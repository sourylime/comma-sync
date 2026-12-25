package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// extra is one of the optional videos made from a drive's individual ones.
type extra struct {
	kind   string // combined, 360 (and 180), vertical
	spec   string // the kind and its arrangement: a different one is a different video
	what   string // for people, with the arrangement
	name   string // for people, in progress and errors
	render func(ctx context.Context, outdir, stamp, suffix string, pg *progressGroup) error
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
			"combined (" + strings.Join(roles, ", ") + ")", "combined video", combineVideo})
	}
	if get("WITH_360") == "1" {
		v, q := vrViewFor(get("VR_VIEW")), vrQualityFor(get("VR_QUALITY"))
		out = append(out, extra{"360", "360 " + v.id + " " + q.id, v.what + " in " + q.id + " quality", v.name,
			func(ctx context.Context, outdir, stamp, suffix string, pg *progressGroup) error {
				return v.render(ctx, q, outdir, stamp, suffix, pg)
			}})
	}
	if get("WITH_VERTICAL") == "1" {
		pos := "bottom"
		if get("VERTICAL_DRIVER_POS") == "top" {
			pos = "top"
		}
		out = append(out, extra{"vertical", "vertical " + pos, "vertical (driver cam " + pos + ")", "vertical video", verticalVideo})
	}
	return out
}

// errExtraStopped: an extra video was given up on purpose, because of a switched setting.
var errExtraStopped = errors.New("stopped because the settings changed")

// renderExtras makes the given extra videos from a drive's individual ones. Each is
// attempted even if another fails; failures are returned so the drive isn't marked done
// (the error event naming the output has already gone out).
//
// They render AT THE SAME TIME. The Mac's media engine is the limit for each, and two
// encodes in parallel finish sooner than one after the other: measured on a 5-minute
// drive, vertical+combined 76 s -> 60 s and all three 140 s -> 116 s, with identical
// quality. Each writes its own .part; one failing does not stop the others.
// EXTRAS_PARALLEL=0 renders them one after another, as before.
//
// Settings can change meanwhile. An extra that is no longer wanted is stopped, and all of
// them are when putOff says that something else goes first now. Those come back in stopped;
// they are neither made nor failed.
func renderExtras(todo []extra, outdir, stamp, suffix string, putOff func(next plan) bool) (stopped []extra, err error) {
	if len(todo) == 0 {
		return nil, nil
	}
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
