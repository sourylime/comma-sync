import SwiftUI
import AppKit
import Darwin
import IOKit.ps
import UserNotifications

// MARK: - Where things are

let appName: String = (Bundle.main.object(forInfoDictionaryKey: "CFBundleName") as? String) ?? "Comma Sync"
let isBeta = appName.localizedCaseInsensitiveContains("beta")
let appVersion: String = (Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String) ?? "0"

enum Paths {
    // The bundled Go core. COMMA_SYNC_BIN overrides it for development.
    static var core: String {
        if let p = ProcessInfo.processInfo.environment["COMMA_SYNC_BIN"], !p.isEmpty { return p }
        let nested = Bundle.main.bundlePath + "/Contents/MacOS/comma-sync"
        if FileManager.default.isExecutableFile(atPath: nested) { return nested }
        return Bundle.main.bundlePath + "/Contents/Resources/comma-sync"
    }
    // Where a bundled ffmpeg/ffprobe would sit (build.sh FFMPEG_DIR); searched first.
    static var bundledTools: String { Bundle.main.bundlePath + "/Contents/MacOS" }
    static var searchPath: String {
        bundledTools + ":/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
    }
    // One folder per app, so the beta's logs are never mixed with the release's.
    static var logsDir: URL {
        FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Logs/\(appName)")
    }
    static var cachesDir: URL {
        let base = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first
            ?? URL(fileURLWithPath: NSTemporaryDirectory())
        return base.appendingPathComponent(Bundle.main.bundleIdentifier ?? "com.sourylime.commasync")
    }
}

// The first copy of a tool on the search path, or nil.
func findTool(_ name: String) -> String? {
    for dir in Paths.searchPath.split(separator: ":") {
        let p = "\(dir)/\(name)"
        if FileManager.default.isExecutableFile(atPath: p) { return p }
    }
    return nil
}

// MARK: - Processes

// Which format this Mac makes the extra videos in faster, as the core measured it. The first
// time that takes a second or two.
func fasterVideoFormat() async -> String? {
    await Task.detached(priority: .utility) {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: Paths.core)
        p.arguments = ["video-format", "--json"]
        var env = ProcessInfo.processInfo.environment
        env["PATH"] = Paths.searchPath
        p.environment = env
        let out = Pipe()
        p.standardOutput = out
        p.standardError = Pipe()
        guard (try? p.run()) != nil else { return nil }
        let data = out.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        struct Answer: Decodable { let best: String }
        guard let line = data.split(separator: 0x0A).last, let a = try? JSONDecoder().decode(Answer.self, from: line) else { return nil }
        return a.best == "h265" ? "H.265" : "H.264"
    }.value
}

// Kill a process and all of its descendants (the core -> ffmpeg).
private func childPids(_ pid: pid_t) -> [pid_t] {
    let p = Process()
    p.executableURL = URL(fileURLWithPath: "/usr/bin/pgrep")
    p.arguments = ["-P", String(pid)]
    let out = Pipe()
    p.standardOutput = out
    p.standardError = Pipe()
    do { try p.run() } catch { return [] }
    let data = out.fileHandleForReading.readDataToEndOfFile()
    p.waitUntilExit()
    return (String(data: data, encoding: .utf8) ?? "")
        .split(whereSeparator: { $0.isNewline }).compactMap { pid_t($0) }
}
func killTree(_ pid: pid_t, _ sig: Int32) {
    for c in childPids(pid) { killTree(c, sig) }
    kill(pid, sig)
}

// Splits a byte stream into lines BEFORE decoding them. Decoding each read as UTF-8 first
// threw a read away whole whenever it ended inside a multi-byte character (the core's
// messages use —, · and …): its events were lost and the next line came out garbled.
final class LineSplitter {
    private var buf = Data()
    func feed(_ d: Data) -> [String] {
        buf.append(d)
        var lines: [String] = []
        while let nl = buf.firstIndex(of: 0x0A) {
            let line = buf[buf.startIndex..<nl]
            lines.append(String(decoding: line, as: UTF8.self))
            buf = Data(buf[buf.index(after: nl)...])
        }
        return lines
    }
    // Whatever is left once the stream has ended (a last line without a newline).
    func finish() -> [String] {
        defer { buf = Data() }
        return buf.isEmpty ? [] : [String(decoding: buf, as: UTF8.self)]
    }
}

// MARK: - Core events

// One JSON event line from the Go core's --json stream.
struct CoreEvent: Decodable {
    let type: String
    let route: String?
    let phase: String?
    let percent: Double?
    let rateMBps: Double?
    let message: String?
    let index: Int?      // this drive's position in the run
    let total: Int?      // how many drives the run covers
    let doneBytes: Int64?
    let totalBytes: Int64?
}

// MARK: - Running the core

// Something that goes on beside the main work, with a bar of its own: a finished video that is copied to
// its folder while the next is made, or the next drive's videos coming in.
struct SideWork: Equatable, Identifiable {
    let id: String      // out or in
    let text: String
    let share: Double
    let rate: Double?
}

private struct Job { let route: String?; let args: [String] }

// Runs the core and streams its output. Owned by the app, not a window: closing the window
// mid-run used to throw the run's state away (no progress, no notifications, the App Nap
// guard gone) while the core carried on, and a reopened window would start a second run.
final class SyncRunner: ObservableObject {
    @Published private(set) var logText = ""
    @Published var isRunning = false
    @Published var batchTotal = 0
    @Published var progress: Double? = nil
    @Published var statusLine = ""
    // The same for the large display: the step in a few words, and what else there is to say.
    @Published var stepTitle = ""
    @Published var stepDetail = ""
    @Published var kind = RunStep.Kind.download
    @Published var rateMBps: Double? = nil
    @Published var side: [SideWork] = []
    @Published var batchLabel = ""
    @Published var currentRoute: String? = nil
    @Published var batchRoutes: [String] = []
    @Published var doneRoutes: Set<String> = []
    @Published var failedRoutes: Set<String> = []
    @Published var driveIndex = 0
    @Published var drivePhase = ""
    @Published var transferredRoutes: Set<String> = []
    // Drives whose individual videos are done while their extra ones are still to come.
    @Published var readyRoutes: Set<String> = []
    // Download sizes, for "4.2 of 9.8 GB · about 6 min left".
    @Published var driveDoneBytes: Int64 = 0
    @Published var driveTotalBytes: Int64 = 0
    @Published var runTotalBytes: Int64 = 0
    @Published var runDoneBytes: Int64 = 0
    // The core reaches the comma over Wi-Fi (from its "link" event).
    @Published var linkWiFi = false
    // Set when the core refused to start because another run holds the folder.
    @Published var busyMessage: String? = nil
    @Published var lastLogFile: URL? = nil

    var driveCounter: String {
        guard batchTotal > 0, driveIndex > 0 else { return "" }
        return "\(countedWord) \(driveIndex)/\(batchTotal)"
    }
    // What the core is counting. Extra videos that come right after their drive aren't counted by
    // themselves: the number is still the drive's.
    var countedWord: String { drivePhase == "extras" ? "Extra video" : drivePhase == "maps" && kind == .maps ? "Map" : "Drive" }
    var tallyText: String {
        if drivePhase == "download" { return "\(transferredRoutes.count) transferred" }
        let watchable = readyRoutes.union(doneRoutes).count
        return watchable > doneRoutes.count ? "\(watchable) ready to watch" : "\(doneRoutes.count) done"
    }
    var transferring: Bool { drivePhase.isEmpty || drivePhase == "download" }
    // A finished drive's bytes, added to the run total once its download completes.
    private var completedBytes: Int64 = 0

    private var proc: Process?
    private var activity: NSObjectProtocol?
    private var battery: DispatchSourceTimer?
    private var warned10 = false, warned5 = false
    private var erroredRoutes: Set<String> = []
    private var routeCount = 0
    private var pending: [Job] = []
    @Published private(set) var cancelled = false
    // What an automatic sync has to know afterwards (AutoSync.ran).
    private(set) var leftRecording = false  // a drive was still being written, and left out
    private(set) var unfinished = false     // something didn't arrive or couldn't be made
    private var automatic = false
    private(set) var env: [String: String] = [:]
    private(set) var runArgs: [String] = []
    // The core's standard input: settings switched during the run go down it, one JSON line
    // each. If the app goes away it closes, and the core stops cleanly.
    private var control: FileHandle?
    private var liveSent: [String: String] = [:]
    private var onFinish: (() -> Void)?
    var onExtra: ((_ route: String, _ kind: String) -> Void)?  // an extra video is in its folder

    // The visible log keeps the last lines only; the whole run goes to a file. A log that
    // grew without limit was re-laid out in full on every event, which over a long run
    // became the busiest thing on the main thread.
    private var lines: [String] = []
    private let maxLines = 2000
    private var logDirty = false
    private var logTimer: Timer?
    private var logFile: FileHandle?
    private let io = DispatchQueue(label: "commasync.runner.io")

    func start(args: [String], routes: [String], env: [String: String], automatic: Bool = false, onFinish: (() -> Void)? = nil) {
        guard !isRunning else { return }
        guard FileManager.default.fileExists(atPath: Paths.core) else {
            append("ERROR: the comma-sync core wasn't found at:\n\(Paths.core)")
            return
        }
        pending = [Job(route: nil, args: args)]
        self.env = env.merging(["LIVE_SETTINGS": "1", "STOP_ON_STDIN_CLOSE": "1"]) { $1 }
        liveSent = env
        runArgs = args
        stepTitle = ""; stepDetail = ""
        kind = args.first == "maps" ? .maps : .download
        self.onFinish = onFinish
        cancelled = false
        self.automatic = automatic
        leftRecording = false; unfinished = false
        batchTotal = routes.count
        driveIndex = 0
        drivePhase = ""
        transferredRoutes = []
        readyRoutes = []
        batchRoutes = routes
        routeCount = routes.count
        batchLabel = ""
        doneRoutes = []
        failedRoutes = []
        erroredRoutes = []
        progress = nil
        statusLine = ""
        driveDoneBytes = 0; driveTotalBytes = 0; runTotalBytes = 0; runDoneBytes = 0; completedBytes = 0
        linkWiFi = false
        side = []
        busyMessage = nil
        lines = []
        logText = ""
        openLogFile(args: args)
        isRunning = true
        // Held for the whole run: tells macOS this is work the user asked for, so the app is
        // never App-Napped (on battery that throttled transfers to 2-5 MB/s).
        activity = ProcessInfo.processInfo.beginActivity(
            options: [.userInitiated, .idleSystemSleepDisabled],
            reason: "Comma Sync is transferring and stitching drives")
        startBatteryWatch()
        startLogTimer()
        startNext()
    }

    private func finishRun() {
        if let a = activity { ProcessInfo.processInfo.endActivity(a) }
        activity = nil
        battery?.cancel()
        battery = nil
        DockProgress.clear()
    }

    private func startBatteryWatch() {
        warned10 = false; warned5 = false
        let t = DispatchSource.makeTimerSource(queue: .main)
        t.schedule(deadline: .now() + 5, repeating: 30)
        t.setEventHandler { [weak self] in
            guard let self = self, let b = batteryState() else { return }
            if !b.onBattery { self.warned10 = false; self.warned5 = false; return }
            if b.percent <= 5 && !self.warned5 {
                self.warned5 = true; self.warned10 = true
                Notifier.shared.post(title: "Battery at \(b.percent)% — plug in now",
                                     body: "Comma Sync is still working. If the Mac shuts down, the next sync resumes where it stopped.",
                                     urgent: true)
            } else if b.percent <= 10 && !self.warned10 {
                self.warned10 = true
                Notifier.shared.post(title: "Battery at \(b.percent)%",
                                     body: "Comma Sync is still transferring or stitching — plug in the Mac to let it finish.",
                                     urgent: true)
            }
        }
        t.resume()
        battery = t
    }

    private func startNext() {
        guard !cancelled, !pending.isEmpty else {
            isRunning = false
            currentRoute = nil
            side = []
            append(cancelled ? "\n— stopped —" : "\n— all done —")
            if !cancelled && busyMessage == nil { notifyRunFinished() }
            finishRun()
            flushLog()
            closeLogFile()
            onFinish?()
            onFinish = nil
            return
        }
        let job = pending.removeFirst()
        currentRoute = job.route
        progress = nil
        statusLine = ""
        batchLabel = routeCount > 1 ? "\(routeCount) drives" : ""

        let p = Process()
        p.executableURL = URL(fileURLWithPath: Paths.core)
        p.arguments = job.args + ["--json"]
        // The core (and the ffmpeg it runs) does work the user is waiting for.
        p.qualityOfService = .userInitiated
        p.environment = env

        let pipe = Pipe()
        p.standardOutput = pipe
        p.standardError = pipe
        let input = Pipe()
        p.standardInput = input
        // Writing to a core that has just finished must be an error, not the end of the app.
        _ = fcntl(input.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
        let reader = pipe.fileHandleForReading
        let readerDone = DispatchSemaphore(value: 0)
        // One reader thread for the whole run: it reads until the core's output ends, so the
        // last lines are never lost to a race with the exit (they used to be), and splits
        // bytes into lines before decoding them (see LineSplitter).
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            let split = LineSplitter()
            let dec = JSONDecoder()
            func handle(_ raw: [String]) {
                var events: [CoreEvent] = []
                var plain: [String] = []
                for l in raw {
                    let line = l.trimmingCharacters(in: .whitespaces)
                    if line.isEmpty { continue }
                    if line.first == "{", let ev = try? dec.decode(CoreEvent.self, from: Data(line.utf8)) {
                        events.append(ev)
                    } else {
                        plain.append(line)
                    }
                }
                guard !events.isEmpty || !plain.isEmpty else { return }
                DispatchQueue.main.async { self?.apply(events: events, plain: plain) }
            }
            while true {
                let d = reader.availableData
                if d.isEmpty { break }
                handle(split.feed(d))
            }
            handle(split.finish())
            readerDone.signal()
        }
        p.terminationHandler = { [weak self] pr in
            let status = pr.terminationStatus
            // Wait for the reader to reach the end of the output, but not forever: a child
            // the core left behind could hold the pipe open after the core has gone.
            DispatchQueue.global().async {
                _ = readerDone.wait(timeout: .now() + 5)
                DispatchQueue.main.async { self?.jobEnded(job, status: status) }
            }
        }
        do { try p.run(); proc = p; control = input.fileHandleForWriting }
        catch {
            append("ERROR launching: \(error.localizedDescription)")
            isRunning = false
            // The keep-awake activity and battery timer must not outlive a run that never ran.
            finishRun()
            flushLog()
            closeLogFile()
            onFinish?()
            onFinish = nil
        }
    }

    private func jobEnded(_ job: Job, status: Int32) {
        if status == 3 && busyMessage == nil {
            busyMessage = "Another Comma Sync run is already working on this footage folder. Wait for it to finish (or stop it in the app that started it), then try again."
        }
        if let r = job.route, !cancelled, status != 0 { failedRoutes.insert(r) }
        if status != 0 || !erroredRoutes.isSubset(of: doneRoutes) { unfinished = true }
        currentRoute = nil
        proc = nil
        control = nil
        startNext()
    }

    // Passes on the settings that changed since the run started (or since the last time).
    // The core takes them up at the next step it starts.
    func switchLive(_ settings: [String: String]) {
        guard isRunning, !cancelled, let control else { return }
        let changed = settings.filter { liveSent[$0.key] != $0.value }
        guard !changed.isEmpty, var line = try? JSONEncoder().encode(changed) else { return }
        line.append(0x0A)
        do { try control.write(contentsOf: line) } catch { return }
        liveSent.merge(changed) { $1 }
    }

    private func apply(events: [CoreEvent], plain: [String]) {
        for line in plain {
            append(line)
            if line.contains("already working on this footage folder") { busyMessage = line.replacingOccurrences(of: "!! ", with: "") }
        }
        for ev in events {
            switch ev.type {
            case "progress":
                let share = (ev.percent ?? 0) / 100.0
                let said = ev.message ?? ""
                stepDetail = ""
                switch ev.phase {
                case "check":  // there may be nothing to do: the steps stay as they are
                    progress = nil; rateMBps = nil
                    statusLine = said + "…"
                    stepTitle = said
                case "stitch":
                    progress = nil; rateMBps = nil
                    statusLine = "Stitching video…"
                    stepTitle = "Stitching the videos"
                    kind = afterMaps ? .extras : .stitch
                case "analyze":
                    rateMBps = nil
                    progress = share
                    statusLine = (said.isEmpty ? "Analyzing" : said) + "…"
                    stepTitle = said.isEmpty ? "Checking the footage" : said.prefix(1).uppercased() + said.dropFirst()
                    kind = afterMaps ? .extras : .stitch  // some extra videos need the footage looked at again
                case "render":
                    rateMBps = nil
                    progress = share
                    statusLine = "Rendering " + (said.isEmpty ? "video" : said) + "…"
                    (stepTitle, stepDetail) = Self.renderWords(said)
                    kind = said.hasPrefix("individual videos") || said.hasPrefix("audio") || said.hasSuffix(")") ? .stitch : .extras
                case "maps":
                    rateMBps = nil
                    progress = share
                    statusLine = "Trip map: " + said.prefix(1).lowercased() + said.dropFirst() + "…"
                    stepTitle = "Making the trip map"; stepDetail = said; kind = .maps
                default:
                    progress = share
                    if let r = ev.rateMBps, r > 0 { rateMBps = r }
                    let checking = said == "verifying"
                    if checking { rateMBps = nil }
                    stepTitle = checking ? "Checking the download" : "Downloading"; kind = .download
                    statusLine = (checking ? "Verifying" : "Downloading") + (ev.route.map { " · \($0)" } ?? "")
                    if let t = ev.totalBytes, t > 0 {
                        driveTotalBytes = t
                        driveDoneBytes = ev.doneBytes ?? 0
                        runDoneBytes = completedBytes + driveDoneBytes
                    }
                }
                if let r = ev.route, !r.isEmpty { currentRoute = r }
                DockProgress.show(progress)
            case "routedone":
                if let r = ev.route, !r.isEmpty {
                    if ev.phase == "download" {
                        transferredRoutes.insert(r)
                        completedBytes += driveTotalBytes
                        driveDoneBytes = 0; driveTotalBytes = 0
                        runDoneBytes = completedBytes
                    } else {
                        if ev.phase == "videos" { readyRoutes.insert(r) } else { doneRoutes.insert(r) }
                        if currentRoute == r { currentRoute = nil }
                    }
                }
            case "plan":
                if let t = ev.total, t > 0 { batchTotal = t }
                if let b = ev.totalBytes, b > 0 { runTotalBytes = b }
                driveIndex = 0
                if let m = ev.message, !m.isEmpty { append(m) }
            case "drive":
                progress = nil
                if let i = ev.index, i > 0 { driveIndex = i }
                if let t = ev.total, t > 0 { batchTotal = t }
                if let r = ev.route, !r.isEmpty { currentRoute = r }
                drivePhase = ev.phase ?? ""
                stepDetail = ""
                switch drivePhase {
                case "download": stepTitle = "Downloading"; kind = .download
                case "stitch": stepTitle = "Stitching the videos"; kind = .stitch
                case "extras": stepTitle = "Making the extra videos"; kind = .extras
                case "maps": stepTitle = "Making the trip map"; kind = .maps
                default: break
                }
                batchLabel = drivePhase == "extras" && !readyRoutes.isEmpty
                    ? driveCounter + " — the individual videos are ready to watch" : driveCounter
                if let m = ev.message, !m.isEmpty { append("==> " + m) }
            case "extra":
                if let r = ev.route, let k = ev.phase, !k.isEmpty { onExtra?(r, k) }
            case "side":
                let id = ev.phase ?? ""
                var all = side.filter { $0.id != id }
                if let m = ev.message, !m.isEmpty { all.append(SideWork(id: id, text: m, share: (ev.percent ?? 0) / 100, rate: ev.rateMBps)) }
                all.sort { $0.id > $1.id }  // what goes out first
                if all != side { side = all }
            case "link":
                linkWiFi = ev.phase == "wifi"
            case "log", "done":
                if kind != .maps { progress = nil }  // maps come so quickly that the bar would only flicker
                if let m = ev.message, !m.isEmpty { append(m); if m.contains(": still recording") { leftRecording = true } }
            case "error":
                if let m = ev.message { append("!! " + m) }
                if let r = ev.route, !r.isEmpty { erroredRoutes.insert(r) }
            case "phasedone":
                if let m = ev.message, !m.isEmpty { append(m) }
                if ev.phase == "download", let total = ev.total, total > 0 {
                    let got = ev.index ?? 0
                    if got < total { unfinished = true }
                    var body = "\(got) of \(total) drive\(total == 1 ? "" : "s") downloaded"
                    if got < total { body += " — \(total - got) didn't finish and will be picked up next sync" }
                    if got > 0 { body += ". Stitching continues." }
                    Notifier.shared.post(title: got == total ? "Transfers complete" : "Transfers finished", body: body)
                } else if ev.phase == "videos", let n = ev.index, n > 0 {
                    Notifier.shared.post(title: "Ready to watch",
                                         body: "The individual videos of \(n) drive\(n == 1 ? "" : "s") are done. The extra videos are being made now.")
                }
            default:
                break
            }
        }
    }

    private var afterMaps: Bool { kind == .maps || kind == .extras }

    // "road video (1/3)", "individual videos: road 42% · wide 37%" or "combined video", as a
    // heading and the rest.
    static func renderWords(_ said: String) -> (String, String) {
        if let c = said.range(of: ": ") {
            let what = said[..<c.lowerBound]
            return ("Making the " + (what == "extras" ? "extra videos" : what), String(said[c.upperBound...]))
        }
        if said.hasSuffix(")"), let c = said.range(of: " (", options: .backwards) {
            return ("Making the " + said[..<c.lowerBound], said[c.upperBound...].dropLast().replacingOccurrences(of: "/", with: " of "))
        }
        return ("Making the " + (said.isEmpty ? "video" : said), "")
    }

    // "4.2 of 9.8 GB · about 6 min left" while transferring, or nil.
    var transferSummary: String? {
        guard transferring, let rate = rateMBps, rate > 0 else { return nil }
        let total = runTotalBytes > 0 ? max(runTotalBytes, runDoneBytes) : driveTotalBytes
        let done = runTotalBytes > 0 ? runDoneBytes : driveDoneBytes
        guard total > 0 else { return nil }
        let left = Double(total - done) / (rate * 1_000_000)
        let scope = runTotalBytes > 0 ? "" : " (this drive)"
        return "\(byteText(done)) of \(byteText(total))\(scope) · \(etaText(left))"
    }

    private func notifyRunFinished() {
        let done = doneRoutes.count
        let failed = erroredRoutes.subtracting(doneRoutes).count
        if runArgs.first == "maps" {
            Notifier.shared.post(title: failed == 0 ? "The maps are done" : "The maps are done, with problems",
                                 body: "\(done) trip map\(done == 1 ? " is" : "s are") up to date" + (failed > 0 ? ", \(failed) couldn't be — see the log." : "."))
            return
        }
        if done == 0 && failed == 0 {
            if automatic { return }  // nobody asked, and there is nothing to say
            Notifier.shared.post(title: "Sync finished", body: "There were no new drives to stitch.")
            return
        }
        var body = "\(done) drive\(done == 1 ? "" : "s") stitched"
        if failed > 0 { body += ", \(failed) with problems — see the log" }
        Notifier.shared.post(title: failed == 0 ? "Stitching complete" : "Stitching finished", body: body + ".")
    }

    // Stop: ask the core to stop (it stops ffmpeg, writes its last lines and removes its
    // scratch), and only force it after a grace period.
    func cancel(then: (() -> Void)? = nil) {
        guard isRunning else { then?(); return }
        if cancelled {  // it is stopping already
            if let then { let prev = onFinish; onFinish = { prev?(); then() } }
            return
        }
        cancelled = true
        pending.removeAll()
        append("\n==> Stopping…")
        if let then { let prev = onFinish; onFinish = { prev?(); then() } }
        if let pid = proc?.processIdentifier, pid > 0 {
            kill(pid, SIGTERM)
            DispatchQueue.global().asyncAfter(deadline: .now() + 8) { [weak self] in
                if self?.proc?.processIdentifier == pid, self?.proc?.isRunning == true { killTree(pid, SIGKILL) }
            }
        }
    }

    // MARK: log

    func append(_ s: String) {
        for l in s.split(separator: "\n", omittingEmptySubsequences: false) {
            lines.append(String(l))
            writeLog(String(l))
        }
        if lines.count > maxLines { lines.removeFirst(lines.count - maxLines) }
        logDirty = true
        if logTimer == nil { flushLog() }
    }

    private func startLogTimer() {
        logTimer?.invalidate()
        // The screen gets the log at most four times a second, however fast lines arrive.
        logTimer = Timer.scheduledTimer(withTimeInterval: 0.25, repeats: true) { [weak self] _ in self?.flushLog() }
    }

    private func flushLog() {
        guard logDirty else { return }
        logDirty = false
        logText = lines.joined(separator: "\n")
        if !isRunning { logTimer?.invalidate(); logTimer = nil }
    }

    private func openLogFile(args: [String]) {
        let dir = Paths.logsDir
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let f = DateFormatter(); f.dateFormat = "yyyy-MM-dd_HH-mm-ss"
        let url = dir.appendingPathComponent("run-\(f.string(from: Date())).log")
        FileManager.default.createFile(atPath: url.path, contents: nil)
        logFile = try? FileHandle(forWritingTo: url)
        lastLogFile = url
        writeLog("\(appName) \(appVersion) — comma-sync \(args.joined(separator: " "))")
        pruneLogs(dir)
    }

    private func writeLog(_ line: String) {
        guard let h = logFile else { return }
        let d = Data((line + "\n").utf8)
        io.async { try? h.write(contentsOf: d) }
    }

    private func closeLogFile() {
        guard let h = logFile else { return }
        logFile = nil
        io.async { try? h.close() }
    }

    // Keeps the newest 50 run logs.
    private func pruneLogs(_ dir: URL) {
        io.async {
            let fm = FileManager.default
            guard let items = try? fm.contentsOfDirectory(at: dir, includingPropertiesForKeys: [.contentModificationDateKey]) else { return }
            let runs = items.filter { $0.lastPathComponent.hasPrefix("run-") }
                .sorted { $0.lastPathComponent > $1.lastPathComponent }
            for old in runs.dropFirst(50) { try? fm.removeItem(at: old) }
        }
    }
}

func byteText(_ b: Int64) -> String {
    let gb = Double(b) / 1_073_741_824
    return gb >= 1 ? String(format: "%.1f GB", gb) : String(format: "%.0f MB", Double(b) / 1_048_576)
}

func etaText(_ secs: Double) -> String {
    if !secs.isFinite || secs < 0 { return "" }
    if secs < 90 { return "under 2 min left" }
    let m = Int(secs / 60 + 0.5)
    if m < 60 { return "about \(m) min left" }
    return String(format: "about %d h %02d min left", m / 60, m % 60)
}

// MARK: - Dock icon progress

enum DockProgress {
    private static var last = -1
    static var enabled: Bool { (UserDefaults.standard.object(forKey: "dockProgress") as? Bool) ?? true }

    static func show(_ p: Double?) {
        guard enabled else { clear(); return }
        let v = p.map { Int($0 * 100) } ?? -2
        guard v != last else { return }
        last = v
        NSApp.dockTile.badgeLabel = v >= 0 ? "\(v)%" : "…"
    }
    static func clear() {
        last = -1
        NSApp.dockTile.badgeLabel = nil
    }
}

// MARK: - Battery, notifications

// The internal battery's state, or nil on a Mac without one.
func batteryState() -> (onBattery: Bool, percent: Int)? {
    guard let info = IOPSCopyPowerSourcesInfo()?.takeRetainedValue(),
          let list = IOPSCopyPowerSourcesList(info)?.takeRetainedValue() as? [CFTypeRef] else { return nil }
    for src in list {
        guard let d = IOPSGetPowerSourceDescription(info, src)?.takeUnretainedValue() as? [String: Any],
              (d[kIOPSTypeKey] as? String) == kIOPSInternalBatteryType,
              let cur = d[kIOPSCurrentCapacityKey] as? Int,
              let max = d[kIOPSMaxCapacityKey] as? Int, max > 0 else { continue }
        return ((d[kIOPSPowerSourceStateKey] as? String) == kIOPSBatteryPowerValue, cur * 100 / max)
    }
    return nil
}

// Posts the run's notifications with a sound, so they're heard with the display asleep.
// "notifyEnabled" turns them off. Battery warnings add an alert sound of their own.
final class Notifier: NSObject, UNUserNotificationCenterDelegate {
    static let shared = Notifier()
    private var allowed = false

    func setUp() {
        let c = UNUserNotificationCenter.current()
        c.delegate = self
        c.requestAuthorization(options: [.alert, .sound]) { ok, _ in DispatchQueue.main.async { self.allowed = ok } }
    }

    var enabled: Bool { (UserDefaults.standard.object(forKey: "notifyEnabled") as? Bool) ?? true }

    func post(title: String, body: String, urgent: Bool = false) {
        guard enabled else { return }
        DispatchQueue.main.async {
            if urgent || !self.allowed {
                NSSound(named: urgent ? "Sosumi" : "Glass")?.play()
            }
            guard self.allowed else { return }
            let content = UNMutableNotificationContent()
            content.title = title
            content.body = body
            content.sound = urgent ? nil : .default
            let req = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
            UNUserNotificationCenter.current().add(req)
        }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void) {
        done([.banner, .list, .sound])
    }
}
