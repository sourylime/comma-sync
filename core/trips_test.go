package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// gpsEvent builds one Cap'n Proto message laid out like an openpilot Event whose active
// member is a GpsLocationData (see trips.go for the field positions).
func gpsEvent(lat, lon float64, ms int64, speed float32) []byte {
	const words = 13
	seg := make([]byte, words*8)
	put := func(w int, v uint64) { binary.LittleEndian.PutUint64(seg[w*8:], v) }
	ptr := func(off, dw, pw int) uint64 {
		return uint64(uint32(int32(off)<<2)) | uint64(dw)<<32 | uint64(pw)<<48
	}
	put(0, ptr(0, 2, 1)) // root -> Event at word 1: 2 data words, 1 pointer
	put(1, 123456789)    // logMonoTime
	put(3, ptr(0, 8, 1)) // Event's member -> struct at word 4: 8 data words, 1 pointer
	d := seg[4*8:]
	binary.LittleEndian.PutUint16(d[0:], 1)
	binary.LittleEndian.PutUint32(d[4:], math.Float32bits(speed))
	binary.LittleEndian.PutUint64(d[8:], math.Float64bits(lat))
	binary.LittleEndian.PutUint64(d[16:], math.Float64bits(lon))
	binary.LittleEndian.PutUint64(d[24:], math.Float64bits(120))
	binary.LittleEndian.PutUint32(d[36:], math.Float32bits(4))
	binary.LittleEndian.PutUint64(d[40:], uint64(ms))
	var msg bytes.Buffer
	binary.Write(&msg, binary.LittleEndian, uint32(0))     // one segment
	binary.Write(&msg, binary.LittleEndian, uint32(words)) // of this many words
	msg.Write(seg)
	return msg.Bytes()
}

// A non-GPS event (a struct with too few data words) must be ignored.
func otherEvent() []byte {
	seg := make([]byte, 5*8)
	binary.LittleEndian.PutUint64(seg[0:], uint64(0)|uint64(1)<<32|uint64(1)<<48)
	binary.LittleEndian.PutUint64(seg[16:], uint64(0)|uint64(2)<<32) // member: 2 data words
	var msg bytes.Buffer
	binary.Write(&msg, binary.LittleEndian, uint32(0))
	binary.Write(&msg, binary.LittleEndian, uint32(5))
	msg.Write(seg)
	return msg.Bytes()
}

func TestGPSFromLog(t *testing.T) {
	t0 := int64(1_766_000_000_000)
	var log []byte
	log = append(log, otherEvent()...)
	log = append(log, gpsEvent(0, 0, t0, 0)...) // no fix yet: null island
	log = append(log, gpsEvent(37.0, -122.0, t0+1000, 10)...)
	log = append(log, gpsEvent(37.0, -122.0, t0+1100, 10)...) // the other GPS service, same fix
	log = append(log, gpsEvent(37.0001, -122.0, t0+2000, 11)...)
	log = append(log, gpsEvent(38.0, -122.0, t0+3000, 11)...) // 111 km in a second: bad fix
	log = append(log, gpsEvent(37.0002, -122.0, t0+4000, 11)...)
	raw, _ := tripFromLog(log)
	pts := cleanTrack(raw)
	if len(pts) != 3 {
		t.Fatalf("got %d points, want 3: %+v", len(pts), pts)
	}
	s := summarize(pts, "x.gpx")
	if s.DistanceKm < 0.01 || s.DistanceKm > 0.03 {
		t.Fatalf("distance %.3f km, want ~0.022", s.DistanceKm)
	}
}

// End to end: qlogs in two segments (one zstd, one plain) become a GPX that reads back.
func TestMakeTripWritesGPX(t *testing.T) {
	t.Setenv("WITH_TRIPS", "1")
	chunks, out := t.TempDir(), t.TempDir()
	t.Setenv("CHUNKS_DIR", chunks)
	t0 := int64(1_766_000_000_000)
	var a, b []byte
	for i := 0; i < 5; i++ {
		a = append(a, gpsEvent(37+float64(i)*0.0001, -122, t0+int64(i)*1000, 10)...)
		b = append(b, gpsEvent(37.001+float64(i)*0.0001, -122, t0+60_000+int64(i)*1000, 10)...)
	}
	os.MkdirAll(filepath.Join(chunks, "r--0"), 0o755)
	os.MkdirAll(filepath.Join(chunks, "r--1"), 0o755)
	os.WriteFile(filepath.Join(chunks, "r--1", "qlog"), b, 0o644)
	if z, err := exec.LookPath("zstd"); err == nil {
		raw := filepath.Join(chunks, "r--0", "qlog")
		os.WriteFile(raw, a, 0o644)
		if err := exec.Command(z, "-q", "--rm", raw, "-o", raw+".zst").Run(); err != nil {
			t.Fatal(err)
		}
	} else {
		os.WriteFile(filepath.Join(chunks, "r--0", "qlog"), a, 0o644)
	}
	stamp := "2026-12-01_10-00-00"
	outdir := filepath.Join(out, stamp)
	os.MkdirAll(outdir, 0o755)
	makeTrip([]string{"r--0", "r--1"}, outdir, stamp)
	s := readTrip(tripPath(outdir, stamp))
	if s == nil || s.Points != 10 {
		t.Fatalf("track: %+v", s)
	}
	if s.Start[0] != 37 || s.End[0] < 37.0013 {
		t.Fatalf("start/end: %+v", s)
	}
	// Read through the index's cache too.
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	if got := tripsFor(out, []string{stamp}, nil); got[stamp] == nil {
		t.Fatal("tripsFor found no track")
	}
}

func TestQlogWantedOnlyWithTrips(t *testing.T) {
	t.Setenv("WITH_TRIPS", "")
	if wantFile("qlog.zst") {
		t.Fatal("qlog downloaded with trip maps off")
	}
	t.Setenv("WITH_TRIPS", "1")
	if !wantFile("qlog.zst") || !wantFile("qlog.bz2") || wantFile("rlog.zst") {
		t.Fatal("trip maps: wrong files wanted")
	}
}

// The log is packed the way the comma does it (zstd, level 10); reading it takes no zstd program.
// It is made up: 4000 lines of a pattern that packs well in parts and badly in others.
func TestReadsZstdByItself(t *testing.T) {
	var want bytes.Buffer
	r := uint32(1)
	for i := range 4000 {
		r = r*1664525 + 1013904223
		fmt.Fprintf(&want, "%06d made-up line %08x %08x\n", i, r, r>>7)
	}
	t.Setenv("PATH", t.TempDir())
	const packed = "testdata/log.zst"
	got, err := qlogBytes(packed)
	if err != nil || !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("%d bytes, want %d: %v", len(got), want.Len(), err)
	}
	// Cut short or damaged, it is an error or other bytes, never a crash.
	b, _ := os.ReadFile(packed)
	bad := filepath.Join(t.TempDir(), "qlog.zst")
	os.WriteFile(bad, b[:len(b)/2], 0o644)
	if _, err := qlogBytes(bad); err == nil {
		t.Error("half a log was read without an error")
	}
	for i := 0; i < len(b); i += 1 + i/40 {
		c := bytes.Clone(b)
		c[i] ^= 0xff
		os.WriteFile(bad, c, 0o644)
		qlogBytes(bad)
	}
}
