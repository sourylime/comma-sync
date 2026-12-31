package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func makeVideo(t *testing.T, out string, args ...string) {
	t.Helper()
	all := append([]string{"-y", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=64x48:rate=20:duration=90"}, args...)
	if b, err := exec.Command("ffmpeg", append(all, out)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, b)
	}
}

// Reading a video's head directly must give ffprobe's answers, and must decline — not
// guess — on anything that isn't a plain, complete MP4.
func TestMP4HeadMatchesFFprobe(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	dir := t.TempDir()
	at := func(n string) string { return filepath.Join(dir, n) }
	x264 := []string{"-c:v", "libx264", "-preset", "ultrafast"}
	sound := append([]string{"-f", "lavfi", "-i", "sine=duration=90", "-c:a", "aac"}, x264...)
	makeVideo(t, at("silent.mp4"), x264...)
	makeVideo(t, at("sound.mp4"), sound...)
	makeVideo(t, at("front.mp4"), append(append([]string{}, sound...), "-movflags", "+faststart")...)
	makeVideo(t, at("hevc.mp4"), "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=none",
		"-tag:v", "hvc1", "-metadata", "comment=csync-segs=2")
	makeVideo(t, at("fragments.mp4"), append(append([]string{}, sound...), "-movflags", "frag_keyframe+empty_moov")...)

	for _, n := range []string{"silent.mp4", "sound.mp4", "front.mp4", "hevc.mp4"} {
		dur, audio, ok := readMP4Head(at(n))
		out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=nk=1:nw=1", at(n)).Output()
		if err != nil {
			t.Fatal(err)
		}
		want, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
		if heard, _ := ffprobeHasAudio(at(n)); !ok || math.Abs(dur-want) > 0.01 || audio != heard {
			t.Errorf("%s: %.3f s, audio %v, ok %v; ffprobe says %.3f s, audio %v", n, dur, audio, ok, want, heard)
		}
	}

	for _, n := range []string{"sound.mp4", "front.mp4"} { // cut short: the index, or the footage, is missing
		b, _ := os.ReadFile(at(n))
		os.WriteFile(at("cut-"+n), b[:len(b)*2/3], 0o644)
	}
	os.WriteFile(at("junk.mp4"), []byte(strings.Repeat("not a video ", 1000)), 0o644)
	os.WriteFile(at("empty.mp4"), nil, 0o644)
	for _, n := range []string{"cut-sound.mp4", "cut-front.mp4", "junk.mp4", "empty.mp4", "fragments.mp4", "missing.mp4"} {
		if _, _, ok := readMP4Head(at(n)); ok {
			t.Errorf("%s: claimed to read it", n)
		}
	}
}

// The scan says how far it is, ending each stage at its total, and never goes backwards.
func TestScanReportsProgress(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	root := t.TempDir()
	t.Setenv("ROOT", root)
	t.Setenv("CHUNKS_DIR", "")
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	src := filepath.Join(t.TempDir(), "v.mp4")
	makeVideo(t, src, "-c:v", "libx264", "-preset", "ultrafast")
	b, _ := os.ReadFile(src)
	for _, st := range []string{"2026-10-20_08-00-00", "2026-10-21_08-00-00", "2026-10-22_08-00-00"} {
		os.MkdirAll(filepath.Join(root, st), 0o755)
		for _, cam := range []string{"road", "driver"} {
			os.WriteFile(filepath.Join(root, st, st+"__"+cam+".mp4"), b, 0o644)
		}
	}
	var lines []scanLine
	scanOut = func(b []byte) {
		var l scanLine
		if err := json.Unmarshal(b, &l); err != nil {
			t.Errorf("bad line %s: %v", b, err)
		}
		lines = append(lines, l)
	}
	t.Cleanup(func() { scanOut = nil })

	if d := listStitched(); len(d) != 3 || d[0].Segments != 2 {
		t.Fatalf("drives: %+v", d)
	}
	last := map[string]scanLine{}
	for _, l := range lines {
		if l.Done < last[l.Stage].Done {
			t.Errorf("%s went backwards: %d after %d", l.Stage, l.Done, last[l.Stage].Done)
		}
		last[l.Stage] = l
	}
	if l := last["folders"]; l.Done != 3 || l.Total != 3 {
		t.Errorf("folders ended at %+v", l)
	}
	if l := last["videos"]; l.Done != 6 || l.Total != 6 {
		t.Errorf("videos ended at %+v", l)
	}

	lines = nil
	if d := listStitched(); len(d) != 3 {
		t.Fatalf("second scan: %+v", d)
	}
	for _, l := range lines {
		if l.Stage == "videos" {
			t.Fatal("a second scan read the videos again")
		}
	}
}

func TestUnreadableFolderIsReported(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	root := filepath.Join(t.TempDir(), "footage")
	t.Setenv("ROOT", root)
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	var got []string
	scanOut = func(b []byte) {
		if strings.Contains(string(b), `"problem"`) {
			got = append(got, string(b))
		}
	}
	t.Cleanup(func() { scanOut = nil })
	if listStitched(); len(got) != 0 {
		t.Fatalf("a folder not made yet is no problem, but: %v", got)
	}
	os.Mkdir(root, 0o000)
	t.Cleanup(func() { os.Chmod(root, 0o755) })
	if runtime.GOOS == "windows" { // takes no notice of 0o000
		if b, err := exec.Command("icacls", root, "/inheritance:r").CombinedOutput(); err != nil {
			t.Fatalf("icacls: %v %s", err, b)
		}
		t.Cleanup(func() { exec.Command("icacls", root, "/reset").Run() })
		if _, err := os.ReadDir(root); err == nil {
			t.Skip("an administrator can read everything")
		}
	}
	if listStitched(); len(got) != 1 {
		t.Fatalf("an unreadable folder gave %d problems", len(got))
	}
}

// What is read straight from a finished video must be what ffprobe says about it.
func TestVideoFactsMatchFFprobe(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	dir := t.TempDir()
	at := func(n string) string { return filepath.Join(dir, n) }
	x264 := []string{"-c:v", "libx264", "-preset", "ultrafast"}
	sound := append([]string{"-f", "lavfi", "-i", "sine=duration=70", "-c:a", "aac"}, x264...)
	makeVideo(t, at("silent.mp4"), x264...)
	makeVideo(t, at("sound.mp4"), append(append([]string{}, sound...), "-metadata", "comment=csync-segs=2;csync-audio=6")...)
	makeVideo(t, at("front.mp4"), append(append([]string{}, sound...), "-movflags", "+faststart", "-metadata", "comment=csync-layout=road,wide", "-metadata", "title=x")...)
	makeVideo(t, at("hevc.mp4"), "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=none", "-tag:v", "hvc1")
	makeVideo(t, at("vr.mp4"), x264...)
	if err := addSpherical(at("vr.mp4"), true); err != nil {
		t.Fatal(err)
	}
	ask := func(n, what string) string {
		out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", what, "-of", "default=nk=1:nw=1", at(n)).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	num := func(s string) float64 { f, _ := strconv.ParseFloat(strings.Trim(s, ","), 64); return f }
	for _, n := range []string{"silent.mp4", "sound.mp4", "front.mp4", "hevc.mp4", "vr.mp4"} {
		v, ok := readVideoFacts(at(n))
		if !ok {
			t.Errorf("%s: can't read it", n)
			continue
		}
		if want := num(ask(n, "format=duration")); math.Abs(v.dur-want) > 0.001 {
			t.Errorf("%s: %v s, ffprobe says %v", n, v.dur, want)
		}
		if want := num(ask(n, "stream=duration")); math.Abs(v.videoDur-want) > 0.001 {
			t.Errorf("%s: video %v s, ffprobe says %v", n, v.videoDur, want)
		}
		if want := num(ask(n, "stream=nb_frames")); v.frames != int(want) {
			t.Errorf("%s: %d frames, ffprobe says %v", n, v.frames, want)
		}
		if want := num(ask(n, "stream=height")); v.height != int(want) {
			t.Errorf("%s: %d high, ffprobe says %v", n, v.height, want)
		}
		if want := ask(n, "format_tags=comment"); v.comment != want {
			t.Errorf("%s: comment %q, ffprobe says %q", n, v.comment, want)
		}
	}
	makeVideo(t, at("fragments.mp4"), append(append([]string{}, sound...), "-movflags", "frag_keyframe+empty_moov")...)
	b, _ := os.ReadFile(at("sound.mp4"))
	os.WriteFile(at("cut.mp4"), b[:len(b)*2/3], 0o644)
	os.WriteFile(at("junk.mp4"), []byte(strings.Repeat("not a video ", 1000)), 0o644)
	for _, n := range []string{"fragments.mp4", "cut.mp4", "junk.mp4", "missing.mp4"} {
		if _, ok := readVideoFacts(at(n)); ok {
			t.Errorf("%s: claimed to read it", n)
		}
	}
	// However an index is damaged, reading it must end, and without a crash.
	moov := bytes.Index(b, []byte("moov")) - 4
	must(t, os.WriteFile(at("bad.mp4"), b, 0o644))
	bad, err := os.OpenFile(at("bad.mp4"), os.O_WRONLY, 0)
	must(t, err)
	defer bad.Close()
	for i := moov; i < len(b); i += 7 {
		bad.WriteAt([]byte{b[i] ^ 0xff}, int64(i))
		readVideoFacts(at("bad.mp4"))
		bad.WriteAt(b[i:i+1], int64(i))
	}
}

func TestConcatInput(t *testing.T) {
	segs := []string{"r--0", "r--1"}
	ref := map[string]int{"r--0": 1200, "r--1": 1200}
	have := map[string]map[string]int{"r--0": {"a.hevc": 1200, "b.hevc": 1200}, "r--1": {"a.hevc": 1200, "b.hevc": 1190}}
	if in, ok := concatInput("/x y", segs, "a.hevc", ref, have); !ok ||
		in != "concat:file:"+filepath.Join("/x y", "r--0", "a.hevc")+"|file:"+filepath.Join("/x y", "r--1", "a.hevc") {
		t.Errorf("%v %q", ok, in)
	}
	if _, ok := concatInput("/x", segs, "b.hevc", ref, have); ok {
		t.Error("a camera with a gap needs frozen frames in between")
	}
	if _, ok := concatInput("/x|y", segs, "a.hevc", ref, have); ok {
		t.Error("this folder's name can't be in a list of files")
	}
	if _, ok := concatInput("/"+strings.Repeat("x", 200_000), segs, "a.hevc", ref, have); ok {
		t.Error("too long")
	}
}
