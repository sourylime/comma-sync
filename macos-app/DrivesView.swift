import SwiftUI
import AppKit

// The index: every drive on this Mac and on the comma, in its own resizable window.
struct DrivesView: View {
    @EnvironmentObject var model: AppModel
    @EnvironmentObject var index: DriveIndex
    @EnvironmentObject var runner: SyncRunner
    @EnvironmentObject var folders: FolderWatch
    @EnvironmentObject var thumbs: ThumbnailStore
    @Environment(\.dismissWindow) private var dismissWindow
    @AppStorage("syncOrder") private var syncOrder = SyncOrder.oldest.rawValue
    @AppStorage("outputDir") private var outputDir = ""
    @State private var selection = Set<String>()
    // Where a Shift-click range starts: the last drive clicked without Shift.
    @State private var anchor: String? = nil

    private var drives: [Drive] { index.drives }
    private var allSelected: Bool { !drives.isEmpty && selection.count == drives.count }
    private var totalSizeText: String {
        let kb = drives.reduce(0) { $0 + $1.sizeKB }
        let gb = Double(kb) / 1024 / 1024
        return gb >= 1 ? String(format: "%.1f GB", gb) : String(format: "%.0f MB", Double(kb) / 1024)
    }
    private var atRisk: [Drive] { drives.filter { $0.atRisk } }
    private var downloadable: [Drive] { drives.filter { $0.onDevice && !$0.alreadySynced } }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            header
            if index.skippedNewNetwork && !index.loading {
                HStack(spacing: 8) {
                    Label("Your comma hasn't been found on this network before, so it wasn't searched.", systemImage: "wifi.exclamationmark")
                        .font(.callout)
                    Button("Search This Network") { model.refreshDrives(searchNew: true) }
                        .help("Look for the comma on every device on this network. Best on a network you know.")
                    Spacer()
                }
            }
            if index.otherComma && !index.loading {
                HStack(spacing: 8) {
                    Label("This isn't the comma you used before, so nothing was copied from it.", systemImage: "exclamationmark.triangle.fill")
                        .font(.callout)
                    Button("Use This Comma") { model.refreshDrives(acceptComma: true) }
                        .help("Only if this is yours, for example a new or second comma. It is remembered, along with the ones used before.")
                    Spacer()
                }
            }
            if let c = index.comma { storageLine(c) }
            if !atRisk.isEmpty && !runner.isRunning {
                Label("\(atRisk.count) drive\(atRisk.count == 1 ? "" : "s") not synced yet will be deleted by the comma soon to make room — it's nearly full.\(atRiskHint)",
                      systemImage: "exclamationmark.triangle.fill")
                    .font(.callout).foregroundStyle(.orange)
            }

            if index.loading && drives.isEmpty {
                VStack(spacing: 10) {
                    if let p = index.progress, p.total > 0 {
                        ProgressView(value: Double(p.done), total: Double(p.total)).frame(maxWidth: 320)
                    } else {
                        ProgressView()
                    }
                    Text(index.progress?.text ?? "Opening your footage folder…").monospacedDigit()
                    if index.progress?.stage == "videos" {
                        Text("The first scan of a folder takes the longest. After that, only new videos are read.")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if drives.isEmpty {
                VStack(spacing: 6) {
                    Image(systemName: index.diag.isEmpty ? "tray" : "exclamationmark.triangle")
                        .font(.system(size: 28)).foregroundStyle(.secondary)
                    Text(index.diag.isEmpty ? "No drives found" : "The scan didn't finish").foregroundStyle(.secondary)
                    Text(emptyText)
                        .font(.caption).foregroundStyle(.secondary).multilineTextAlignment(.center)
                        .frame(maxWidth: 460).help(index.commaWhy)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                if !runner.isRunning {
                    HStack {
                        Button(action: toggleAll) {
                            Image(systemName: allSelected ? "checkmark.circle.fill"
                                  : (selection.isEmpty ? "circle" : "minus.circle.fill"))
                            Text("Select all")
                        }
                        .buttonStyle(.plain)
                        .keyboardShortcut("a", modifiers: .command)
                        Text("Click a drive to select it · Shift-click to select a range · ⌘-click to add or remove one")
                            .font(.caption2).foregroundStyle(.tertiary)
                        Spacer()
                        Text("\(selection.count) selected" + downloadEstimate).font(.caption).foregroundStyle(.secondary)
                    }
                }
                ScrollView {
                    LazyVStack(spacing: 8) { ForEach(drives) { row($0) } }.padding(.vertical, 2)
                }
                footer
            }
        }
        .padding(20)
        .frame(minWidth: 720, idealWidth: 800, maxWidth: .infinity, minHeight: 420, idealHeight: 640, maxHeight: .infinity)
        .onAppear { model.drivesOpened() }
        .onChange(of: index.drives) { _, ds in
            // A drive that vanished in a refresh can't stay selected.
            selection.formIntersection(Set(ds.map { $0.route }))
        }
        .sheet(isPresented: Binding(get: { model.orderCandidates != nil },
                                    set: { if !$0 { model.orderCandidates = nil } })) {
            OrderSheet(drives: model.orderCandidates ?? [])
                .environmentObject(model)
        }
    }

    private var atRiskHint: String {
        let first = (UserDefaults.standard.object(forKey: "atRiskFirst") as? Bool) ?? true
        return first ? " Sync New downloads them first." : ""
    }

    // MARK: header

    private var header: some View {
        HStack {
            VStack(alignment: .leading, spacing: 2) {
                Text("Indexing Results").font(.title2).bold()
                Text(headerSubtitle).font(.caption).foregroundStyle(.secondary).monospacedDigit()
                    .lineLimit(3).fixedSize(horizontal: false, vertical: true)
                    .help(index.commaWhy)
                if searchingAfterFolder {
                    // The list is already complete for this Mac; only the comma's own drives can still be added.
                    HStack(spacing: 5) {
                        ProgressView().controlSize(.mini)
                        Text("Searching your network for your comma. You can use the list now.")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
            Spacer()
            if index.loading && !searchingAfterFolder {
                if let p = index.progress, p.total > 0, !drives.isEmpty {
                    ProgressView(value: Double(p.done), total: Double(p.total)).frame(width: 90)
                } else {
                    ProgressView().controlSize(.small)
                }
            }
            Button { model.refreshDrives() } label: { Image(systemName: "arrow.clockwise") }
                .help(index.loading ? "Start the scan again" : "Re-scan for the comma and refresh the list")
            Button("Close Window") { dismissWindow(id: "drives") }.keyboardShortcut(.cancelAction)
                .help("Closes this window only. Anything downloading, stitching or scanning carries on.")
        }
    }

    private func storageLine(_ c: CommaStorage) -> some View {
        let used = Double(c.totalKB - c.freeKB), total = Double(max(c.totalKB, 1))
        return HStack(spacing: 8) {
            Text("Comma storage").font(.caption).foregroundStyle(.secondary)
            ProgressView(value: used, total: total)
                .tint(c.freeKB - c.reserveKB < c.hourKB ? .orange : .accentColor)
                .frame(width: 160)
            Text("\(byteText(c.freeKB * 1024)) free of \(byteText(c.totalKB * 1024))")
                .font(.caption).foregroundStyle(.secondary).monospacedDigit()
                .help("The comma deletes its oldest drives to keep \(byteText(c.reserveKB * 1024)) free. An hour of driving records about \(byteText(c.hourKB * 1024)).")
            Spacer()
        }
    }

    private var searchingAfterFolder: Bool { index.loading && index.checkingComma && !drives.isEmpty }

    private var emptyText: String {
        if !index.diag.isEmpty { return index.diag }
        return index.offline ? "There are no drives in \(outputDir), and \(commaShort)."
                             : "There are no drives in \(outputDir) or on your comma yet."
    }

    private var headerSubtitle: String {
        if searchingAfterFolder { return "\(drives.count) drives · \(totalSizeText) total\(checkedText)" }
        if index.loading {
            if index.checkingComma { return index.progress?.text ?? "Searching your network for your comma…" }
            if drives.isEmpty { return "Scanning your footage folder and looking for your comma" }
            return (index.progress?.text ?? "Scanning again…") + " · showing the previous list until it finishes"
        }
        if drives.isEmpty { return "" }  // the middle of the window says why
        if !index.diag.isEmpty { return index.diag }
        if index.offline {
            return "\(drives.count) drives · \(totalSizeText) total · \(commaShort)" + indexedSuffix
        }
        return "\(drives.count) drives · \(totalSizeText) total — on this Mac and still on the comma" + indexedSuffix
    }

    // Why the comma's own drives aren't here, in a few words. The full reason is in the tooltip.
    private var commaShort: String {
        let why = index.commaWhy
        if let rest = why.range(of: ". Searching for the comma") { return String(why[..<rest.lowerBound]) }  // the address in Settings is wrong
        if why.isEmpty || index.skippedNewNetwork { return "your comma is offline" }
        if index.otherComma { return "a different comma wasn't used" }
        if why.hasPrefix("no comma found") { return "your comma wasn't found on this network" }
        return why
    }

    private var indexedSuffix: String {
        guard let d = index.lastIndexed else { return "" }
        let f = DateFormatter(); f.dateFormat = Calendar.current.isDateInToday(d) ? "HH:mm:ss" : "HH:mm 'on' d MMM"
        return "\(checkedText) at \(f.string(from: d))"
    }

    private var checkedText: String {
        " · footage folder checked" + (index.folderDuration.map { String(format: " in %.1fs", $0) } ?? "")
    }

    // MARK: footer

    @ViewBuilder private var footer: some View {
        if runner.isRunning {
            HStack(spacing: 8) {
                ProgressView().controlSize(.small)
                Text(runner.driveCounter.isEmpty
                     ? "\(runner.tallyText) — you can close this and come back."
                     : "\(runner.driveCounter) · \(runner.tallyText) — you can close this and come back.")
                    .font(.caption).foregroundStyle(.secondary)
                Spacer()
                Button(role: .destructive) { runner.cancel() } label: { Text("Stop") }
            }
        } else {
            if let why = folders.blockReason {
                Label(why, systemImage: "exclamationmark.triangle.fill").font(.callout).foregroundStyle(.red)
            }
            HStack(spacing: 10) {
                Button { model.syncNew() } label: {
                    Label(SyncOrder(rawValue: syncOrder) == .choose ? "Sync New…" : "Sync New", systemImage: "arrow.down.circle.fill")
                }
                .fixedSize()
                .disabled(folders.blockReason != nil)
                .help(syncNewHelp)
                Picker("", selection: $syncOrder) {
                    ForEach(SyncOrder.allCases) { Text($0.title).tag($0.rawValue) }
                }
                .labelsHidden().frame(minWidth: 110, maxWidth: 230)
                .help("The order Sync New downloads and renders drives in (also in Settings)")
                Spacer()
                if !mapsToRedo.isEmpty {
                    Button("Redo Maps (\(mapsToRedo.count))") { model.redoMaps(mapsToRedo.map(\.route)) }
                        .fixedSize().disabled(folders.blockReason != nil)
                        .help("Makes the trip maps of the selected drives again, from the GPS track saved with each. Only a drive without a good one asks the comma for its small GPS logs. Their videos stay as they are.")
                }
                Button(selectionTitle) { model.process(drives.filter { selection.contains($0.route) }, skipSynced: false) }
                    .fixedSize()
                    .disabled(selection.isEmpty || folders.blockReason != nil)
                    .help(selectionHelp)
                Button("Download All (\(downloadable.count))") { model.process(downloadable, skipSynced: true) }
                    .buttonStyle(.borderedProminent).fixedSize()
                    .disabled(downloadable.isEmpty || folders.blockReason != nil)
                    .help("Downloads and stitches every drive still on the comma that isn't synced yet, in the sync order. Drives already synced are left alone.")
            }
        }
    }

    private var syncNewHelp: String {
        switch SyncOrder(rawValue: syncOrder) ?? .oldest {
        case .oldest: return "Download and stitch every new drive, oldest first"
        case .newest: return "Download and stitch every new drive, newest first"
        case .choose: return "Pick and order the drives to sync, then download and stitch them in that order"
        }
    }

    // Selected drives that are finished and have a GPS track here, or logs for one on the comma.
    private var mapsToRedo: [Drive] {
        drives.filter { selection.contains($0.route) && ($0.trip != nil || $0.alreadySynced && $0.onDevice) }
    }

    private var selectionTitle: String {
        let sel = drives.filter { selection.contains($0.route) }
        if sel.isEmpty { return "Download Selected" }
        let toDownload = sel.filter { $0.onDevice && !$0.alreadySynced }.count
        if toDownload == sel.count { return "Download Selected (\(sel.count))" }
        if toDownload == 0 { return "Re-stitch Selected (\(sel.count))" }
        return "Sync Selected (\(sel.count))"  // some of each: the tooltip says how many
    }

    private var selectionHelp: String {
        let sel = drives.filter { selection.contains($0.route) }
        let toDownload = sel.filter { $0.onDevice && !$0.alreadySynced }.count
        if toDownload > 0 && toDownload < sel.count {
            return "Downloads \(toDownload) of the selected drives from the comma and re-stitches the other \(sel.count - toDownload), which are already here, in the sync order."
        }
        return "Downloads the selected drives that are still on the comma and re-stitches the ones already here, in the sync order."
    }

    private var downloadEstimate: String {
        let cams = selectedCameras()
        let audio = (UserDefaults.standard.object(forKey: "syncAudio") as? Bool) ?? true
        var want = 0, all = 0
        for d in drives where selection.contains(d.route) && d.onDevice && !d.alreadySynced {
            guard let kb = d.downloadKB(cameras: cams, audio: audio) else { continue }
            want += kb; all += d.sizeKB
        }
        guard all > 0 else { return "" }
        let gb = { (kb: Int) in String(format: "%.1f", Double(kb) / 1024 / 1024) }
        return want < all ? " · will download \(gb(want)) of \(gb(all)) GB" : " · will download \(gb(all)) GB"
    }

    // MARK: rows

    @ViewBuilder
    private func row(_ d: Drive) -> some View {
        HStack(spacing: 12) {
            if !runner.isRunning {
                // The circle adds or removes just this drive (Shift still selects a range).
                Button { click(d.route, circle: true) } label: {
                    Image(systemName: selection.contains(d.route) ? "checkmark.circle.fill" : "circle")
                        .foregroundStyle(selection.contains(d.route) ? Color.accentColor : .secondary)
                }
                .buttonStyle(.plain)
            }
            thumbnail(d)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Image(systemName: icon(d))
                        .foregroundStyle(d.hasAudio == true ? Color.accentColor : .secondary)
                        .help(iconHelp(d))
                    Text(d.stamp).font(.callout).bold()
                }
                Text(d.subtitle).font(.caption).foregroundStyle(.secondary)
            }
            Spacer()
            statusAccessory(d)
        }
        .padding(8)
        .background(RoundedRectangle(cornerRadius: 8).fill(
            !runner.isRunning && selection.contains(d.route)
                ? Color.accentColor.opacity(0.18) : Color(nsColor: .controlBackgroundColor)))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(d.atRisk ? Color.orange.opacity(0.6) : .clear))
        // Clicking anywhere on the row selects it, like a Finder list. The row's own
        // buttons (Download, Show in Finder, Maps) still do their own thing.
        .contentShape(Rectangle())
        .onTapGesture { if !runner.isRunning { click(d.route, circle: false) } }
        .contextMenu {
            Button("Show in Finder") { model.revealDrive(d) }
            if d.trip != nil {
                Button("Open Trip Map") { model.openTripMap(d) }
                Button("Show Start and End in Maps") { model.openTripInMaps(d) }
            }
        }
    }

    @ViewBuilder
    private func thumbnail(_ d: Drive) -> some View {
        Group {
            if let img = thumbs.image(for: d, outputDir: outputDir) {
                Image(nsImage: img).resizable().aspectRatio(contentMode: .fill)
            } else {
                Image(systemName: d.onDevice && !d.alreadySynced ? "arrow.down.circle" : "film")
                    .foregroundStyle(.tertiary)
            }
        }
        .frame(width: 64, height: 40)
        .background(RoundedRectangle(cornerRadius: 4).fill(Color.secondary.opacity(0.1)))
        .clipShape(RoundedRectangle(cornerRadius: 4))
    }

    @ViewBuilder
    private func statusAccessory(_ d: Drive) -> some View {
        if runner.currentRoute == d.route {
            if let p = runner.progress {
                HStack(spacing: 8) {
                    ProgressView(value: p).frame(width: 90)
                    Text("\(Int(p * 100))%" + (runner.rateMBps.map { String(format: " · %.1f MB/s", $0) } ?? ""))
                        .font(.caption).foregroundStyle(.secondary).monospacedDigit()
                }
            } else {
                HStack(spacing: 6) {
                    ProgressView().controlSize(.small)
                    Text(runner.statusLine.isEmpty ? "Starting…" : runner.statusLine)
                        .font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
            }
        } else if runner.isRunning {
            if runner.doneRoutes.contains(d.route) {
                Label("Synced", systemImage: "checkmark.circle.fill")
                    .font(.caption).foregroundStyle(.green).labelStyle(.titleAndIcon)
            } else if runner.failedRoutes.contains(d.route) {
                Label("Failed", systemImage: "exclamationmark.triangle.fill").font(.caption).foregroundStyle(.orange)
            } else if runner.readyRoutes.contains(d.route) {
                HStack(spacing: 8) {
                    Label("Ready to watch", systemImage: "play.circle.fill").font(.caption).foregroundStyle(.green)
                        .help("The individual videos are done. The extra ones come after the other drives.")
                    Button { model.revealDrive(d) } label: { Image(systemName: "folder") }
                        .buttonStyle(.borderless).help("Show this drive's videos in Finder")
                }
            } else if runner.transferredRoutes.contains(d.route) {
                Label("Transferred", systemImage: "internaldrive").font(.caption).foregroundStyle(.secondary)
            } else if runner.batchRoutes.contains(d.route) {
                Text("Queued").font(.caption).foregroundStyle(.secondary)
            }
        } else {
            HStack(spacing: 8) {
                if runner.doneRoutes.contains(d.route) {
                    Image(systemName: "checkmark.circle.fill").foregroundStyle(.green).help("Synced this session")
                } else if runner.failedRoutes.contains(d.route) {
                    Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange).help("Last attempt failed")
                } else {
                    HStack(spacing: 5) {
                        if d.atRisk { badge("at risk", tint: .orange).help("The comma will delete this drive soon to make room, and it isn't synced yet") }
                        badge(d.stitchedOnly ? "videos only" : (d.onDevice ? "on comma" : "on Mac"))
                            .help(d.stitchedOnly ? "Raw chunks are gone — rebuild new outputs (combined, 360/180, vertical, trip map) from what is in its folder" : "")
                        if d.alreadySynced && !d.stitchedOnly {
                            badge("synced", tint: .green).help("Already stitched — the videos are in your output folder")
                        }
                    }
                }
                if d.trip != nil {
                    Button { model.openTripMap(d) } label: { Image(systemName: "map") }
                        .buttonStyle(.borderless).help("Open the map of this drive (the .pdf next to its videos)")
                }
                if d.alreadySynced || d.stitchedOnly {
                    Button { model.revealDrive(d) } label: { Image(systemName: "folder") }
                        .buttonStyle(.borderless).help("Show this drive's videos in Finder")
                }
                Button(buttonTitle(d)) { model.startBatch([d.route]) }
            }
        }
    }

    private func icon(_ d: Drive) -> String {
        if let a = d.hasAudio { return a ? "speaker.wave.2.fill" : "speaker.slash" }
        if d.stitchedOnly { return "wand.and.stars" }
        return d.onDevice ? "arrow.down.circle" : "film"
    }
    @ViewBuilder
    private func badge(_ text: String, tint: Color? = nil) -> some View {
        Text(text)
            .font(.caption2)
            .foregroundStyle(tint ?? .primary)
            .padding(.horizontal, 7).padding(.vertical, 3)
            .background(Capsule().fill(tint?.opacity(0.15) ?? Color(nsColor: .quaternaryLabelColor)))
    }
    private func iconHelp(_ d: Drive) -> String {
        guard let a = d.hasAudio else { return "Audio not known — the drive hasn't been read yet" }
        return a ? "Recorded with audio" : "No audio in this drive"
    }
    private func buttonTitle(_ d: Drive) -> String {
        if d.stitchedOnly { return "Rebuild" }
        return (runner.doneRoutes.contains(d.route) || !d.onDevice || d.alreadySynced) ? "Re-stitch" : "Download"
    }
    // Finder-style selection. Click: just this drive. ⌘-click (or its circle): add or
    // remove it. Shift-click: every drive from the last one clicked to this one, added to
    // the selection.
    private func click(_ route: String, circle: Bool) {
        let mods = NSEvent.modifierFlags
        if mods.contains(.shift), let a = anchor,
           let i = drives.firstIndex(where: { $0.route == a }),
           let j = drives.firstIndex(where: { $0.route == route }) {
            selection.formUnion(drives[min(i, j)...max(i, j)].map { $0.route })
            return
        }
        if circle || mods.contains(.command) {
            if selection.contains(route) { selection.remove(route) } else { selection.insert(route) }
        } else {
            selection = [route]
        }
        anchor = route
    }
    private func toggleAll() {
        if allSelected { selection.removeAll() } else { selection = Set(drives.map { $0.route }) }
        anchor = nil
    }
}

// "Let me choose the order": the drives Sync New would take, dragged into the order they
// should download — and then render — in. Unticked drives are left for another time.
struct OrderSheet: View {
    @EnvironmentObject var model: AppModel
    @State private var items: [Drive]
    @State private var skip: Set<String> = []
    @Environment(\.dismiss) private var dismiss

    init(drives: [Drive]) { _items = State(initialValue: drives) }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Order this sync").font(.title2).bold()
            Text("Drag the drives into the order you want. They download in this order, and with “Download all drives first” on they're rendered in the same order afterwards. Untick a drive to leave it for later.")
                .font(.caption).foregroundStyle(.secondary)
            HStack(spacing: 8) {
                Button("Newest First") { items.sort { $0.stamp > $1.stamp } }
                Button("Oldest First") { items.sort { $0.stamp < $1.stamp } }
                Button("At-Risk First") { items.sort { ($0.atRisk ? 0 : 1, $0.stamp) < ($1.atRisk ? 0 : 1, $1.stamp) } }
                Spacer()
            }
            .controlSize(.small)
            List {
                ForEach(Array(items.enumerated()), id: \.element.id) { i, d in
                    HStack(spacing: 10) {
                        Image(systemName: "line.3.horizontal").foregroundStyle(.tertiary)
                        Toggle("", isOn: Binding(get: { !skip.contains(d.route) },
                                                 set: { if $0 { skip.remove(d.route) } else { skip.insert(d.route) } }))
                            .toggleStyle(.checkbox).labelsHidden()
                        Text("\(i + 1).").monospacedDigit().foregroundStyle(.secondary).frame(width: 26, alignment: .trailing)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(d.stamp).bold()
                            Text(d.subtitle).font(.caption).foregroundStyle(.secondary)
                        }
                        Spacer()
                        if d.atRisk {
                            Text("at risk").font(.caption2).foregroundStyle(.orange)
                                .padding(.horizontal, 6).padding(.vertical, 2)
                                .background(Capsule().fill(Color.orange.opacity(0.15)))
                        }
                        Text(d.onDevice ? "on comma" : "on Mac").font(.caption2).foregroundStyle(.secondary)
                    }
                    .opacity(skip.contains(d.route) ? 0.45 : 1)
                }
                .onMove { items.move(fromOffsets: $0, toOffset: $1) }
            }
            .frame(minHeight: 260)
            HStack {
                Text("\(items.count - skip.count) of \(items.count) drives").font(.caption).foregroundStyle(.secondary)
                Spacer()
                Button("Cancel") { model.orderCandidates = nil; dismiss() }.keyboardShortcut(.cancelAction)
                Button("Start Sync") {
                    let routes = items.map { $0.route }.filter { !skip.contains($0) }
                    dismiss()
                    model.startOrdered(routes)
                }
                .buttonStyle(.borderedProminent).keyboardShortcut(.defaultAction)
                .disabled(items.count == skip.count)
            }
        }
        .padding(20)
        .frame(width: 560, height: 520)
    }
}
