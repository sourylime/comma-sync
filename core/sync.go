package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"time"
)

// beginPlan publishes the size of the run before the first byte moves, so a UI can show the
// total straight away instead of inferring it as drives trickle past: Sync New is given no
// list, the core finds the drives. bytes is roughly how much it will download, if known.
func beginPlan(drives int, bytes int64) {
	emit(ProgressEvent{Type: "plan", Total: drives, TotalBytes: bytes,
		Message: fmt.Sprintf("==> %d drive(s) to process", drives)})
}

// driveStep announces one drive's turn. The phase matters because a drive can come round
// more than once — to transfer, to stitch, to make its extra videos — and a bare "Drive 3 of
// 7" reappearing would look like the run had gone backwards. It also lets a UI count the
// right thing: while everything is transferring nothing is stitched yet, so a "done" tally
// would sit at zero and read as stuck.
func driveStep(phase, doing, route string, index, total int) {
	emit(ProgressEvent{Type: "drive", Route: route, Index: index, Total: total, Phase: phase,
		Message: fmt.Sprintf("Drive %d of %d — %s %s", index, total, doing, route)})
}

// transfersDone announces that the transfer part of the run is over — got of total drives
// arrived — so the apps can say so (a notification) before the long render starts.
func transfersDone(got, total int) {
	if total == 0 {
		return
	}
	msg := fmt.Sprintf("==> Transfers done: %d of %d drive(s) downloaded", got, total)
	emit(ProgressEvent{Type: "phasedone", Phase: "download", Index: got, Total: total, Message: msg})
}

// syncNewestFirst: SYNC_ORDER_BY=newest makes Sync New take the most recent drive first
// (to watch the latest drive soonest); the default is oldest first.
func syncNewestFirst() bool { return os.Getenv("SYNC_ORDER_BY") == "newest" }

// atRiskFirst (default on; AT_RISK_FIRST=0 turns it off) puts drives the comma is about
// to delete ahead of everything else, whichever order was chosen.
func atRiskFirst() bool { return os.Getenv("AT_RISK_FIRST") != "0" }

// orderDrives sorts the drives Sync New will download: oldest or newest first, with the
// drives the comma will soon delete ahead of the rest.
func orderDrives(ds []Drive) {
	newest := syncNewestFirst()
	sort.SliceStable(ds, func(i, j int) bool {
		if atRiskFirst() && ds[i].DeleteSoon != ds[j].DeleteSoon {
			return ds[i].DeleteSoon
		}
		if newest {
			return ds[i].Stamp > ds[j].Stamp
		}
		return ds[i].Stamp < ds[j].Stamp
	})
}

// wantedKB is about how much of a drive a download of the chosen cameras (and the mic
// track, with audio on) moves.
func wantedKB(d Drive) int64 {
	if d.CameraSizesKB == nil {
		return d.SizeKB
	}
	var kb int64
	for _, l := range wantedLabels() {
		kb += d.CameraSizesKB[l]
	}
	if withAudio() {
		kb += d.CameraSizesKB["audio"]
	}
	return kb
}

// localPending lists drives already here that still need stitching, in the chosen sync
// order, skipping any already accounted for so a drive never comes round twice in one run.
// Drives with only a part downloaded are left out, and named when say is set.
func localPending(counted []string, say bool) []string {
	var out []string
	for _, r := range localRoutes() {
		if slices.Contains(counted, r) || ledgerHas(r) {
			continue
		}
		if !localRouteLooksComplete(r) {
			if say {
				logf("==> Skipping %s: only partially downloaded — re-run with the comma connected to finish it.", r)
			}
			continue
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := routeStamp(out[i], localSegs(out[i])), routeStamp(out[j], localSegs(out[j]))
		if syncNewestFirst() {
			return a > b
		}
		return a < b
	})
	return out
}

// cmdSync is the default flow: find the comma, download each new drive (resiliently,
// with reconnect), and stitch it ONLY once its download is verified complete — a
// partially transferred drive is left for the next run, never stitched or marked done.
func cmdSync() error {
	defer keepAwake()()
	sweepStaleTemps()

	w := &syncRun{}
	var sizes int64
	host, port, cleanup, err := target()
	if err != nil {
		logf("Could not reach the comma (%v) — stitching complete local drives only.", err)
	} else {
		defer cleanup()
		c, derr := dial(host, port, 10*time.Second)
		if derr != nil {
			logf("Could not connect (%v) — stitching complete local drives only.", derr)
		} else {
			defer c.Close()
			logf("==> Comma found at %s", host)

			// Settle the whole job before starting it. Drives that get skipped (already
			// synced, or still recording) are filtered out here, so the total is the number
			// actually being worked on rather than everything on the comma.
			reportLink(c)
			var pick []Drive
			for _, d := range listDeviceWith(c) {
				if ledgerHas(d.Route) {
					continue
				}
				if skipLatest() && minAgeSecs() > 0 {
					newest := d.newest // from the listing; asked separately only if it lacked it
					if newest == 0 {
						newest = remoteNewestMtime(c, d.Route)
					}
					if newest > 0 && time.Now().Unix()-newest < minAgeSecs() {
						logf("==> Skipping %s: still recording (re-run later).", d.Route)
						continue
					}
				}
				pick = append(pick, d)
			}
			orderDrives(pick)
			for _, d := range pick {
				w.toDownload = append(w.toDownload, d.Route)
				sizes += wantedKB(d) * 1024
			}
			if len(pick) > 0 && pick[0].DeleteSoon && atRiskFirst() {
				logf("==> The comma is nearly full and will delete its oldest drives soon — downloading those first.")
			}
			w.download = func(r string) (bool, error) {
				if commaGone.Load() {
					// Unplugged mid-run: the rest can't download now. They stay unsynced, so
					// the next Sync New picks them up; what did arrive is still rendered.
					logf("==> Skipping %s for now — the comma is disconnected.", r)
					return false, errSkipped
				}
				// The listing connection is reused for the transfer while it stays healthy.
				if e := pullRouteResilient(r, host, port, c, nil); e != nil {
					return false, fmt.Errorf("download didn't finish — left for the next run: %w", e)
				}
				return true, nil
			}
		}
	}

	// Complete, unprocessed drives already here are part of the same run, so they count.
	// They are stitched after the ones that are downloading; so is whatever else has become
	// complete by then. Partially downloaded drives are never stitched half-finished.
	fromComma := slices.Clone(w.toDownload)
	w.expected = len(localPending(fromComma, false))
	beginPlan(len(fromComma)+w.expected, sizes)
	if syncAllFirst() && len(fromComma) > 0 {
		logf("==> Downloading every new drive first; stitching starts after the transfers.")
	}
	w.leftovers = func() []string {
		return localPending(slices.Concat(w.toStitch, w.stitching), true)
	}
	w.mend = mendMaps
	w.do()
	emit(ProgressEvent{Type: "done", Message: "Done. Stitched drives are in: " + rootDir()})
	return nil
}

// maybeCleanChunks deletes a route's raw chunks only when CLEAN_RAW is on AND the
// stitched outputs are verified present/playable/complete — so the originals are never
// thrown away before the videos that replace them are confirmed to exist.
func maybeCleanChunks(route string) {
	if !cleanRaw() || len(localSegs(route)) == 0 {
		return
	}
	if ok, missing := stitchedOutputsStatus(route); !ok {
		logf("      KEEPING raw chunks for %s — %s is missing, so they'd be needed to make it", route, missing)
		return
	}
	removeRouteChunks(route)
	logf("      raw chunks deleted for %s (every requested output verified)", route)
}

// cmdBatch processes several drives in ONE run so the core controls the ordering.
// With "download all first" (the default) it does every transfer before any stitching
// — the point being to finish pulling off the comma while it's reachable. Otherwise it
// downloads and stitches each drive in turn. Either can be switched mid-run (run.go).
// Emits a "routedone" event per finished drive so the UIs can mark rows without needing one
// process per drive.
func cmdBatch(routes []string) error {
	defer keepAwake()()
	sweepStaleTemps()
	if len(routes) == 0 {
		return fmt.Errorf("no drives given")
	}

	// What there is of these drives is learned all at once, and the comma is only looked for when there
	// may be something to get from it: a drive of which just the finished videos are left has nothing.
	checking()
	stamps := loadStamps()
	readAhead(stampsOf(routes, stamps))
	host, port := "", 0
	reachErr := errors.New("it wasn't needed")
	if slices.ContainsFunc(routes, func(r string) bool { return !onlyVideosLeft(r) }) {
		if h, p, cl, err := target(); err == nil {
			host, port, reachErr = h, p, nil
			defer cl()
		} else {
			reachErr = err
		}
	}
	// With --skip-synced (Download All), drives already synced with the cameras chosen
	// now are passed over instead of being re-rendered.
	if skipSynced {
		var todo []string
		for _, r := range routes {
			if ledgerHas(r) {
				logf("==> %s is already synced — skipping it (Re-stitch makes the extra videos it doesn't have yet)", r)
				emit(ProgressEvent{Type: "routedone", Route: r})
				continue
			}
			todo = append(todo, r)
		}
		routes = todo
		if len(routes) == 0 {
			mendMaps()
			emit(ProgressEvent{Type: "done", Message: "Nothing to do — every drive given is already synced."})
			return nil
		}
	}

	w := &syncRun{toDownload: routes, finished: map[string]string{}}
	w.reuse = func(r string) string {
		if onlyVideosLeft(r) {
			return r
		}
		return reuseFinished(r, host, port)
	}
	w.complete = func(r string) bool { return host == "" && localRouteLooksComplete(r) }
	w.download = func(r string) (bool, error) {
		here := localRouteLooksComplete(r)
		var checkErr error
		if host != "" {
			onDev, e := fetchFromComma(r, host, port)
			if onDev {
				if e != nil && !localRouteLooksComplete(r) {
					return false, fmt.Errorf("download didn't finish: %w", e)
				}
				return !here, nil
			}
			checkErr = e
		} else {
			checkErr = reachErr
		}
		if localRouteLooksComplete(r) {
			return false, nil // already fully downloaded
		}
		if len(stitchedCameras(r)) > 0 {
			return false, nil // only the stitched videos remain — nothing to fetch; rebuild uses them
		}
		if commaGone.Load() {
			return false, fmt.Errorf("download didn't finish: the comma disconnected before this drive finished — left for the next sync")
		}
		if checkErr != nil {
			return false, fmt.Errorf("download didn't finish: couldn't check the comma (%v), and it isn't fully downloaded here", checkErr)
		}
		return false, fmt.Errorf("download didn't finish: not on the comma and not fully downloaded here")
	}
	beginPlan(len(routes), 0)
	toFetch := slices.ContainsFunc(routes, func(r string) bool { return len(stitchedCameras(r)) == 0 && !w.complete(r) })
	if syncAllFirst() && len(routes) > 1 && toFetch {
		logf("==> Downloading all %d drives first; stitching starts after the transfers.", len(routes))
	}
	w.mend = mendMaps
	w.do()
	emit(ProgressEvent{Type: "done", Message: "Done. Stitched drives are in: " + rootDir()})
	return nil
}

// onlyVideosLeft: the drive goes by the name of its folder, as nothing but its finished videos is known.
func onlyVideosLeft(route string) bool {
	return stampDirRe.MatchString(route) && len(localSegs(route)) == 0 && len(stitchedCameras(route)) > 0
}

// stampsOf is the names of these drives' folders, of those that have one.
func stampsOf(routes []string, stamps map[string]string) (out []string) {
	for _, r := range routes {
		if s := stamps[r]; s != "" {
			out = append(out, s)
		} else if stampDirRe.MatchString(r) {
			out = append(out, r)
		}
	}
	return out
}

// cmdDownload fetches one drive's chunks (resiliently, verified complete) WITHOUT
// stitching — the UIs use it to run a batch in two phases when "download all first"
// is on: every drive transfers while the comma is reachable, then the restitches run.
func cmdDownload(route string) error {
	defer keepAwake()()
	sweepStaleTemps()

	if host, port, cleanup, err := target(); err == nil {
		defer cleanup()
		logf("==> Downloading %s", route)
		if onDev, e := fetchFromComma(route, host, port); onDev && e != nil && !localRouteLooksComplete(route) {
			return fmt.Errorf("couldn't finish downloading %s: %w", route, e)
		}
	}
	if len(localSegs(route)) == 0 {
		if len(stitchedCameras(route)) > 0 {
			emit(ProgressEvent{Type: "log", Route: route, Message: "==> " + route + " has stitched videos only — nothing to download"})
			return nil
		}
		return fmt.Errorf("no local chunks for %s and the comma isn't reachable", route)
	}
	if !localRouteLooksComplete(route) {
		return fmt.Errorf("%s is only partially downloaded — connect the comma and try again", route)
	}
	emit(ProgressEvent{Type: "log", Route: route, Message: "==> " + route + " downloaded — stitching runs after all transfers"})
	return nil
}

// cmdRestitch makes what a drive doesn't have yet. It first tries to (re)fetch from the comma to fill
// any gaps — this is what lets a partially-synced drive recover instead of being stuck.
// It refuses to stitch a drive that's still incomplete and can't be finished, rather
// than silently producing a partial output.
func cmdRestitch(route string) error {
	defer keepAwake()()
	sweepStaleTemps()

	if host, port, cleanup, err := target(); err == nil {
		defer cleanup()
		if stamp := reuseFinished(route, host, port); stamp != "" {
			beginPlan(1, 0)
			w := &syncRun{toStitch: []string{route}, finished: map[string]string{route: stamp}}
			w.do()
			emit(ProgressEvent{Type: "done", Message: "Done. Output in: " + rootDir()})
			return nil
		}
		logf("==> Checking %s against the comma…", route)
		if onDev, e := fetchFromComma(route, host, port); onDev && e != nil && !localRouteLooksComplete(route) {
			return fmt.Errorf("couldn't finish downloading %s from the comma: %w", route, e)
		}
	}

	if len(localSegs(route)) == 0 {
		// No chunks and not on the comma — but if the stitched per-camera videos survive
		// in the output folder, rebuild the derived outputs from them.
		if len(stitchedCameras(route)) > 0 {
			if err := stitchRoute(route); err != nil {
				return err
			}
			emit(ProgressEvent{Type: "done", Message: "Rebuilt from stitched videos. Output in: " + rootDir()})
			return nil
		}
		return fmt.Errorf("no local chunks for %s and the comma isn't reachable", route)
	}
	if !localRouteLooksComplete(route) {
		return fmt.Errorf("%s is only partially downloaded and the comma isn't reachable to finish it — connect and try again", route)
	}
	if err := stitchRoute(route); err != nil {
		return err
	}
	ledgerAdd(route)
	emit(ProgressEvent{Type: "done", Message: "Re-sync complete. Output in: " + rootDir()})
	return nil
}
