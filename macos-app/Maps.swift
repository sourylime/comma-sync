import SwiftUI
import AppKit

// The maps of states and countries kept on this Mac, for trip maps without the internet. The
// core has the list, downloads them and draws from them; this shows it and passes on the clicks.
struct MapPlace: Decodable, Identifiable {
    let id: String
    let name: String
    let `in`: String?
    let get: Int64?     // bytes to download, roughly
    let disk: Int64?    // what it takes once it's here, roughly
    let have: Int64?    // what it takes now
    let made: Double?   // when it was downloaded
    let part: Bool?     // a download of it was broken off
    let old: Bool?      // there is a newer one
    let drives: Int?    // drives of yours that begin or end there
}

// "228 MB", "6.7 GB": a guess needs no more than that.
private func roughSize(_ b: Int64) -> String {
    b < 1_000_000_000 ? "\(max(1, b / 1_000_000)) MB" : String(format: "%.1f GB", Double(b) / 1e9)
}

final class MapStore: ObservableObject {
    @Published private(set) var places: [MapPlace] = []
    @Published private(set) var kids: [String: [MapPlace]] = [:]  // "" for the continents
    @Published private(set) var free: Int64 = 0
    @Published private(set) var now: String? = nil    // the region that is downloading
    @Published private(set) var share: Double? = nil
    @Published private(set) var detail = ""
    @Published private(set) var waiting: [String] = []  // chosen while another downloads
    @Published var problem: String? = nil
    @Published private(set) var asked = false   // which edition is the newest is known
    @Published private(set) var asking = false
    @Published private(set) var noAnswer = false
    private(set) var folder = ""
    private var askedAt = Date.distantPast
    private var hold: Pipe?
    private var stopped = false
    private var byID: [String: MapPlace] = [:]

    private struct Answer: Decodable { let folder: String; let free: Int64; let asked: Int64; let places: [MapPlace] }

    func load() {
        AppModel.shared.runCore(["map-regions"], env: [:]) { [weak self] ok, out, why in
            guard let self else { return }
            guard ok, let a = try? JSONDecoder().decode(Answer.self, from: Data(out.utf8)) else { self.problem = "The list of maps couldn't be read: \(why)"; return }
            self.folder = a.folder
            self.free = a.free
            self.asked = a.asked > 0
            self.byID = Dictionary(uniqueKeysWithValues: a.places.map { ($0.id, $0) })
            self.kids = Dictionary(grouping: a.places) { $0.in ?? "" }
            self.places = a.places
        }
    }

    // Asks whether there are newer maps than the ones here. The list says which.
    func check(failed: (() -> Void)? = nil) {
        guard !asking, Date().timeIntervalSince(askedAt) > 600 else { return }
        asking = true
        AppModel.shared.runCore(["map-updates"], env: [:]) { [weak self] ok, _, _ in
            guard let self else { return }
            self.asking = false
            self.noAnswer = !ok  // offline, mostly: what was known before still holds
            if ok { self.askedAt = Date() } else { failed?() }
            self.load()
        }
    }
    var old: [MapPlace] { places.filter { $0.old == true } }
    var oldText: String { old.count == 1 ? "1 map has a newer version" : "\(old.count) maps have a newer version" }

    func name(_ id: String) -> String { id == "world" ? "the whole world" : id == "updates" ? "the newer maps" : byID[id]?.name ?? id }

    // The maps a place stands for: itself, or everything in it.
    func leaves(_ id: String) -> [MapPlace] {
        if id == "world" { return places.filter { $0.get != nil } }
        if let p = byID[id], p.get != nil { return [p] }
        return (kids[id] ?? []).flatMap { leaves($0.id) }
    }
    func size(_ id: String) -> Int64 { id == "updates" ? old.reduce(0) { $0 + ($1.get ?? 0) } : leaves(id).filter { $0.have == nil }.reduce(0) { $0 + ($1.get ?? 0) } }
    func isHere(_ id: String) -> Bool { let l = leaves(id); return !l.isEmpty && l.allSatisfy { $0.have != nil } }
    var here: [MapPlace] { places.filter { $0.have != nil } }
    func here(in id: String) -> [MapPlace] { leaves(id).filter { $0.have != nil } }

    // Where a place is: "Ohio" gives "Midwest, United States".
    func within(_ p: MapPlace) -> String {
        var out: [String] = [], at = p.in
        while let id = at, let q = byID[id] { out.append(q.name); at = q.in }
        return out.dropLast().joined(separator: ", ")  // the continent goes without saying
    }

    func get(_ id: String) {
        let bytes = size(id)
        guard bytes > 2_000_000_000 else { queue(id); return }
        AppModel.shared.alert = AppAlert(title: id == "updates" ? "Download the newer maps?" : "Download the maps of \(name(id))?",
            message: "They are about \(roughSize(bytes)), and \(free.formatted(.byteCount(style: .file))) is free on this Mac. You can stop at any time and go on later.",
            confirmTitle: "Download", onConfirm: { [weak self] in self?.queue(id) })
    }

    private func queue(_ id: String) {
        problem = nil
        if now != nil { if !waiting.contains(id) { waiting.append(id) }; return }
        start(id)
    }

    private func start(_ id: String) {
        now = id
        share = nil
        detail = ""
        stopped = false
        AppModel.shared.runCore(["get-maps", id, "--json"], env: [:], started: { [weak self] _, pipe in self?.hold = pipe }, onEvent: { [weak self] ev in
            guard let self, self.now == id else { return }
            if ev.type == "routedone" { self.load() }
            guard ev.type == "progress" else { return }
            self.share = (ev.percent ?? 0) / 100
            var parts = [ev.message.map { $0 == self.name(id) ? "" : $0 } ?? ""]
            if let d = ev.doneBytes, let t = ev.totalBytes, t > 0 { parts.append("\(byteText(d)) of \(byteText(t))") }
            if let r = ev.rateMBps, r > 0 {
                parts.append(String(format: "%.1f MB/s", r))
                if let d = ev.doneBytes, let t = ev.totalBytes { parts.append(etaText(Double(t - d) / (r * 1e6))) }
            }
            self.detail = parts.filter { !$0.isEmpty }.joined(separator: " · ")
        }) { [weak self] ok, _, why in
            guard let self else { return }
            self.now = nil
            self.hold = nil
            self.load()
            if !ok && !self.stopped { self.problem = why.prefix(1).uppercased() + why.dropFirst() + "." }
            if self.stopped || !ok { self.waiting = [] } else if !self.waiting.isEmpty { self.start(self.waiting.removeFirst()) }
        }
    }

    // What has come is kept: choosing it again goes on from there.
    func stop() {
        stopped = true
        waiting = []
        try? hold?.fileHandleForWriting.close()
    }
    func forget(_ id: String) { waiting.removeAll { $0 == id } }

    func remove(_ id: String) {
        AppModel.shared.runCore(["drop-maps", id], env: [:]) { [weak self] ok, _, why in
            if !ok { self?.problem = why.prefix(1).uppercased() + why.dropFirst() + "." }
            self?.load()
        }
    }
}

struct MapSettings: View {
    @EnvironmentObject var maps: MapStore
    @AppStorage("withTrips") private var withTrips = false
    @AppStorage("mapStreets") private var mapStreets = true
    @AppStorage("mapStyle") private var mapStyle = "light"
    @State private var search = ""

    var body: some View {
        Form {
            Section {
                Toggle("Make a trip map for each drive", isOn: $withTrips)
                Text("Saves a map of the drive that opens in Preview (.pdf) next to its videos, and the exact GPS track for mapping apps (.gpx). For drives you already have, use Redo Maps on the Drives page.")
                    .font(.caption).foregroundStyle(.secondary)
                Picker("Map style", selection: $mapStyle) {
                    Text("Light").tag("light")
                    Text("Dark").tag("dark")
                    Text("Both").tag("both")
                }
                .pickerStyle(.segmented).disabled(!withTrips)
                Toggle("Show streets on the map", isOn: $mapStreets).disabled(!withTrips)
                Text("From the maps you download below. Drives outside them get their streets from OpenFreeMap, a free online map, which sees the area it's asked for but not your track.")
                    .font(.caption).foregroundStyle(.secondary)
            } header: { Text("Trip maps") }

            Section {
                if let id = maps.now { downloading(id) }
                if let p = maps.problem {
                    Label(p, systemImage: "exclamationmark.triangle.fill").font(.caption).foregroundStyle(.red)
                }
                if !maps.here.isEmpty { news }
                ForEach((maps.kids[""] ?? []).filter(isKept)) { MapBranch(p: $0, wanted: isKept) { kept($0) } }
                if maps.here.isEmpty && maps.now == nil {
                    Text("None yet. Download the places you drive in, and trip maps get their streets without the internet.")
                        .font(.caption).foregroundStyle(.secondary)
                } else if maps.here.count > 1 {
                    Text("\(maps.here.count) maps, \(maps.here.reduce(0) { $0 + ($1.have ?? 0) }.formatted(.byteCount(style: .file))). \(maps.free.formatted(.byteCount(style: .file))) is free on this Mac.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            } header: { Text("Offline maps on this Mac") }

            Section {
                TextField("Find a state or country", text: $search, prompt: Text("Find a state or country")).labelsHidden().textFieldStyle(.roundedBorder)
                if !search.trimmingCharacters(in: .whitespaces).isEmpty {
                    let found = matches
                    if found.isEmpty { Text("Nothing by that name").foregroundStyle(.secondary) }
                    ForEach(found.prefix(40)) { place($0, path: true) }
                } else {
                    if !yours.isEmpty {
                        Text("Where you drive").font(.caption).foregroundStyle(.secondary)
                        ForEach(yours) { place($0, path: true) }
                        Text("Everywhere").font(.caption).foregroundStyle(.secondary)
                    }
                    ForEach(maps.kids[""] ?? []) { MapBranch(p: $0, wanted: { _ in true }) { place($0, path: false) } }
                    row("The whole world", "", size: maps.size("world"), about: true) { getButton("world") }
                }
            } header: { Text("Download maps") } footer: {
                Text("Made from OpenStreetMap by VersaTiles, both free. A map stays until you remove it.").font(.caption).foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
        .onAppear { maps.load(); maps.check() }
    }

    // Whether the maps here are the newest.
    @ViewBuilder private var news: some View {
        if !maps.old.isEmpty {
            HStack(spacing: 8) {
                Label(maps.oldText, systemImage: "arrow.down.circle.fill").foregroundStyle(.tint)
                Spacer(minLength: 8)
                Text("about " + roughSize(maps.size("updates"))).font(.caption).foregroundStyle(.secondary).monospacedDigit().fixedSize()
                Button("Update All") { maps.get("updates") }.buttonStyle(.borderedProminent).controlSize(.small).disabled(maps.now != nil)
            }
        } else if maps.noAnswer {
            Text("Couldn't check for newer maps").foregroundStyle(.secondary)
        } else if maps.asked {
            Label("All maps are up to date", systemImage: "checkmark.circle.fill").foregroundStyle(.green)
        } else if maps.asking {
            Text("Checking for newer maps…").foregroundStyle(.secondary)
        }
    }

    // A row of the maps that are here: one of them, or what is here of a country or continent.
    private func isKept(_ p: MapPlace) -> Bool { !maps.here(in: p.id).isEmpty }
    @ViewBuilder private func kept(_ p: MapPlace) -> some View {
        let here = maps.here(in: p.id), old = here.filter { $0.old == true }.count
        if p.get == nil {
            row(p.name, "\(here.count) map\(here.count == 1 ? "" : "s")", size: here.reduce(0) { $0 + ($1.have ?? 0) }) {
                if old > 0 { Text("\(old) update\(old == 1 ? "" : "s")").font(.caption.weight(.semibold)).foregroundStyle(.tint) }
            }
        } else {
            let made = p.made.map { Date(timeIntervalSince1970: $0).formatted(date: .abbreviated, time: .omitted) } ?? ""
            row(p.name, "", size: p.have) {
                if old > 0 {
                    Button("Update") { maps.get(p.id) }.disabled(maps.now != nil).help("There is a newer map than this one, from \(made)")
                        .accessibilityLabel("Update the map of \(p.name)")
                }
                Button("Remove") { maps.remove(p.id) }.disabled(maps.now != nil).help("Downloaded on \(made)")
                    .accessibilityLabel("Remove the map of \(p.name)")
            }
        }
    }

    private var yours: [MapPlace] {
        maps.places.filter { ($0.drives ?? 0) > 0 && $0.have == nil }.sorted { ($0.drives ?? 0) > ($1.drives ?? 0) }
    }
    private var matches: [MapPlace] {
        let q = search.trimmingCharacters(in: .whitespaces)
        let hits = maps.places.filter { $0.name.range(of: q, options: [.caseInsensitive, .diacriticInsensitive]) != nil }
        return hits.filter { $0.name.lowercased().hasPrefix(q.lowercased()) } + hits.filter { !$0.name.lowercased().hasPrefix(q.lowercased()) }
    }

    private func downloading(_ id: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("Downloading \(maps.name(id))").fontWeight(.medium)
                Spacer()
                if let s = maps.share { Text("\(Int(s * 100))%").fontWeight(.semibold).monospacedDigit() }
                Button("Stop") { maps.stop() }.controlSize(.small).help("What has come is kept. Download it again to go on from there.")
            }
            if let s = maps.share { ProgressView(value: s) } else { ProgressView().progressViewStyle(.linear) }
            Text(maps.detail.isEmpty ? "Looking up what it needs…" : maps.detail).font(.caption).foregroundStyle(.secondary).monospacedDigit()
            if !maps.waiting.isEmpty {
                Text("Then: " + maps.waiting.map(maps.name).joined(separator: ", ")).font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    private func place(_ p: MapPlace, path: Bool) -> some View {
        row(p.name, path ? maps.within(p) : "", size: maps.isHere(p.id) ? nil : maps.size(p.id), about: true) { getButton(p.id, part: p.part == true) }
    }

    @ViewBuilder private func getButton(_ id: String, part: Bool = false) -> some View {
        if maps.isHere(id) {
            Label("Here", systemImage: "checkmark.circle.fill").font(.caption).foregroundStyle(.green)
        } else if maps.now == id {
            ProgressView().controlSize(.small)
        } else if maps.waiting.contains(id) {
            Button("Waiting") { maps.forget(id) }.help("Click to take it off the list")
        } else {
            Button(part ? "Go On" : "Download") { maps.get(id) }.accessibilityLabel("Download the map of \(maps.name(id))")
        }
    }

    private func row<V: View>(_ name: String, _ sub: String, size: Int64?, about: Bool = false, @ViewBuilder _ buttons: () -> V) -> some View {
        HStack(spacing: 8) {
            Text(name)
            if !sub.isEmpty { Text(sub).font(.caption).foregroundStyle(.secondary).lineLimit(1) }
            Spacer(minLength: 8)
            if let size, size > 0 {
                Text((about ? "about " : "") + roughSize(size)).font(.caption).foregroundStyle(.secondary).monospacedDigit().fixedSize()
            }
            HStack(spacing: 6) { buttons() }.controlSize(.small).fixedSize()
        }
    }
}

// A place, and what's in it once it's opened.
private struct MapBranch<Row: View>: View {
    @EnvironmentObject var maps: MapStore
    let p: MapPlace
    let wanted: (MapPlace) -> Bool
    @ViewBuilder let row: (MapPlace) -> Row

    var body: some View {
        if let inside = maps.kids[p.id] {
            DisclosureGroup {
                ForEach(inside.filter(wanted)) { MapBranch(p: $0, wanted: wanted, row: row) }.padding(.leading, 18)
            } label: { row(p) }
        } else {
            row(p)
        }
    }
}
