package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// noOfflineMaps gives a test an empty folder for maps, not the one of whoever runs it.
func noOfflineMaps(t *testing.T) {
	t.Helper()
	t.Setenv("COMMA_SYNC_MAPS_DIR", t.TempDir())
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir()) // the newest edition is noted there
	lookAgain()
	t.Cleanup(lookAgain)
}

func lookAgain() { offlinePacks = sync.OnceValue(openPacks) }

// brotliStored packs data the way Brotli packs what it can't make smaller.
func brotliStored(b []byte) []byte {
	var out []byte
	var acc, n uint
	put := func(v, bits uint) {
		acc |= v << n
		for n += bits; n >= 8; n -= 8 {
			out = append(out, byte(acc))
			acc >>= 8
		}
	}
	flush := func() {
		if n > 0 {
			out = append(out, byte(acc))
			acc, n = 0, 0
		}
	}
	put(0, 1)
	for len(b) > 0 {
		m := min(len(b), 1<<16)
		put(0, 1)
		put(0, 2)
		put(uint(m-1), 16)
		put(1, 1)
		flush()
		out = append(out, b[:m]...)
		b = b[m:]
	}
	put(3, 2)
	flush()
	return out
}

func shortbreadTile() []byte {
	str := func(s string) []byte { return pbBytes(1, []byte(s)) }
	zig := func(v int) uint64 { return uint64(uint32(v<<1) ^ uint32(v>>31)) }
	layer := func(name string, kind uint64, geom []uint64, keys []string, vals [][]byte) []byte {
		var tags, shape, f, l []byte
		for i := range keys {
			tags = binary.AppendUvarint(binary.AppendUvarint(tags, uint64(i)), uint64(i))
		}
		for _, g := range geom {
			shape = binary.AppendUvarint(shape, g)
		}
		f = append(f, pbBytes(2, tags)...)
		f = append(f, 3<<3)
		f = binary.AppendUvarint(f, kind)
		f = append(f, pbBytes(4, shape)...)
		l = append(l, pbBytes(1, []byte(name))...)
		l = append(l, pbBytes(2, f)...)
		for i := range keys {
			l = append(l, pbBytes(3, []byte(keys[i]))...)
			l = append(l, pbBytes(4, vals[i])...)
		}
		return pbBytes(3, l)
	}
	across := []uint64{1<<3 | 1, zig(0), zig(2048), 1<<3 | 2, zig(4096), zig(0)}
	square := []uint64{1<<3 | 1, zig(0), zig(0), 3<<3 | 2, zig(4096), zig(0), zig(0), zig(1000), zig(-4096), zig(0), 1<<3 | 7}
	var b []byte
	b = append(b, layer("buildings", 3, square, nil, nil)...)
	b = append(b, layer("land", 3, square, []string{"kind"}, [][]byte{str("forest")})...)
	b = append(b, layer("streets", 2, across, []string{"kind", "link"}, [][]byte{str("residential"), {7 << 3, 0}})...)
	b = append(b, layer("street_labels", 2, across, []string{"kind", "name"}, [][]byte{str("residential"), str("Invented Lane")})...)
	return b
}

// fakeWorld is a map file of the world with the same tile everywhere at zoom 11 to 14 around
// one spot, and at every zoom above.
type fakeWorld struct {
	file    []byte
	edition string
	asked   atomic.Int64 // bytes
	cut     atomic.Int32 // this many answers from now on break off
	dead    atomic.Bool
}

func newFakeWorld(t *testing.T, near [2]float64) *fakeWorld {
	t.Helper()
	w := &fakeWorld{edition: `"one"`}
	tile := brotliStored(shortbreadTile())
	file := make([]byte, 66)
	var blocks []byte
	for z := 0; z <= mapMaxZoom; z++ {
		n := 1 << z
		cx, cy := int(near[0]*float64(n)), int(near[1]*float64(n))
		bx, by := cx>>8, cy>>8
		side := min(n, 256)
		at := len(file)
		var index []byte
		for y := range side {
			for x := range side {
				off, size := 0, 0
				// Each has its own copy, so that there is something to fetch.
				if far := max(math.Abs(float64(bx<<8+x-cx)), math.Abs(float64(by<<8+y-cy))); far < 20 {
					off, size = len(file)-at, len(tile)
					file = append(file, tile...)
				}
				index = binary.BigEndian.AppendUint64(index, uint64(off))
				index = binary.BigEndian.AppendUint32(index, uint32(size))
			}
		}
		size := len(file) - at
		packed := brotliStored(index)
		file = append(file, packed...)
		blocks = append(blocks, byte(z))
		blocks = binary.BigEndian.AppendUint32(blocks, uint32(bx))
		blocks = binary.BigEndian.AppendUint32(blocks, uint32(by))
		blocks = append(blocks, 0, 0, byte(side-1), byte(side-1))
		blocks = binary.BigEndian.AppendUint64(blocks, uint64(at))
		blocks = binary.BigEndian.AppendUint64(blocks, uint64(size))
		blocks = binary.BigEndian.AppendUint32(blocks, uint32(len(packed)))
	}
	packed := brotliStored(blocks)
	copy(file, "versatiles_v02")
	file[14], file[15] = 0x20, 2
	binary.BigEndian.PutUint64(file[50:], uint64(len(file)))
	binary.BigEndian.PutUint64(file[58:], uint64(len(packed)))
	w.file = append(file, packed...)

	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if w.dead.Load() || !strings.HasPrefix(r.UserAgent(), "CommaSync/") {
			rw.WriteHeader(http.StatusForbidden)
			return
		}
		var a, b int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b); err != nil || b >= len(w.file) {
			t.Errorf("odd request: %q", r.Header.Get("Range"))
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		rw.Header().Set("ETag", w.edition)
		rw.Header().Set("Content-Length", fmt.Sprint(b-a+1))
		rw.WriteHeader(http.StatusPartialContent)
		if b-a > 100 && w.cut.Add(-1) >= 0 {
			rw.Write(w.file[a : a+(b-a)/2])
			rw.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		w.asked.Add(int64(b - a + 1))
		rw.Write(w.file[a : b+1])
	}))
	was, wait := mapsFrom, mapWait
	mapsFrom, mapWait = srv.URL, time.Millisecond
	t.Cleanup(func() { mapsFrom, mapWait = was, wait; srv.Close() })
	return w
}

// around is a region of squares around a spot.
func around(near [2]float64, squares int) string {
	n := float64(int(1) << regionZoom)
	x, y := int(near[0]*n), int(near[1]*n)
	var b []byte
	at := 0
	for r := y - squares; r <= y+squares; r++ {
		b = binary.AppendUvarint(b, uint64(r-at))
		b = binary.AppendUvarint(b, 1)
		b = binary.AppendUvarint(b, uint64(x-squares))
		b = binary.AppendUvarint(b, uint64(2*squares+1))
		at = r
	}
	return base64.StdEncoding.EncodeToString(b)
}

func fetchRegion(t *testing.T, r mapRegion) error {
	t.Helper()
	must(t, os.MkdirAll(mapsDir(), 0o755))
	src, err := openMapSource(t.Context())
	if err != nil {
		return err
	}
	err = getMap(t.Context(), src, r, &mapsProgress{})
	lookAgain()
	return err
}

// With the map of its region here, a drive gets its streets with no internet at all.
func TestTripMapFromADownloadedMap(t *testing.T) {
	dir, stamp := pretendTrip(t) // with no map service to be reached
	near := toWorld(readTrack(tripPath(dir, stamp))[0])
	newFakeWorld(t, near)
	must(t, makeTripMap(dir, stamp))
	if noteOf(mapPath(dir, stamp, false)) != mapNote {
		t.Fatal("there should be no streets yet")
	}
	must(t, fetchRegion(t, mapRegion{ID: "test", Name: "Test", Get: 1, Cells: around(near, 1)}))
	if fileExists(mapFile("test")+".part") || !fileExists(mapFile("test")) {
		t.Fatal("the map isn't there")
	}
	must(t, makeTripMap(dir, stamp)) // as the end of the next sync does
	if noteOf(mapPath(dir, stamp, false)) != mapNoteStreets {
		t.Fatal("the streets weren't added")
	}
	d := drawing(t, mapPath(dir, stamp, false))
	for _, want := range []string{"(Invented Lane) Tj", "OpenStreetMap contributors"} {
		if !strings.Contains(d, want) {
			t.Errorf("the map doesn't have %q on it", want)
		}
	}
	// Made again with streets off the table, the good map stays.
	must(t, os.Remove(mapFile("test")))
	lookAgain()
	must(t, drawTripMaps(dir, stamp, true))
	if noteOf(mapPath(dir, stamp, false)) != mapNoteStreets {
		t.Error("a map with streets was replaced by one without")
	}
	t.Setenv("MAP_STREETS", "0") // unless that is what was asked for
	must(t, drawTripMaps(dir, stamp, true))
	if noteOf(mapPath(dir, stamp, false)) != mapNote {
		t.Error("streets that were switched off are still there")
	}
}

// A drive that leaves the downloaded region has streets where there are some, and gets the rest
// from the internet once that is there.
func TestTripMapPartlyDownloaded(t *testing.T) {
	dir, stamp := pretendTrip(t)
	const edge = 330.0/(1<<regionZoom)*360 - 180 // from one square of the regions into the next
	var pts []gpsPoint
	for i := range 60 {
		pts = append(pts, gpsPoint{lat: 37, lon: edge + float64(i-30)*0.0005, t: 1_766_000_000_000 + int64(i)*2000})
	}
	must(t, writeGPX(tripPath(dir, stamp), stamp, pts))
	near := toWorld(pts[0])
	newFakeWorld(t, near)
	must(t, fetchRegion(t, mapRegion{ID: "test", Name: "Test", Get: 1, Cells: around(near, 0)}))
	ids := newMapView(readTrack(tripPath(dir, stamp)), false).tiles()
	here, all := offlineTiles(ids)
	if all || len(here) == 0 {
		t.Fatalf("the drive isn't on the edge: %d of %d", len(here), len(ids))
	}
	must(t, makeTripMap(dir, stamp))
	if noteOf(mapPath(dir, stamp, false)) != mapNotePart {
		t.Errorf("got %q", noteOf(mapPath(dir, stamp, false)))
	}
	streetsDown.why = nil
	mapServer(t, pretendTile())
	must(t, makeTripMap(dir, stamp))
	if noteOf(mapPath(dir, stamp, false)) != mapNoteStreets {
		t.Errorf("got %q", noteOf(mapPath(dir, stamp, false)))
	}
}

// Dropped connections are got over, and a download that was given up goes on where it was.
func TestMapDownloadGoesOn(t *testing.T) {
	noOfflineMaps(t)
	near := [2]float64{0.3, 0.4}
	w := newFakeWorld(t, near)
	r := mapRegion{ID: "test", Name: "Test", Get: 1, Cells: around(near, 2)}
	w.cut.Store(3)
	must(t, fetchRegion(t, r))
	whole, err := os.ReadFile(mapFile("test"))
	must(t, err)
	p, err := openPack(mapFile("test"))
	must(t, err)
	tiles := p.info.Tiles
	// 25 squares of 1+4+16+64 tiles, and those above them.
	if tiles < 1800 || tiles > 25*85+60 { // at zoom 14 the made-up world ends within the region
		t.Errorf("%d tiles", tiles)
	}

	// Half of it is here, the last tile broken off in the middle.
	for _, edition := range []string{`"one"`, `"two"`} {
		w.edition = edition
		must(t, os.Remove(mapFile("test")))
		must(t, os.WriteFile(mapFile("test")+".part", whole[:p.info.Index/2+5], 0o644))
		w.asked.Store(0)
		must(t, fetchRegion(t, r))
		q, err := openPack(mapFile("test"))
		must(t, err)
		if q.info.Tiles != tiles {
			t.Errorf("%d tiles, not %d", q.info.Tiles, tiles)
		}
		for z := range mapMaxZoom + 1 {
			n := float64(int(1) << z)
			id := tileID{z, int(near[0] * n), int(near[1] * n)}
			if got, err := q.tile(id); err != nil || got == nil || len(got.layers["transportation"]) != 1 || !q.covers(id) {
				t.Errorf("tile %v: %v, %v", id, got, err)
			}
		}
		if q.covers(tileID{14, 5, 5}) {
			t.Error("it says it covers the other side of the world")
		}
		t.Logf("edition %s: %d bytes asked for", edition, w.asked.Load())
	}

	// With the service gone, what came stays, and the map that was there works.
	w.dead.Store(true)
	if err := fetchRegion(t, r); err == nil {
		t.Error("no error")
	}
	if !fileExists(mapFile("test")) {
		t.Error("the good map is gone")
	}
}

func TestDamagedMapsAreLeftAlone(t *testing.T) {
	dir, stamp := pretendTrip(t)
	near := toWorld(readTrack(tripPath(dir, stamp))[0])
	newFakeWorld(t, near)
	must(t, fetchRegion(t, mapRegion{ID: "test", Name: "Test", Get: 1, Cells: around(near, 1)}))
	whole, _ := os.ReadFile(mapFile("test"))
	for _, b := range [][]byte{nil, whole[:100], whole[:len(whole)-9], bytes.Repeat([]byte{255}, 5000), append(bytes.Clone(whole[:len(whole)/2]), bytes.Repeat([]byte{7}, len(whole)/2)...)} {
		must(t, os.WriteFile(mapFile("test"), b, 0o644))
		lookAgain()
		os.Remove(mapPath(dir, stamp, false))
		if err := makeTripMap(dir, stamp); err != nil || !fileExists(mapPath(dir, stamp, false)) {
			t.Errorf("%d bytes: %v", len(b), err)
		}
	}
}

func TestMapRegions(t *testing.T) {
	list := mapRegions()
	at := map[string]mapRegion{}
	for _, r := range list.Regions {
		at[r.ID] = r
	}
	for _, r := range list.Regions {
		if _, ok := at[r.In]; r.In != "" && !ok {
			t.Errorf("%s is in %s, which isn't there", r.ID, r.In)
		}
		if strings.ContainsAny(r.ID, `/\.: `) || r.Name == "" {
			t.Errorf("%q can't be a file name, or has no name", r.ID)
		}
		cells, err := readCells(r.Cells)
		if err != nil {
			t.Errorf("%s: %v", r.ID, err)
		}
		for i, c := range cells {
			if c.end <= c.x || c.end > 1<<regionZoom || c.y >= 1<<regionZoom || i > 0 && (cells[i-1].y > c.y || cells[i-1].y == c.y && cells[i-1].end > c.x) {
				t.Fatalf("%s: %v after %v", r.ID, c, cells[max(0, i-1)])
			}
		}
	}
	// Some places and the regions they're in.
	for id, spot := range map[string]gpsPoint{
		"usa-colorado": {lat: 39.74, lon: -104.99}, "usa-hawaii": {lat: 21.31, lon: -157.86}, "usa-alaska": {lat: 61.22, lon: -149.9},
		"can-ontario": {lat: 43.65, lon: -79.38}, "deu": {lat: 52.52, lon: 13.4}, "kor": {lat: 37.57, lon: 126.98}, "nzl": {lat: -36.85, lon: 174.76},
	} {
		cells, _ := readCells(at[id].Cells)
		p := mapPack{cells: cells}
		q := toWorld(spot)
		for z := range mapMaxZoom + 1 {
			n := float64(int(1) << z)
			if !p.covers(tileID{z, int(q[0] * n), int(q[1] * n)}) {
				t.Errorf("%s doesn't have its own city at zoom %d", id, z)
			}
		}
		if p.covers(tileID{11, 1030, 1030}) {
			t.Errorf("%s has some of the Gulf of Guinea", id)
		}
	}
	usa, err := regionMaps([]string{"usa", "usa-ohio", "usa-west"})
	if err != nil || len(usa) != 51 {
		t.Errorf("%d states and a district, %v", len(usa), err)
	}
	if all, err := regionMaps([]string{"world"}); err != nil || len(all) < 350 {
		t.Errorf("%d regions in the world, %v", len(all), err)
	}
	if _, err := regionMaps([]string{""}); err == nil {
		t.Error("nothing was found")
	}
	if _, err := regionMaps([]string{"../x"}); err == nil {
		t.Error("a made-up region was found")
	}
}

func TestGetAndDropMaps(t *testing.T) {
	noOfflineMaps(t)
	newFakeWorld(t, toWorld(gpsPoint{lat: 43.94, lon: 12.45}))
	must(t, cmdGetMaps([]string{"smr"}))
	if !fileExists(mapFile("smr")) {
		t.Fatal("no map of San Marino")
	}
	if err := cmdGetMaps([]string{"nowhere"}); err == nil {
		t.Error("nowhere was found")
	}
	must(t, os.WriteFile(filepath.Join(mapsDir(), "mco.map.part"), []byte("x"), 0o644))
	must(t, cmdDropMaps([]string{"smr", "mco", "and"}))
	if es, _ := filepath.Glob(filepath.Join(mapsDir(), "*.map*")); len(es) > 0 {
		t.Errorf("left: %v", es)
	}
}

// The maps that a newer edition came out of are known, and "updates" fetches those and no others,
// also while a sync is drawing from them.
func TestMapUpdates(t *testing.T) {
	noOfflineMaps(t)
	near := toWorld(gpsPoint{lat: 43.94, lon: 12.45})
	w := newFakeWorld(t, near)
	newest := func() string {
		var n mapNews
		readCacheJSON(mapNewsName, &n)
		return n.Edition
	}
	must(t, cmdMapUpdates())
	if newest() != "" || w.asked.Load() > 0 {
		t.Error("the service was asked although there are no maps here")
	}
	must(t, cmdGetMaps([]string{"smr", "vat"}))
	must(t, cmdMapUpdates())
	if newest() != "one" || oldMap("smr", newest()) || oldMap("vat", newest()) || oldMap("mco", newest()) {
		t.Errorf("edition %q: something is out of date", newest())
	}

	must(t, os.WriteFile(mapFile("mco"), []byte("not a map"), 0o644))
	w.edition = `W/"two"`
	must(t, cmdGetMaps([]string{"vat"}))
	if newest() != "two" || !oldMap("smr", newest()) || oldMap("vat", newest()) || !oldMap("mco", newest()) {
		t.Errorf("edition %q: smr %v, vat %v, mco %v", newest(), oldMap("smr", newest()), oldMap("vat", newest()), oldMap("mco", newest()))
	}
	vat, err := os.Stat(mapFile("vat"))
	must(t, err)

	lookAgain()
	if len(offlinePacks()) != 2 { // open from here on, as in a sync
		t.Fatalf("%d maps can be used", len(offlinePacks()))
	}
	must(t, cmdGetMaps([]string{"updates"}))
	for _, id := range []string{"smr", "vat", "mco"} {
		if oldMap(id, "two") {
			t.Errorf("%s wasn't updated", id)
		}
	}
	if now, err := os.Stat(mapFile("vat")); err != nil || !os.SameFile(vat, now) {
		t.Error("a map that was up to date was fetched again")
	}
	n := float64(int(1) << 11)
	for _, p := range offlinePacks() {
		if p.info.ID == "smr" {
			if _, err := p.tile(tileID{11, int(near[0] * n), int(near[1] * n)}); err != nil || p.info.Source != "one" {
				t.Errorf("the map that was open can't be read any more: %v", err)
			}
		}
	}

	was := newest()
	w.dead.Store(true)
	if cmdMapUpdates() == nil {
		t.Error("no error although the service is gone")
	}
	if newest() != was {
		t.Error("what was known is gone")
	}
}
