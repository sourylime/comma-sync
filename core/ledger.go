package main

import (
	"bufio"
	"os"
	"strings"
)

// The ledger (.processed_routes) records routes already stitched, so they're never
// re-downloaded or re-stitched. Same file/format the bash script uses: one route per
// line.
//
// A drive processed with only some cameras chosen gets "<route> cameras=road,wide", so
// that choosing another camera later makes Sync New go back for just that camera's files
// (the ones already here are verified and skipped). A bare route — every line written by
// older versions — means all three cameras.

// ledgerCams parses one ledger line into its route and recorded camera labels.
func ledgerCams(line string) (string, map[string]bool) {
	route, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
	cams := map[string]bool{}
	if v, ok := strings.CutPrefix(strings.TrimSpace(rest), "cameras="); ok {
		for _, l := range strings.Split(v, ",") {
			cams[strings.TrimSpace(l)] = true
		}
	} else {
		for _, c := range allCameras {
			cams[labelFor(c)] = true
		}
	}
	return route, cams
}

// ledgerHas reports whether the route was processed with at least the cameras now chosen.
func ledgerHas(route string) bool {
	f, err := os.Open(ledgerPath())
	if err != nil {
		return false
	}
	defer f.Close()
	want := wantedLabels()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		r, cams := ledgerCams(sc.Text())
		if r != route {
			continue
		}
		covered := true
		for _, l := range want {
			if !cams[l] {
				covered = false
				break
			}
		}
		if covered {
			return true
		}
	}
	return false
}

func ledgerAdd(route string) {
	if ledgerHas(route) {
		return
	}
	_ = os.MkdirAll(rootDir(), 0o755)
	f, err := os.OpenFile(ledgerPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	line := route
	if want := wantedLabels(); len(want) < len(allCameras) {
		line += " cameras=" + strings.Join(want, ",")
	}
	_, _ = f.WriteString(line + "\n")
}
