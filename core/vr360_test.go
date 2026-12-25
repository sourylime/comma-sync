package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// tinyVideo makes a two-second video, or skips the test where there is no ffmpeg.
func tinyVideo(t *testing.T, path string) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s=192x120:r=20:d=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", path).CombinedOutput()
	if err != nil {
		t.Skipf("this ffmpeg can't make a test video: %s", out)
	}
}

func decoded(t *testing.T, path string) []byte {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-f", "md5", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("doesn't play: %s", out)
	}
	return out
}

func TestSphericalMetadata(t *testing.T) {
	for _, half := range []bool{false, true} {
		p := filepath.Join(t.TempDir(), "x.mp4")
		tinyVideo(t, p)
		before := decoded(t, p)
		if err := addSpherical(p, half); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, decoded(t, p)) {
			t.Errorf("half %v: the picture changed", half)
		}
		out, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
			"-show_entries", "stream_side_data=projection,bound_left,bound_right,bound_top,bound_bottom",
			"-of", "default=nw=1", p).Output()
		got := string(out)
		if !strings.Contains(got, "equirectangular") {
			t.Errorf("half %v: not recognised as a VR video: %q", half, got)
		}
		// Half of the sphere is missing: a quarter on the left and a quarter on the right.
		if tiled := strings.Contains(got, "tiled equirectangular"); tiled != half {
			t.Errorf("half %v: %q", half, got)
		}
		if half && (!strings.Contains(got, "bound_top=0") || strings.Contains(got, "bound_left=0")) {
			t.Errorf("the missing part is in the wrong place: %q", got)
		}
	}
}

func TestSphericalNeedsVideo(t *testing.T) {
	for _, b := range [][]byte{nil, mp4Box("free"), mp4Box("moov"), mp4Box("moov", mp4Box("trak"))} {
		if _, err := insertSpherical(b, true); err == nil {
			t.Errorf("%q has no video, but that wasn't noticed", b)
		}
	}
}

func TestVRViews(t *testing.T) {
	if v := vrViewFor(""); v.id != "360" {
		t.Errorf("without a choice it has to stay the 360 video, not %q", v.id)
	}
	if v := vrViewFor("something newer"); v.id != "360" {
		t.Errorf("an unknown view gave %q", v.id)
	}
	labels := map[string]bool{}
	for _, v := range vrViews {
		if labels[v.label] {
			t.Errorf("two views would write %s", v.label)
		}
		labels[v.label] = true
		if v.id != "360" && !strings.HasSuffix(v.label, "_180") {
			t.Errorf("players wouldn't know %s for a 180 video", v.label)
		}
	}

	clearLive(t, "WITH_360=1", "VR_VIEW=wide")
	if got := specs(wantedExtras(os.Getenv)); len(got) != 1 || got[0] != "360 wide best" {
		t.Errorf("got %q", got)
	}
	setLive([]byte(`{"VR_VIEW":"driver"}`))
	if currentPlan(liveEnv).wants("360 wide best") || !currentPlan(liveEnv).wantsKind("360") {
		t.Error("another view is another video of the same kind")
	}
}

func TestVRQualities(t *testing.T) {
	if q := vrQualityFor(""); q.id != "best" {
		t.Errorf("the usual quality is best, not %q", q.id)
	}
	for _, v := range vrViews {
		lastW, lastMbit := 1<<20, 1<<20
		for _, q := range vrQualities { // from the best down
			w, h := v.size(q)
			if (v.id == "360" && w != 2*h) || (v.id != "360" && w != h) || w%4 != 0 || h%4 != 0 {
				t.Errorf("%s in %s quality is %dx%d", v.id, q.id, w, h)
			}
			if w >= lastW || v.mbit(q) >= lastMbit {
				t.Errorf("%s: %s isn't less than the one above it", v.id, q.id)
			}
			lastW, lastMbit = w, v.mbit(q)
			// 36864 blocks of 16x16 is the most H.264 level 5.2 has, and 35651584 pixels the
			// most H.265 level 6 has.
			if (!q.hevc && w*h > 36864*256) || w*h > 35651584 {
				t.Errorf("%s in %s quality is more than headsets can play: %dx%d", v.id, q.id, w, h)
			}
		}
	}
	clearLive(t, "WITH_360=1")
	setLive([]byte(`{"VR_QUALITY":"low"}`))
	if s := specs(currentPlan(liveEnv).extras); len(s) != 1 || s[0] != "360 360 low" {
		t.Errorf("got %q", s)
	}
}

// A view only counts as missing when the drive has the cameras for it.
func TestVRViewCompleteness(t *testing.T) {
	for _, c := range []struct{ view, cams, missing string }{
		{"360", "road wide driver", "360 video"},
		{"360", "road wide", ""},
		{"driver", "driver", "180 video"},
		{"driver", "road wide", ""},
		{"wide", "wide", "180 video"},
		{"wide-road", "wide driver", ""},
		{"wide-road", "road wide", "180 video"},
		{"wide-road", "road wide wide_road_180", ""},
		{"wide", "road wide wide_road_180", "180 video"},
	} {
		clearLive(t, "WITH_360=1", "VR_VIEW="+c.view)
		dir := t.TempDir()
		for _, l := range strings.Fields(c.cams) {
			tinyVideo(t, filepath.Join(dir, "x__"+l+".mp4"))
		}
		ok, what := extrasPresent(dir, "x")
		if ok != (c.missing == "") || what != c.missing {
			t.Errorf("%s with %s: %v, %q", c.view, c.cams, ok, what)
		}
	}
}
