package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// makeChunk writes a raw HEVC chunk of n frames (Main, yuv420p, 20 fps declared in-stream,
// no B-frames — like the comma's own).
func makeChunk(t *testing.T, path string, n int) {
	t.Helper()
	if out, err := exec.Command("ffmpeg", "-hide_banner", "-encoders").Output(); err != nil || !strings.Contains(string(out), "libx265") {
		t.Skip("ffmpeg without libx265")
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	ffmpegT(t, "-f", "lavfi", "-i", "testsrc=s=64x64:r=20", "-frames:v", strconv.Itoa(n), "-pix_fmt", "yuv420p",
		"-c:v", "libx265", "-x265-params", "bframes=0:log-level=none", "-f", "hevc", path)
}

func setupCountDrive(t *testing.T) []string {
	needFFmpeg(t)
	dir := t.TempDir()
	t.Setenv("CHUNKS_DIR", dir)
	t.Setenv("COUNT_MODE", "")
	counterOff.Store(false)
	t.Cleanup(func() { counterOff.Store(false) })
	segs := []string{"r--0", "r--1"}
	makeChunk(t, filepath.Join(dir, "r--0", "fcamera.hevc"), 20)
	makeChunk(t, filepath.Join(dir, "r--1", "fcamera.hevc"), 13)
	return segs
}

func TestPlanFillsRecordsAndReusesCounts(t *testing.T) {
	segs := setupCountDrive(t)
	ref, _, _ := planFills(segs, []string{"fcamera.hevc"})
	if ref["r--0"] != 20 || ref["r--1"] != 13 {
		t.Fatalf("ffprobe counts: %v", ref)
	}
	// Counted once, recorded: the next plan reads the sidecar.
	if n, ok := sidecarPics(filepath.Join(chunksDir(), "r--1", "fcamera.hevc")); !ok || n != 13 {
		t.Fatalf("count not recorded: %d %v", n, ok)
	}
	ref, _, _ = planFills(segs, []string{"fcamera.hevc"})
	if ref["r--0"] != 20 || ref["r--1"] != 13 || counterOff.Load() {
		t.Fatalf("reused counts: %v (counter off: %v)", ref, counterOff.Load())
	}
}

// The download recorded wrong picture counts. The spot-check must catch it, the drive must
// be counted with ffprobe, and recorded counts must not be trusted again in this run.
func TestPlanFillsSpotCheckCatchesLyingSidecar(t *testing.T) {
	segs := setupCountDrive(t)
	for _, s := range segs {
		p := filepath.Join(chunksDir(), s, "fcamera.hevc")
		st, _ := os.Stat(p)
		updateSidecar(filepath.Dir(p), func(sc *sidecarFile) {
			sc.Files["fcamera.hevc"] = sidecarEntry{Size: st.Size(), MtimeNs: st.ModTime().UnixNano(), Pics: 25, Verified: true}
		})
	}
	ref, _, _ := planFills(segs, []string{"fcamera.hevc"})
	if ref["r--0"] != 20 || ref["r--1"] != 13 {
		t.Fatalf("lying sidecar was used: %v", ref)
	}
	if !counterOff.Load() {
		t.Fatal("the recorded counts were not switched off after a mismatch")
	}
	if countTrust() {
		t.Fatal("countTrust still true after a mismatch")
	}
	if n, _ := sidecarPics(filepath.Join(chunksDir(), "r--0", "fcamera.hevc")); n != 20 {
		t.Fatalf("the wrong count was not corrected in the sidecar: %d", n)
	}
}

func TestCountModeFFprobeIgnoresSidecar(t *testing.T) {
	segs := setupCountDrive(t)
	t.Setenv("COUNT_MODE", "ffprobe")
	p := filepath.Join(chunksDir(), "r--0", "fcamera.hevc")
	st, _ := os.Stat(p)
	updateSidecar(filepath.Dir(p), func(sc *sidecarFile) {
		sc.Files["fcamera.hevc"] = sidecarEntry{Size: st.Size(), MtimeNs: st.ModTime().UnixNano(), Pics: 99}
	})
	if ref, _, _ := planFills(segs, []string{"fcamera.hevc"}); ref["r--0"] != 20 {
		t.Fatalf("COUNT_MODE=ffprobe used the sidecar: %v", ref)
	}
}

func TestConcatReturnsFramesWritten(t *testing.T) {
	segs := setupCountDrive(t)
	ref, have, _ := planFills(segs, []string{"fcamera.hevc"})
	p, n, err := concatCameraFilled(chunksDir(), segs, "fcamera.hevc", ref, have)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p)
	if n != 33 || countPackets(p) != 33 {
		t.Fatalf("concat says %d frames, ffprobe %d, want 33", n, countPackets(p))
	}
}

// The engine's copy of the counter against ffprobe on real chunks. Set CSYNC_CORPUS to a
// folder of segment folders (the plan's real-footage corpus) to run it.
func TestCounterOnRealCorpus(t *testing.T) {
	root := os.Getenv("CSYNC_CORPUS")
	if root == "" {
		t.Skip("CSYNC_CORPUS not set")
	}
	files, _ := filepath.Glob(filepath.Join(root, "*", "*.hevc"))
	if len(files) == 0 {
		t.Fatal("no chunks in CSYNC_CORPUS")
	}
	for _, f := range files {
		_, pics, err := hashFile(f, true)
		if err != nil {
			t.Fatal(err)
		}
		if want := countPackets(f); pics != want {
			t.Errorf("%s: counter %d, ffprobe %d", f, pics, want)
		}
	}
	t.Logf("%d real chunks: counter == ffprobe", len(files))
}

// Streaming a camera into the mux must give exactly what the temp-file path did: the same
// bytes, the same frame count (worked out up front), and a video that passes the check.
func TestStreamedConcatMatchesFileAndMuxes(t *testing.T) {
	segs := setupCountDrive(t)
	// A missing chunk in a second camera forces freeze-filling, the tricky part.
	makeChunk(t, filepath.Join(chunksDir(), "r--0", "ecamera.hevc"), 20)
	cams := []string{"ecamera.hevc", "fcamera.hevc"}
	ref, have, _ := planFills(segs, cams)
	for _, cam := range cams {
		p, n, err := concatCameraFilled(chunksDir(), segs, cam, ref, have)
		if err != nil {
			t.Fatal(err)
		}
		fileBytes, _ := os.ReadFile(p)
		os.Remove(p)
		var buf strings.Builder
		sn, err := writeCameraFilled(&buf, chunksDir(), segs, cam, ref, have)
		if err != nil {
			t.Fatal(err)
		}
		if pre := cameraFrames(chunksDir(), segs, cam, ref, have); pre != n || sn != n {
			t.Fatalf("%s: frames up front %d, streamed %d, file %d", cam, pre, sn, n)
		}
		// fcamera has no gaps, so its stream is the chunks byte for byte; ecamera's holds a
		// freeze chunk, which is encoded afresh each time — compared by frame count.
		if cam == "fcamera.hevc" && buf.String() != string(fileBytes) {
			t.Fatalf("%s: streamed bytes differ from the temp file", cam)
		}
		out := filepath.Join(t.TempDir(), "o.mp4")
		feed := func(w io.Writer) error { _, err := writeCameraFilled(w, chunksDir(), segs, cam, ref, have); return err }
		if err := muxCamera("pipe:0", feed, n, "", 0, out, len(segs), "test", nil, nil); err != nil {
			t.Fatalf("%s: streamed mux: %v", cam, err)
		}
		if got := countPackets(out); got != n {
			t.Fatalf("%s: muxed %d frames, want %d", cam, got, n)
		}
	}
}
