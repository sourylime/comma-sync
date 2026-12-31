package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// jsonProgress is set by the --json flag; when true, sync/restitch emit one JSON
// object per line (for GUIs). Otherwise human-friendly text.
var jsonProgress bool

// curRoute is the drive being processed right now. The extra-output renderers only get
// (outdir, stamp), but the UIs key their per-drive rows by route, so they tag their
// progress events with this instead of guessing.
var curRoute string

// eventsToStderr sends every event to stderr instead of stdout. The query commands set
// it (list, discover, update-check): their stdout must carry nothing but their answer,
// because the apps decode that output whole — a single log line in front of it (a
// re-dated stamp, say) and the app reads zero drives.
var eventsToStderr bool

// eventOverride replaces the event output (tests). Guarded by writeMu.
var eventOverride io.Writer

func eventOut() io.Writer {
	if eventOverride != nil {
		return eventOverride
	}
	if eventsToStderr {
		return os.Stderr
	}
	return os.Stdout
}

// Events leave through ONE writer goroutine fed by a buffered channel.
//
// This is not decoration. Writing to stdout blocks when the reading UI falls behind and
// the pipe fills — and with several extras rendering at once (and the indexer's two scans)
// that is reachable. The previous version held a mutex across that write, so one slow
// reader froze every producer, mid-drive, with the bars stopped where they stood.
//
// So: producers hand the event over and carry on. Progress is disposable — if the queue
// is full it is dropped, because a stale percentage is worth nothing and stalling real
// work to deliver it is worth less than nothing. Everything else (log lines, drive
// boundaries, errors, completion) is kept.
var (
	evCh     chan ProgressEvent
	evDone   chan struct{}
	evOnce   sync.Once
	evMu     sync.RWMutex // read-held to hand an event over, write-held only to close
	evClosed bool

	// Progress is also rate-limited per stream. A frame-count pass over a 48-segment
	// drive fires an event per file; nothing on screen can use them faster than this.
	progMu   sync.Mutex
	progLast = map[string]time.Time{}
)

const progressInterval = 100 * time.Millisecond

func startEmitter() {
	evCh = make(chan ProgressEvent, 512)
	evDone = make(chan struct{})
	go func() {
		defer close(evDone)
		for e := range evCh {
			writeEvent(e)
		}
	}()
}

// flushEvents drains anything still queued before the process exits, so a run never ends
// with its last lines unwritten. Anything emitted afterwards is written inline rather
// than handed to a queue that is no longer being served.
func flushEvents() {
	evMu.Lock()
	defer evMu.Unlock()
	if evCh == nil || evClosed {
		return
	}
	evClosed = true
	close(evCh)
	<-evDone
}

func emit(e ProgressEvent) {
	evOnce.Do(startEmitter)
	evMu.RLock()
	defer evMu.RUnlock()
	if evClosed {
		writeEvent(e)
		return
	}

	if e.Type == "progress" {
		// Always let a completion through; thin out the rest.
		if e.Percent < 99.9 {
			// Keyed on the stream (phase + drive), never the message: render messages carry
			// changing percentages, which made every one a new key — the map grew for the
			// whole render and those events were never thinned at all.
			key := e.Phase + "\x00" + e.Route
			progMu.Lock()
			last, seen := progLast[key]
			if seen && time.Since(last) < progressInterval {
				progMu.Unlock()
				return
			}
			progLast[key] = time.Now()
			progMu.Unlock()
		}
		select {
		case evCh <- e:
		default: // queue full: drop it rather than stall the work behind it
		}
		return
	}
	if e.Type == "side" && e.Message != "" { // a percentage, too; that it is over has to arrive
		select {
		case evCh <- e:
		default:
		}
		return
	}
	// Everything else is worth waiting a moment for — but only a moment. These are
	// emitted from worker pools too, and a reader that has stopped taking events must
	// cost us a log line, never the run.
	select {
	case evCh <- e:
	case <-time.After(5 * time.Second):
	}
}

// writeMu keeps the inline writes (after flushEvents) from interleaving.
var writeMu sync.Mutex

func writeEvent(e ProgressEvent) {
	writeMu.Lock()
	defer writeMu.Unlock()
	out := eventOut()
	if jsonProgress {
		b, _ := json.Marshal(e)
		fmt.Fprintln(out, string(b))
		return
	}
	switch e.Type {
	case "log", "done", "plan", "phasedone":
		fmt.Fprintln(out, e.Message)
	case "drive":
		fmt.Fprintln(out, "==> "+e.Message)
	case "progress":
		fmt.Fprintf(out, "\r      %s %3.0f%%        ", e.Phase, e.Percent)
		if e.Percent >= 100 {
			fmt.Fprintln(out)
		}
	case "error":
		fmt.Fprintln(os.Stderr, "!! "+e.Message)
	}
}

// progressGroup merges the progress of several renders running at once into ONE
// stream, so the UI's single render bar shows them together ("extras: vertical 42% ·
// combined 37%") instead of flipping between them. A nil group means "report directly".
type progressGroup struct {
	mu      sync.Mutex
	route   string
	title   string
	order   []string
	pct     map[string]float64
	lastOut time.Time
}

func newProgressGroup(route, title string, labels []string) *progressGroup {
	g := &progressGroup{route: route, title: title, pct: map[string]float64{}}
	for _, l := range labels {
		g.order = append(g.order, l)
		g.pct[l] = 0
	}
	return g
}

// update records one member's percent and emits the merged view at most ~5 times a
// second (and always when a member finishes).
func (g *progressGroup) update(label string, pct float64) {
	g.mu.Lock()
	if !slices.Contains(g.order, label) {
		g.mu.Unlock()
		return // dropped
	}
	g.pct[label] = pct
	if pct < 100 && time.Since(g.lastOut) < 200*time.Millisecond {
		g.mu.Unlock()
		return
	}
	g.lastOut = time.Now()
	sum := 0.0
	parts := make([]string, 0, len(g.order))
	for _, l := range g.order {
		sum += g.pct[l]
		parts = append(parts, fmt.Sprintf("%s %.0f%%", strings.TrimSuffix(l, " video"), g.pct[l]))
	}
	mean := sum / float64(len(g.order))
	msg := g.title + ": " + strings.Join(parts, " · ")
	g.mu.Unlock()
	if mean > 99.5 {
		mean = 99.5 // 100 is for the caller to announce
	}
	emit(ProgressEvent{Type: "progress", Route: g.route, Phase: "render", Percent: mean, Message: msg})
}

// drop takes a member that was stopped out of the average.
func (g *progressGroup) drop(label string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.order = slices.DeleteFunc(g.order, func(l string) bool { return l == label })
}

// stepTimer reports how long a stage of the stitch took. "It felt slower than it used
// to" is impossible to act on from a log that never says; short steps stay quiet so the
// log only gains a line where there's actually time to account for.
func stepTimer(name string) func() {
	start := time.Now()
	return func() {
		if d := time.Since(start); d >= 3*time.Second {
			logf("      (%s took %s)", name, d.Round(100*time.Millisecond))
		}
	}
}

func logf(format string, a ...any) {
	emit(ProgressEvent{Type: "log", Message: fmt.Sprintf(format, a...)})
}
