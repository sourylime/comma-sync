package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// If ffprobe is missing or broken, the videos must NOT be remembered as unplayable —
// otherwise the whole library stays hidden after ffmpeg is fixed. Once ffprobe works,
// they appear, and the next scan answers from the cache without probing again. (The videos
// here are Matroska inside, so that ffprobe is needed: MP4s are read without it.)
func TestStitchedCacheNeverRemembersFailures(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	root, cache := t.TempDir(), t.TempDir()
	t.Setenv("ROOT", root)
	t.Setenv("COMMA_SYNC_CACHE_DIR", cache)
	stamp := "2026-10-20_08-00-00"
	if err := os.MkdirAll(filepath.Join(root, stamp), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, cam := range []string{"road", "wide"} {
		out := filepath.Join(root, stamp, stamp+"__"+cam+".mp4")
		if b, err := exec.Command(ff, "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=64x48:rate=20:duration=90",
			"-f", "lavfi", "-i", "sine=duration=90", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-f", "matroska", out).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v\n%s", err, b)
		}
	}
	good := os.Getenv("PATH")

	t.Setenv("PATH", "/usr/bin:/bin") // no ffprobe here
	if d := listStitched(); len(d) != 0 {
		t.Fatalf("listed %d drives with no ffprobe available", len(d))
	}
	var c stitchedCache
	if readCacheJSON(stitchedCacheName, &c) && len(c.Files) != 0 {
		t.Fatalf("cached %d verdicts from a broken ffprobe", len(c.Files))
	}

	t.Setenv("PATH", good)
	d := listStitched()
	if len(d) != 1 || len(d[0].Cameras) != 2 || d[0].Segments != 2 || d[0].HasAudio == nil || !*d[0].HasAudio {
		t.Fatalf("after ffprobe restored: %+v", d)
	}

	t.Setenv("PATH", "/usr/bin:/bin") // remembered now: no ffprobe needed for unchanged files
	if again := listStitched(); len(again) != 1 || again[0].Segments != 2 {
		t.Fatalf("cached scan differs: %+v", again)
	}
}
