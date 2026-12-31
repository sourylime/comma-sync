package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// When the car is switched off, the comma can leave an empty sound file in a drive's very last
// segment. The drive was then listed as "no audio", with sound in every other segment and in its
// finished videos.
func TestDriveSoundWithAnEmptyLastSegment(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	made := t.TempDir()
	sound, silent := filepath.Join(made, "sound.ts"), filepath.Join(made, "silent.ts")
	video := []string{"-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=20:duration=3"}
	enc := []string{"-c:v", "libx264", "-preset", "ultrafast", "-f", "mpegts"}
	for path, extra := range map[string][]string{
		sound:  {"-f", "lavfi", "-i", "sine=duration=3", "-c:a", "aac"},
		silent: nil,
	} {
		args := append(append(append(append([]string{}, video...), extra...), enc...), path)
		if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v\n%s", err, out)
		}
	}
	read := func(p string) []byte {
		b, err := os.ReadFile(p)
		must(t, err)
		return b
	}
	heard, mute, junk := read(sound), read(silent), make([]byte, 40000)

	chunks := t.TempDir()
	t.Setenv("ROOT", t.TempDir())
	t.Setenv("CHUNKS_DIR", chunks)
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	yes, no := true, false
	drives := []struct {
		route, what string
		segs        [][]byte
		want        *bool
	}{
		{"0000beef--fakeroute1", "sound, then an empty file", [][]byte{heard, heard, {}}, &yes},
		{"0000beef--fakeroute2", "sound, then files that can't be read", [][]byte{heard, junk, {}}, &yes},
		{"0000beef--fakeroute3", "no sound, then an empty file", [][]byte{mute, mute, {}}, &no},
		{"0000beef--fakeroute4", "nothing but empty files", [][]byte{{}, {}}, nil},
		{"0000beef--fakeroute5", "sound all the way", [][]byte{heard, heard}, &yes},
	}
	for _, d := range drives {
		for i, b := range d.segs {
			seg := filepath.Join(chunks, d.route+"--"+string(rune('0'+i)))
			must(t, os.Mkdir(seg, 0o755))
			must(t, os.WriteFile(filepath.Join(seg, "fcamera.hevc"), make([]byte, 5000), 0o644))
			must(t, os.WriteFile(filepath.Join(seg, "qcamera.ts"), b, 0o644))
			age(t, seg)
		}
	}
	say := func(b *bool) string {
		if b == nil {
			return "unknown"
		}
		return map[bool]string{true: "audio", false: "no audio"}[*b]
	}
	for _, scan := range []string{"first scan", "second scan, from what it remembers"} {
		got := map[string]*bool{}
		for _, d := range listLocal() {
			got[d.Route] = d.HasAudio
		}
		for _, d := range drives {
			if say(got[d.route]) != say(d.want) {
				t.Errorf("%s: %s: listed as %q, want %q", scan, d.what, say(got[d.route]), say(d.want))
			}
		}
	}
}

// A finished video with sound settles it, whatever the chunks seem to say. One without doesn't:
// it may have been made with the microphone switched off.
func TestFinishedVideoSettlesDriveSound(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		what              string
		chunks, done, out *bool
	}{
		{"chunks unknown, video with sound", nil, &yes, &yes},
		{"chunks say no, video with sound", &no, &yes, &yes},
		{"chunks with sound, video without", &yes, &no, &yes},
		{"chunks unknown, video without", nil, &no, nil},
	} {
		const stamp = "2026-01-02_03-04-05"
		got := mergeDrives(nil, []Drive{{Route: "0000beef--fakeroute1", Stamp: stamp, HasAudio: tc.chunks}},
			[]Drive{{Route: stamp, Stamp: stamp, HasAudio: tc.done}})
		if len(got) != 1 || (got[0].HasAudio == nil) != (tc.out == nil) || tc.out != nil && *got[0].HasAudio != *tc.out {
			t.Errorf("%s: %+v", tc.what, got)
		}
	}
}
