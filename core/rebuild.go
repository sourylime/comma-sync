package main

import (
	"path/filepath"
	"regexp"
)

// stampDirRe matches an output folder named for a drive's recording start
// (YYYY-MM-DD_HH-MM-SS) — the folders listStitched scans.
var stampDirRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}$`)

// knownCamLabels are the standard per-camera output labels. The derived outputs
// (combined, 360/180, vertical) use other labels, so matching only these picks out exactly
// the individual camera videos we can rebuild from.
var knownCamLabels = []string{"road", "wide", "driver"}

// stitchedCameras returns which per-camera videos (base name, no collision suffix) are
// present and playable in a drive's output folder — i.e. the individual angles we can
// rebuild derived outputs from even when the raw chunks are gone.
func stitchedCameras(stamp string) []string {
	outdir := filepath.Join(rootDir(), stamp)
	var cams []string
	for _, lbl := range knownCamLabels {
		if mp4OK(filepath.Join(outdir, stamp+"__"+lbl+".mp4")) {
			cams = append(cams, lbl)
		}
	}
	return cams
}

// listStitched lives in indexcache.go: it now remembers what it learns about each video.
