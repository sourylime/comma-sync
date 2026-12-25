package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// mp4CommentTag returns the value after `prefix` in an MP4's `comment` metadata tag —
// we stamp per-camera videos with "csync-segs=N" and combined videos with
// "csync-layout=..." — or ("", false) if it isn't there.
func mp4CommentTag(path, prefix string) (string, bool) {
	v, ok := readVideoFacts(path)
	comment := v.comment
	if !ok {
		out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format_tags=comment",
			"-of", "default=nk=1:nw=1", path).Output()
		if err != nil {
			return "", false
		}
		comment = string(out)
	}
	// The comment may carry several ";"-separated fields (e.g.
	// "csync-vertical=bottom;csync-render=2"); match any of them. A single-field
	// comment written by an older version still works.
	for _, f := range strings.Split(strings.TrimSpace(comment), ";") {
		if f = strings.TrimSpace(f); strings.HasPrefix(f, prefix) {
			return strings.TrimPrefix(f, prefix), true
		}
	}
	return "", false
}

// individualSegs returns the segment count a per-camera video was stitched from (its
// "csync-segs=N" tag), or -1 if untagged. Lets a reuse check notice that a drive has
// since had more segments downloaded, so a stale/partial output gets re-stitched
// instead of reused.
func individualSegs(path string) int {
	if v, ok := mp4CommentTag(path, "csync-segs="); ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return -1
}

// individualAudioCurrent reports whether a per-camera video's audio was built by the
// CURRENT audio code. Files from an older version are re-stitched rather than reused,
// so an audio fix actually reaches drives that were already processed.
func individualAudioCurrent(path string) bool {
	v, _ := mp4CommentTag(path, "csync-audio=")
	return v == audioRenderVer
}

// outputFresh reports whether the output at `out` exists and is at least as new as
// every input — used so a combined or 360/180 video is rebuilt when its source per-camera
// videos have been re-stitched (e.g. after more chunks were downloaded).
func outputFresh(out string, inputs []string) bool {
	oi, err := os.Stat(out)
	if err != nil {
		return false
	}
	for _, in := range inputs {
		if ii, err := os.Stat(in); err == nil && ii.ModTime().After(oi.ModTime()) {
			return false
		}
	}
	return true
}

// stitchedOutputsOK verifies a route's stitched per-camera videos actually exist, are
// playable, and were built from every segment currently on disk. This is the gate for
// deleting raw chunks: chunks are only removed once the outputs they'd be needed to
// re-create are confirmed present and complete.
func stitchedOutputsOK(route string) bool {
	ok, _ := stitchedOutputsStatus(route)
	return ok
}

// stitchedOutputsStatus reports whether EVERY output this drive should have is present
// and playable, and names the first thing missing.
//
// This is the gate for deleting raw chunks, so it must cover the extra outputs too, not
// just the per-camera videos. The extra renderers report failure by logging and
// returning, so a combined, 360/180 or vertical video that failed to render is otherwise invisible
// here — and the chunks needed to make it would be deleted while the video the user
// asked for does not exist.
func stitchedOutputsStatus(route string) (bool, string) {
	segs := localSegs(route)
	if len(segs) == 0 {
		return false, "no chunks"
	}
	if !localRouteLooksComplete(route) {
		return false, "part of the footage (not every chunk is here and verified)"
	}
	cams := camerasOf(segs)
	if len(cams) == 0 {
		return false, "no camera files"
	}
	stamp := routeStamp(route, segs)
	outdir := filepath.Join(rootDir(), stamp)
	for _, cam := range cams {
		p := filepath.Join(outdir, stamp+"__"+labelFor(cam)+".mp4")
		if !mp4OK(p) || individualSegs(p) != len(segs) {
			return false, labelFor(cam) + " video"
		}
	}
	return extrasPresent(outdir, stamp)
}

// extrasPresent checks the optional outputs the user switched on. An output that cannot
// apply to this drive (a 360 video needs all three cameras; a vertical needs wide + driver)
// is not counted as missing.
func extrasPresent(outdir, stamp string) (bool, string) {
	has := func(lbl string) bool {
		return mp4OK(filepath.Join(outdir, stamp+"__"+lbl+".mp4"))
	}
	if withCombined() {
		if roles := combinedRoles(outdir, stamp, ""); len(roles) >= 2 {
			layout := strings.Join(roles, ",")
			found := false
			ms, _ := filepath.Glob(filepath.Join(outdir, stamp+"__combined*.mp4"))
			for _, m := range ms {
				if combinedLayoutTag(m) == layout && mp4OK(m) {
					found = true
					break
				}
			}
			if !found {
				return false, "combined video"
			}
		}
	}
	if v, _ := vrChoice(); with360() && !has(v.label) {
		possible := true
		for _, c := range v.cams {
			possible = possible && has(c)
		}
		if possible {
			return false, v.name
		}
	}
	if withVertical() && has("wide") && has("driver") {
		pos := verticalDriverPos()
		found := false
		ms, _ := filepath.Glob(filepath.Join(outdir, stamp+"__vertical*.mp4"))
		for _, m := range ms {
			if v, ok := mp4CommentTag(m, "csync-vertical="); ok && v == pos && mp4OK(m) {
				found = true
				break
			}
		}
		if !found {
			return false, "vertical video"
		}
	}
	return true, ""
}

// localRouteLooksComplete is the offline completeness heuristic, used only when the
// comma can't be reached to confirm against it. A mid-transfer drop leaves the last
// segment missing some cameras (or a gap in the segment numbering), so we require:
// at least one segment, contiguous segment numbers, and every segment carrying the
// same non-empty set of camera .hevc files with no zero-byte files. The online path
// verifies file-for-file against the device instead (see pullRoute).
//
// A chunk whose verification record (sidecar.go) no longer matches it — changed size or
// time since it was proven — fails the check: it has to be checked again. Chunks with no
// record (downloaded by older versions) are judged as before.
//
// Segments downloaded by this version also record which cameras the comma had (the
// sidecar's Expected list): there, every expected camera must be present. Only segments
// without that record fall back to "the same cameras as the other segments".
func localRouteLooksComplete(route string) bool {
	segs := localSegs(route) // sorted ascending by segment number
	if len(segs) == 0 {
		return false
	}
	var want map[string]bool
	for i, s := range segs {
		if i > 0 && segNum(segs[i]) != segNum(segs[i-1])+1 {
			return false // gap in the segment numbering
		}
		cams := map[string]bool{}
		sidecarMu.Lock()
		expected := readSidecar(filepath.Join(chunksDir(), s)).Expected
		sidecarMu.Unlock()
		files, _ := os.ReadDir(filepath.Join(chunksDir(), s))
		for _, f := range files {
			if !strings.HasSuffix(f.Name(), ".hevc") {
				continue
			}
			info, err := f.Info()
			if err != nil || info.Size() == 0 {
				return false
			}
			if trustOf(filepath.Join(chunksDir(), s, f.Name())) == chunkChanged {
				return false
			}
			cams[f.Name()] = true
		}
		if len(expected) > 0 {
			for _, e := range expected {
				if !cams[e] {
					return false // the comma had it, it never arrived
				}
			}
			continue
		}
		if len(cams) == 0 {
			return false
		}
		if want == nil {
			want = cams
			continue
		}
		if len(cams) != len(want) {
			return false
		}
		for c := range want {
			if !cams[c] {
				return false
			}
		}
	}
	return true
}
