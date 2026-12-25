package main

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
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
		if !ok || math.Abs(dur-want) > 0.01 || audio != ffprobeHasAudio(at(n)) {
			t.Errorf("%s: %.3f s, audio %v, ok %v; ffprobe says %.3f s, audio %v", n, dur, audio, ok, want, ffprobeHasAudio(at(n)))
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
	if listStitched(); len(got) != 1 {
		t.Fatalf("an unreadable folder gave %d problems", len(got))
	}
}
