package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// Settings that can be switched while a run is under way.
//
// With LIVE_SETTINGS=1 the app writes one line of JSON to our standard input whenever one of
// these changes: {"WITH_360":"1","EXTRAS_LAST":"0"}. What it sends is put aside and only
// takes effect between two steps (applyLive), so a drive that is halfway through never sees
// a setting change under it. The one thing that reacts sooner is an extra video being made:
// it stops if it was just switched off, or if something else is now to go first (renderExtras).
var liveKeys = map[string]bool{
	"SYNC_ORDER": true, "EXTRAS_LAST": true, "CLEAN_RAW": true,
	"WITH_COMBINED": true, "PRIMARY_CAM": true, "SECONDARY_CAM": true, "TERTIARY_CAM": true,
	"WITH_360": true, "VR_VIEW": true, "VR_QUALITY": true, "WITH_VERTICAL": true, "VERTICAL_DRIVER_POS": true, "EXTRAS_CODEC": true,
}

var live struct {
	mu      sync.Mutex
	next    map[string]string // sent, not in effect yet
	changed time.Time         // when the last of them arrived
}

// liveSettle is how long a change has to stand before a video being made is stopped for it,
// so that a click by mistake, taken back at once, costs nothing.
var liveSettle = 3 * time.Second

// readLiveSettings takes changes until the app closes our standard input.
func readLiveSettings(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 64*1024)
	for sc.Scan() {
		setLive(sc.Bytes())
	}
	_, _ = io.Copy(io.Discard, r) // an over-long line ends the scanner; the end still matters
}

func setLive(line []byte) {
	var sent map[string]string
	if json.Unmarshal(line, &sent) != nil {
		return
	}
	before := currentPlan(liveEnv)
	live.mu.Lock()
	for k, v := range sent {
		if !liveKeys[k] {
			continue
		}
		cur, waiting := live.next[k]
		if !waiting {
			cur = os.Getenv(k)
		}
		if cur == v {
			continue
		}
		if live.next == nil {
			live.next = map[string]string{}
		}
		live.next[k] = v
		live.changed = time.Now()
	}
	live.mu.Unlock()
	for _, s := range currentPlan(liveEnv).changesFrom(before) {
		logf("==> %s", s)
	}
}

// liveEnv reads a setting as it will be once the changes that are waiting take effect.
func liveEnv(k string) string {
	live.mu.Lock()
	defer live.mu.Unlock()
	if v, ok := live.next[k]; ok {
		return v
	}
	return os.Getenv(k)
}

// liveSettled is true while changes are waiting that nobody has touched for a moment.
func liveSettled() bool {
	live.mu.Lock()
	defer live.mu.Unlock()
	return len(live.next) > 0 && time.Since(live.changed) >= liveSettle
}

// applyLive puts the waiting changes into effect. Only the run itself calls it, between
// steps, when nothing is reading the settings.
func applyLive() {
	live.mu.Lock()
	defer live.mu.Unlock()
	for k, v := range live.next {
		_ = os.Setenv(k, v)
	}
	live.next = nil
}

// plan is what the switchable settings come to.
type plan struct {
	allFirst   bool    // download every drive before stitching any
	extrasLast bool    // make the extra videos once every drive's own videos are done
	cleanRaw   bool    // delete raw chunks once everything asked for is there
	codec      string  // h264, h265 or auto; one that is there or being made isn't made again for it
	extras     []extra // the extra videos to make
}

func currentPlan(get func(string) string) plan {
	return plan{
		allFirst:   get("SYNC_ORDER") != "per-drive",
		extrasLast: get("EXTRAS_LAST") != "0",
		cleanRaw:   get("CLEAN_RAW") == "1",
		codec:      codecWanted(get),
		extras:     wantedExtras(get),
	}
}

func (p plan) wants(spec string) bool {
	return slices.ContainsFunc(p.extras, func(x extra) bool { return x.spec == spec })
}

// wantsKind is wants for any arrangement.
func (p plan) wantsKind(kind string) bool {
	return slices.ContainsFunc(p.extras, func(x extra) bool { return x.kind == kind })
}

// changesFrom says what is different from an earlier plan, for the log.
func (p plan) changesFrom(old plan) []string {
	var out []string
	pick := func(on bool, yes, no string) {
		if on {
			out = append(out, yes)
		} else {
			out = append(out, no)
		}
	}
	if p.allFirst != old.allFirst {
		pick(p.allFirst, "Switched: every drive downloads first, then they're stitched",
			"Switched: each drive is stitched right after it downloads")
	}
	if p.extrasLast != old.extrasLast {
		pick(p.extrasLast, "Switched: individual videos first, extra videos at the end",
			"Switched: each drive's extra videos are made right after its individual ones")
	}
	names := func(xs []extra) string {
		var n []string
		for _, x := range xs {
			n = append(n, x.what)
		}
		return strings.Join(n, ", ")
	}
	if now := names(p.extras); now != names(old.extras) {
		if now == "" {
			now = "none"
		}
		out = append(out, "Switched: extra videos to make: "+now)
	}
	if p.codec != old.codec {
		out = append(out, "Switched: extra videos from now on are "+map[string]string{"h264": "H.264", "h265": "H.265",
			"auto": "in the format this computer makes faster"}[p.codec])
	}
	if p.cleanRaw != old.cleanRaw {
		pick(p.cleanRaw, "Switched: raw chunks are deleted once a drive's videos are checked",
			"Switched: raw chunks are kept")
	}
	return out
}
