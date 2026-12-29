import SwiftUI
import AppKit

// A settings line whose ONLY click target is the checkbox, so a click on the line (say, to
// bring the window forward) never flips a setting by accident. The full explanation is in
// the tooltip; detail is the few words worth showing when there is room.
struct OptionRow: View {
    @Binding var isOn: Bool
    let title: String
    var detail: String? = nil
    var help = ""
    @Environment(\.isEnabled) private var isEnabled

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Toggle(title, isOn: $isOn).toggleStyle(.checkbox).labelsHidden()
            VStack(alignment: .leading, spacing: 1) {
                Text(title)
                if let detail { Text(detail).font(.caption).foregroundStyle(.secondary) }
            }
            .opacity(isEnabled ? 1 : 0.5)
            Spacer(minLength: 0)
        }
        .help(help)
    }
}

// One titled group of settings.
struct Card<Content: View>: View {
    let title: String
    var compact = false
    var note: String? = nil  // something to know about these settings right now
    @ViewBuilder let content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: compact ? 5 : 8) {
            HStack(spacing: 6) {
                Text(title).font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                Spacer(minLength: 0)
                if let note { Text(note).font(.caption).foregroundStyle(.orange).lineLimit(1) }
            }
            content
        }
        .padding(.horizontal, 13).padding(.vertical, compact ? 8 : 11)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(RoundedRectangle(cornerRadius: 10).fill(Color.primary.opacity(0.06)))
    }
}

struct AppTitle: View {
    var body: some View {
        HStack(spacing: 8) {
            Text(appName.replacingOccurrences(of: " Beta", with: "")).font(.headline)
            if isBeta {
                Text("BETA").font(.caption.bold()).foregroundStyle(.white)
                    .padding(.horizontal, 6).padding(.vertical, 2)
                    .background(Capsule().fill(Color.orange))
                    .help("This is the beta build: new features to try before they reach the main app.")
            }
        }
    }
}

struct ContentView: View {
    @EnvironmentObject var model: AppModel
    @EnvironmentObject var runner: SyncRunner
    @EnvironmentObject var folders: FolderWatch
    @Environment(\.openWindow) private var openWindow

    @AppStorage("outputDir") private var outputDir = ""
    @AppStorage("chunksDir") private var chunksDir = ""
    @AppStorage("chunksCustom") private var chunksCustom = false
    @AppStorage("autoDelete") private var autoDelete = false
    @AppStorage("syncAudio") private var syncAudio = true
    @AppStorage("withCombined") private var withCombined = false
    @AppStorage("primaryCam") private var primaryCam = "road"
    @AppStorage("secondaryCam") private var secondaryCam = "wide"
    @AppStorage("tertiaryCam") private var tertiaryCam = "driver"
    @AppStorage("with360") private var with360 = false
    @AppStorage("vrView") private var vrView = VRView.all
    @AppStorage("vrQuality") private var vrQuality = "best"
    @AppStorage("withVertical") private var withVertical = false
    @AppStorage("verticalDriverPos") private var verticalDriverPos = "bottom"
    @AppStorage("extrasLast") private var extrasLast = true
    @AppStorage("camRoad") private var camRoad = true
    @AppStorage("camWide") private var camWide = true
    @AppStorage("camDriver") private var camDriver = true
    @AppStorage("wifiTipDismissed") private var wifiTipDismissed = false
    @AppStorage("oneClickUpdate") private var oneClickUpdate = false

    // The settings sit beside the output, so neither has to scroll. In a tall, narrow
    // window they go above it instead.
    var body: some View {
        GeometryReader { geo in
            let stacked = geo.size.width < 780 && geo.size.height >= 690
            let side = min(max(geo.size.width * 0.38, 306), 360)
            // How large the progress is shown, from the room there is for it.
            let scale = min(1.8, max(0.82, min((geo.size.width - (stacked ? 28 : side + 42)) / 520, geo.size.height / (stacked ? 860 : 640))))
            VStack(spacing: 12) {
                banners
                if stacked {
                    fitted { stackedSettings(compact: $0) }.layoutPriority(1)
                    work(scale).frame(minHeight: runner.isRunning ? 290 : 170)
                } else {
                    HStack(alignment: .top, spacing: 14) {
                        fitted { sideSettings(compact: $0) }
                            .frame(width: side)
                        work(scale)
                    }
                }
            }
            .padding(14)
            .frame(width: geo.size.width, height: geo.size.height, alignment: .top)
        }
        .frame(minWidth: 640, maxWidth: .infinity, minHeight: 528, maxHeight: .infinity)
        .mainToolbar()
        .onChange(of: chosenCams) { _, cams in fixRoles(cams) }
        .onChange(of: outputDir) { _, _ in
            model.followChunks()
            folders.watch(out: outputDir, chunks: chunksDir)
        }
        .onChange(of: chunksDir) { _, _ in folders.watch(out: outputDir, chunks: chunksDir) }
    }

    // The roomiest version that fits: with the short explanations, then without them. It
    // scrolls only as a last resort, when warnings fill a window that is already small.
    private func fitted<V: View>(@ViewBuilder _ settings: (_ compact: Bool) -> V) -> some View {
        ViewThatFits(in: .vertical) {
            settings(false)
            settings(true)
            ScrollView { settings(true) }
        }
    }

    private func sideSettings(compact: Bool) -> some View {
        VStack(spacing: compact ? 8 : 12) {
            Card(title: "Folders", compact: compact) { outRow; chunksRow }
            camerasCard(compact)
            extrasCard(compact)
        }
        .fixedSize(horizontal: false, vertical: true)
    }

    private func stackedSettings(compact: Bool) -> some View {
        VStack(spacing: compact ? 8 : 12) {
            Card(title: "Folders", compact: compact) {
                HStack(alignment: .top, spacing: 24) { outRow; chunksRow }
            }
            HStack(spacing: 12) { camerasCard(compact); extrasCard(compact) }  // as tall as each other
                .fixedSize(horizontal: false, vertical: true)
        }
        .fixedSize(horizontal: false, vertical: true)
    }

    // The buttons, how far the run is, and what it says.
    private func work(_ scale: Double) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 8) {
                if runner.isRunning {
                    Button { openWindow(id: "drives"); model.drivesOpened() } label: {
                        Label("Index Drives", systemImage: "list.bullet.rectangle").frame(maxWidth: .infinity)
                    }
                    .controlSize(.large).buttonStyle(.borderedProminent)
                    Button(role: .destructive) { runner.cancel() } label: {
                        Label("Stop", systemImage: "stop.circle.fill").frame(maxWidth: .infinity)
                    }
                    .controlSize(.large).buttonStyle(.borderedProminent).tint(.red)
                } else {
                    Button { openWindow(id: "drives"); model.drivesOpened() } label: {
                        Label("Index Drives", systemImage: "list.bullet.rectangle").frame(maxWidth: .infinity)
                    }
                    .controlSize(.large).buttonStyle(.borderedProminent).disabled(outputDir.isEmpty)
                }
            }
            if runner.isRunning { progressBlock(scale) }
            logView
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
    }

    // MARK: banners

    @ViewBuilder private var banners: some View {
        // The comma only lets in a computer whose key is on the owner's GitHub account.
        if model.keyMissing || model.keyMade {
            HStack(spacing: 10) {
                Image(systemName: "key.fill").font(.title3).foregroundStyle(.tint)
                VStack(alignment: .leading, spacing: 2) {
                    Text(model.keyMade ? "Now add the key to GitHub" : "This Mac needs an SSH key to reach your comma")
                        .font(.callout).bold()
                    Text(model.keyMade
                         ? "Copy the key, paste it on GitHub and save. Then on the comma, under Settings → Developer, turn on SSH and enter your GitHub username."
                         : "The comma only lets in computers whose key is on your GitHub account.")
                        .font(.caption).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                Spacer()
                if model.keyMade {
                    Button("Copy Key") { model.copyPublicKey() }
                    Button("Open GitHub") { model.openKeyPage() }
                    Button("Done") { model.keyMade = false }
                } else {
                    Button("Make a Key") { model.makeKey() }.buttonStyle(.borderedProminent)
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Color.accentColor.opacity(0.12)))
        }
        if model.ffmpegMissing {
            HStack(spacing: 10) {
                Image(systemName: "exclamationmark.triangle.fill").font(.title3).foregroundStyle(.red)
                VStack(alignment: .leading, spacing: 2) {
                    Text("ffmpeg isn't installed").font(.callout).bold()
                    Text("Comma Sync needs it to make the videos. In Terminal, run:  brew install ffmpeg")
                        .font(.caption).foregroundStyle(.secondary).textSelection(.enabled)
                }
                Spacer()
                Button("Copy Command") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString("brew install ffmpeg", forType: .string)
                }
                Button("Check Again") { model.checkTools() }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Color.red.opacity(0.12)))
        }
        if let v = model.updatedTo {
            HStack(spacing: 10) {
                Image(systemName: "checkmark.circle.fill").font(.title3).foregroundStyle(.green)
                Text("Updated to \(v)").font(.callout).bold()
                Spacer()
                Button("What's New") { model.openReleasePage() }
                Button { model.updatedTo = nil } label: { Image(systemName: "xmark") }
                    .buttonStyle(.plain).foregroundStyle(.secondary)
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Color.green.opacity(0.12)))
        }
        if let v = model.updateVersion {
            HStack(spacing: 10) {
                Image(systemName: "arrow.down.circle.fill").font(.title3).foregroundStyle(.tint)
                VStack(alignment: .leading, spacing: 1) {
                    Text("Update available — \(v)").font(.callout).bold()
                    Text(model.updating?.text ?? (oneClickUpdate && model.updateWhyNot == nil
                         ? "You're on \(appVersion). Installs itself, then opens again."
                         : "You're on \(appVersion). Download the latest version."))
                        .font(.caption).foregroundStyle(.secondary).monospacedDigit()
                }
                Spacer()
                if let u = model.updating {
                    if let done = u.done { ProgressView(value: done).frame(width: 110) } else { ProgressView().controlSize(.small) }
                } else {
                    if oneClickUpdate && model.updateWhyNot == nil {
                        Button("What's New") { model.openReleasePage() }.buttonStyle(.link)
                        Button("Update…") { model.offerUpdate() }.buttonStyle(.borderedProminent)
                            .disabled(runner.isRunning)
                            .help(runner.isRunning ? "Wait until the sync is done" : "Downloads and installs it, after asking once")
                    } else {
                        Button("Download") { model.openReleasePage() }.buttonStyle(.borderedProminent)
                            .help("Opens the release page. Settings ▸ About can install updates for you.")
                    }
                    Button { model.updateVersion = nil } label: { Image(systemName: "xmark") }
                        .buttonStyle(.plain).foregroundStyle(.secondary)
                }
            }
            .padding(.horizontal, 10).padding(.vertical, 7)
            .background(RoundedRectangle(cornerRadius: 8).fill(Color.accentColor.opacity(0.12)))
        }
    }

    // MARK: cameras

    private var chosenCams: [String] {
        [("road", camRoad), ("wide", camWide), ("driver", camDriver)].filter { $0.1 }.map { $0.0 }
    }
    private var canVertical: Bool { camWide && camDriver }
    private var canVR: Bool { VRView.allCases.contains { $0.possible(chosenCams) } }  // one view or another
    private var anyExtra: Bool {
        (withCombined && chosenCams.count >= 2) || (with360 && vrView.possible(chosenCams)) || (withVertical && canVertical)
    }
    // What a sync downloads is settled when it starts. Everything else here can be switched
    // while it runs.
    private var nextSyncDiffers: Bool {
        runner.isRunning && (runner.env["CAMERAS"] != chosenCams.joined(separator: ",") || runner.env["WITH_AUDIO"] != (syncAudio ? "1" : "0"))
    }

    private func camerasCard(_ compact: Bool) -> some View {
        Card(title: "Cameras and sound", compact: compact, note: nextSyncDiffers ? "From the next sync on" : nil) {
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 16) {
                    camToggle("Road", $camRoad)
                    camToggle("Wide", $camWide)
                    camToggle("Driver", $camDriver)
                }
                if !compact {
                    Text("Fewer cameras download faster").font(.caption).foregroundStyle(.secondary)
                }
            }
            .help("Each camera is about a third of the transfer. The comma's WiFi is the limit, so fewer cameras is the only way to finish sooner. Unchecked cameras are never downloaded.")
            OptionRow(isOn: $syncAudio, title: "Include microphone audio",
                      help: "Adds the recorded audio to the video when it's available")
            OptionRow(isOn: $autoDelete, title: "Delete raw chunks after stitching",
                      help: "Reclaims space automatically once a drive is rendered")
            if autoDelete && chosenCams.count < 3 {
                Label("Unchecked cameras aren't saved anywhere, and the comma deletes old drives when it fills up.",
                      systemImage: "exclamationmark.triangle.fill")
                    .font(.caption).foregroundStyle(.orange)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    // An option that can't be used says why, however small the window is.
    private func extrasCard(_ compact: Bool) -> some View {
        Card(title: "Extra videos", compact: compact) {
            OptionRow(isOn: $withCombined, title: "Combined multi-angle",
                      detail: chosenCams.count < 2 ? "Needs at least two cameras" : (compact ? nil : "Two or three cameras in one video"),
                      help: "One extra file: 2 angles side by side, or 3 with the primary on top and the other two below. Set the third camera to None to combine just two.")
                .disabled(chosenCams.count < 2)
            if withCombined && chosenCams.count >= 2 {
                HStack(spacing: 4) {
                    camPicker("Primary camera", $primaryCam)
                    camPicker("Secondary camera", $secondaryCam)
                    camPicker("Tertiary camera", $tertiaryCam, allowNone: true)
                }
                .padding(.leading, 20)
            }
            OptionRow(isOn: $with360, title: "360/180 for VR headsets",
                      detail: !vrView.possible(chosenCams) ? vrView.needs : (compact ? nil : vrView.detail),
                      help: "A video for a VR headset. 360°: the wide camera in front, the driver camera behind you, and the sharper road camera over the center. 180°: only the half in front of you, from the driver camera, the wide camera, or the wide one with the road camera over its center.")
                .disabled(!vrView.possible(chosenCams))
            // Also when this view can't be made, because it's the way to one that can.
            if canVR && (with360 || !vrView.possible(chosenCams)) {
                HStack(spacing: 4) {
                    Picker("What the 360/180 video shows", selection: $vrView) {
                        ForEach(VRView.allCases, id: \.self) { Text($0.title).tag($0) }
                    }
                    .help("What the 360/180 video shows. Each choice makes its own file.")
                    if with360 && vrView.possible(chosenCams) {
                        Picker("Quality of the 360/180 video", selection: $vrQuality) {
                            Text("Best quality").tag("best")
                            Text("High quality").tag("high")
                            Text("Standard quality").tag("standard")
                            Text("Low quality").tag("low")
                        }
                        .help("Best: up to 8K, as sharp as headsets can play. Takes the longest, and many times longer on an older computer. High: up to 5.7K. Standard: 4K, plays on nearly everything. Low: the fastest and smallest.")
                    }
                }
                .labelsHidden().controlSize(.small).fixedSize().padding(.leading, 20)
            }
            HStack(alignment: .top, spacing: 0) {
                OptionRow(isOn: $withVertical, title: "Vertical for phones",
                          detail: !canVertical ? "Needs the wide and driver cameras" : (compact ? nil : "Wide and driver, stacked"),
                          help: "A portrait file made for phone screens: the wide cam (with the road cam sharpened over its center) stacked with the driver cam.")
                    .disabled(!canVertical)
                if withVertical && canVertical {
                    Spacer(minLength: 2)
                    Picker("Driver camera in the vertical video", selection: $verticalDriverPos) {
                        Text("Driver below").tag("bottom")
                        Text("Driver on top").tag("top")
                    }
                    .labelsHidden().controlSize(.small).fixedSize().frame(height: compact ? 16 : nil).help("Where the driver camera goes")
                }
            }
            if anyExtra {
                if !compact { Divider() }
                HStack(alignment: .center, spacing: 8) {
                    VStack(alignment: .leading, spacing: 1) {
                        Text("Individual videos first")
                        if !compact {
                            Text(extrasLast ? "Extras wait until every drive is done" : "Extras are made drive by drive")
                                .font(.caption).foregroundStyle(.secondary)
                        }
                    }
                    Spacer(minLength: 0)
                    Toggle("Individual videos first", isOn: $extrasLast)
                    .toggleStyle(.switch).labelsHidden().controlSize(.mini)
                }
                .help("On: every drive's road, wide and driver videos are made first, so you can watch them sooner, and the extra videos after that. Off: each drive's extra videos are made right after its own. Works during a sync too.")
            }
        }
    }

    private func camToggle(_ title: String, _ on: Binding<Bool>) -> some View {
        HStack(spacing: 4) {
            Toggle(title, isOn: on).toggleStyle(.checkbox).labelsHidden()
                .disabled(on.wrappedValue && chosenCams.count == 1)
            Text(title)
        }
    }

    private func fixRoles(_ cams: [String]) {
        guard cams.count >= 2 else { return }
        if !cams.contains(primaryCam) { primaryCam = cams.first { $0 != secondaryCam } ?? cams[0] }
        if !cams.contains(secondaryCam) || secondaryCam == primaryCam {
            secondaryCam = cams.first { $0 != primaryCam } ?? cams[0]
        }
        if tertiaryCam != "none" && (!cams.contains(tertiaryCam) || tertiaryCam == primaryCam || tertiaryCam == secondaryCam) {
            tertiaryCam = cams.first { $0 != primaryCam && $0 != secondaryCam } ?? "none"
        }
    }

    @ViewBuilder
    private func camPicker(_ title: String, _ sel: Binding<String>, allowNone: Bool = false) -> some View {
        Picker(title, selection: sel) {
            ForEach([("Road", "road"), ("Wide", "wide"), ("Driver", "driver")].filter { chosenCams.contains($0.1) }, id: \.1) {
                Text($0.0).tag($0.1)
            }
            if allowNone { Text("None").tag("none") }
        }
        .labelsHidden().controlSize(.small).help(title)
    }

    // MARK: progress + log

    private func progressBlock(_ scale: Double) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            ProgressPanel(step: runner.step(model.index.drives), scale: scale)
            if runner.linkWiFi && !wifiTipDismissed && runner.transferring {
                HStack(alignment: .top, spacing: 8) {
                    Image(systemName: "lightbulb").foregroundStyle(.yellow)
                    Text("Connecting this Mac to the router with Ethernet can make transfers faster.")
                        .font(.caption).foregroundStyle(.secondary)
                        .help("This Mac reaches the comma over Wi-Fi, so every byte crosses two wireless hops. Ethernet leaves only the comma's own hop.")
                    Spacer()
                    Button("Don't show again") { wifiTipDismissed = true }.buttonStyle(.link).font(.caption).fixedSize()
                }
            }
        }
    }

    private var logView: some View {
        VStack(spacing: 0) {
            HStack {
                Text("Output").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                    .help("Shows the last 2,000 lines; each run's full log is saved.")
                Spacer()
                Button("Show Logs") {
                    if let f = runner.lastLogFile, FileManager.default.fileExists(atPath: f.path) {
                        NSWorkspace.shared.activateFileViewerSelecting([f])
                    } else {
                        try? FileManager.default.createDirectory(at: Paths.logsDir, withIntermediateDirectories: true)
                        NSWorkspace.shared.open(Paths.logsDir)
                    }
                }
                .controlSize(.small)
            }
            .padding(.horizontal, 12).padding(.vertical, 7)
            Divider()
            ScrollViewReader { sp in
                ScrollView {
                    Text(runner.logText.isEmpty ? "Output will appear here…" : runner.logText)
                        .font(.system(.caption, design: .monospaced))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .foregroundStyle(runner.logText.isEmpty ? .secondary : .primary)
                        .textSelection(.enabled)
                    Color.clear.frame(height: 1).id("END")
                }
                .contentMargins(10, for: .scrollContent)
                .onChange(of: runner.logText) { _, _ in sp.scrollTo("END", anchor: .bottom) }
            }
        }
        .background(Color(nsColor: .textBackgroundColor))
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(.quaternary))
        .frame(minHeight: 90, maxHeight: .infinity)
    }

    // MARK: folders

    private var outRow: some View {
        folderRow(title: "Stitched videos", path: $outputDir, issue: folders.outIssue, space: folders.outSpace, isChunks: false)
    }
    private var chunksRow: some View {
        folderRow(title: "Raw HEVC chunks", path: $chunksDir, issue: folders.chunksIssue, space: folders.chunksSpace, isChunks: true)
    }

    private func folderRow(title: String, path: Binding<String>, issue: String?,
                           space: (free: Int64, total: Int64)?, isChunks: Bool) -> some View {
        let full = path.wrappedValue.isEmpty ? "Not set" : path.wrappedValue
        return VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 8) {
                Text(title).fontWeight(.medium).lineLimit(1)
                Spacer(minLength: 0)
                if isChunks && chunksCustom {
                    Button("Use Default") {
                        chunksCustom = false
                        model.followChunks()
                    }
                    .buttonStyle(.link).font(.caption)
                    .help("Keep the raw chunks in a folder inside the stitched videos folder")
                }
                Button("Choose…") { choose(path, isChunks: isChunks) }
                    .controlSize(.small).accessibilityLabel("Choose the folder for \(title.lowercased())")
            }
            Text(isChunks && !chunksCustom ? "Inside the stitched videos folder" : full)
                .font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle).help(full)
            if let issue {
                Label(issue, systemImage: "exclamationmark.triangle.fill")
                    .font(.caption).foregroundStyle(.red).fixedSize(horizontal: false, vertical: true)
            } else if let s = space, s.total > 0 {
                HStack(spacing: 8) {
                    ProgressView(value: Double(s.total - s.free), total: Double(s.total))
                        .tint(Double(s.free) / Double(s.total) < 0.1 ? .red : .accentColor)
                        .frame(maxWidth: 100)
                    Text("\(s.free.formatted(.byteCount(style: .file))) free of \(s.total.formatted(.byteCount(style: .file)))")  // as Finder shows it
                        .font(.caption).foregroundStyle(.secondary).monospacedDigit().fixedSize()
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func choose(_ binding: Binding<String>, isChunks: Bool) {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        panel.canCreateDirectories = true
        panel.prompt = "Select"
        if panel.runModal() == .OK, let url = panel.url {
            if isChunks { chunksCustom = true }
            binding.wrappedValue = url.path
            UserDefaults.standard.set(true, forKey: "foldersConfirmed")
        }
    }
}

// The name and the Settings button share the bar with the window's own buttons.
private struct MainToolbar: ViewModifier {
    @EnvironmentObject var maps: MapStore  // a dot on Settings… says that there are newer maps
    func body(content: Content) -> some View {
        if #available(macOS 15, *) {
            content.toolbar(removing: .title).toolbar { name; settings }
        } else {
            content.toolbar { settings }  // macOS 14 keeps the window's own title
        }
    }

    @ToolbarContentBuilder private var name: some ToolbarContent {
        if #available(macOS 26, *) {
            ToolbarItem(placement: .navigation) { AppTitle().padding(.leading, 4) }.sharedBackgroundVisibility(.hidden)
            ToolbarSpacer(.flexible)  // Settings… goes to the far right
        } else {
            ToolbarItem(placement: .navigation) { AppTitle().padding(.leading, 4) }
            ToolbarItem { Spacer() }
        }
    }

    private var settings: some ToolbarContent {
        ToolbarItem(placement: .primaryAction) {
            SettingsLink {
                HStack(spacing: 5) {
                    Label("Settings…", systemImage: "gearshape").labelStyle(.titleAndIcon)
                    if !maps.old.isEmpty { Circle().fill(.tint).frame(width: 8, height: 8).accessibilityLabel(maps.oldText) }
                }
            }
            .help(maps.old.isEmpty ? "Sync order, automatic sync, speed limit, notifications, updates…" : maps.oldText + ": see Maps in Settings")
        }
    }
}

private extension View {
    func mainToolbar() -> some View { modifier(MainToolbar()) }
}
