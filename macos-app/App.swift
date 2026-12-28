import SwiftUI
import AppKit

// Quitting mid-run used to kill the core at its next write and leave ffmpeg running on its
// own. Now Quit asks first, then stops the run cleanly before the app goes.
final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        Appearance.apply()
        AppModel.shared.launched()
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        let runner = AppModel.shared.runner
        guard runner.isRunning else { return .terminateNow }
        let a = NSAlert()
        a.messageText = "A sync is still running"
        a.informativeText = "Quitting stops it. Everything already downloaded or rendered is kept, and the next sync picks up the rest."
        a.addButton(withTitle: "Stop and Quit")
        a.addButton(withTitle: "Keep Running")
        guard a.runModal() == .alertFirstButtonReturn else { return .terminateCancel }
        runner.cancel { NSApp.reply(toApplicationShouldTerminate: true) }
        return .terminateLater
    }

    // Closing the window leaves the app (and any run, and auto-sync) going in the menu bar.
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }
}

@main
struct CommaSyncApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @StateObject private var model = AppModel.shared
    @AppStorage("showMenuBar") private var showMenuBar = true

    var body: some Scene {
        WindowGroup(appName, id: "main") {
            ContentView()
                .environmentObject(model)
                .environmentObject(model.runner)
                .environmentObject(model.folders)
                .environmentObject(model.maps)
        }
        .defaultSize(width: 960, height: 640)
        .windowResizability(.contentMinSize)
        .commands {
            // One main window: every window shows the same run, so a second adds nothing.
            CommandGroup(replacing: .newItem) {}
            CommandMenu("Sync") {
                SyncMenuItems().environmentObject(model).environmentObject(model.runner)
            }
        }

        Window("Drives", id: "drives") {
            DrivesView()
                .environmentObject(model)
                .environmentObject(model.index)
                .environmentObject(model.runner)
                .environmentObject(model.folders)
                .environmentObject(model.thumbs)
        }
        .defaultSize(width: 760, height: 640)
        .windowResizability(.contentMinSize)

        Settings {
            SettingsView()
                .environmentObject(model)
                .environmentObject(model.auto)
                .environmentObject(model.maps)
        }
        .defaultSize(width: 620, height: 800) // the longest page (Sync) fits without scrolling
        .windowResizability(.contentMinSize)

        MenuBarExtra(isInserted: $showMenuBar) {
            MenuBarContent()
                .environmentObject(model)
                .environmentObject(model.runner)
                .environmentObject(model.folders)
        } label: {
            MenuBarLabel().environmentObject(model.runner)
        }
    }
}

// The menu bar icon: a car when idle, the run's percentage while working.
struct MenuBarLabel: View {
    @EnvironmentObject var runner: SyncRunner
    var body: some View {
        if runner.isRunning {
            if let p = runner.progress {
                Text("\(Int(p * 100))%").monospacedDigit()
            } else {
                Image(systemName: "arrow.triangle.2.circlepath")
            }
        } else {
            Image(systemName: "car.side")
        }
    }
}

struct MenuBarContent: View {
    @EnvironmentObject var model: AppModel
    @EnvironmentObject var runner: SyncRunner
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        if runner.isRunning {
            Text(runner.driveCounter.isEmpty ? "Working…" : "\(runner.driveCounter) · \(runner.tallyText)")
            if !runner.statusLine.isEmpty { Text(runner.statusLine) }
            if let s = runner.transferSummary { Text(s) }
        } else {
            Text(isBeta ? "\(appName) \(appVersion)" : "Idle")
        }
        Divider()
        Button("Open \(appName)") { show("main") }
        Button("Show Drives…") { show("drives") }
        Divider()
        SyncMenuItems()
        Divider()
        Button("Open Footage Folder") { NSWorkspace.shared.open(URL(fileURLWithPath: model.outputDir)) }
        SettingsLink { Text("Settings…") }
        Divider()
        Button("Quit \(appName)") { NSApp.terminate(nil) }
    }

    // An open window comes forward; a second copy of the main window is never made.
    private func show(_ id: String) {
        if !bringForward(id) { openWindow(id: id); NSApp.activate(ignoringOtherApps: true) }
        if id == "drives" { model.drivesOpened() }
    }
}

struct SyncMenuItems: View {
    @EnvironmentObject var model: AppModel
    @EnvironmentObject var runner: SyncRunner
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Button("Sync New") {
            if model.syncOrder == .choose {
                if !bringForward("drives") { openWindow(id: "drives") }
                model.drivesOpened()
            }
            NSApp.activate(ignoringOtherApps: true)
            model.syncNew()
        }
        .keyboardShortcut("s", modifiers: [.command, .shift])
        .disabled(runner.isRunning)
        Button("Stop") { runner.cancel() }
            .keyboardShortcut(".", modifiers: .command)
            .disabled(!runner.isRunning)
    }
}
