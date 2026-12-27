import SwiftUI
import AppKit

// Comma Sync ▸ Settings… (⌘,): how syncs run, automatic syncing, extras and display.
struct SettingsView: View {
    var body: some View {
        TabView {
            SyncSettings().tabItem { Label("Sync", systemImage: "arrow.down.circle") }
            ConnectionSettings().tabItem { Label("Connection", systemImage: "wifi") }
            OutputSettings().tabItem { Label("Outputs", systemImage: "film") }
            DisplaySettings().tabItem { Label("Display", systemImage: "menubar.rectangle") }
            AboutSettings().tabItem { Label("About", systemImage: "info.circle") }
        }
        .padding(.vertical, 8)
        .frame(minWidth: 460, maxWidth: .infinity, minHeight: 300, maxHeight: .infinity)
        .background(ResizableWindow())
    }
}

// macOS makes the Settings window a fixed size. This lets it be resized like the others.
private struct ResizableWindow: NSViewRepresentable {
    final class Finder: NSView {
        override func viewDidMoveToWindow() { window?.styleMask.insert(.resizable) }
    }
    func makeNSView(context: Context) -> NSView { Finder() }
    func updateNSView(_ view: NSView, context: Context) { view.window?.styleMask.insert(.resizable) }
}

private struct SyncSettings: View {
    @EnvironmentObject var model: AppModel
    @EnvironmentObject var auto: AutoSync
    @AppStorage("syncOrder") private var syncOrder = SyncOrder.oldest.rawValue
    @AppStorage("atRiskFirst") private var atRiskFirst = true
    @AppStorage("syncAllFirst") private var syncAllFirst = true
    @AppStorage("autoSync") private var autoSync = false
    @State private var loginOn = LoginItem.isOn
    @State private var loginError: String?

    var body: some View {
        Form {
            Section {
                Picker("Sync New takes drives", selection: $syncOrder) {
                    ForEach(SyncOrder.allCases) { Text($0.title).tag($0.rawValue) }
                }
                .pickerStyle(.radioGroup)
                Text(orderDetail).font(.caption).foregroundStyle(.secondary)
                Toggle("Download drives the comma is about to delete first", isOn: $atRiskFirst)
                Text("When the comma is nearly full it deletes its oldest drives to make room. Drives that would go within about an hour of driving, and aren't synced yet, are taken before everything else — whichever order is chosen above.")
                    .font(.caption).foregroundStyle(.secondary)
                Toggle("Download all drives first, then stitch", isOn: $syncAllFirst)
                Text("Every transfer finishes while the comma is reachable, then the drives are rendered in the same order. Off: each drive is stitched right after it downloads. You can switch this during a sync: it counts from the next drive.")
                    .font(.caption).foregroundStyle(.secondary)
            } header: { Text("Order") }

            Section {
                Toggle("Sync automatically when the comma comes home", isOn: $autoSync)
                    .onChange(of: autoSync) { _, on in if on { auto.start() } else { auto.stop() } }
                Text("While Comma Sync is open (the window can be closed), it watches for the comma on the network and runs Sync New when it arrives back from a drive. It never sweeps the network to look, and it skips the sync on battery below 20%. With “Let me choose” above, automatic syncs go oldest first.")
                    .font(.caption).foregroundStyle(.secondary)
                if autoSync {
                    HStack(spacing: 6) {
                        Circle().fill(auto.commaHere ? Color.green : Color.secondary).frame(width: 8, height: 8)
                        Text(auto.commaHere ? "The comma is on the network now" : "Waiting for the comma")
                        if let d = auto.lastAutoSync {
                            Text("· last automatic sync \(d.formatted(.relative(presentation: .named)))").foregroundStyle(.secondary)
                        }
                    }
                    .font(.caption)
                }
                Toggle("Open \(appName) at login", isOn: $loginOn)
                    .onChange(of: loginOn) { _, on in
                        loginError = LoginItem.set(on)
                        loginOn = LoginItem.isOn
                    }
                if let e = loginError {
                    Text("Couldn't change the login item: \(e)").font(.caption).foregroundStyle(.red)
                }
                Text("With both on, the Mac picks up new drives whenever the car gets home, with no clicks.")
                    .font(.caption).foregroundStyle(.secondary)
            } header: { Text("Automatic") }
        }
        .formStyle(.grouped)
        .onAppear { loginOn = LoginItem.isOn }
    }

    private var orderDetail: String {
        switch SyncOrder(rawValue: syncOrder) ?? .oldest {
        case .oldest: return "The oldest unsynced drive downloads first, then the next — and they're rendered in that order."
        case .newest: return "The most recent drive downloads (and renders) first, so the drive you just finished is ready to watch soonest."
        case .choose: return "Sync New shows the drives it's about to sync. Drag them into any order — transfers and renders follow it — and untick any to leave for later."
        }
    }
}

private struct ConnectionSettings: View {
    @AppStorage("commaAddress") private var address = ""
    @AppStorage("limitPower") private var limitPower = false

    var body: some View {
        Form {
            Section {
                LabeledContent("The comma's address") {
                    TextField("The comma's address", text: $address, prompt: Text("Found automatically").foregroundStyle(.tertiary))
                        .labelsHidden().textFieldStyle(.roundedBorder).multilineTextAlignment(.leading).autocorrectionDisabled().frame(width: 200)
                }
                Text("Leave this empty: Comma Sync finds your comma by itself. Fill it in only if that doesn't work. The address is on the comma's own screen, under Settings → Network → Advanced, and looks like 192.168.1.50. If the comma isn't there, Comma Sync searches for it as usual.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section {
                Toggle("Limit speed for weak power sources", isOn: $limitPower)
                Text("Caps the transfer to about 3 MB/s to lower the comma's power draw. Use it if the comma restarts in the middle of a transfer.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
    }
}

private struct OutputSettings: View {
    @EnvironmentObject var model: AppModel
    @AppStorage("withTrips") private var withTrips = false
    @AppStorage("mapStreets") private var mapStreets = true
    @AppStorage("mapStyle") private var mapStyle = "light"
    @AppStorage("extrasCodec") private var extrasCodec = "auto"
    @State private var faster: String?

    var body: some View {
        Form {
            Section {
                Toggle("Make a trip map for each drive", isOn: $withTrips)
                Text("Saves a map of the drive that opens in Preview (.pdf) next to its videos, and the exact GPS track for mapping apps (.gpx). They're made from the comma's small GPS logs, a few MB an hour. Drives already synced get theirs when you re-stitch them while their raw chunks are still here, or rebuild them if they have a .gpx file.")
                    .font(.caption).foregroundStyle(.secondary)
                Picker("Map style", selection: $mapStyle) {
                    Text("Light").tag("light")
                    Text("Dark").tag("dark")
                    Text("Both").tag("both")
                }
                .pickerStyle(.segmented).disabled(!withTrips)
                Text("Both saves a light and a dark map of each drive. This stays as it is when the app's own appearance changes.")
                    .font(.caption).foregroundStyle(.secondary)
                Toggle("Show streets on the map", isOn: $mapStreets).disabled(!withTrips)
                Text("The streets come from OpenFreeMap, a free online map. Like any online map, it sees which area it's asked for. Your track and videos stay on this Mac. Off: the map shows the route on its own.")
                    .font(.caption).foregroundStyle(.secondary)
            } header: { Text("Trip maps") }
            Section {
                Picker("Video format", selection: $extrasCodec) {
                    Text("Automatic").tag("auto")
                    Text("H.264").tag("h264")
                    Text("H.265").tag("h265")
                }
                .pickerStyle(.segmented)
                Text("Automatic picks the one this Mac makes faster\(faster.map { ": " + $0 } ?? ""). H.264 plays on nearly everything; older phones, TVs and computers may not play H.265. Videos you already have stay as they are. The two largest 360/180 qualities are always H.265.")
                    .font(.caption).foregroundStyle(.secondary)
            } header: { Text("Extra videos") }
        }
        .formStyle(.grouped)
        .task { faster = await fasterVideoFormat() }
    }
}

private struct DisplaySettings: View {
    @AppStorage("appearance") private var appearance = Appearance.system.rawValue
    @AppStorage("showMenuBar") private var showMenuBar = true
    @AppStorage("dockProgress") private var dockProgress = true
    @AppStorage("notifyEnabled") private var notifyEnabled = true
    @AppStorage("wifiTipDismissed") private var wifiTipDismissed = false
    @AppStorage("indexOnOpen") private var indexOnOpen = true

    var body: some View {
        Form {
            Section {
                Picker("Appearance", selection: $appearance) {
                    ForEach(Appearance.allCases) { Text($0.title).tag($0.rawValue) }
                }
                .onChange(of: appearance) { _, _ in Appearance.apply() }
            }
            Section {
                Toggle("Reload the drives each time Index Drives is opened", isOn: $indexOnOpen)
                Text("Looks through your footage folder and at your comma again, so the list is always current. Off: the list stays as it was until you click its reload button.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section {
                Toggle("Show Comma Sync in the menu bar", isOn: $showMenuBar)
                Text("Progress at a glance, plus Sync New and Stop, with the window closed.")
                    .font(.caption).foregroundStyle(.secondary)
                Toggle("Show progress on the Dock icon", isOn: $dockProgress)
                    .onChange(of: dockProgress) { _, on in if !on { DockProgress.clear() } }
                Toggle("Notify me when it's done", isOn: $notifyEnabled)
                Text("A notification with a sound when the transfers finish, when stitching finishes, and if the battery drops to 10% or 5% during a sync.")
                    .font(.caption).foregroundStyle(.secondary)
                Toggle("Show the Ethernet tip when transferring over Wi-Fi", isOn: Binding(
                    get: { !wifiTipDismissed }, set: { wifiTipDismissed = !$0 }))
            }
        }
        .formStyle(.grouped)
    }
}

private struct AboutSettings: View {
    @EnvironmentObject var model: AppModel
    @AppStorage("autoUpdateCheck") private var autoUpdateCheck = true
    @AppStorage("oneClickUpdate") private var oneClickUpdate = false
    var body: some View {
        Form {
            Section {
                LabeledContent("Version", value: appVersion)
                LabeledContent("ffmpeg", value: findTool("ffmpeg") ?? "not installed — brew install ffmpeg")
                HStack {
                    Button("Show Logs") {
                        try? FileManager.default.createDirectory(at: Paths.logsDir, withIntermediateDirectories: true)
                        NSWorkspace.shared.open(Paths.logsDir)
                    }
                    Button("Check for Updates") { model.checkForUpdate(asked: true) }
                    Text(model.updateNote).font(.caption).foregroundStyle(.secondary)
                }
            }
            Section {
                Toggle("Automatically check for updates", isOn: $autoUpdateCheck)
                    .onChange(of: autoUpdateCheck) { _, _ in model.checkForUpdate() }
                Text("Tells you when a newer version is on GitHub. It only reads the public list of releases and sends no data.")
                    .font(.caption).foregroundStyle(.secondary)
                Toggle("Install updates for me", isOn: $oneClickUpdate).disabled(model.updateWhyNot != nil)
                Text(model.updateWhyNot ?? "Adds an Update button next to the news of a new version. It asks once, then downloads it from GitHub, checks it, and opens the new version. Nothing is installed without that click. Off: the button opens the GitHub page, and you install it yourself.")
                    .font(.caption).foregroundStyle(.secondary)
            } header: { Text("Updates") }
        }
        .formStyle(.grouped)
        .onAppear { model.checkUpdateSupport() }
    }
}
