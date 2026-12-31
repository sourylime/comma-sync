import SwiftUI
import AppKit
import Network
import ServiceManagement

// MARK: - Drives

final class DriveIndex: ObservableObject {
    @Published var drives: [Drive] = []
    @Published var loading = false
    @Published var offline = false
    @Published var lastIndexed: Date? = nil
    @Published var diag = ""
    @Published var commaWhy = ""
    // The core left a network alone because the comma has never been found on it.
    var skippedNewNetwork: Bool { commaWhy.contains("hasn't been found on this network before") }
    @Published var checkingComma = false
    @Published var progress: IndexProgress? = nil  // while loading: how far the scan is
    @Published var folderDuration: Double? = nil  // how long the footage folder took, without the search for the comma
    @Published var comma: CommaStorage? = nil  // how full the comma is, from the last index
    // The latest scan reached the comma. Otherwise what is known of it is from some earlier day: which
    // drives it is about to delete, and how full it is, may long be different.
    @Published var commaAnswered = false
}

struct CommaStorage: Codable, Equatable {
    let freeKB: Int64
    let totalKB: Int64
    let reserveKB: Int64
    let hourKB: Int64
}

struct Trip: Codable, Equatable {
    let points: Int
    let distanceKm: Double
    let start: [Double]
    let end: [Double]
    let file: String
}

// One line of `list --json --stream`: the on-this-Mac list first ("local"), then the full
// list ("final"). In between come "progress" and "problem" lines.
struct IndexSnapshot: Decodable {
    let phase: String?
    let drives: [Drive]?
    let comma: CommaStorage?
    let stage: String?
    let done: Int?
    let total: Int?
    let message: String?
}

// How far a scan is: "videos", 120 of 512.
struct IndexProgress: Equatable {
    let stage: String
    let done: Int
    let total: Int
    var text: String {
        let count = total > 0 ? " — \(done) of \(total)" : "…"
        switch stage {
        case "folders": return "Looking through your footage folder" + count
        case "chunks": return "Looking through your raw footage" + count
        case "videos": return "Reading new videos" + count
        case "trips": return "Reading trip maps" + count
        case "comma": return total > 0 ? "Searching your network for your comma — \(done * 100 / total)%" : "Searching your network for your comma…"
        default: return "Working…"
        }
    }
}

struct Drive: Identifiable, Codable, Equatable {
    let route: String
    let stamp: String
    let cameras: [String]
    let hasAudio: Bool?
    let sizeKB: Int
    let segments: Int
    let location: String
    var synced: Bool?
    let cameraSizesKB: [String: Int]?
    let deleteSoon: Bool?
    let trip: Trip?
    var extras: [String]?  // the extra videos in its folder: vertical, combined, vr360, wide_180…
    var id: String { route }
    var alreadySynced: Bool { synced == true }

    // Decoded field by field with defaults: a strict decode throws away the ENTIRE list
    // when one row has an unexpected field.
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        func str(_ k: CodingKeys, _ d: String = "") -> String {
            ((try? c.decodeIfPresent(String.self, forKey: k)) ?? nil) ?? d
        }
        func int(_ k: CodingKeys) -> Int {
            ((try? c.decodeIfPresent(Int.self, forKey: k)) ?? nil) ?? 0
        }
        route = str(.route)
        stamp = str(.stamp, route)
        cameras = ((try? c.decodeIfPresent([String].self, forKey: .cameras)) ?? nil) ?? []
        hasAudio = (try? c.decodeIfPresent(Bool.self, forKey: .hasAudio)) ?? nil
        sizeKB = int(.sizeKB)
        segments = int(.segments)
        location = str(.location, "local")
        synced = (try? c.decodeIfPresent(Bool.self, forKey: .synced)) ?? nil
        cameraSizesKB = (try? c.decodeIfPresent([String: Int].self, forKey: .cameraSizesKB)) ?? nil
        deleteSoon = (try? c.decodeIfPresent(Bool.self, forKey: .deleteSoon)) ?? nil
        trip = (try? c.decodeIfPresent(Trip.self, forKey: .trip)) ?? nil
        extras = (try? c.decodeIfPresent([String].self, forKey: .extras)) ?? nil
    }
    func downloadKB(cameras: [String], audio: Bool) -> Int? {
        guard let s = cameraSizesKB else { return nil }
        return cameras.reduce(0) { $0 + (s[$1] ?? 0) } + (audio ? (s["audio"] ?? 0) : 0)
    }
    var onDevice: Bool { location == "device" }
    var stitchedOnly: Bool { location == "stitched" }
    // Not saved yet, and the comma will delete it to make room within about an hour of driving.
    var atRisk: Bool { deleteSoon == true && !alreadySynced }
    // Still to sync: on the comma or here, not stitched yet.
    var unsynced: Bool { !alreadySynced && !stitchedOnly }
    var sizeText: String {
        let mb = Double(sizeKB) / 1024.0
        return mb >= 1024 ? String(format: "%.1f GB", mb / 1024) : String(format: "%.0f MB", mb)
    }
    var subtitle: String {
        var parts = [cameras.joined(separator: ", ")]
        if let a = hasAudio { parts.append(a ? "audio" : "no audio") }
        parts.append(sizeText)
        parts.append("\(segments) min")
        if let t = trip { parts.append(distanceText(t.distanceKm)) }
        return parts.joined(separator: " · ")
    }
}

func distanceText(_ km: Double) -> String {
    let m = Measurement(value: km, unit: UnitLength.kilometers)
    let f = MeasurementFormatter()
    f.unitOptions = .naturalScale
    f.numberFormatter.maximumFractionDigits = 1
    f.unitStyle = .short
    return f.string(from: m)
}

// The cameras chosen for download (labels, core order). Never empty.
func selectedCameras() -> [String] {
    let ud = UserDefaults.standard
    let cams = [("road", "camRoad"), ("wide", "camWide"), ("driver", "camDriver")]
        .filter { (ud.object(forKey: $0.1) as? Bool) ?? true }.map { $0.0 }
    return cams.isEmpty ? ["road", "wide", "driver"] : cams
}

// MARK: - Folders

// Watches whether the chosen folders can be reached and how much room their drives have.
final class FolderWatch: ObservableObject {
    @Published private(set) var outIssue: String?
    @Published private(set) var chunksIssue: String?
    @Published private(set) var outSpace: (free: Int64, total: Int64)?
    @Published private(set) var chunksSpace: (free: Int64, total: Int64)?
    @Published private(set) var worksOverNetwork = false  // both folders are on a network drive
    private var out = "", chunks = ""
    private var checking = false, again = false
    private var observers: [(NotificationCenter, NSObjectProtocol)] = []
    private var timer: Timer?

    init() {
        let ws = NSWorkspace.shared.notificationCenter
        for n in [NSWorkspace.didMountNotification, NSWorkspace.didUnmountNotification,
                  NSWorkspace.didRenameVolumeNotification] {
            observers.append((ws, ws.addObserver(forName: n, object: nil, queue: .main) { [weak self] _ in self?.recheck() }))
        }
        let nc = NotificationCenter.default
        observers.append((nc, nc.addObserver(forName: NSApplication.didBecomeActiveNotification, object: nil,
                                             queue: .main) { [weak self] _ in self?.recheck() }))
        // Free space changes as drives download; a minute is plenty for a gauge.
        timer = Timer.scheduledTimer(withTimeInterval: 60, repeats: true) { [weak self] _ in self?.recheck() }
    }
    deinit { for (c, o) in observers { c.removeObserver(o) } }

    func watch(out: String, chunks: String) {
        self.out = out
        self.chunks = chunks
        recheck()
    }

    func recheck() {
        guard !checking else { again = true; return }  // a network drive can take its time to answer
        checking = true
        let (a, b) = (out, chunks)
        DispatchQueue.global(qos: .utility).async {
            let o = Self.problem(a), c = b.isEmpty ? o : Self.problem(b)
            DispatchQueue.main.async {
                guard a == self.out, b == self.chunks else { return }
                if o != self.outIssue { self.outIssue = o }
                if c != self.chunksIssue { self.chunksIssue = c }
            }
            let os = Self.space(a), cs = Self.space(b.isEmpty ? a : b)
            let far = os != nil && cs != nil && Self.onNetwork(a) && Self.onNetwork(b.isEmpty ? a : b)
            DispatchQueue.main.async {
                self.checking = false
                if self.again { self.again = false; self.recheck() }
                if self.worksOverNetwork != far { self.worksOverNetwork = far }
                self.outSpace = os
                self.chunksSpace = cs
            }
        }
    }

    var blockReason: String? { outIssue ?? chunksIssue }

    static func problem(_ path: String) -> String? {
        let parts = (path as NSString).pathComponents
        guard parts.count >= 3, parts[0] == "/", parts[1] == "Volumes" else { return nil }
        let vol = "/Volumes/" + parts[2]
        let mountedAt = try? URL(fileURLWithPath: vol).resourceValues(forKeys: [.volumeURLKey]).volume?.path
        if mountedAt != vol {
            return "“\(parts[2])” isn't connected — plug the drive in before starting a transfer."
        }
        return nil
    }

    static func onNetwork(_ path: String) -> Bool {
        var url = URL(fileURLWithPath: path)
        while !FileManager.default.fileExists(atPath: url.path), url.path != "/" { url.deleteLastPathComponent() }
        return (try? url.resourceValues(forKeys: [.volumeIsLocalKey]))?.volumeIsLocal == false
    }

    // Free and total space of the volume holding path (its nearest existing folder).
    static func space(_ path: String) -> (free: Int64, total: Int64)? {
        guard !path.isEmpty, problem(path) == nil else { return nil }
        var url = URL(fileURLWithPath: path)
        while !FileManager.default.fileExists(atPath: url.path), url.path != "/" { url.deleteLastPathComponent() }
        guard let v = try? url.resourceValues(forKeys: [.volumeAvailableCapacityForImportantUsageKey,
                                                        .volumeAvailableCapacityKey, .volumeTotalCapacityKey]),
              let total = v.volumeTotalCapacity else { return nil }
        // The first figure counts what macOS would clear out to make room, but only the Mac's
        // own disks have it: for a network drive it is 0, however much is free.
        let free = max(v.volumeAvailableCapacityForImportantUsage ?? 0, Int64(v.volumeAvailableCapacity ?? 0))
        return (free, Int64(total))
    }
}

// MARK: - The app's state

enum SyncOrder: String, CaseIterable, Identifiable {
    case oldest, newest, choose
    var id: String { rawValue }
    var title: String {
        switch self {
        case .oldest: return "Oldest first"
        case .newest: return "Newest first"
        case .choose: return "Let me choose the order each time"
        }
    }
}

// Light or dark windows, or whichever the Mac is using.
enum Appearance: String, CaseIterable, Identifiable {
    case system, light, dark
    var id: String { rawValue }
    var title: String {
        switch self {
        case .system: return "Follow the system"
        case .light: return "Light"
        case .dark: return "Dark"
        }
    }
    static func apply() {
        switch Appearance(rawValue: UserDefaults.standard.string(forKey: "appearance") ?? "") ?? .system {
        case .system: NSApp.appearance = nil
        case .light: NSApp.appearance = NSAppearance(named: .aqua)
        case .dark: NSApp.appearance = NSAppearance(named: .darkAqua)
        }
    }
}

// How far putting in a new version is. done is nil when there is nothing to count.
struct UpdateProgress: Equatable {
    let text: String
    let done: Double?
}

struct AppAlert: Identifiable {
    let id = UUID()
    let title: String
    let message: String
    var confirmTitle: String? = nil
    var onConfirm: (() -> Void)? = nil
    var otherTitle: String? = nil
    var onOther: (() -> Void)? = nil
}

// What `ssh-key --json` answers.
struct SSHKey: Decodable {
    let state: String  // ready, none, problem
    let line: String?  // the public half, as GitHub takes it
    let why: String?
    enum CodingKeys: String, CodingKey { case state, line = "public", why }
}

final class AppModel: ObservableObject {
    static let shared = AppModel()

    let runner = SyncRunner()
    let index = DriveIndex()
    let folders = FolderWatch()
    let thumbs = ThumbnailStore()
    let maps = MapStore()
    let viewer = ViewerStore()
    private(set) var auto: AutoSync!

    @Published var page = Page.sync  // of the main window
    @Published var updateVersion: String? = nil
    @Published var updateURL = ""
    @Published var updateNote = ""  // what the Check for Updates button found
    @Published var updating: UpdateProgress? = nil  // while a new version is being put in
    @Published var updatedTo: String? = nil  // just opened after an update
    @Published var updateWhyNot: String? = nil  // why this copy can't update itself
    @Published var ffmpegMissing = false
    @Published var key: SSHKey? = nil
    @Published var keyClosed = false  // the notice that there is none
    @Published var keyCopied = false
    // One was made here, and isn't known to be on GitHub yet.
    @Published var keyToAdd = UserDefaults.standard.bool(forKey: "keyToAdd") {
        didSet { ud.set(keyToAdd, forKey: "keyToAdd"); keyCopied = false }
    }
    // Shown as an app-wide alert, whichever window is in front.
    var alert: AppAlert? = nil {
        didSet {
            guard let a = alert else { return }
            DispatchQueue.main.async { [weak self] in
                self?.alert = nil
                let n = NSAlert()
                n.messageText = a.title
                n.informativeText = a.message
                if let t = a.confirmTitle { n.addButton(withTitle: t) }
                if let t = a.otherTitle { n.addButton(withTitle: t) }
                n.addButton(withTitle: a.confirmTitle == nil ? "OK" : "Cancel")
                NSApp.activate(ignoringOtherApps: true)
                switch n.runModal() {
                case .alertFirstButtonReturn: if a.confirmTitle != nil { a.onConfirm?() }
                case .alertSecondButtonReturn: if a.otherTitle != nil { a.onOther?() }
                default: break
                }
            }
        }
    }
    // Drives offered for ordering before a Sync New (the "let me choose" order).
    @Published var orderCandidates: [Drive]? = nil

    private var scanProc: Process? = nil
    private var scanGeneration = 0
    private var fetchingPictures = false
    private let netPrimer = LocalNetworkPrimer()
    private var ud: UserDefaults { .standard }

    var outputDir: String { ud.string(forKey: "outputDir") ?? "" }
    var chunksDir: String { ud.string(forKey: "chunksDir") ?? "" }
    var syncOrder: SyncOrder { SyncOrder(rawValue: ud.string(forKey: "syncOrder") ?? "") ?? .oldest }

    private init() {
        migrate()
        auto = AutoSync(model: self)
        runner.onExtra = { [weak self] route, kind in
            guard let self, let i = self.index.drives.firstIndex(where: { $0.route == route }) else { return }
            var d = self.index.drives[i]
            if d.extras?.contains(kind) != true { d.extras = (d.extras ?? []) + [kind]; self.index.drives[i] = d }
            self.viewer.added(to: d.stamp)
        }
        // Whatever is switched, in whichever window, reaches a run that is under way.
        NotificationCenter.default.addObserver(forName: UserDefaults.didChangeNotification, object: nil, queue: .main) { [weak self] _ in
            self?.switchLive()
        }
    }

    // Runs once per launch, before anything reads the settings.
    private func migrate() {
        // The first launch after updating from 1.3.0 or older, which kept its settings under
        // another identifier. foldersConfirmed is always set below, so this happens once.
        if Bundle.main.bundleIdentifier == OldSettings.newID, ud.object(forKey: "foldersConfirmed") == nil,
           let old = ud.persistentDomain(forName: OldSettings.oldID) {
            for (key, value) in OldSettings.carriedOver(old) where ud.object(forKey: key) == nil {
                ud.set(value, forKey: key)
            }
        }
        // Up to 2.0.1 the Settings window had one small size, which macOS remembers.
        if !ud.bool(forKey: "settingsResizes") {
            ud.removeObject(forKey: "NSWindow Frame com_apple_SwiftUI_Settings_window")
            ud.set(true, forKey: "settingsResizes")
        }
        // Folders set by an earlier version count as chosen; only a brand-new install is
        // asked to confirm where footage goes.
        if ud.object(forKey: "foldersConfirmed") == nil {
            ud.set(!(ud.string(forKey: "outputDir") ?? "").isEmpty, forKey: "foldersConfirmed")
        }
        // The chunks folder follows the output folder unless it was chosen separately.
        if ud.object(forKey: "chunksCustom") == nil {
            let o = ud.string(forKey: "outputDir") ?? "", c = ud.string(forKey: "chunksDir") ?? ""
            ud.set(!c.isEmpty && c != o + "/Raw HEVC Chunks", forKey: "chunksCustom")
        }
        // A new install saves footage in Movies, never next to the app (that was
        // /Applications/Comma Footage, on the internal disk).
        if outputDir.isEmpty {
            let movies = FileManager.default.urls(for: .moviesDirectory, in: .userDomainMask).first
                ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Movies")
            ud.set(movies.appendingPathComponent("Comma Footage").path, forKey: "outputDir")
        }
        followChunks()
    }

    // Keeps the chunks folder inside the output folder until the user picks one of its own.
    func followChunks() {
        if !ud.bool(forKey: "chunksCustom") || chunksDir.isEmpty {
            ud.set(outputDir + "/Raw HEVC Chunks", forKey: "chunksDir")
        }
    }

    func launched() {
        Notifier.shared.setUp()
        // Trip maps start out light or dark as the Mac is, and stay that way until changed.
        if ud.string(forKey: "mapStyle") == nil {
            ud.set(ud.string(forKey: "AppleInterfaceStyle") == "Dark" ? "dark" : "light", forKey: "mapStyle")
        }
        netPrimer.prime()
        folders.watch(out: outputDir, chunks: chunksDir)
        if index.drives.isEmpty { index.drives = loadCachedDrives() }
        checkTools()
        checkKey()
        // One may have been made in Terminal meanwhile.
        NotificationCenter.default.addObserver(forName: NSApplication.didBecomeActiveNotification, object: nil, queue: .main) { [weak self] _ in
            if let k = self?.key, k.state != "ready" { self?.checkKey() }
        }
        noteFinishedUpdate()
        checkForUpdate()
        checkMaps()
        // An app that is left open hears about new releases too. By the clock: a timer doesn't count the hours the Mac sleeps.
        Timer.scheduledTimer(withTimeInterval: 60, repeats: true) { [weak self] _ in
            guard let self, (self.ud.object(forKey: "autoUpdateCheck") as? Bool) ?? true else { return }
            if Date() >= self.nextUpdateCheck { self.checkForUpdate() }
            if Date() >= self.nextMapsCheck { self.checkMaps() }
        }
        auto.start()
    }

    // MARK: tools

    func checkTools() {
        ffmpegMissing = findTool("ffmpeg") == nil || findTool("ffprobe") == nil
    }

    // MARK: this Mac's key

    // The comma only lets in computers whose key is on its owner's GitHub account. The core says what there
    // is, and makes one when asked. It never writes over what is there.
    func checkKey(create: Bool = false) {
        runCore(["ssh-key", "--json"] + (create ? ["--create"] : []), env: [:]) { [weak self] ok, out, err in
            guard let self else { return }
            if ok, let k = try? JSONDecoder().decode(SSHKey.self, from: Data(out.utf8)) {
                self.key = k
                if create { self.keyToAdd = true }
            } else if create {
                self.alert = AppAlert(title: "No key was made", message: err)
            }
        }
    }

    func copyKey() {
        guard let line = key?.line else { return }
        NSPasteboard.general.clearContents()
        keyCopied = NSPasteboard.general.setString(line, forType: .string)
    }

    func openKeyPage() {
        if let u = URL(string: "https://github.com/settings/ssh/new") { NSWorkspace.shared.open(u) }
    }

    // MARK: environment for the core

    func engineEnv() -> [String: String] {
        var env = ProcessInfo.processInfo.environment
        env["PATH"] = Paths.searchPath
        env["ROOT"] = outputDir
        if !chunksDir.isEmpty { env["CHUNKS_DIR"] = chunksDir }
        env["WITH_AUDIO"] = ((ud.object(forKey: "syncAudio") as? Bool) ?? true) ? "1" : "0"
        if ud.bool(forKey: "limitPower") { env["BWLIMIT"] = "3m" }
        env.merge(commaEnv) { $1 }
        env["SYNC_ORDER_BY"] = syncOrder == .newest ? "newest" : "oldest"
        env["AT_RISK_FIRST"] = ((ud.object(forKey: "atRiskFirst") as? Bool) ?? true) ? "1" : "0"
        env["WITH_TRIPS"] = ud.bool(forKey: "withTrips") ? "1" : "0"
        env.merge(mapEnv) { $1 }
        let cams = selectedCameras()
        env["CAMERAS"] = cams.joined(separator: ",")
        return env.merging(liveEnv(cams)) { $1 }
    }

    // Where the comma is, if the user says so in Settings. Otherwise the engine finds it.
    var commaEnv: [String: String] {
        let address = (ud.string(forKey: "commaAddress") ?? "").trimmingCharacters(in: .whitespaces)
        return address.isEmpty ? [:] : ["COMMA_IP": address]
    }

    // How trip maps are drawn.
    var mapEnv: [String: String] {
        ["MAP_STREETS": ((ud.object(forKey: "mapStreets") as? Bool) ?? true) ? "1" : "0",
         "MAP_STYLE": ud.string(forKey: "mapStyle") ?? "light"]
    }

    // The settings that can be switched while a sync runs, for the cameras it downloads.
    private func liveEnv(_ cams: [String]) -> [String: String] {
        var env: [String: String] = [:]
        env["SYNC_ORDER"] = ((ud.object(forKey: "syncAllFirst") as? Bool) ?? true) ? "all-first" : "per-drive"
        env["EXTRAS_LAST"] = ((ud.object(forKey: "extrasLast") as? Bool) ?? true) ? "1" : "0"
        env["CLEAN_RAW"] = ud.bool(forKey: "autoDelete") ? "1" : "0"
        let canCombine = cams.count >= 2, view = VRView.chosen
        let canVertical = cams.contains("wide") && cams.contains("driver")
        env["WITH_COMBINED"] = (ud.bool(forKey: "withCombined") && canCombine) ? "1" : "0"
        env["WITH_360"] = (ud.bool(forKey: "with360") && view.possible(cams)) ? "1" : "0"
        env["VR_VIEW"] = view.rawValue
        env["VR_QUALITY"] = ud.string(forKey: "vrQuality") ?? "best"
        env["EXTRAS_CODEC"] = ud.string(forKey: "extrasCodec") ?? "auto"
        env["WITH_VERTICAL"] = (ud.bool(forKey: "withVertical") && canVertical) ? "1" : "0"
        env["VERTICAL_DRIVER_POS"] = ud.string(forKey: "verticalDriverPos") ?? "bottom"
        // With other cameras chosen for the next sync, the roles may be for those.
        if cams == selectedCameras() {
            env["PRIMARY_CAM"] = ud.string(forKey: "primaryCam") ?? "road"
            env["SECONDARY_CAM"] = ud.string(forKey: "secondaryCam") ?? "wide"
            env["TERTIARY_CAM"] = ud.string(forKey: "tertiaryCam") ?? "driver"
        }
        return env
    }

    private func switchLive() {
        guard runner.isRunning else { return }
        runner.switchLive(liveEnv((runner.env["CAMERAS"] ?? "").split(separator: ",").map(String.init)))
    }

    // MARK: starting work

    // Why work can't start right now (shown in an alert), or nil.
    private func startProblem() -> String? {
        if updating != nil { return "A new version of Comma Sync is being installed." }
        if let why = folders.blockReason { return why }
        checkTools()
        if ffmpegMissing { return "ffmpeg isn't installed, and Comma Sync needs it to make the videos. Install it with Homebrew — brew install ffmpeg — then try again." }
        return nil
    }

    // First sync on a new install: say where the footage will go before writing anything.
    private func confirmFolders(_ go: @escaping () -> Void) {
        if ud.bool(forKey: "foldersConfirmed") { go(); return }
        alert = AppAlert(title: "Save footage here?",
                         message: "Stitched videos will be saved in:\n\(outputDir)\n\nTemporary files, such as the raw footage from the comma, go in:\n\(chunksDir)\n\nA drive is about 6 GB an hour of driving. You can change either folder on the Sync page.",
                         confirmTitle: "Continue", onConfirm: { [weak self] in
                             self?.ud.set(true, forKey: "foldersConfirmed"); go()
                         }, otherTitle: "Choose Folders…", onOther: {
                             showMainWindow()
                         })
    }

    // Sync New. interactive=false (auto-sync) never asks anything.
    func syncNew(interactive: Bool = true) {
        guard !runner.isRunning else { return }
        if let p = startProblem() {
            if interactive { alert = AppAlert(title: "Can't sync yet", message: p) }
            return
        }
        let go = { [weak self] in
            guard let self else { return }
            if interactive && self.syncOrder == .choose {
                self.offerOrder()
                return
            }
            self.runner.start(args: ["sync"], routes: [], env: self.engineEnv(), automatic: !interactive, onFinish: { [weak self] in self?.afterRun() })
        }
        if interactive { confirmFolders(go) } else if ud.bool(forKey: "foldersConfirmed") { go() }
    }

    // Drives in the chosen sync order (oldest or newest first; "let me choose" starts from
    // oldest), with those the comma will delete soon on top when that's switched on.
    func orderedForSync(_ ds: [Drive]) -> [Drive] {
        let atRiskFirst = (ud.object(forKey: "atRiskFirst") as? Bool) ?? true
        let newest = syncOrder == .newest
        return ds.sorted { a, b in
            if atRiskFirst && a.atRisk != b.atRisk { return a.atRisk }
            return newest ? a.stamp > b.stamp : a.stamp < b.stamp
        }
    }

    // "Let me choose": the drives Sync New would take, for dragging into order.
    private func offerOrder() {
        let list = orderedForSync(index.drives.filter { $0.unsynced })
        if list.isEmpty {
            // Nothing known to be pending: let the core look for itself.
            runner.start(args: ["sync"], routes: [], env: engineEnv(), onFinish: { [weak self] in self?.afterRun() })
            return
        }
        orderSkipSynced = true
        orderCandidates = list
    }
    private var orderSkipSynced = true

    // Several drives at once (Download All, the selection): in the chosen sync order, or
    // offered for ordering first when that's what was chosen.
    func process(_ ds: [Drive], skipSynced: Bool) {
        guard !ds.isEmpty, !runner.isRunning else { return }
        let ordered = orderedForSync(ds)
        if syncOrder == .choose && ordered.count > 1 {
            orderSkipSynced = skipSynced
            orderCandidates = ordered
            return
        }
        startBatch(ordered.map { $0.route }, skipSynced: skipSynced)
    }

    // Transfers and renders follow the given order exactly.
    func startOrdered(_ routes: [String]) {
        orderCandidates = nil
        startBatch(routes, skipSynced: orderSkipSynced)
    }

    func startBatch(_ routes: [String], skipSynced: Bool = false) {
        guard !routes.isEmpty, !runner.isRunning else { return }
        if let p = startProblem() { alert = AppAlert(title: "Can't start yet", message: p); return }
        confirmFolders { [weak self] in
            guard let self else { return }
            var args = ["batch"]
            if skipSynced { args.append("--skip-synced") }
            self.runner.start(args: args + routes, routes: routes, env: self.engineEnv(),
                              onFinish: { [weak self] in self?.afterRun() })
        }
    }

    // New trip maps for finished drives, from their GPS tracks.
    func redoMaps(_ routes: [String]) {
        guard !routes.isEmpty, !runner.isRunning else { return }
        if let p = startProblem() { alert = AppAlert(title: "Can't start yet", message: p); return }
        runner.start(args: ["maps"] + routes, routes: routes, env: engineEnv(),
                     onFinish: { [weak self] in self?.afterRun() })
    }

    private func afterRun() {
        folders.recheck()
        thumbs.forgetMissing()
        if reloadsOnOpen { refreshDrives() } else { markSynced(runner.doneRoutes) }
        if runner.runArgs.first == "sync" { auto.ran(runner) }
        if let m = runner.busyMessage { alert = AppAlert(title: "Already syncing", message: m) }
    }

    // MARK: index

    private func loadCachedDrives() -> [Drive] {
        guard let data = ud.data(forKey: "cachedDrives"),
              let d = try? JSONDecoder().decode([Drive].self, from: data) else { return [] }
        return d
    }

    private func saveDrives(_ ds: [Drive]) {
        guard let data = try? JSONEncoder().encode(ds) else { return }
        ud.set(data, forKey: "cachedDrives")
        ud.set(folderPair, forKey: "cachedDrivesFrom")
        ud.set(index.lastIndexed, forKey: "cachedDrivesAt")
        ud.set(index.offline, forKey: "cachedDrivesOffline")
    }

    private var folderPair: String { outputDir + "\n" + chunksDir }
    // Settings ▸ Display: scan each time the Drives page opens, or only when asked to.
    private var reloadsOnOpen: Bool { (ud.object(forKey: "indexOnOpen") as? Bool) ?? true }

    // The Drives page was opened.
    func drivesOpened() {
        guard !index.loading else { return }
        // Going back and forth between the pages isn't a reason to look through everything again.
        if let at = index.lastIndexed, Date().timeIntervalSince(at) < 60, !index.drives.isEmpty, ud.string(forKey: "cachedDrivesFrom") == folderPair { return }
        if reloadsOnOpen || !showSavedDrives() { refreshDrives() }
    }

    // The last list, if it's of the folders in use now.
    private func showSavedDrives() -> Bool {
        guard ud.string(forKey: "cachedDrivesFrom") == folderPair else { return false }
        if index.drives.isEmpty { index.drives = loadCachedDrives() }
        if index.lastIndexed == nil { // when it was made, in an earlier session
            index.lastIndexed = ud.object(forKey: "cachedDrivesAt") as? Date
            index.offline = ud.bool(forKey: "cachedDrivesOffline")
        }
        return !index.drives.isEmpty
    }

    // Without a scan after a run, the list still has to know what the run did.
    private func markSynced(_ routes: Set<String>) {
        guard !index.loading, showSavedDrives() else { return }
        var ds = index.drives
        for i in ds.indices where routes.contains(ds[i].route) && !ds[i].stitchedOnly { ds[i].synced = true }
        index.drives = ds
        saveDrives(ds)
        // Which extra videos they have now is in their folders, which may be on the network.
        let done = ds.filter { routes.contains($0.route) }.map { ($0.stamp, outputFolder(for: $0).path) }
        DispatchQueue.global(qos: .utility).async {
            var found: [String: [String]] = [:]
            for (stamp, folder) in done {
                let kinds = ((try? FileManager.default.contentsOfDirectory(atPath: folder)) ?? []).filter { $0.hasPrefix(stamp + "__") && $0.hasSuffix(".mp4") }
                    .map { String($0.dropFirst(stamp.count + 2).dropLast(4).split(separator: " ").first ?? "") }
                found[stamp] = kinds.filter { !["road", "wide", "driver"].contains($0) }
            }
            DispatchQueue.main.async {
                guard !self.index.loading else { return }
                var ds = self.index.drives
                for i in ds.indices { if let x = found[ds[i].stamp] { ds[i].extras = x } }
                self.index.drives = ds
                self.saveDrives(ds)
            }
        }
    }

    // searchNew also looks on networks the comma has never been found on.
    func refreshDrives(searchNew: Bool = false) {
        // Never refuse. A stuck scan used to leave "indexing" set forever.
        if let p = scanProc, p.isRunning {
            killTree(p.processIdentifier, SIGKILL)
            scanProc = nil
        }
        scanGeneration += 1
        let generation = scanGeneration
        index.loading = true
        index.checkingComma = false
        index.progress = nil
        index.folderDuration = nil
        let root = outputDir, chunks = chunksDir, comma = commaEnv, scanned = folderPair
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            let r = Self.runIndex(core: Paths.core, root: root, chunks: chunks, comma: comma, searchNew: searchNew, onStart: { p in
                DispatchQueue.main.async { if generation == self?.scanGeneration { self?.scanProc = p } }
            }, onProgress: { p in
                DispatchQueue.main.async {
                    // The comma is looked for at the same time; its steps only matter once the folder is done.
                    guard let self, generation == self.scanGeneration, p.stage != "comma" || self.index.checkingComma else { return }
                    self.index.progress = p
                }
            }, onLocal: { local, took in
                DispatchQueue.main.async {
                    guard let self, generation == self.scanGeneration else { return }
                    self.index.checkingComma = true
                    self.index.folderDuration = took
                    self.index.progress = nil
                    guard !local.isEmpty else { return }
                    let haveRoutes = Set(local.map { $0.route }), haveStamps = Set(local.map { $0.stamp })
                    var merged = local + self.loadCachedDrives().filter {
                        $0.onDevice && !haveRoutes.contains($0.route) && !haveStamps.contains($0.stamp)
                    }
                    merged.sort { $0.stamp > $1.stamp }
                    self.index.drives = merged
                }
            })
            DispatchQueue.main.async {
                guard let self, generation == self.scanGeneration else { return }
                self.scanProc = nil
                self.index.loading = false
                self.index.checkingComma = false
                self.index.progress = nil
                self.index.lastIndexed = Date()
                self.index.diag = r.diag
                self.index.commaWhy = r.why
                if let c = r.comma { self.index.comma = c }
                self.index.offline = !r.reached
                self.index.commaAnswered = r.reached
                if r.reached, self.keyToAdd { self.keyToAdd = false }  // it let this Mac in
                guard !r.drives.isEmpty else { return }
                self.index.diag = ""
                var merged = r.drives
                if !r.reached {
                    let haveRoutes = Set(r.drives.map { $0.route }), haveStamps = Set(r.drives.map { $0.stamp })
                    merged += self.loadCachedDrives().filter {
                        $0.onDevice && !haveRoutes.contains($0.route) && !haveStamps.contains($0.stamp)
                    }
                    merged.sort { $0.stamp > $1.stamp }
                }
                self.index.drives = merged
                if scanned == self.folderPair { self.saveDrives(merged) }
                if r.reached { self.fetchPictures(merged) }
            }
        }
    }

    // Small stills of the drives that are only on the comma. They come in after the list, so
    // it isn't held up, and each is fetched once.
    private func fetchPictures(_ ds: [Drive]) {
        let want = ds.filter { $0.onDevice && !$0.alreadySynced && !thumbs.has($0) }
        guard !want.isEmpty, !fetchingPictures else { return }
        fetchingPictures = true
        runCore(["pictures", thumbs.dir.path] + want.map { "\($0.route)=\($0.stamp)" }, env: commaEnv.merging(["ROOT": outputDir]) { $1 },
                onEvent: { [weak self] ev in if ev.type == "picture", let name = ev.message { self?.thumbs.arrived(name) } },
                done: { [weak self] _, _, _ in self?.fetchingPictures = false })
    }

    struct IndexResult { let drives: [Drive]; let diag: String; let took: Double; let why: String; let comma: CommaStorage?
        let reached: Bool  // the comma answered, even if everything on it is already here
    }

    // Runs `list --json --stream` and reports what happened, logging the outcome so a scan
    // that comes back empty can be diagnosed from facts rather than guesswork.
    private static func runIndex(core: String, root: String, chunks: String, comma: [String: String], searchNew: Bool,
                                 onStart: (Process) -> Void,
                                 onProgress: @escaping (IndexProgress) -> Void,
                                 onLocal: @escaping ([Drive], Double) -> Void) -> IndexResult {
        let started = Date()
        let p = Process()
        p.executableURL = URL(fileURLWithPath: core)
        p.arguments = ["list", "--json", "--stream"]
        var env = ProcessInfo.processInfo.environment
        env["PATH"] = Paths.searchPath
        env["ROOT"] = root
        if !chunks.isEmpty { env["CHUNKS_DIR"] = chunks }
        if searchNew { env["SCAN_NEW_NETWORKS"] = "1" }
        env.merge(comma) { $1 }
        p.environment = env
        let out = Pipe(), err = Pipe()
        p.standardOutput = out
        p.standardError = err
        do { try p.run() } catch {
            return IndexResult(drives: [], diag: "The scan couldn't start: \(error.localizedDescription)", took: 0, why: "", comma: nil, reached: false)
        }
        onStart(p)
        let errLock = NSLock()
        var errText = ""
        let errDone = DispatchSemaphore(value: 0)
        DispatchQueue.global(qos: .utility).async {
            let d = err.fileHandleForReading.readDataToEndOfFile()
            errLock.lock(); errText = String(decoding: d, as: UTF8.self); errLock.unlock()
            errDone.signal()
        }
        // A scan may take as long as it needs while it keeps getting somewhere. It is stopped
        // only after a stretch without a single step: 45 s for the footage folder (a network
        // drive that stopped answering), longer for the comma, whose list comes in one piece.
        let beat = NSLock()
        var lastStep = Date(), readingFolder = true, stalled = false
        let watchdog = DispatchSource.makeTimerSource(queue: .global(qos: .utility))
        watchdog.schedule(deadline: .now() + 1, repeating: 1)
        watchdog.setEventHandler {
            beat.lock()
            let quiet = Date().timeIntervalSince(lastStep), limit = readingFolder ? 45.0 : 120.0
            let stop = !stalled && quiet > limit && p.isRunning
            if stop { stalled = true }
            beat.unlock()
            if stop { killTree(p.processIdentifier, SIGKILL) }
        }
        watchdog.resume()

        var all = Data()  // the start of the output, for the log
        var received = 0
        var final: [Drive]? = nil
        var comma: CommaStorage? = nil
        var decodeError = ""
        var problem = ""
        var local: [Drive]? = nil
        var localAt: Double? = nil
        var steps: [String: IndexProgress] = [:]
        let dec = JSONDecoder()
        let split = LineSplitter()
        func handle(_ line: String) {
            guard !line.isEmpty else { return }
            let data = Data(line.utf8)
            if line.first == "[" {
                do { final = try dec.decode([Drive].self, from: data) } catch { decodeError = "\(error)" }
                return
            }
            do {
                let snap = try dec.decode(IndexSnapshot.self, from: data)
                // The comma's steps don't show that the footage folder is still answering.
                beat.lock()
                if snap.phase == "local" { readingFolder = false }
                if !readingFolder || snap.stage != "comma" { lastStep = Date() }
                beat.unlock()
                switch snap.phase {
                case "progress":
                    let step = IndexProgress(stage: snap.stage ?? "", done: snap.done ?? 0, total: snap.total ?? 0)
                    steps[step.stage] = step
                    onProgress(step)
                case "problem":
                    problem = snap.message ?? ""
                case "local":
                    let took = Date().timeIntervalSince(started)
                    localAt = took
                    local = snap.drives ?? []
                    onLocal(local ?? [], took)
                default:
                    final = snap.drives ?? []
                    comma = snap.comma
                }
            } catch { decodeError = "\(error)" }
        }
        let fh = out.fileHandleForReading
        while true {
            let chunk = fh.availableData
            if chunk.isEmpty { break }
            if all.count < 400 { all.append(chunk) }
            received += chunk.count
            split.feed(chunk).forEach(handle)
        }
        split.finish().forEach(handle)
        p.waitUntilExit()
        watchdog.cancel()
        _ = errDone.wait(timeout: .now() + 2)
        errLock.lock(); let errOut = errText; errLock.unlock()
        let took = Date().timeIntervalSince(started)

        // Stopped while waiting for the comma: what's in the footage folder still stands.
        let result = final ?? local ?? []
        beat.lock(); let gaveUp = stalled; beat.unlock()
        if gaveUp && local == nil {
            problem = "Your footage folder stopped answering, so the scan was stopped. Check that its drive or NAS is connected, then scan again. It carries on from where it was."
        }
        var diag = ""
        if !problem.isEmpty { diag = problem }
        else if result.isEmpty {
            if !decodeError.isEmpty { diag = "The scan's results couldn't be read. Details are in the index log." }
            else if final == nil { diag = "The scan ended before it finished. Scan again; details are in the index log." }
        }
        let head = String(decoding: all.prefix(400), as: UTF8.self)
        let phases = localAt.map { String(format: "this Mac at %.2fs, ", $0) } ?? ""
        let log = """
        [\(Date())] exit=\(p.terminationStatus) stdout=\(received)B rows=\(result.count) took=\(String(format: "%.2f", took))s (\(phases)complete at \(String(format: "%.2f", took))s)
        ROOT=\(root)
        CHUNKS=\(chunks)
        steps: \(steps.values.map { "\($0.stage) \($0.done)/\($0.total)" }.sorted().joined(separator: ", "))\(gaveUp ? " — stopped: no progress" : "")
        problem: \(problem)
        stderr: \(errOut.trimmingCharacters(in: .whitespacesAndNewlines))
        decodeError: \(decodeError)
        stdout[0..400]: \(head)

        """
        appendIndexLog(log)
        let why = errOut.split(whereSeparator: { $0.isNewline }).map(String.init)
            .last(where: { $0.hasPrefix("comma unreachable: ") })
            .map { String($0.dropFirst("comma unreachable: ".count)) } ?? ""
        return IndexResult(drives: result.sorted { $0.stamp > $1.stamp }, diag: diag, took: took, why: why, comma: comma,
                           reached: final != nil && why.isEmpty)
    }

    // The index log, kept to its last ~500 KB.
    private static func appendIndexLog(_ s: String) {
        let dir = Paths.logsDir
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let url = dir.appendingPathComponent("index.log")
        if let a = try? FileManager.default.attributesOfItem(atPath: url.path)[.size] as? Int, a > 1_000_000,
           let d = try? Data(contentsOf: url) {
            try? d.suffix(500_000).write(to: url)
        }
        if let h = try? FileHandle(forWritingTo: url) {
            h.seekToEndOfFile(); h.write(Data(s.utf8)); try? h.close()
        } else {
            try? s.write(to: url, atomically: true, encoding: .utf8)
        }
    }

    // MARK: update check

    private var nextUpdateCheck = Date.distantPast, nextMapsCheck = Date.distantPast

    private func checkMaps() {
        guard (ud.object(forKey: "autoUpdateCheck") as? Bool) ?? true else { return }
        nextMapsCheck = Date() + 12 * 3600
        maps.check { [weak self] in self?.nextMapsCheck = Date() + 900 }
    }

    // asked: someone pressed the button, so it checks whatever the setting is and says what
    // it found.
    func checkForUpdate(asked: Bool = false) {
        updateNote = asked ? "Checking…" : ""
        guard asked || (ud.object(forKey: "autoUpdateCheck") as? Bool) ?? true else { updateVersion = nil; return }
        nextUpdateCheck = Date() + 600 // without an answer; else later
        let note = { (s: String) in DispatchQueue.main.async { if asked { self.updateNote = s } } }
        let core = Paths.core, version = appVersion
        DispatchQueue.global().async {
            let p = Process()
            p.executableURL = URL(fileURLWithPath: core)
            p.arguments = ["update-check", "--current", version, "--json"]
            var env = ProcessInfo.processInfo.environment
            env["PATH"] = Paths.searchPath
            p.environment = env
            let out = Pipe()
            p.standardOutput = out
            p.standardError = Pipe()
            do { try p.run() } catch { note("The check couldn't start."); return }
            let data = out.fileHandleForReading.readDataToEndOfFile()
            p.waitUntilExit()
            struct U: Decodable { let updateAvailable: Bool; let tag: String?; let url: String?; let error: String? }
            guard let u = try? JSONDecoder().decode(U.self, from: data), u.error == nil else {
                note("GitHub couldn't be reached. Try again later.")
                return
            }
            DispatchQueue.main.async { self.nextUpdateCheck = Date() + 2 * 3600 }
            guard u.updateAvailable, let tag = u.tag, let url = u.url, Self.trustedReleaseURL(url) else {
                note("You have the newest version.")
                return
            }
            note("\(tag) is available. Get it on the Sync page.")
            DispatchQueue.main.async {
                guard asked || tag != self.closedUpdate else { return }
                self.updateVersion = tag
                self.updateURL = url
            }
        }
    }

    // It isn't shown again until the next start, or until the button in Settings is pressed.
    private var closedUpdate: String?
    func closeUpdateNotice() { closedUpdate = updateVersion; updateVersion = nil }

    // Only this project's own GitHub pages are ever opened from the update banner.
    static func trustedReleaseURL(_ s: String) -> Bool {
        guard let u = URL(string: s), u.scheme == "https", u.host == "github.com" else { return false }
        return u.path.hasPrefix("/sourylime/comma-sync/") && !u.pathComponents.contains("..")
    }

    // MARK: one-click updates (opt-in)

    // Whether this copy can replace itself, for Settings and the banner.
    func checkUpdateSupport() {
        if isBeta { updateWhyNot = "The beta doesn't update itself. This works in the regular app."; return }
        runCore(["update-support", "--app", Bundle.main.bundlePath], env: [:]) { _, out, _ in
            struct S: Decodable { let kind: String?; let why: String? }
            guard let s = try? JSONDecoder().decode(S.self, from: Data(out.utf8)) else { return }
            self.updateWhyNot = s.kind == nil ? (s.why ?? "This copy can't update itself.") : nil
        }
    }

    var oneClickUpdates: Bool { ud.bool(forKey: "oneClickUpdate") && updateWhyNot == nil }

    func openReleasePage() {
        if Self.trustedReleaseURL(updateURL), let u = URL(string: updateURL) { NSWorkspace.shared.open(u) }
    }

    func offerUpdate() {
        guard let v = updateVersion, updating == nil, !runner.isRunning else { return }
        alert = AppAlert(title: "Update to \(v)?",
                         message: "Comma Sync downloads it from the project's GitHub page and checks it, then closes and opens again as the new version. Your settings and footage stay as they are.\n\nmacOS may ask again for access to your network or your footage folder.",
                         confirmTitle: "Update Now", onConfirm: { [weak self] in self?.installUpdate(v) })
    }

    private func installUpdate(_ v: String) {
        guard updating == nil, !runner.isRunning else { return }
        updating = UpdateProgress(text: "Starting…", done: nil)
        let app = Bundle.main.bundlePath
        let failed = { [weak self] (why: String) in
            guard let self else { return }
            self.updating = nil
            self.alert = AppAlert(title: "The update couldn't be installed",
                                  message: "\(why.prefix(1).uppercased() + why.dropFirst()).\n\nNothing was changed. You can still download it from GitHub.",
                                  otherTitle: "Open GitHub Page", onOther: { self.openReleasePage() })
        }
        runCore(["update-install", "--app", app, "--current", appVersion, "--json"], env: [:], onEvent: { [weak self] ev in
            guard ev.type == "progress" else { return }
            self?.updating = UpdateProgress(text: ev.message ?? "", done: (ev.percent ?? 0) < 100 ? (ev.percent ?? 0) / 100 : nil)
        }) { [weak self] ok, _, err in
            guard let self else { return }
            guard ok else { failed(err); return }
            self.runCore(["update-apply", "--app", app, "--pid", String(getpid())], env: [:]) { ok, _, err in
                guard ok else { failed(err); return }
                self.ud.set(v, forKey: "updatingTo")
                self.ud.synchronize()
                NSApp.terminate(nil)
            }
        }
    }

    // The first launch after an update says how it went.
    private func noteFinishedUpdate() {
        checkUpdateSupport()
        guard let v = ud.string(forKey: "updatingTo") else { return }
        ud.removeObject(forKey: "updatingTo")
        if v.trimmingCharacters(in: CharacterSet(charactersIn: "v")) == appVersion {
            updatedTo = v
            updateURL = "https://github.com/sourylime/comma-sync/releases/tag/\(v)"
        } else {
            alert = AppAlert(title: "The update didn't go through",
                             message: "This is still version \(appVersion), and it works as before. You can try again, or download \(v) from GitHub.")
        }
    }

    // Runs one of the core's short commands. done gets whether it worked, what it printed,
    // and what went wrong.
    // started gets the process, and a pipe that stops it when it closes, also when the app goes away.
    func runCore(_ args: [String], env extra: [String: String], started: ((Process, Pipe) -> Void)? = nil, onEvent: ((CoreEvent) -> Void)? = nil,
                 done: @escaping (_ ok: Bool, _ out: String, _ error: String) -> Void) {
        DispatchQueue.global(qos: .userInitiated).async {
            let p = Process()
            p.executableURL = URL(fileURLWithPath: Paths.core)
            p.arguments = args
            var env = ProcessInfo.processInfo.environment
            env["PATH"] = Paths.searchPath
            p.environment = env.merging(extra) { $1 }
            let out = Pipe(), err = Pipe()
            p.standardOutput = out
            p.standardError = err
            if let started {
                let hold = Pipe()
                p.standardInput = hold
                p.environment?["STOP_ON_STDIN_CLOSE"] = "1"
                DispatchQueue.main.sync { started(p, hold) }
            }
            do { try p.run() } catch {
                DispatchQueue.main.async { done(false, "", error.localizedDescription) }
                return
            }
            var problem = Data()
            let read = DispatchGroup()
            read.enter()
            DispatchQueue.global(qos: .utility).async { problem = err.fileHandleForReading.readDataToEndOfFile(); read.leave() }
            let split = LineSplitter(), dec = JSONDecoder()
            var text = ""
            while true {
                let d = out.fileHandleForReading.availableData
                if d.isEmpty { break }
                for l in split.feed(d) {
                    text += l + "\n"
                    if let onEvent, let ev = try? dec.decode(CoreEvent.self, from: Data(l.utf8)) { DispatchQueue.main.async { onEvent(ev) } }
                }
            }
            text += split.finish().joined()
            p.waitUntilExit()
            read.wait()
            let why = String(decoding: problem, as: UTF8.self).split(separator: "\n").last { $0.hasPrefix("!! ") }.map { String($0.dropFirst(3)) }
            DispatchQueue.main.async { done(p.terminationStatus == 0, text, why ?? "it stopped unexpectedly") }
        }
    }

    // MARK: trip maps

    // Opens the picture of where a drive went, drawing it first for a drive that has none yet.
    func openTripMap(_ d: Drive) {
        runCore(["tripmap", d.stamp], env: mapEnv.merging(["ROOT": outputDir]) { $1 }) { [weak self] ok, out, err in
            struct M: Decodable { let file: String; let dark: String?; let noStreets: String? }
            guard ok, let m = try? JSONDecoder().decode(M.self, from: Data(out.utf8)) else {
                self?.alert = AppAlert(title: "The trip map couldn't be opened", message: err.prefix(1).uppercased() + err.dropFirst() + ".")
                return
            }
            // With a light and a dark one, the one that goes with how the app looks now.
            let darkNow = NSApp.effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua
            NSWorkspace.shared.open(URL(fileURLWithPath: darkNow ? m.dark ?? m.file : m.file, isDirectory: false))
            if let why = m.noStreets {
                self?.alert = AppAlert(title: "This map has no streets yet",
                                       message: "They couldn't be fetched: \(why). Comma Sync tries again when you next open the map from here, and at the end of the next sync. To have the streets without the internet, download your state or country in Settings ▸ Maps.")
            }
        }
    }

    // MARK: Finder

    // Nothing here may ask for anything in the footage folder on the main thread, not even what kind of
    // thing it is, as URL does by itself unless it is told: on a busy network drive that takes as long as
    // it takes, and the whole window stands still.
    func outputFolder(for d: Drive) -> URL { URL(fileURLWithPath: outputDir + "/" + d.stamp, isDirectory: true) }

    func revealDrive(_ d: Drive) {
        let out = outputFolder(for: d), raw = URL(fileURLWithPath: chunksDir, isDirectory: true)
        DispatchQueue.global(qos: .userInitiated).async {
            let there = FileManager.default.fileExists(atPath: out.path)
            DispatchQueue.main.async { NSWorkspace.shared.activateFileViewerSelecting([there ? out : raw]) }
        }
    }

    func openTripInMaps(_ d: Drive) {
        guard let t = d.trip, t.start.count == 2, t.end.count == 2 else { return }
        var c = URLComponents(string: "https://maps.apple.com/")!
        c.queryItems = [URLQueryItem(name: "saddr", value: "\(t.start[0]),\(t.start[1])"),
                        URLQueryItem(name: "daddr", value: "\(t.end[0]),\(t.end[1])")]
        if let u = c.url { NSWorkspace.shared.open(u) }
    }
}

// Brings an open window of the given scene forward; false if none is open.
@discardableResult
func bringForward(_ id: String) -> Bool {
    NSApp.activate(ignoringOtherApps: true)
    guard let w = NSApp.windows.first(where: { ($0.identifier?.rawValue ?? "").hasPrefix(id) && $0.canBecomeMain }) else { return false }
    w.makeKeyAndOrderFront(nil)
    return true
}

// The main window, wherever it is. With it closed, the Dock icon (or the menu bar item)
// opens it again.
func showMainWindow() { AppModel.shared.page = .sync; bringForward("main") }

// macOS only asks about local network access when the APP itself touches the network.
final class LocalNetworkPrimer {
    private var browser: NWBrowser?
    func prime() {
        let params = NWParameters()
        params.includePeerToPeer = true
        let b = NWBrowser(for: .bonjour(type: "_ssh._tcp", domain: nil), using: params)
        b.stateUpdateHandler = { _ in }
        b.browseResultsChangedHandler = { _, _ in }
        b.start(queue: .main)
        browser = b
        DispatchQueue.main.asyncAfter(deadline: .now() + 10) { [weak self] in
            self?.browser?.cancel(); self?.browser = nil
        }
    }
}

// MARK: - Sync automatically when the comma comes home

// Watches for the comma on the network and runs Sync New when it arrives. The comma
// announces itself over Bonjour, so arriving is an event, not something to poll for; a
// light check every 10 minutes (no network sweep: cached address and Bonjour only) covers
// networks where Bonjour doesn't pass. It only syncs after the comma has been away for a
// while (it came home from a drive), or once at launch if the last auto-sync was over an
// hour ago — never in a loop while it sits on the network. An arrival counts until a sync has
// really started. And as the comma arrives, its last drive is still being written and left out, so
// there is a second sync for that one shortly after; one that broke off is tried again as well.
final class AutoSync: ObservableObject {
    @Published private(set) var commaHere = false
    @Published private(set) var lastAutoSync: Date? = UserDefaults.standard.object(forKey: "lastAutoSync") as? Date
    private weak var model: AppModel?
    private var browser: NWBrowser?
    private var timer: Timer?
    private var awaySince: Date? = Date.distantPast
    private var checking = false
    // Seen by Bonjour / by the periodic check. Either counts; the check keeps running
    // while Bonjour can't see it, so leaving is noticed on networks without Bonjour too.
    private var bonjourHere = false
    private var probeHere = false
    private var due: Date?   // from when on a sync is wanted
    private var tries = 0    // syncs in a row that didn't finish
    private var announced = false
    private var waiting: Timer?

    var enabled: Bool { UserDefaults.standard.bool(forKey: "autoSync") }

    init(model: AppModel) { self.model = model }

    func start() {
        stop()
        guard enabled else { return }
        let params = NWParameters()
        params.includePeerToPeer = true
        let b = NWBrowser(for: .bonjour(type: "_ssh._tcp", domain: nil), using: params)
        b.browseResultsChangedHandler = { [weak self] results, _ in
            let here = results.contains { r in
                if case let .service(name, _, _, _) = r.endpoint { return name.lowercased().contains("comma") }
                return false
            }
            self?.bonjourHere = here
            self?.update()
        }
        b.stateUpdateHandler = { _ in }
        b.start(queue: .main)
        browser = b
        timer = Timer.scheduledTimer(withTimeInterval: 600, repeats: true) { [weak self] _ in self?.probe() }
        DispatchQueue.main.asyncAfter(deadline: .now() + 15) { [weak self] in self?.probe() }
    }

    func stop() {
        browser?.cancel(); browser = nil
        timer?.invalidate(); timer = nil
        want(nil)
    }

    // A quiet check: ask the core to find the comma without sweeping the network.
    private func probe() {
        guard enabled, !checking, !bonjourHere, let model, !model.runner.isRunning else { return }
        checking = true
        DispatchQueue.global(qos: .utility).async { [weak self] in
            let p = Process()
            p.executableURL = URL(fileURLWithPath: Paths.core)
            p.arguments = ["discover", "--json"]
            var env = ProcessInfo.processInfo.environment
            env["PATH"] = Paths.searchPath
            env["AUTO_DISCOVER"] = "0"
            env["QUIET_CHECK"] = "1"
            env["ROOT"] = model.outputDir
            p.environment = env.merging(model.commaEnv) { $1 }
            p.standardOutput = Pipe(); p.standardError = Pipe()
            var ok = false
            if (try? p.run()) != nil { p.waitUntilExit(); ok = p.terminationStatus == 0 }
            DispatchQueue.main.async {
                self?.checking = false
                self?.probeHere = ok
                self?.update()
            }
        }
    }

    private func update() {
        let here = bonjourHere || probeHere
        guard enabled else { return }
        if !here {
            if commaHere { awaySince = Date() }
            commaHere = false
            return
        }
        let wasAway = awaySince
        commaHere = true
        awaySince = nil
        guard let away = wasAway else { attempt(); return }
        let cameHome = away == Date.distantPast
            ? (lastAutoSync.map { Date().timeIntervalSince($0) > 3600 } ?? true) // first sighting since launch
            : Date().timeIntervalSince(away) > 600 // gone 10+ minutes: it was out driving
        if cameHome { tries = 0; announced = false; want(Date()) }
        attempt()
    }

    private func want(_ when: Date?) {
        due = when
        waiting?.invalidate()
        waiting = when == nil ? nil : Timer.scheduledTimer(withTimeInterval: 15, repeats: true) { [weak self] _ in self?.attempt() }
    }

    // Starts the sync that is wanted, or leaves it for the next turn: another one may be running, the
    // footage drive may be away, or the battery low.
    private func attempt() {
        guard enabled, commaHere, let when = due, when <= Date(), let model, !model.runner.isRunning, model.folders.blockReason == nil else { return }
        if let b = batteryState(), b.onBattery, b.percent < 20 { return }
        want(nil)  // before it starts: how it ends may want another
        model.syncNew(interactive: false)
        guard model.runner.isRunning else { want(when); return }
        lastAutoSync = Date()
        UserDefaults.standard.set(lastAutoSync, forKey: "lastAutoSync")
        if !announced { Notifier.shared.post(title: "Comma found", body: "Syncing new drives automatically.") }
        announced = true
    }

    // How a Sync New went, whoever started it.
    func ran(_ r: SyncRunner) {
        guard enabled else { return }
        if r.cancelled {  // not again until the next drive
            tries = 0
            want(nil)
        } else if r.leftRecording {  // the core leaves out what was written to in the last two minutes
            tries = 0
            want(Date().addingTimeInterval(135))
        } else if r.unfinished {
            tries += 1
            if tries < 3 { want(Date().addingTimeInterval(600)) }
        } else {
            tries = 0
        }
    }
}

// MARK: - Open at login

enum LoginItem {
    static var isOn: Bool { SMAppService.mainApp.status == .enabled }
    static func set(_ on: Bool) -> String? {
        do {
            if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
            return nil
        } catch {
            return error.localizedDescription
        }
    }
}

// MARK: - Thumbnails

// A still from each synced drive's video, made once with ffmpeg and kept in this app's
// cache folder (never the footage drive).
final class ThumbnailStore: ObservableObject {
    @Published private(set) var images: [String: NSImage] = [:]
    private var inFlight: Set<String> = []
    private var failed: Set<String> = []
    private let queue = DispatchQueue(label: "commasync.thumbs", attributes: .concurrent)
    private let limit = DispatchSemaphore(value: 2)
    var dir: URL { Paths.cachesDir.appendingPathComponent("thumbs") }

    func image(for d: Drive, outputDir: String) -> NSImage? {
        if let i = images[d.stamp] { return i }
        load(d, outputDir: outputDir)
        return nil
    }

    func forgetMissing() { failed.removeAll() }

    func has(_ d: Drive) -> Bool {
        images[d.stamp] != nil || FileManager.default.fileExists(atPath: dir.appendingPathComponent(d.stamp + ".jpg").path)
    }
    // A picture was put in the folder (of a drive on the comma).
    func arrived(_ key: String) {
        if let i = NSImage(contentsOf: dir.appendingPathComponent(key + ".jpg")) { images[key] = i }
    }

    private func load(_ d: Drive, outputDir: String) {
        let key = d.stamp
        guard !inFlight.contains(key), !failed.contains(key) else { return }
        inFlight.insert(key)
        let cache = dir.appendingPathComponent(key + ".jpg")
        let folder = outputDir + "/" + key
        queue.async { [weak self] in
            guard let self else { return }
            self.limit.wait()
            defer { self.limit.signal() }
            var img = NSImage(contentsOf: cache)
            if img == nil, let ffmpeg = findTool("ffmpeg") {
                try? FileManager.default.createDirectory(at: self.dir, withIntermediateDirectories: true)
                for lbl in ["wide", "road", "driver"] {
                    let src = "\(folder)/\(key)__\(lbl).mp4"
                    guard FileManager.default.fileExists(atPath: src) else { continue }
                    for at in ["20", "1"] {
                        let p = Process()
                        p.executableURL = URL(fileURLWithPath: ffmpeg)
                        p.arguments = ["-y", "-v", "error", "-ss", at, "-i", src, "-frames:v", "1",
                                       "-vf", "scale=192:-2", "-q:v", "4", cache.path]
                        p.standardOutput = Pipe(); p.standardError = Pipe()
                        if (try? p.run()) != nil { p.waitUntilExit() }
                        if p.terminationStatus == 0, let i = NSImage(contentsOf: cache) { img = i; break }
                    }
                    if img != nil { break }
                }
            }
            DispatchQueue.main.async {
                self.inFlight.remove(key)
                if let img { self.images[key] = img } else { self.failed.insert(key) }
            }
        }
    }
}

// What the 360/180 video shows, by the engine's names for it (VR_VIEW).
enum VRView: String, CaseIterable {
    case all = "360", driver, wide, wideRoad = "wide-road"

    static var chosen: VRView { UserDefaults.standard.string(forKey: "vrView").flatMap(VRView.init) ?? .all }

    var title: String {
        switch self {
        case .all: return "360° all around"
        case .driver: return "180° driver"
        case .wide: return "180° wide"
        case .wideRoad: return "180° wide + road"
        }
    }
    func possible(_ cams: [String]) -> Bool {
        switch self {
        case .all: return cams.count == 3
        case .driver: return cams.contains("driver")
        case .wide: return cams.contains("wide")
        case .wideRoad: return cams.contains("wide") && cams.contains("road")
        }
    }
    var needs: String {
        switch self {
        case .all: return "Needs all three cameras"
        case .driver: return "Needs the driver camera"
        case .wide: return "Needs the wide camera"
        case .wideRoad: return "Needs the wide and road cameras"
        }
    }
    var detail: String {
        switch self {
        case .all: return "All three cameras, all around you"
        case .driver: return "The driver camera in front of you"
        case .wide: return "The wide camera in front of you"
        case .wideRoad: return "Wide, with the sharper road on top"
        }
    }
}

// What 1.3.0 and older had saved, for the first launch of a newer version. Only read, never
// changed, so going back to the old version still works.
enum OldSettings {
    static let oldID = "com.example.commasync"
    static let newID = "com.sourylime.commasync"

    private static let flags = ["autoDelete", "syncAudio", "limitPower", "syncAllFirst", "autoUpdateCheck",
                                "withCombined", "with360", "withVertical"]
    private static let choices = ["primaryCam": ["road", "wide", "driver"], "secondaryCam": ["road", "wide", "driver"],
                                  "tertiaryCam": ["road", "wide", "driver", "none"], "verticalDriverPos": ["top", "bottom"]]

    static func carriedOver(_ old: [String: Any], usable: (String) -> Bool = usable) -> [String: Any] {
        var new: [String: Any] = [:]
        for key in flags { if let on = old[key] as? Bool { new[key] = on } }
        for (key, allowed) in choices { if let v = old[key] as? String, allowed.contains(v) { new[key] = v } }
        // The old version filled in a folder next to itself without asking, so a folder only
        // counts if it was ever used. A chunks folder means nothing without its output folder.
        if let out = old["outputDir"] as? String, usable(out) {
            new["outputDir"] = out
            if let chunks = old["chunksDir"] as? String, chunks.hasPrefix(out + "/") || usable(chunks) {
                new["chunksDir"] = chunks
            }
        }
        return new
    }

    // True for a folder that exists, or that is on a drive which isn't connected right now.
    static func usable(_ path: String) -> Bool {
        // Where macOS runs a quarantined app from: a temporary place that is soon gone.
        guard path.hasPrefix("/"), !path.contains("/AppTranslocation/") else { return false }
        var isDir: ObjCBool = false
        if FileManager.default.fileExists(atPath: path, isDirectory: &isDir) { return isDir.boolValue }
        let parts = path.split(separator: "/")
        return parts.count > 1 && parts[0] == "Volumes" && !FileManager.default.fileExists(atPath: "/Volumes/\(parts[1])")
    }
}
