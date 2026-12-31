package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// extra is one of the optional videos made from a drive's individual ones.
type extra struct {
	kind   string  // combined, 360 (and 180), vertical
	spec   string  // the kind and its arrangement: a different one is a different video
	what   string  // for people, with the arrangement
	name   string  // for people, in progress and errors
	cost   float64 // how long a second of driving takes, compared with the vertical one (measured on a Mac)
	render func(ctx context.Context, outdir, stamp, suffix string, pg *progressGroup) error
	cams   []string // whose videos it is made from, those that there are
}

// there says that nothing has to be made of this extra video for a drive, and why: it is up to date, or
// the drive doesn't have the cameras for it. By the same rules as what makes it.
func (x extra) there(outdir, stamp string) (why string, yes bool) {
	at := func(label string) string { return filepath.Join(outdir, stamp+"__"+label+".mp4") }
	var inputs []string
	for _, c := range x.cams {
		if mp4OK(at(c)) {
			inputs = append(inputs, at(c))
		}
	}
	fresh := false
	switch x.kind {
	case "combined":
		roles := combinedRoles(outdir, stamp, "")
		if len(roles) < 2 {
			return "needs two cameras", true
		}
		_, fresh = combinedThere(outdir, stamp, strings.Join(roles, ","), inputs)
	case "vertical":
		if !mp4OK(at("wide")) || !mp4OK(at("driver")) {
			return "needs the wide and driver cameras", true
		}
		_, fresh = verticalThere(outdir, stamp, verticalDriverPos(), inputs)
	case "360":
		v, q := vrChoice()
		if len(inputs) < len(v.cams) {
			return "needs " + strings.Join(v.cams, " + "), true
		}
		if w, h := v.size(q); q.hevc && hevcEncoder(w, h) == nil {
			q = vrQualityFor("standard")
		}
		_, h := v.size(q)
		out := at(v.label)
		fresh = mp4OK(out) && outputFresh(out, inputs) && videoHeight(out) >= h
	}
	return "there already", fresh
}

// wantedExtras is what is switched on, read through get so that a run can also look at
// changes that haven't taken effect yet (liveEnv).
func wantedExtras(get func(string) string) []extra {
	or := func(k, d string) string {
		if v := get(k); v != "" {
			return v
		}
		return d
	}
	var out []extra
	if get("WITH_COMBINED") == "1" {
		roles := []string{or("PRIMARY_CAM", "road"), or("SECONDARY_CAM", "wide")}
		if t := or("TERTIARY_CAM", "driver"); t != "none" {
			roles = append(roles, t)
		}
		out = append(out, extra{"combined", "combined " + strings.Join(roles, ","),
			"combined (" + strings.Join(roles, ", ") + ")", "combined video", 1.07, combineVideo, roles})
	}
	if get("WITH_360") == "1" {
		v, q := vrViewFor(get("VR_VIEW")), vrQualityFor(get("VR_QUALITY"))
		out = append(out, extra{"360", "360 " + v.id + " " + q.id, v.what + " in " + q.id + " quality", v.name, q.cost(),
			func(ctx context.Context, outdir, stamp, suffix string, pg *progressGroup) error {
				return v.render(ctx, q, outdir, stamp, suffix, pg)
			}, v.cams})
	}
	if get("WITH_VERTICAL") == "1" {
		pos := "bottom"
		if get("VERTICAL_DRIVER_POS") == "top" {
			pos = "top"
		}
		out = append(out, extra{"vertical", "vertical " + pos, "vertical (driver cam " + pos + ")", "vertical video", 1, verticalVideo, knownCamLabels[:]})
	}
	return out
}

// errExtraStopped: an extra video was given up on purpose, because of a switched setting.
var errExtraStopped = errors.New("stopped because the settings changed")

// renderExtras makes the given extra videos from a drive's individual ones. Each is
// attempted even if another fails; failures are returned so the drive isn't marked done
// (the error event naming the output has already gone out).
//
// They are made one after another, the quickest first, so that the first is there as soon as
// it can be. Making them at the same time (EXTRAS_PARALLEL=1) keeps every one waiting for the
// longest and gains nothing: a 45-second drive took 56 s that way with the best 360 video and
// 50 s this way, with the vertical one ready after 3. Each writes its own .part; one failing
// does not stop the others.
//
// Settings can change meanwhile. An extra that is no longer wanted is stopped, and all of
// them are when putOff says that something else goes first now. Those come back in stopped;
// they are neither made nor failed.
func renderExtras(todo []extra, outdir, stamp, suffix string, putOff func(next plan) bool) (stopped []extra, err error) {
	if len(todo) == 0 {
		return nil, nil
	}
	todo = slices.Clone(todo)
	slices.SortStableFunc(todo, func(a, b extra) int { return cmp.Compare(a.cost, b.cost) })
	logf("      video encoder: %s", hwEncodeLabel())
	var pg *progressGroup
	if len(todo) > 1 && extrasParallel() {
		var names []string
		for _, x := range todo {
			names = append(names, x.name)
		}
		pg = newProgressGroup(curRoute, "extras", names)
	}

	ctx := make([]context.Context, len(todo))
	stop := make([]context.CancelFunc, len(todo))
	for i := range todo {
		ctx[i], stop[i] = context.WithCancel(context.Background())
		defer stop[i]()
	}
	over, gone := make(chan struct{}), make(chan struct{})
	defer func() { close(over); <-gone }()
	go func() {
		defer close(gone)
		for {
			select {
			case <-over:
				return
			case <-time.After(250 * time.Millisecond):
			}
			if !liveSettled() {
				continue
			}
			next := currentPlan(liveEnv)
			later := putOff != nil && putOff(next)
			for i, x := range todo {
				switch {
				case ctx[i].Err() != nil:
				case !next.wants(x.spec):
					if next.wantsKind(x.kind) {
						logf("==> Starting the %s over with its new arrangement", x.name)
					} else {
						logf("==> Not making the %s: it was switched off", x.name)
					}
					stop[i]()
				case later:
					logf("==> Leaving the %s for later: other drives go first now", x.name)
					stop[i]()
				}
			}
		}
	}()

	result := make([]error, len(todo))
	one := func(i int) {
		x := todo[i]
		if result[i] = ctx[i].Err(); result[i] == nil {
			for sameOnItsWay(outdir, x.name) && waitSent(ctx[i]) { // in another arrangement: it takes the next free name
			}
			t := stepTimer("the " + x.name)
			result[i] = x.render(ctx[i], outdir, stamp, suffix, pg)
			t()
		}
		if ctx[i].Err() != nil && result[i] != nil {
			result[i] = errExtraStopped // whatever it says went wrong, stopping it did it
		}
		stop[i]()
		if pg != nil {
			if result[i] == errExtraStopped {
				pg.drop(x.name)
			} else {
				pg.update(x.name, 100) // finished, skipped or failed: it no longer holds the bar back
			}
		}
	}
	if pg != nil {
		var wg sync.WaitGroup
		for i := range todo {
			wg.Add(1)
			go func() {
				defer wg.Done()
				one(i)
			}()
		}
		wg.Wait()
	} else {
		for i := range todo {
			one(i)
		}
	}
	var failed []string
	for i, x := range todo {
		switch {
		case result[i] == errExtraStopped:
			stopped = append(stopped, x)
		case result[i] != nil:
			failed = append(failed, x.name)
		}
	}
	if len(failed) > 0 {
		err = fmt.Errorf("%s failed for %s", strings.Join(failed, " and "), stamp)
	}
	return stopped, err
}
