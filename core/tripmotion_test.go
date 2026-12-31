package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// poseEvent builds a livePose (see tripmotion.go): an Event whose member has an orientation
// and a velocity behind its first two pointers.
func poseEvent(at, yaw, speed float64) []byte {
	seg := make([]byte, 19*8)
	put := func(w int, v uint64) { binary.LittleEndian.PutUint64(seg[w*8:], v) }
	ptr := func(off, dw, pw int) uint64 {
		return uint64(uint32(int32(off)<<2)) | uint64(dw)<<32 | uint64(pw)<<48
	}
	put(0, ptr(0, 2, 1))
	put(1, uint64(at*1e9))
	put(2, livePoseEvent)
	put(3, ptr(0, 2, 5)) // livePose at word 4: 2 data words, 5 pointers
	put(6, ptr(4, 4, 0)) // orientation at word 11
	put(7, ptr(7, 4, 0)) // velocity at word 15
	f := func(w, i int, v float64) {
		binary.LittleEndian.PutUint32(seg[w*8+4*i:], math.Float32bits(float32(v)))
	}
	f(11, 2, yaw)
	f(15, 0, speed)
	put(14, 1) // both valid
	put(18, 1)
	var msg bytes.Buffer
	binary.Write(&msg, binary.LittleEndian, uint32(0))
	binary.Write(&msg, binary.LittleEndian, uint32(len(seg)/8))
	msg.Write(seg)
	return msg.Bytes()
}

// fixAt is gpsEvent with the log's own clock and the "has a fix" bit.
func fixAt(at, lat, lon float64, fixed bool) []byte {
	b := gpsEvent(lat, lon, 1_766_000_000_000+int64(at*1000), 10)
	binary.LittleEndian.PutUint64(b[8+8:], uint64(at*1e9))
	if fixed {
		b[8+4*8+60] = 1
	}
	return b
}

// madeUpDrive goes 10 m/s for 200 s: north, east from 60 s on, north again from 120 s. The comma's
// own north is 40 degrees off. place says where the car is.
func madeUpDrive() (poses func(from, to float64) []byte, place func(at float64) (lat, lon float64)) {
	const lat0, lon0 = 37.0, -122.0
	heading := func(at float64) float64 {
		if at >= 60 && at < 120 {
			return math.Pi / 2
		}
		return 0
	}
	place = func(at float64) (float64, float64) {
		north := 10 * (min(at, 60) + max(0, at-120))
		east := 10 * max(0, min(at, 120)-60)
		return lat0 + north/metersPerDegree, lon0 + east/(metersPerDegree*math.Cos(lat0*math.Pi/180))
	}
	poses = func(from, to float64) (b []byte) {
		for at := from; at < to; at += 0.2 {
			b = append(b, poseEvent(at, heading(at)-40*math.Pi/180, 10)...)
		}
		return b
	}
	return poses, place
}

func metersOff(p gpsPoint, lat, lon float64) float64 {
	return haversineKm(p, gpsPoint{lat: lat, lon: lon}) * 1000
}

func TestTripStartsAndEndsWhereTheDriveDid(t *testing.T) {
	poses, place := madeUpDrive()
	log := poses(0, 200)
	log = append(log, fixAt(29, 37.05, -122.05, false)...) // the comma's guess before it has a fix
	for at := 30.0; at <= 170; at++ {
		lat, lon := place(at)
		if at < 35 {
			lat += 150 / metersPerDegree // the first fixes, still settling
		}
		log = append(log, fixAt(at, lat, lon, true)...)
	}
	pts, ms := tripFromLog(log)
	if len(ms) < 1000 || ms[500].ahead != 10 {
		t.Fatalf("%d movements", len(ms))
	}
	alone := cleanTrack(pts)
	if off := metersOff(alone[0], 37, -122); off < 100 {
		t.Fatalf("the fixes alone start %.0f m from the start: nothing to test", off)
	}
	got := fillEnds(alone, ms)
	for _, c := range []struct {
		name string
		p    gpsPoint
		at   float64
	}{{"start", got[0], 0}, {"settling", got[32], 32}, {"middle", got[90], 90}, {"end", got[len(got)-1], 199.8}} {
		lat, lon := place(c.at)
		if off := metersOff(c.p, lat, lon); off > 15 {
			t.Errorf("%s: %.0f m off", c.name, off)
		}
	}
	for i := 1; i < len(got); i++ {
		if got[i].t <= got[i-1].t {
			t.Fatalf("point %d isn't after the one before", i)
		}
	}
}

// encodeEvent says that a frame of a segment was filmed at some moment (see encodeEvents).
func encodeEvent(said, filmed float64, segment, frame int) []byte {
	seg := make([]byte, 9*8)
	put := func(w int, v uint64) { binary.LittleEndian.PutUint64(seg[w*8:], v) }
	put(0, 2<<32|1<<48)
	put(1, uint64(said*1e9))
	put(2, 14)
	put(3, 5<<32)
	put(5, uint64(uint32(segment))<<32)
	put(6, uint64(uint32(frame)))
	put(7, uint64(filmed*1e9))
	var msg bytes.Buffer
	binary.Write(&msg, binary.LittleEndian, uint32(0))
	binary.Write(&msg, binary.LittleEndian, uint32(len(seg)/8))
	msg.Write(seg)
	return msg.Bytes()
}

// The track says when the drive's videos begin, from the frames in the logs, also when the first
// log is missing. When nobody knows where the videos begin, neither does the track.
func TestTrackKnowsWhenItsVideosBegin(t *testing.T) {
	_, place := madeUpDrive()
	log := func(segment int) []byte {
		from := 3.2 + 60*float64(segment)
		b := encodeEvent(from+0.17, from+0.1, segment, 2)
		for at := from + 5; at < from+60; at++ {
			lat, lon := place(at)
			b = append(b, fixAt(at, lat, lon, true)...)
		}
		return b
	}
	dir := t.TempDir()
	var logs []string
	for i := range 3 {
		logs = append(logs, filepath.Join(dir, "log"+string(rune('0'+i))))
		must(t, os.WriteFile(logs[i], log(i), 0o644))
	}
	const start = 1_766_000_000_000
	for _, c := range []struct {
		logs  []string
		first int
		want  int64
	}{{logs, 0, start + 3200}, {logs[1:], 0, start + 3200}, {logs[1:], 1, start + 63200}, {logs, -1, 0}} {
		out := t.TempDir()
		must(t, trackFromLogs(c.logs, c.first, out, "x"))
		if got := videoStart(tripPath(out, "x")); got != c.want {
			t.Errorf("first %d: %d, not %d", c.first, got, c.want)
		}
		if !trackIsCurrent(tripPath(out, "x")) || len(readTrack(tripPath(out, "x"))) < 100 {
			t.Error("it isn't a whole track")
		}
	}
}

// Motion that doesn't match the fixes is left alone.
func TestTripIgnoresWrongMotion(t *testing.T) {
	_, place := madeUpDrive()
	var log []byte
	for at := 0.0; at < 200; at += 0.2 {
		log = append(log, poseEvent(at, at/7, 10)...) // going round in circles
	}
	for at := 30.0; at <= 170; at++ {
		lat, lon := place(at)
		log = append(log, fixAt(at, lat, lon, true)...)
	}
	pts, ms := tripFromLog(log)
	pts = cleanTrack(pts)
	if got := fillEnds(pts, ms); len(got) != len(pts) {
		t.Errorf("%d points, want the %d fixes", len(got), len(pts))
	}
}

// A log cut short, as when the car switches the comma off, counts as far as it goes.
func TestTripFromALogCutShort(t *testing.T) {
	whole, err := os.ReadFile(filepath.Join("testdata", "log.zst"))
	must(t, err)
	p := filepath.Join(t.TempDir(), "qlog.zst")
	must(t, os.WriteFile(p, whole[:len(whole)-20], 0o644))
	b, err := qlogBytes(p)
	if err == nil {
		t.Error("nobody said that it was cut short")
	}
	if all, _ := qlogBytes(filepath.Join("testdata", "log.zst")); len(b) == 0 || !bytes.HasPrefix(all, b) {
		t.Errorf("%d of %d bytes", len(b), len(all))
	}
}

func TestQuickestExtrasFirst(t *testing.T) {
	clearLive(t, "WITH_360=1", "WITH_COMBINED=1", "WITH_VERTICAL=1", "VR_QUALITY=best")
	mk := func(r string, secs float64) *drive {
		return &drive{stitched: stitched{route: r}, mapped: true, tried: map[string]bool{}, secs: secs}
	}
	w := &syncRun{drives: []*drive{mk("long", 900), mk("short", 100)}}
	var order []string
	for range 6 {
		p := currentPlan(os.Getenv)
		s, d, todo := w.next(p)
		if s != stepExtras || len(todo) != 1 {
			t.Fatal(s, todo)
		}
		d.tried[todo[0].kind] = true
		order = append(order, d.route+" "+todo[0].kind)
	}
	if got, want := strings.Join(order, ", "), "short vertical, short combined, short 360, long vertical, long combined, long 360"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	w = &syncRun{together: true, drives: []*drive{mk("long", 900), mk("short", 100)}} // their videos are copied here first
	order = nil
	for range 6 {
		_, d, todo := w.next(currentPlan(os.Getenv))
		d.tried[todo[0].kind] = true
		order = append(order, d.route+" "+todo[0].kind)
	}
	if got, want := strings.Join(order, ", "), "short vertical, short combined, short 360, long vertical, long combined, long 360"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	w.drives = []*drive{mk("a", 600), mk("b", 500)}
	for range 6 {
		_, d, todo := w.next(currentPlan(os.Getenv))
		d.tried[todo[0].kind] = true
		order = append(order, d.route+" "+todo[0].kind)
	}
	if got, want := strings.Join(order[6:], ", "), "b vertical, b combined, b 360, a vertical, a combined, a 360"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	w.together = false
	w.drives = []*drive{mk("a", 600), mk("b", 500)}
	order = nil
	for range 6 {
		_, d, todo := w.next(currentPlan(os.Getenv))
		d.tried[todo[0].kind] = true
		order = append(order, d.route+" "+todo[0].kind)
	}
	if got, want := strings.Join(order, ", "), "b vertical, b combined, a vertical, a combined, b 360, a 360"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestVideoFormatIsMeasuredOnce(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	c := measuredCodecs()
	if c.H264 <= 0 {
		t.Fatalf("H.264 wasn't measured: %+v", c)
	}
	if again := measuredCodecs(); again != c {
		t.Errorf("measured again: %+v, then %+v", c, again)
	}
	for _, x := range []struct {
		c    codecSpeed
		want bool
	}{{codecSpeed{1, 0.7}, true}, {codecSpeed{1, 1}, true}, {codecSpeed{1, 1.05}, true}, {codecSpeed{1, 1.3}, false}, {codecSpeed{1, 0}, false}} {
		if x.c.h265() != x.want {
			t.Errorf("%+v: H.265 %v", x.c, !x.want)
		}
	}
}
