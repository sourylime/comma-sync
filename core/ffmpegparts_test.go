package main

import (
	"cmp"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The ffmpeg inside the Windows installers, the AppImage and the .rpm has only what the engine uses. This
// notices when the engine begins to use something that isn't on the lists in gui/build-ffmpeg.sh.
func TestIncludedFFmpegHasTheParts(t *testing.T) {
	b, err := os.ReadFile("../gui/build-ffmpeg.sh")
	if err != nil {
		t.Skip("not in the repository")
	}
	has := map[string]map[string]bool{}
	for _, m := range regexp.MustCompile(`--enable-(encoder|muxer|filter|bsf)=([a-z0-9_,]+)`).FindAllStringSubmatch(string(b), -1) {
		if has[m[1]] == nil {
			has[m[1]] = map[string]bool{}
		}
		for _, n := range strings.Split(m[2], ",") {
			has[m[1]][n] = true
		}
	}
	// How the engine names them on the command line, and what there is on other systems only.
	elsewhere := regexp.MustCompile(`videotoolbox|vaapi|_nvenc$`)
	muxers := map[string]string{"s16le": "pcm_s16le"}
	files, _ := filepath.Glob("*.go")
	n := 0
	need := func(file, kind, name string) {
		if n++; !has[kind][name] && !elsewhere.MatchString(name) {
			t.Errorf("%s uses the %s %q, which gui/build-ffmpeg.sh leaves out", file, kind, name)
		}
	}
	codec := regexp.MustCompile(`"-c(?::[va])?", *"([a-z0-9_]+)"`)
	format := regexp.MustCompile(`"-f", *"([a-z0-9_]+)", *(?:[^"]|"-"|"pipe:1")`)
	// A filter comes after a pad's name, a comma or a semicolon, or begins the text, and has a value.
	filter := regexp.MustCompile("(?:%(?:\\[\\d+\\])?s|[\\];,\"`])([a-z][a-z0-9_]*)=")
	other := map[string]bool{"creator": true, "comment": true, "default": true, "format_tags": true, "stream": true, "frame": true, "packet": true, "csv": true,
		"bytes": true, "share": true, "cameras": true, "bframes": true, "out_time_ms": true, "out_time_us": true, "progress": true}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		must(t, err)
		text := string(b)
		if !strings.Contains(text, `"ffmpeg"`) && !strings.Contains(text, "-filter_complex") && !strings.Contains(text, "runFFmpeg") {
			continue
		}
		for _, m := range codec.FindAllStringSubmatch(text, -1) {
			if m[1] != "copy" {
				need(f, "encoder", m[1])
			}
		}
		for _, m := range format.FindAllStringSubmatch(text, -1) {
			if name := cmp.Or(muxers[m[1]], m[1]); name != "lavfi" {
				need(f, "muxer", name)
			}
		}
		for _, m := range filter.FindAllStringSubmatch(text, -1) {
			if !other[m[1]] {
				need(f, "filter", m[1])
			}
		}
	}
	if n < 30 {
		t.Errorf("only %d uses found: this test doesn't look where it should", n)
	}
}
