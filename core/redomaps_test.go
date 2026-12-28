package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// An old map is made again from the comma's logs: right at both ends, without downloading
// the drive, and in the other style too when there is one.
func TestRedoMapsFromTheComma(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	fc := newFakeComma(t, testRoute)
	t.Setenv("WITH_TRIPS", "")
	t.Setenv("MAP_STREETS", "0")
	t.Setenv("MAP_STYLE", "light")
	const stamp = "2026-12-01_10-00-00"
	outdir := filepath.Join(rootDir(), stamp)
	must(t, os.MkdirAll(outdir, 0o755))
	video := filepath.Join(outdir, stamp+"__road.mp4")
	makeVideo(t, video, "-c:v", "libx264", "-preset", "ultrafast")
	before, err := os.Stat(video)
	must(t, err)
	recordStamp(testRoute, stamp)

	// The track an older version made: only the fixes, and the map drawn from it, in dark.
	poses, place := madeUpDrive()
	var first, second []byte
	first = poses(0, 100)
	for at := 40.0; at < 100; at++ {
		lat, lon := place(at)
		first = append(first, fixAt(at, lat, lon, true)...)
	}
	second = poses(100, 200)
	for at := 100.0; at < 200; at++ {
		lat, lon := place(at)
		second = append(second, fixAt(at, lat, lon, true)...)
	}
	pts, _ := tripFromLog(first)
	gpx := tripPath(outdir, stamp)
	must(t, writeGPX(gpx, stamp, pts))
	b, err := os.ReadFile(gpx)
	must(t, err)
	must(t, os.WriteFile(gpx, []byte(strings.Replace(string(b), trackMaker, "Comma Sync", 1)), 0o644))
	dark := mapPath(outdir, stamp, true)
	must(t, os.WriteFile(dark, []byte("%PDF-1.4\n%old\n"), 0o644))
	age(t, outdir)
	if trackIsCurrent(gpx) {
		t.Fatal("the old track passes for a new one")
	}

	fc.addFile(0, "qlog", first, time.Hour)
	fc.addFile(0, "fcamera.hevc", randBytes(1000), time.Hour)
	fc.addFile(1, "qlog", second, time.Hour)
	_ = os.Setenv("WITH_TRIPS", "1") // as cmdMaps does
	c := fc.dialT()
	defer c.Close()
	comma := func() (*ssh.Client, error) { return c, nil }
	must(t, redoMap(comma, testRoute))

	got := readTrack(gpx)
	lat, lon := place(0)
	if off := metersOff(got[0], lat, lon); off > 15 {
		t.Errorf("it starts %.0f m from where the drive did", off)
	}
	lat, lon = place(199)
	if off := metersOff(got[len(got)-1], lat, lon); off > 15 {
		t.Errorf("it ends %.0f m from where the drive did", off)
	}
	if !trackIsCurrent(gpx) || !fileExists(mapPath(outdir, stamp, false)) {
		t.Error("no new track, or no map of it")
	}
	if d, _ := os.ReadFile(dark); len(d) < 100 {
		t.Error("the dark map still shows the old track")
	}
	if len(localSegs(testRoute)) != 0 {
		t.Error("it left something among the raw chunks")
	}
	if after, _ := os.Stat(video); after.Size() != before.Size() {
		t.Error("the video changed")
	}

	// Its track is right now, so doing it once more takes nothing from the comma.
	nobody := func() (*ssh.Client, error) {
		t.Error("the comma was asked for a track that is here")
		return nil, errors.New("no")
	}
	old, _ := os.Stat(mapPath(outdir, stamp, false))
	time.Sleep(20 * time.Millisecond)
	must(t, redoMap(nobody, testRoute))
	if now, _ := os.Stat(mapPath(outdir, stamp, false)); !now.ModTime().After(old.ModTime()) {
		t.Error("the map wasn't made again")
	}
	must(t, redoMap(nobody, stamp)) // also when only its folder is known

	// Logs without a single fix leave what is there alone, and an old track will do without the comma.
	b, _ = os.ReadFile(gpx)
	must(t, os.WriteFile(gpx, []byte(strings.Replace(string(b), trackMaker, "Comma Sync", 1)), 0o644))
	fc.addFile(0, "qlog", poses(0, 5), time.Hour)
	fc.addFile(1, "qlog", poses(5, 9), time.Hour)
	for _, how := range []func() (*ssh.Client, error){comma, func() (*ssh.Client, error) { return nil, errors.New("not on the network") }} {
		must(t, redoMap(how, testRoute))
		if again := readTrack(gpx); len(again) != len(got) {
			t.Error("the good track is gone")
		}
	}
	os.Remove(gpx)
	if err := redoMap(comma, testRoute); err == nil {
		t.Error("a map from no fixes at all")
	}
	if err := redoMap(comma, "0000beef--fakeroute2"); err == nil {
		t.Error("a drive that isn't here got a map")
	}
}
