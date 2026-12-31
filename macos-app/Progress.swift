import SwiftUI

// What a run is doing now, in the words the main window shows.
struct RunStep: Equatable {
    enum Kind: Int, CaseIterable {
        case download, stitch, maps, extras  // in the order they come in
        var title: String { ["Download", "Stitch", "Maps", "Extras"][rawValue] }
        var icon: String { ["arrow.down", "film", "map", "sparkles"][rawValue] }
    }
    var kind = Kind.download
    var title = "Starting"
    var progress: Double? = nil     // nil: under way, no telling how far
    var counter = ""                // "Drive 2 of 7"
    var drive = ""                  // which one
    var figures: [String] = []      // "18.4 MB/s", "4.2 of 9.8 GB", "about 6 min left"
    var note = ""                   // "3 ready to watch"
    var side: [SideWork] = []       // what goes on at the same time
    var plan: [Kind] = [.download, .stitch]  // the steps this run has

    var percent: String? { progress.map { "\(Int($0 * 100))%" } }
    var which: String { [counter, drive].filter { !$0.isEmpty }.joined(separator: "  ·  ") }
}

extension SyncRunner {
    // From what the core last said. drives gives a route its date and time.
    func step(_ drives: [Drive]) -> RunStep {
        var s = RunStep()
        s.kind = kind
        s.title = cancelled ? "Stopping…" : stepTitle.isEmpty ? "Starting" : stepTitle
        s.progress = progress
        if batchTotal > 0, driveIndex > 0 {
            s.counter = "\(countedWord) \(driveIndex) of \(batchTotal)"
        }
        if let r = currentRoute { s.drive = stampText(drives.first { $0.route == r }?.stamp ?? r) }
        if transferring {
            if let r = rateMBps { s.figures.append(String(format: "%.1f MB/s", r)) }
            if let t = transferSummary { s.figures += t.components(separatedBy: " · ") }
        }
        if !stepDetail.isEmpty { s.figures.append(stepDetail) }
        let ready = readyRoutes.union(doneRoutes).count
        if kind == .extras && ready > 0 { s.note = "\(ready) drive\(ready == 1 ? " is" : "s are") ready to watch" }
        s.side = side
        s.plan = plan
        return s
    }

    private var plan: [RunStep.Kind] {
        if runArgs.first == "maps" { return [.maps] }
        var p: [RunStep.Kind] = [.download, .stitch]
        if ["WITH_COMBINED", "WITH_360", "WITH_VERTICAL"].contains(where: { env[$0] == "1" }) || kind == .extras { p.append(.extras) }
        if env["WITH_TRIPS"] == "1" || kind == .maps { p.insert(.maps, at: 2) }
        return p
    }
}

// "2026-03-14_08-05-31" the way people write it.
func stampText(_ s: String) -> String {
    let f = DateFormatter()
    f.locale = Locale(identifier: "en_US_POSIX")
    f.dateFormat = "yyyy-MM-dd_HH-mm-ss"
    guard let d = f.date(from: s) else { return s }
    return d.formatted(.dateTime.month(.abbreviated).day().hour().minute())
}

// The block above the output: every step of the run in a row with the one it's on lit up, then
// that step in words with a percentage to read from across the room. scale grows with the
// window, and everything in it with that. The lines are there even when empty, so that the
// output below stays where it is.
struct ProgressPanel: View {
    let step: RunStep
    let scale: Double

    var body: some View {
        VStack(alignment: .leading, spacing: 11 * scale) {
            ViewThatFits(in: .horizontal) { pills(14, icons: true); pills(13, icons: false); pills(11, icons: false) }
            HStack(spacing: 12 * scale) {
                VStack(alignment: .leading, spacing: 2 * scale) {
                    Text(step.title).font(size(19, .bold)).lineLimit(2).minimumScaleFactor(0.7).fixedSize(horizontal: false, vertical: true)
                    line(step.which, .medium)
                }
                Spacer(minLength: 0)
                if let p = step.percent {
                    Text(p).font(.system(size: 36 * scale, weight: .bold, design: .rounded)).monospacedDigit().foregroundStyle(.tint).fixedSize()
                }
            }
            bar
            line((step.figures + [step.note]).filter { !$0.isEmpty }.joined(separator: "  ·  "), .regular).foregroundStyle(.secondary)
            ForEach(step.side) { w in
                VStack(alignment: .leading, spacing: 5 * scale) {
                    HStack(spacing: 8 * scale) {
                        Text("At the same time: " + w.text.prefix(1).lowercased() + w.text.dropFirst()).font(size(13, .medium)).lineLimit(1).truncationMode(.tail).layoutPriority(1)
                        Spacer(minLength: 0)
                        Text("\(Int(w.share * 100))%" + (w.rate.map { String(format: "  ·  %.1f MB/s", $0) } ?? "")).font(size(13, .semibold)).monospacedDigit().foregroundStyle(.secondary).fixedSize()
                    }
                    GeometryReader { g in
                        ZStack(alignment: .leading) {
                            Capsule().fill(Color.primary.opacity(0.12))
                            Capsule().fill(Color.accentColor.opacity(0.65)).frame(width: max(6 * scale, g.size.width * min(1, w.share)))
                                .animation(.easeOut(duration: 0.3), value: w.share)
                        }
                        .clipShape(Capsule())
                    }
                    .frame(height: 6 * scale)
                }
            }
        }
        .padding(.horizontal, 14 * scale).padding(.vertical, 12 * scale)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 10).fill(Color.accentColor.opacity(0.10)))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Color.accentColor.opacity(0.28)))
        .accessibilityElement(children: .combine)
    }

    // All of them in the same size, whichever is the longest.
    private func pills(_ points: Double, icons: Bool) -> some View {
        HStack(spacing: 6 * scale) {
            ForEach(step.plan, id: \.self) { k in
                let now = k == step.kind
                let done = k.rawValue < step.kind.rawValue
                HStack(spacing: 5 * scale) {
                    if icons { Image(systemName: done ? "checkmark" : k.icon).font(size(points - 2, .bold)) }
                    Text(k.title).font(size(points, now ? .bold : .medium)).fixedSize()
                }
                .foregroundStyle(now ? Color.white : done ? Color.green : Color.secondary)
                .padding(.vertical, 6 * scale).padding(.horizontal, 4 * scale).frame(maxWidth: .infinity)
                .background(Capsule().fill(now ? Color.accentColor : done ? Color.green.opacity(0.16) : Color.primary.opacity(0.07)))
            }
        }
    }

    private func size(_ points: Double, _ weight: Font.Weight) -> Font { .system(size: points * scale, weight: weight) }

    private func line(_ words: String, _ weight: Font.Weight) -> some View {
        Text(words.isEmpty ? " " : words).font(size(14, weight)).monospacedDigit().lineLimit(1).minimumScaleFactor(0.7)
            .fixedSize(horizontal: false, vertical: true)
    }

    private var bar: some View {
        GeometryReader { g in
            ZStack(alignment: .leading) {
                Capsule().fill(Color.primary.opacity(0.12))
                if let p = step.progress {
                    Capsule().fill(Color.accentColor).frame(width: max(10 * scale, g.size.width * min(1, p)))
                        .animation(.easeOut(duration: 0.3), value: p)
                } else {
                    Sliding(width: g.size.width)
                }
            }
            .clipShape(Capsule())
        }
        .frame(height: 10 * scale)
    }
}

// Under way, without a percentage: a piece that runs along the bar.
private struct Sliding: View {
    let width: Double
    @State private var there = false
    var body: some View {
        Capsule().fill(Color.accentColor).frame(width: width * 0.3)
            .offset(x: there ? width : -width * 0.3)
            .onAppear { withAnimation(.linear(duration: 1.4).repeatForever(autoreverses: false)) { there = true } }
    }
}
