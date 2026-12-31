import SwiftUI
import AppKit
import WebKit

// The Viewer page: the videos and the map of the drive that was opened last. The pages and everything on them come from
// the engine (`comma-sync viewer`), which answers this Mac only, at an address nobody else knows, and
// only while the window is open.
final class ViewerStore: ObservableObject {
    enum Content: Equatable { case looking, page(URL), missing(String), failed(String) }
    @Published private(set) var drive: Drive?
    @Published private(set) var content = Content.looking
    @Published var inSight = true       // its page is the one that is shown
    @Published private(set) var begun = 0  // goes up when the drive that is there is to play
    private var play = true
    @Published private(set) var news = 0  // goes up when the drive that is shown got another video
    private var address: String?
    private var hold: Pipe?  // the engine ends when this closes, also if the app goes away
    private var servedFrom: [String: String] = [:]
    private var looked = 0

    // plays: it was opened by its play button, and not only because the page was gone to.
    func show(_ d: Drive, plays: Bool = true) {
        play = plays && ((UserDefaults.standard.object(forKey: "viewerPlays") as? Bool) ?? true)
        if drive?.stamp == d.stamp, case .page = content { if play { begun += 1 }; return }
        UserDefaults.standard.set(d.stamp, forKey: "lastViewed")
        drive = d
        if case .page = content {} else { content = .looking }  // one page makes way for the next without a gap
        look()
    }

    func added(to stamp: String) {
        guard drive?.stamp == stamp else { return }
        if case .page = content { news += 1 } else { look() }
    }

    // Looks for the drive's videos, away from the main thread: the folder may be on the network.
    func look() {
        guard let d = drive else { return }
        looked += 1
        let mine = looked, root = AppModel.shared.outputDir, dir = AppModel.shared.outputFolder(for: d)
        DispatchQueue.global(qos: .userInitiated).async {
            let away = FolderWatch.problem(root)
            let names = (try? FileManager.default.contentsOfDirectory(atPath: dir.path)) ?? []
            let has = names.contains { $0.hasPrefix(d.stamp + "__") && $0.hasSuffix(".mp4") }
            DispatchQueue.main.async {
                guard mine == self.looked, self.drive?.stamp == d.stamp else { return }
                if has { self.serve() } else {
                    self.content = .missing(away ?? (d.onDevice ? "This drive is still on the comma. Download it to watch it."
                                                                : "This drive's videos haven't been stitched yet."))
                }
            }
        }
    }

    private func serve() {
        let model = AppModel.shared, env = model.mapEnv.merging(["ROOT": model.outputDir, "CHUNKS_DIR": model.chunksDir]) { $1 }
        if address != nil, env != servedFrom { stop() }
        if address != nil { open(); return }
        guard hold == nil else { return }  // it is starting
        servedFrom = env
        var pipe: Pipe?
        model.runCore(["viewer", "--json"], env: env, started: { _, p in pipe = p; self.hold = p }, onEvent: { [weak self] ev in
            guard let self, ev.type == "viewer", let m = ev.message, self.hold === pipe else { return }
            self.address = m
            self.open()
        }) { [weak self] _, _, why in
            guard let self, self.hold === pipe else { return }  // it was told to end
            self.hold = nil
            self.address = nil
            if self.drive != nil { self.content = .failed("The viewer couldn't be opened: \(why).") }
        }
    }

    private func open() {
        guard let d = drive, let a = address, var c = URLComponents(string: a) else { return }
        c.queryItems = [URLQueryItem(name: "drive", value: d.stamp),
                        URLQueryItem(name: "play", value: play ? "1" : "0"),
                        URLQueryItem(name: "miles", value: Locale.current.measurementSystem == .metric ? "0" : "1")]
        if let u = c.url { content = .page(u) }
    }

    private func stop() {
        let h = hold
        hold = nil
        address = nil
        try? h?.fileHandleForWriting.close()
    }

    // The window was closed: nothing goes on playing or running.
    func closed() {
        looked += 1
        drive = nil
        content = .looking
        stop()
    }

    // The file a page names: one of this drive's, or a clip.
    func file(_ named: String) -> URL? {
        let p = (named.removingPercentEncoding ?? "").split(separator: "/", omittingEmptySubsequences: false).map(String.init)
        guard p.first == "media", p.allSatisfy({ !$0.isEmpty && !$0.hasPrefix(".") }), let d = drive else { return nil }
        if p.count == 3, p[1] == d.stamp { return URL(fileURLWithPath: "\(AppModel.shared.outputDir)/\(d.stamp)/\(p[2])", isDirectory: false) }
        guard p.count == 4, p[1] == "clips" else { return nil }
        let cache = ProcessInfo.processInfo.environment["COMMA_SYNC_CACHE_DIR"].map { URL(fileURLWithPath: $0) }
            ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Caches/comma-sync")
        return cache.appendingPathComponent("viewer/clips/\(p[2])/\(p[3])")
    }
}

struct ViewerView: View {
    @EnvironmentObject var model: AppModel
    @EnvironmentObject var viewer: ViewerStore
    @EnvironmentObject var runner: SyncRunner
    @EnvironmentObject var index: DriveIndex

    var body: some View {
        if let d = viewer.drive {
            VStack(spacing: 0) {
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    Text(driveDate(d.stamp)).font(.headline)
                    Text(d.subtitle).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    Spacer()
                }
                .padding(.horizontal, 14).padding(.top, 12)
                Group {
                    switch viewer.content {
                    case .looking: ProgressView()
                    case .page(let u): WebPage(url: u, news: viewer.news, begun: viewer.begun, inSight: viewer.inSight, viewer: viewer)
                    case .missing(let why): note("film", why)
                    case .failed(let why): note("exclamationmark.triangle", why)
                    }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            // Its videos may have come in meanwhile.
            .onChange(of: runner.readyRoutes.union(runner.doneRoutes)) { again() }
            .onChange(of: index.drives) { again() }
        } else {
            VStack(spacing: 12) {
                Image(systemName: "play.rectangle").font(.system(size: 34)).foregroundStyle(.tertiary)
                Text("Pick a drive to watch: point at it in Drives and click its play button.").foregroundStyle(.secondary)
                Button("Go to Drives") { model.page = .drives }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private func again() { if case .missing = viewer.content { viewer.look() } }

    @ViewBuilder private func note(_ symbol: String, _ text: String) -> some View {
        VStack(spacing: 12) {
            Image(systemName: symbol).font(.system(size: 34)).foregroundStyle(.tertiary)
            Text(text).foregroundStyle(.secondary).multilineTextAlignment(.center).frame(maxWidth: 420)
            if let d = viewer.drive {
                if runner.isRunning {
                    if runner.batchRoutes.contains(d.route) { Text("It opens here as soon as it's ready.").font(.caption).foregroundStyle(.secondary) }
                } else if case .failed = viewer.content {
                    Button("Try Again") { viewer.look() }
                } else if model.folders.blockReason == nil {
                    Button(d.onDevice ? "Download" : "Stitch") { model.startBatch([d.route]) }.buttonStyle(.borderedProminent)
                }
            }
        }
        .padding(30)
    }
}

// "2026-01-31_08-15-00" as people write it.
func driveDate(_ stamp: String) -> String {
    let f = DateFormatter()
    f.locale = Locale(identifier: "en_US_POSIX")
    f.dateFormat = "yyyy-MM-dd_HH-mm-ss"
    guard let d = f.date(from: String(stamp.prefix(19))) else { return stamp }
    return d.formatted(.dateTime.weekday().month().day().year().hour().minute())
}

private struct WebPage: NSViewRepresentable {
    let url: URL
    let news: Int
    let begun: Int
    let inSight: Bool
    let viewer: ViewerStore

    func makeCoordinator() -> Coordinator { Coordinator(viewer) }

    func makeNSView(context: Context) -> WKWebView {
        let c = WKWebViewConfiguration()
        c.websiteDataStore = .nonPersistent()  // nothing of a drive is left behind
        c.mediaTypesRequiringUserActionForPlayback = []
        c.preferences.isElementFullscreenEnabled = true
        c.userContentController.add(Said(context.coordinator), name: "app")
        let w = WKWebView(frame: .zero, configuration: c)
        w.navigationDelegate = context.coordinator
        w.underPageBackgroundColor = .windowBackgroundColor
        w.setValue(false, forKey: "drawsBackground")  // no white flash before the page is there
        context.coordinator.web = w
        return w
    }

    func updateNSView(_ w: WKWebView, context: Context) {
        if context.coordinator.inSight != inSight {
            context.coordinator.inSight = inSight
            if inSight { w.window?.makeFirstResponder(w) } else {  // another page is shown: it waits, and takes no keys
                w.pauseAllMediaPlayback(completionHandler: nil)
                w.window?.makeFirstResponder(nil)
            }
        }
        if context.coordinator.url == url {
            if context.coordinator.news != news { w.evaluateJavaScript("window.lookAgain?.()") }
            context.coordinator.news = news
            if context.coordinator.begun != begun { w.evaluateJavaScript("window.begin?.()") }
            context.coordinator.begun = begun
            return
        }
        context.coordinator.news = news
        context.coordinator.begun = begun
        context.coordinator.url = url
        w.load(URLRequest(url: url))
        DispatchQueue.main.async { w.window?.makeFirstResponder(w) }  // the space bar plays
    }

    static func dismantleNSView(_ w: WKWebView, coordinator: Coordinator) {
        w.configuration.userContentController.removeAllScriptMessageHandlers()
        w.pauseAllMediaPlayback(completionHandler: nil)
        w.loadHTMLString("", baseURL: nil)
    }

    // The web view keeps whoever listens to it, so that is this and not the coordinator.
    private final class Said: NSObject, WKScriptMessageHandler {
        weak var to: Coordinator?
        init(_ c: Coordinator) { to = c }
        func userContentController(_ c: WKUserContentController, didReceive m: WKScriptMessage) { to?.said(m.body) }
    }

    final class Coordinator: NSObject, WKNavigationDelegate {
        let viewer: ViewerStore
        weak var web: WKWebView?
        var url: URL?
        var news = 0
        var begun = 0
        var inSight = true
        init(_ v: ViewerStore) { viewer = v }

        // Only ever the viewer's own page.
        func webView(_ w: WKWebView, decidePolicyFor a: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
            decisionHandler(a.request.url == url || a.request.url?.absoluteString == "about:blank" ? .allow : .cancel)
        }
        func webViewWebContentProcessDidTerminate(_ w: WKWebView) { if let url { w.load(URLRequest(url: url)) } }

        func said(_ body: Any) {
            guard let m = body as? [String: Any], let what = m["what"] as? String, let named = m["file"] as? String,
                  let file = viewer.file(named), let web else { return }
            DispatchQueue.global(qos: .userInitiated).async {
                let there = FileManager.default.fileExists(atPath: file.path)
                DispatchQueue.main.async { [weak self] in
                    if there { self?.go(what, file, m["at"] as? [Double] ?? [], web) } else {
                        AppModel.shared.alert = AppAlert(title: "The file isn't there any more", message: file.lastPathComponent)
                    }
                }
            }
        }

        private func go(_ what: String, _ file: URL, _ n: [Double], _ web: WKWebView) {
            switch what {
            case "open": NSWorkspace.shared.open(file)
            case "reveal": NSWorkspace.shared.activateFileViewerSelecting([file])
            case "share":
                var r = n.count == 4 ? NSRect(x: n[0], y: n[1], width: n[2], height: n[3]) : .zero
                if !web.isFlipped { r.origin.y = web.bounds.height - r.maxY }
                NSSharingServicePicker(items: [file]).show(relativeTo: r, of: web, preferredEdge: .minY)
            case "save": save(file, web)
            default: break
            }
        }

        private func save(_ file: URL, _ web: WKWebView) {
            guard let window = web.window else { return }
            let p = NSSavePanel()
            p.nameFieldStringValue = file.lastPathComponent
            p.allowedContentTypes = [.mpeg4Movie]
            p.beginSheetModal(for: window) { answer in
                guard answer == .OK, let to = p.url else { return }
                DispatchQueue.global(qos: .userInitiated).async {
                    do {
                        // The panel has asked about replacing one that is there. That goes last, so a copy that fails loses nothing.
                        let part = to.deletingLastPathComponent().appendingPathComponent("." + to.lastPathComponent + ".part")
                        try? FileManager.default.removeItem(at: part)
                        try FileManager.default.copyItem(at: file, to: part)
                        if FileManager.default.fileExists(atPath: to.path) { _ = try FileManager.default.replaceItemAt(to, withItemAt: part) }
                        else { try FileManager.default.moveItem(at: part, to: to) }
                    } catch {
                        DispatchQueue.main.async { AppModel.shared.alert = AppAlert(title: "The clip couldn't be saved", message: error.localizedDescription) }
                    }
                }
            }
        }
    }
}
