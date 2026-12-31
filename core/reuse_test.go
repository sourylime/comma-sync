package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFinishedVideosAreReused(t *testing.T) {
	needFFmpeg(t)
	const route, stamp = "0000beef--fakeroute1", "2026-12-01_10-00-00"
	root := t.TempDir()
	t.Setenv("ROOT", root)
	t.Setenv("CHUNKS_DIR", filepath.Join(root, "chunks"))
	t.Setenv("CAMERAS", "road,wide,driver")
	recordStamp(route, stamp)
	make1 := func(cam string, segs, frames int, audio string) {
		p := filepath.Join(root, stamp, stamp+"__"+cam+".mp4")
		os.MkdirAll(filepath.Dir(p), 0o755)
		src := fmt.Sprintf("testsrc=s=64x48:r=20:d=%f", float64(frames)/20)
		ffmpegT(t, "-y", "-f", "lavfi", "-i", src, "-c:v", "mpeg4", "-metadata", fmt.Sprintf("comment=csync-segs=%d;csync-audio=%s", segs, audio), p)
	}
	onComma := func(minutes int, cams ...string) (fs []remoteFile) {
		for i := range minutes {
			for _, c := range cams {
				fs = append(fs, remoteFile{rel: fmt.Sprintf("%s--%d/%s", route, i, c), size: 1})
			}
		}
		return fs
	}
	expect := func(what string, files []remoteFile, ok bool) {
		t.Helper()
		if got, why := finishedVideos(route, files); (got == stamp) != ok || (!ok && got != "") {
			t.Errorf("%s: %q, %q", what, got, why)
		}
	}
	expect("nothing there", onComma(2, "fcamera.hevc"), false)
	make1("road", 2, 40, audioRenderVer)
	make1("wide", 2, 40, audioRenderVer)
	two := onComma(2, "fcamera.hevc", "ecamera.hevc")
	expect("all there, no driver camera recorded", two, true)
	expect("the comma has deleted its start", onComma(1, "fcamera.hevc", "ecamera.hevc"), true)
	expect("a camera is missing", onComma(2, "fcamera.hevc", "ecamera.hevc", "dcamera.hevc"), false)
	expect("the comma has more", onComma(3, "fcamera.hevc", "ecamera.hevc"), false)
	make1("wide", 2, 80, audioRenderVer)
	expect("different lengths", two, false)
	make1("wide", 2, 40, "1")
	expect("old sound", two, false)
	expect("old sound, but they're all there is", nil, true)

	// Being asked again doesn't mean making them again, whether or not there is an extra video to make.
	for _, k := range []string{"WITH_COMBINED", "WITH_360", "WITH_VERTICAL"} {
		t.Setenv(k, "0")
	}
	if s := reuseFinished(route, "", 0); s != stamp {
		t.Errorf("made again: %q", s)
	}
	t.Setenv("WITH_COMBINED", "1")
	if s := reuseFinished(route, "", 0); s != stamp || strings.Contains(s, "/") {
		t.Errorf("got %q", s)
	}
}
