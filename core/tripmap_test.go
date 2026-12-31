package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// No test may ask the real map service for anything.
func init() { mapSource, mapWait = "http://127.0.0.1:9/nothing-here", time.Millisecond }

func pbBytes(num int, b []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(num<<3|2))
	return append(binary.AppendUvarint(out, uint64(len(b))), b...)
}

func pbPacked(num int, vs ...uint32) []byte {
	var b []byte
	for _, v := range vs {
		b = binary.AppendUvarint(b, uint64(v))
	}
	return pbBytes(num, b)
}

func zig(v int) uint32 { return uint32(int32(v)<<1 ^ int32(v)>>31) }

// pretendTile has a street called Example Road across its middle, and a pond.
func pretendTile() []byte {
	layer := func(name string, kind int, geom []uint32, props ...string) []byte {
		b := pbBytes(1, []byte(name))
		var tags []uint32
		for i := 0; i < len(props); i += 2 {
			b = append(b, pbBytes(3, []byte(props[i]))...)
			b = append(b, pbBytes(4, pbBytes(1, []byte(props[i+1])))...)
			tags = append(tags, uint32(i/2), uint32(i/2))
		}
		f := pbPacked(2, tags...)
		f = binary.AppendUvarint(append(f, 3<<3), uint64(kind))
		f = append(f, pbPacked(4, geom...)...)
		return pbBytes(3, append(b, pbBytes(2, f)...))
	}
	line := []uint32{1<<3 | 1, zig(0), zig(2048), 1<<3 | 2, zig(4096), zig(0)}
	pond := []uint32{1<<3 | 1, zig(100), zig(100), 3<<3 | 2, zig(500), zig(0), zig(0), zig(500), zig(-500), zig(0), 1<<3 | 7}
	return bytes.Join([][]byte{
		layer("transportation", 2, line, "class", "primary"),
		layer("transportation_name", 2, line, "class", "primary", "name", "Example Road (B)"),
		layer("water", 3, pond, "class", "lake"),
		layer("place", 1, []uint32{1<<3 | 1, zig(3000), zig(1000)}, "class", "town", "name", "Żabno"),
	}, nil)
}

// drawing is what is on a map's page, uncompressed.
func drawing(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, s, _ := bytes.Cut(b, []byte("FlateDecode>>stream\n"))
	z, err := zlib.NewReader(bytes.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func pretendTrip(t *testing.T) (dir, stamp string) {
	t.Helper()
	stamp = "2026-12-01_10-00-00"
	dir = filepath.Join(t.TempDir(), stamp)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var pts []gpsPoint
	for i := 0; i < 60; i++ {
		pts = append(pts, gpsPoint{lat: 37 + float64(i)*0.0002, lon: -122 + float64(i)*0.0004, t: 1_766_000_000_000 + int64(i)*2000})
	}
	if err := writeGPX(tripPath(dir, stamp), stamp, pts); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROOT", filepath.Dir(dir))
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	noOfflineMaps(t)
	t.Setenv("MAP_STREETS", "")
	t.Setenv("MAP_STYLE", "")
	streetsDown.why = nil
	t.Cleanup(func() { streetsDown.why = nil })
	return dir, stamp
}

func mapServer(t *testing.T, tile []byte) *atomic.Int32 {
	t.Helper()
	var asked atomic.Int32
	mapServerSaying(t, func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if !strings.HasPrefix(r.UserAgent(), "CommaSync/") {
			t.Errorf("the map service has to be told who is asking, not %q", r.UserAgent())
		}
		w.Write(tile)
	})
	return &asked
}

// mapServerSaying is a map service that answers a request for a tile with say.
func mapServerSaying(t *testing.T, say http.HandlerFunc) {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	mux.HandleFunc("/planet", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"tiles":["`+srv.URL+`/tiles/{z}/{x}/{y}.pbf"]}`)
	})
	mux.HandleFunc("/tiles/", say)
	old := mapSource
	mapSource = srv.URL + "/planet"
	t.Cleanup(func() { mapSource = old; srv.Close() })
}

func TestTripMapWithStreets(t *testing.T) {
	dir, stamp := pretendTrip(t)
	asked := mapServer(t, pretendTile())
	if err := makeTripMap(dir, stamp); err != nil {
		t.Fatal(err)
	}
	d := drawing(t, mapPath(dir, stamp, false))
	for _, want := range []string{`(Example Road \(B\)) Tj`, "OpenStreetMap", "(Start) Tj", "2025"} {
		if !strings.Contains(d, want) {
			t.Errorf("the map doesn't have %q on it", want)
		}
	}
	n := asked.Load()
	if n == 0 || n > 16 {
		t.Errorf("asked for %d tiles", n)
	}
	// It's there now: nothing to do, and drawing it again needs no more tiles.
	before, _ := os.Stat(mapPath(dir, stamp, false))
	if err := makeTripMap(dir, stamp); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(mapPath(dir, stamp, false)); !after.ModTime().Equal(before.ModTime()) {
		t.Error("a good map was drawn again")
	}
	os.Remove(mapPath(dir, stamp, false))
	if err := makeTripMap(dir, stamp); err != nil || asked.Load() != n {
		t.Errorf("the tiles weren't kept: %v, %d more", err, asked.Load()-n)
	}
}

func TestTripMapWithoutStreets(t *testing.T) {
	dir, stamp := pretendTrip(t)
	if err := makeTripMap(dir, stamp); err != nil { // the map service can't be reached
		t.Fatal(err)
	}
	if noteOf(mapPath(dir, stamp, false)) != mapNote || strings.Contains(drawing(t, mapPath(dir, stamp, false)), "OpenStreetMap") {
		t.Error("this map should have no streets on it")
	}
	// Once it can be, the streets are added.
	streetsDown.why = nil
	mapServer(t, pretendTile())
	if err := makeTripMap(dir, stamp); err != nil || noteOf(mapPath(dir, stamp, false)) != mapNoteStreets {
		t.Errorf("the streets weren't added: %v", err)
	}
}

// A connection that drops, or an answer cut short, is no reason for a map without streets.
func TestTripMapOverABadConnection(t *testing.T) {
	dir, stamp := pretendTrip(t)
	tile := pretendTile()
	var asked atomic.Int32
	mapServerSaying(t, func(w http.ResponseWriter, _ *http.Request) {
		switch asked.Add(1) {
		case 1:
			panic(http.ErrAbortHandler)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 3:
			w.Write(tile[:len(tile)-3])
		default:
			w.Write(tile)
		}
	})
	if err := makeTripMap(dir, stamp); err != nil || noteOf(mapPath(dir, stamp, false)) != mapNoteStreets {
		t.Errorf("the map has no streets: %v, %v", err, streetsDown.why)
	}
	es, _ := os.ReadDir(mapCacheDir())
	for _, e := range es {
		if b, _ := os.ReadFile(filepath.Join(mapCacheDir(), e.Name())); strings.HasSuffix(e.Name(), ".pbf") && !bytes.Equal(b, tile) {
			t.Errorf("%s was kept damaged", e.Name())
		}
	}
}

func TestTripMapWithoutAUsableCache(t *testing.T) {
	dir, stamp := pretendTrip(t)
	mapServer(t, pretendTile())
	file := filepath.Join(t.TempDir(), "a file, not a folder")
	os.WriteFile(file, nil, 0o600)
	t.Setenv("COMMA_SYNC_CACHE_DIR", file)
	if err := makeTripMap(dir, stamp); err != nil || noteOf(mapPath(dir, stamp, false)) != mapNoteStreets {
		t.Errorf("the map has no streets: %v, %v", err, streetsDown.why)
	}
}

// Where a drive was must not end up in a log that someone attaches to a bug report.
func TestMapErrorsDontSayWhere(t *testing.T) {
	dir, stamp := pretendTrip(t)
	mapServerSaying(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	makeTripMap(dir, stamp)
	if err := streetsDown.why; err == nil || strings.Contains(err.Error(), "tiles/") {
		t.Errorf("got %v", err)
	}
}

// The next run puts the streets on every map an earlier one, of any version, made without.
func TestMapsAreMendedLater(t *testing.T) {
	dir, stamp := pretendTrip(t)
	second := filepath.Join(filepath.Dir(dir), "2026-12-02_10-00-00")
	os.MkdirAll(second, 0o755)
	track, _ := os.ReadFile(tripPath(dir, stamp))
	os.WriteFile(tripPath(second, filepath.Base(second)), track, 0o644)
	notes := func() [2]string {
		return [2]string{noteOf(mapPath(dir, stamp, false)), noteOf(mapPath(second, filepath.Base(second), false))}
	}
	makeTripMap(dir, stamp)
	makeTripMap(second, filepath.Base(second))
	t.Setenv("WITH_TRIPS", "1")
	mendMaps()            // still down
	streetsDown.why = nil // another run
	if notes() != [2]string{mapNote, mapNote} {
		t.Fatalf("got %q", notes())
	}
	mapServer(t, pretendTile())
	t.Setenv("MAP_STREETS", "0")
	mendMaps()
	if notes() != [2]string{mapNote, mapNote} {
		t.Error("streets were added with streets switched off")
	}
	t.Setenv("MAP_STREETS", "1")
	mendMaps()
	if notes() != [2]string{mapNoteStreets, mapNoteStreets} {
		t.Errorf("got %q", notes())
	}
}

func TestTripMapStyles(t *testing.T) {
	dir, stamp := pretendTrip(t)
	asked := mapServer(t, pretendTile())
	light, dark := mapPath(dir, stamp, false), mapPath(dir, stamp, true)
	page := func(path string) string { return strings.SplitN(drawing(t, path), " rg", 2)[0] }

	t.Setenv("MAP_STYLE", "dark")
	if err := makeTripMap(dir, stamp); err != nil || !fileExists(dark) || fileExists(light) {
		t.Fatalf("only the dark map was asked for: %v", err)
	}
	if noteOf(dark) != mapNoteStreets || strings.Contains(page(dark), "1.000 1.000 1.000") {
		t.Error("the dark map isn't dark, or has no streets")
	}
	before, _ := os.Stat(dark)
	n := asked.Load()

	// The light one is added, from the same tiles, and the dark one is left alone.
	t.Setenv("MAP_STYLE", "both")
	if err := makeTripMap(dir, stamp); err != nil || !fileExists(light) || asked.Load() != n {
		t.Fatalf("the light map wasn't added: %v, %d more tiles", err, asked.Load()-n)
	}
	if after, _ := os.Stat(dark); !after.ModTime().Equal(before.ModTime()) {
		t.Error("a good map was drawn again")
	}
	if !strings.Contains(page(light), "1.000 1.000 1.000") {
		t.Error("the light map isn't light")
	}
}

func TestTripMapStreetsOff(t *testing.T) {
	dir, stamp := pretendTrip(t)
	asked := mapServer(t, pretendTile())
	t.Setenv("MAP_STREETS", "0")
	if err := makeTripMap(dir, stamp); err != nil || asked.Load() != 0 {
		t.Errorf("%v, and %d tiles were asked for", err, asked.Load())
	}
}

func TestTripMapOnlyForDrives(t *testing.T) {
	_, stamp := pretendTrip(t)
	for _, bad := range []string{"../" + stamp, ".", "..", "", "2026-12-02_10-00-00"} {
		if err := cmdTripMap(bad); err == nil {
			t.Errorf("%q made a map", bad)
		}
	}
}

// Whatever comes back, reading it must not go wrong.
func TestDamagedTiles(t *testing.T) {
	good := pretendTile()
	if tl, err := readTile(good); err != nil || len(tl.layers["water"]) != 1 || len(tl.layers["water"][0].parts[0]) != 4 {
		t.Fatalf("a good tile can't be read: %v", err)
	}
	dir, stamp := pretendTrip(t)
	pts := readTrack(tripPath(dir, stamp))
	for i := range good {
		for _, b := range [][]byte{good[:i], append(append(bytes.Clone(good[:i]), good[i]^0xff), good[i+1:]...)} {
			if tl, err := readTile(b); err == nil {
				v := newMapView(pts, false)
				v.draw(pts, map[tileID]*mapTile{v.tiles()[0]: tl})
			}
		}
	}
}

func TestMapViews(t *testing.T) {
	at := func(lat, lon float64) gpsPoint { return gpsPoint{lat: lat, lon: lon} }
	for name, pts := range map[string][]gpsPoint{
		"parked":     {at(37, -122), at(37, -122)},
		"long":       {at(37, -122), at(48, 2)},
		"north":      {at(84.9, 179.9), at(85, 180)},
		"south west": {at(-85, -180), at(-84, -179)},
	} {
		v := newMapView(pts, false)
		if n := len(v.tiles()); n == 0 || n > 20 {
			t.Errorf("%s: %d tiles", name, n)
		}
		for _, p := range pts {
			if q := v.at(toWorld(p)); math.IsNaN(q[0]) || q[0] < v.x || q[0] > v.x+v.w || q[1] < v.y || q[1] > v.y+v.h {
				t.Errorf("%s: a point is off the map: %v", name, q)
			}
		}
		v.draw(pts, nil)
	}
}

func TestPDFText(t *testing.T) {
	for in, want := range map[string]string{"Żabno": "Zabno", "Café": "Caf\xe9", "a – b": "a \x96 b", "東京": ""} {
		if got := string(pdfText(in)); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
	if w := textWidth("Example", fontPlain, 10); w < 30 || w > 45 {
		t.Errorf("a width of %.1f can't be right", w)
	}
}

func TestMapCacheIsTrimmed(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "1-1-1.pbf")
	os.WriteFile(old, []byte("x"), 0o600)
	os.WriteFile(filepath.Join(dir, "1-1-2.pbf"), []byte("x"), 0o600)
	long := time.Now().AddDate(0, 0, -mapTileDays-1)
	os.Chtimes(old, long, long)
	trimMapCache(dir)
	if es, _ := os.ReadDir(dir); len(es) != 1 || es[0].Name() != "1-1-2.pbf" {
		t.Errorf("left: %v", es)
	}
}

// A drive whose chunks are gone, with the comma nowhere near, still gets its maps from the
// track in its folder when it is made again, whether or not an extra video is wanted.
func TestTripMapsWithoutChunks(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir, stamp := pretendTrip(t)
	clearLive(t)
	t.Setenv("CHUNKS_DIR", t.TempDir())
	t.Setenv("MAP_STREETS", "0")
	t.Setenv("MAP_STYLE", "both")
	makeAV(t, filepath.Join(dir, stamp+"__road.mp4"), 20, "1")
	track, _ := os.ReadFile(tripPath(dir, stamp))
	light, dark := mapPath(dir, stamp, false), mapPath(dir, stamp, true)

	t.Setenv("WITH_TRIPS", "0")
	if err := stitchRoute(stamp); err != nil || fileExists(light) || fileExists(dark) {
		t.Fatalf("trip maps are off: %v", err)
	}
	t.Setenv("WITH_TRIPS", "1")
	for _, vertical := range []string{"0", "1"} {
		t.Setenv("WITH_VERTICAL", vertical)
		if err := stitchRoute(stamp); err != nil {
			t.Fatal(err)
		}
		if !fileExists(light) || !fileExists(dark) {
			t.Errorf("vertical %s: the maps weren't made", vertical)
		}
		os.Remove(light)
		os.Remove(dark)
	}
	if now, _ := os.ReadFile(tripPath(dir, stamp)); !bytes.Equal(now, track) {
		t.Error("the track was changed")
	}
}

// A drive whose track and maps are there isn't taken through the maps step again.
func TestCurrentTripsAreLeftAlone(t *testing.T) {
	dir, stamp := pretendTrip(t)
	clearLive(t)
	t.Setenv("WITH_TRIPS", "1")
	t.Setenv("MAP_STREETS", "0")
	t.Setenv("CHUNKS_DIR", t.TempDir())
	if tripIsCurrent(nil, dir, stamp) {
		t.Error("it has a track and no map")
	}
	makeTrip(nil, dir, stamp)
	if !fileExists(mapPath(dir, stamp, false)) || !tripIsCurrent(nil, dir, stamp) {
		t.Fatal("the map was made, and that is all there is to do")
	}
	var buf bytes.Buffer
	listen := func(w io.Writer, json bool) {
		time.Sleep(50 * time.Millisecond) // what is on its way still goes to the one before
		writeMu.Lock()
		eventOverride, jsonProgress = w, json
		writeMu.Unlock()
	}
	said := func() string {
		time.Sleep(50 * time.Millisecond)
		writeMu.Lock()
		defer writeMu.Unlock()
		return buf.String()
	}
	listen(&buf, true)
	t.Cleanup(func() { listen(nil, false) })
	makeTrip(nil, dir, stamp)
	if s := said(); s != "" {
		t.Errorf("it said %s", s)
	}
	t.Setenv("MAP_STYLE", "both")
	if tripIsCurrent(nil, dir, stamp) {
		t.Error("a dark one is wanted now")
	}
	makeTrip(nil, dir, stamp)
	if s := said(); !strings.Contains(s, `"percent":100`) || !tripIsCurrent(nil, dir, stamp) {
		t.Errorf("the bar doesn't get to its end: %s", s)
	}
	must(t, os.MkdirAll(filepath.Join(chunksDir(), "r--0"), 0o755))
	must(t, os.WriteFile(filepath.Join(chunksDir(), "r--0", "qlog"), []byte("x"), 0o644))
	if tripIsCurrent([]string{"r--0"}, dir, stamp) {
		t.Error("there are logs newer than the track")
	}
	if !tripIsCurrent([]string{}, t.TempDir(), "2026-12-05_10-00-00") {
		t.Error("without a track or logs there is nothing to make")
	}
}
