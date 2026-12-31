import SwiftUI
import AppKit

// The one window: its pages are always in reach on the left, as in the web app.
enum Page: String, CaseIterable, Identifiable {
    case sync, drives, viewer, settings
    var id: String { rawValue }
    var title: String {
        switch self {
        case .sync: return "Sync"
        case .drives: return "Drives"
        case .viewer: return "Viewer"
        case .settings: return "Settings"
        }
    }
    var icon: String {
        switch self {
        case .sync: return "arrow.triangle.2.circlepath"
        case .drives: return "list.bullet.rectangle"
        case .viewer: return "play.rectangle"
        case .settings: return "gearshape"
        }
    }
    var key: KeyEquivalent { ["sync": "1", "drives": "2", "viewer": "3", "settings": "4"][rawValue]! }
}

struct RootView: View {
    @EnvironmentObject var model: AppModel
    @EnvironmentObject var viewer: ViewerStore
    @State private var seen: Set<Page> = [.sync]  // a page is made when it is first opened, and then stays as it was left

    var body: some View {
        HStack(spacing: 0) {
            Rail(page: $model.page)
            Divider()
            ZStack {
                ForEach(Page.allCases) { p in
                    if seen.contains(p) || p == model.page {
                        content(p)
                            .opacity(p == model.page ? 1 : 0)
                            .disabled(p != model.page)  // its keys, too
                            .accessibilityHidden(p != model.page)
                    }
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .frame(minWidth: 810, maxWidth: .infinity, minHeight: 540, maxHeight: .infinity)
        .mainToolbar()
        .onAppear { turned(to: model.page) }
        .onDisappear { viewer.closed() }  // the window was closed: nothing goes on playing
        .onChange(of: model.page) { _, p in turned(to: p) }
        .sheet(isPresented: Binding(get: { model.orderCandidates != nil }, set: { if !$0 { model.orderCandidates = nil } })) {
            OrderSheet(drives: model.orderCandidates ?? []).environmentObject(model)
        }
    }

    private func turned(to p: Page) {
        seen.insert(p)
        if p == .drives { model.drivesOpened() }
        viewer.inSight = p == .viewer
        if p == .viewer, viewer.drive == nil, let last = UserDefaults.standard.string(forKey: "lastViewed"),
           let d = model.index.drives.first(where: { $0.stamp == last }) { viewer.show(d, plays: false) }
    }

    @ViewBuilder private func content(_ p: Page) -> some View {
        switch p {
        case .sync: ContentView()
        case .drives: DrivesView()
        case .viewer: ViewerView()
        case .settings: SettingsView()
        }
    }
}

// The pages' names on the left. While something runs, Sync says how far it is.
private struct Rail: View {
    @Binding var page: Page
    @EnvironmentObject var runner: SyncRunner
    @EnvironmentObject var maps: MapStore

    var body: some View {
        VStack(spacing: 6) {
            ForEach(Page.allCases) { p in
                Button { page = p } label: {
                    VStack(spacing: 4) {
                        Image(systemName: p.icon).font(.system(size: 20)).frame(height: 24)
                            .overlay(alignment: .topTrailing) {
                                if p == .settings && !maps.old.isEmpty { Circle().fill(.tint).frame(width: 8, height: 8).offset(x: 7, y: -2).accessibilityLabel(maps.oldText) }
                            }
                        Text(word(p)).font(.system(size: 11, weight: .medium)).monospacedDigit()
                    }
                    .frame(width: 68, height: 56)
                    .foregroundStyle(p == page ? Color.accentColor : Color.secondary)
                    .background(RoundedRectangle(cornerRadius: 10).fill(p == page ? Color.accentColor.opacity(0.14) : .clear))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help(p == .settings && !maps.old.isEmpty ? maps.oldText + ": see Maps in Settings" : p.title + " (⌘\(p.key.character))")
                .accessibilityLabel(p.title)
                .accessibilityAddTraits(p == page ? .isSelected : [])
            }
            Spacer()
        }
        .padding(.top, 12)
        .frame(width: 84)
        .background(Color(nsColor: .controlBackgroundColor).opacity(0.5))
    }

    private func word(_ p: Page) -> String {
        guard p == .sync, runner.isRunning else { return p.title }
        return runner.progress.map { "\(Int($0 * 100))%" } ?? "Syncing"
    }
}
