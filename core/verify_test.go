package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " not installed")
		}
	}
}

func ffmpegT(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
	}
}

// makeAV writes an MP4 with `frames` video frames at 20 fps and `audioSecs` of audio.
func makeAV(t *testing.T, path string, frames int, audioSecs string) {
	// The video length is set on its source (not -frames:v, which would end the audio too).
	src := "testsrc=s=64x48:r=20:d=" + strconv.FormatFloat(float64(frames)/20, 'f', 2, 64)
	ffmpegT(t, "-f", "lavfi", "-i", src, "-f", "lavfi", "-i", "sine=r=16000:d="+audioSecs,
		"-c:v", "mpeg4", "-c:a", "aac", path)
}

func TestVerifyVideoOutputGood(t *testing.T) {
	needFFmpeg(t)
	p := filepath.Join(t.TempDir(), "good.mp4")
	makeAV(t, p, 100, "5")
	if err := verifyVideoOutput(p, 100, 20); err != nil {
		t.Fatalf("a correct 100-frame video failed the check: %v", err)
	}
	if err := verifyVideoOutput(p, 101, 20); err == nil {
		t.Fatal("a frame-count mismatch passed")
	}
}

// The failure that used to pass: 50 frames of video, but 5 s of audio keep the container's
// duration at 5 s, so "duration > 0" (and even "duration ≈ expected") said it was fine.
func TestVerifyVideoOutputShortVideoLongAudio(t *testing.T) {
	needFFmpeg(t)
	p := filepath.Join(t.TempDir(), "short.mp4")
	makeAV(t, p, 50, "5")
	if !mp4OK(p) {
		t.Fatal("fixture should look playable to the old check")
	}
	if d := mp4Duration(p); d < 4.9 {
		t.Fatalf("fixture's container duration should be kept at ~5s by its audio, got %.2f", d)
	}
	if err := verifyVideoOutput(p, 100, 20); err == nil {
		t.Fatal("a 50-frame video with 5 s of audio passed the check for 100 frames")
	}
}

// The `-framerate` failure mode: every frame present, but after the 50th the timestamps
// advance by one tick each, so 100 frames last ~2.5 s instead of 5 s.
func TestVerifyVideoOutputCrushedTimestamps(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	n, p := filepath.Join(dir, "n.mp4"), filepath.Join(dir, "crushed.mp4")
	makeAV(t, n, 100, "5")
	// mpeg4 at 20 fps gets a 1/10240 time base: 512 ticks per frame, then 1 tick per frame.
	ffmpegT(t, "-i", n, "-c", "copy", "-bsf:v", "setts=ts='if(lt(N,50),N*512,49*512+(N-49))'", p)
	frames, _, err := videoStreamFacts(p)
	if err != nil || frames != 100 {
		t.Fatalf("fixture should still hold 100 frames: %d %v", frames, err)
	}
	err = verifyVideoOutput(p, 100, 20)
	if err == nil {
		t.Fatal("100 frames crushed into ~2.5 s passed the check")
	}
	if !strings.Contains(err.Error(), "timestamps") {
		t.Fatalf("expected a timestamp complaint, got %v", err)
	}
}

func TestVerifyExtraOutput(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	in100, in99, out52 := filepath.Join(dir, "a.mp4"), filepath.Join(dir, "b.mp4"), filepath.Join(dir, "c.mp4")
	makeAV(t, in100, 100, "5")
	makeAV(t, in99, 99, "5")
	makeAV(t, out52, 52, "5")
	ins := []string{in100, in100}
	if err := verifyExtraOutput(in100, ins, 20, 0); err != nil {
		t.Fatalf("equal-length extra failed: %v", err)
	}
	if err := verifyExtraOutput(in99, ins, 20, 0); err != nil {
		t.Fatalf("one frame short must be tolerated: %v", err)
	}
	for frames, good := range map[int]bool{97: true, 95: false} { // the end that a hardware decoder leaves out, and more than that
		p := filepath.Join(t.TempDir(), "end.mp4")
		makeAV(t, p, frames, "5")
		if err := verifyExtraOutput(p, []string{in100}, 20, 0); (err == nil) != good {
			t.Errorf("%d of 100 frames: %v", frames, err)
		}
	}
	if err := verifyExtraOutput(out52, ins, 20, 0); err == nil {
		t.Fatal("52 of 100 frames passed")
	}
	// A 0.5 s camera shift allows 10 frames either way, never 48.
	if err := verifyExtraOutput(out52, ins, 20, 0.5); err == nil {
		t.Fatal("52 of 100 frames passed with a 0.5 s shift")
	}
}

func TestStderrTailKeepsLastLines(t *testing.T) {
	tl := &stderrTail{max: 3}
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		tl.add(s)
	}
	if got := tl.String(); got != "c | d | e" {
		t.Fatalf("got %q", got)
	}
}

func TestRunFFmpegProgressReportsStderr(t *testing.T) {
	needFFmpeg(t)
	err := runFFmpegProgress(context.Background(), []string{"-v", "error", "-i", filepath.Join(t.TempDir(), "missing.mp4"), "-f", "null", "-"}, 0, 0, "test", nil)
	if err == nil {
		t.Fatal("ffmpeg on a missing input succeeded")
	}
	if !strings.Contains(err.Error(), "missing.mp4") {
		t.Fatalf("error should carry ffmpeg's own message, got %v", err)
	}
}
