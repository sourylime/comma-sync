package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The piece of a recording that is fetched starts anywhere, also in the middle of a picture.
func TestPictureFromAPiece(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	ts, jpg := filepath.Join(dir, "qcamera.ts"), filepath.Join(dir, "a.jpg")
	ffmpegT(t, "-f", "lavfi", "-i", "testsrc2=s=526x330:r=20:d=12", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "20", "-f", "mpegts", ts)
	b, err := os.ReadFile(ts)
	if err != nil {
		t.Fatal(err)
	}
	if err := makePicture(b[len(b)/3+77:], jpg); err != nil || !fileExists(jpg) {
		t.Errorf("no picture: %v", err)
	}
	os.Remove(jpg)
	if err := makePicture([]byte("not a video"), jpg); err == nil || fileExists(jpg) {
		t.Error("a picture of nothing")
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("left over: %v", es)
	}
}

func TestPicturesStayInTheirFolder(t *testing.T) {
	for _, bad := range []string{"0000beef--fakeroute1", "0000beef--fakeroute1=", "0000beef--fakeroute1=../x", "0000beef--fakeroute1=.x", "a b=x", "../x=y"} {
		if err := cmdPictures(t.TempDir(), []string{bad}); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}
