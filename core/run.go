package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// syncRun is the work of one sync: drives to download, drives to stitch, and the extra videos
// that go with them. What comes next is decided one step at a time, from the settings as
// they are at that moment (live.go), so switching one changes what the rest of the run does.
type syncRun struct {
	toDownload []string
	toStitch   []string // here and complete, not stitched yet
	drives     []*drive // stitched in this run, in that order
	last       *drive   // the newest of those
	stitching  []string // every drive whose turn to be stitched has come, whatever came of it

	// download makes a drive complete on this computer. moved is whether it came from the
	// comma just now, rather than being here already.
	download func(route string) (moved bool, err error)
	// leftovers names more drives to stitch. It is asked once, when the downloads are over;
	// expected is how many there were at the start.
	leftovers func() []string
	expected  int
	// keep: individual videos that are there and up to date are not made again.
	keep bool
	// reuse says whether a drive's finished individual videos will do, so that nothing has to be
	// downloaded: the name of their folder, or nothing.
	reuse func(route string) (stamp string)
	// finished: drives to use the finished individual videos of, and the name of their folder.
	finished map[string]string

	downloads, extras int // how many drives were downloaded, how many extra videos had their turn
	moved, missed     int // how the downloads went
	saidVideos        bool
}

// drive is one whose individual videos are done.
type drive struct {
	stitched
	tried    map[string]bool // kinds of extra video this run made, or tried to
	failed   bool            // one of them couldn't be made: the next run tries again
	ready    bool            // announced as ready to watch
	finished bool            // everything asked for is there, and written down as synced
	room     bool            // checked that its extra videos fit
	secs     float64         // how long it is
}

// lacks is the extra videos still to make for a drive.
func (d *drive) lacks(p plan) []extra {
	var out []extra
	for _, x := range p.extras {
		if !d.tried[x.kind] {
			out = append(out, x)
		}
	}
	return out
}

// errSkipped: nothing went wrong and nothing was done; what there is to say has been said.
var errSkipped = errors.New("skipped")

type step int

const (
	stepOver step = iota
	stepDownload
	stepStitch
	stepExtras
)

// next is what to do now, under the given settings, and for extra videos which ones.
func (w *syncRun) next(p plan) (step, *drive, []extra) {
	downloads := len(w.toDownload) > 0
	// Unless they were put off, a drive's extra videos come right after its own. Drives done
	// before an extra was switched on wait for the end: going back would hold up the rest.
	if d := w.last; d != nil && !p.extrasLast && !(p.allFirst && downloads) && len(d.lacks(p)) > 0 {
		return stepExtras, d, d.lacks(p)
	}
	if downloads && (p.allFirst || len(w.toStitch) == 0) {
		return stepDownload, nil, nil
	}
	if len(w.toStitch) > 0 {
		return stepStitch, nil, nil
	}
	// At the end they are made one at a time, the quickest of them all first, so that there is
	// something to watch as soon as there can be and the longest holds up nothing.
	var first *drive
	var todo []extra
	var least float64
	for _, d := range w.drives {
		for _, x := range d.lacks(p) {
			if t := max(d.secs, 1) * x.cost; first == nil || t < least {
				first, todo, least = d, []extra{x}, t
			}
		}
	}
	if first != nil {
		return stepExtras, first, todo
	}
	return stepOver, nil, nil
}

func (w *syncRun) do() {
	for {
		applyLive()
		if len(w.toDownload) == 0 && w.leftovers != nil {
			w.toStitch = append(w.toStitch, w.leftovers()...)
			w.leftovers, w.expected = nil, 0
		}
		p := currentPlan(os.Getenv)
		for _, d := range w.drives {
			w.settle(d, p)
		}
		switch s, d, todo := w.next(p); s {
		case stepDownload:
			w.downloadNext()
		case stepStitch:
			w.stitchNext()
		case stepExtras:
			w.makeExtras(d, todo, p)
		default:
			return
		}
	}
}

func pop(list *[]string) string {
	first := (*list)[0]
	*list = (*list)[1:]
	return first
}

func (w *syncRun) downloadNext() {
	r := pop(&w.toDownload)
	curRoute = r
	keepConns(len(w.toDownload) > 0)
	var moved bool
	var err error
	stamp := ""
	if w.reuse != nil {
		stamp = w.reuse(r)
	}
	if stamp == "" {
		w.downloads++
		driveStep("download", "downloading", r, w.downloads, w.downloads+len(w.toDownload))
		moved, err = w.download(r)
	}
	switch {
	case stamp != "":
		w.finished[r] = stamp
		w.toStitch = append(w.toStitch, r)
	case err == nil:
		emit(ProgressEvent{Type: "routedone", Route: r, Phase: "download"})
		w.toStitch = append(w.toStitch, r)
		if moved {
			w.moved++
		}
	case errors.Is(err, errSkipped):
		w.missed++
	default: // never stitch a partial drive
		w.missed++
		emit(ProgressEvent{Type: "error", Route: r, Message: err.Error()})
	}
	if len(w.toDownload) == 0 {
		closeParked()
		transfersDone(w.moved, w.moved+w.missed)
	}
}

func (w *syncRun) stitchNext() {
	r := pop(&w.toStitch)
	w.stitching = append(w.stitching, r)
	n := len(w.stitching)
	stamp, finished := w.finished[r]
	doing := "stitching"
	if finished {
		doing = "making new videos from the finished ones of"
	}
	driveStep("stitch", doing, r, n, n+len(w.toStitch)+len(w.toDownload)+w.expected)
	var at stitched
	var err error
	if finished {
		at = stitched{route: r, outdir: filepath.Join(rootDir(), stamp), stamp: stamp, reused: true}
		makeTrip(nil, at.outdir, stamp)
	} else {
		at, err = stitchVideos(r, w.keep)
	}
	if err != nil {
		emit(ProgressEvent{Type: "error", Route: r, Message: err.Error()})
		return
	}
	w.last = &drive{stitched: at, tried: map[string]bool{}, secs: at.length()}
	w.drives = append(w.drives, w.last)
}

// settle writes a drive down as synced once nothing it should have is missing, and until
// then says that it can be watched already.
func (w *syncRun) settle(d *drive, p plan) {
	if d.failed {
		return
	}
	if len(d.lacks(p)) > 0 {
		d.finished = false // an extra was switched on after it was done: it comes round again
		if !d.ready {
			d.ready = true
			emit(ProgressEvent{Type: "routedone", Route: d.route, Phase: "videos"})
		}
		return
	}
	if d.finished {
		return
	}
	d.finished, d.ready = true, true
	ledgerAdd(d.route)
	maybeCleanChunks(d.route)
	emit(ProgressEvent{Type: "routedone", Route: d.route})
}

func (w *syncRun) makeExtras(d *drive, todo []extra, p plan) {
	curRoute = d.route
	present, _ := extrasPresent(d.outdir, d.stamp)
	if p.extrasLast || d != w.last {
		if !w.saidVideos && !present {
			w.saidVideos = true
			made := 0
			for _, o := range w.drives {
				if !o.reused {
					made++
				}
			}
			videosDone(made, len(w.stitching))
		}
		total := w.extras
		for _, o := range w.drives {
			total += len(o.lacks(p))
		}
		w.extras++
		emit(ProgressEvent{Type: "drive", Route: d.route, Index: w.extras, Total: total, Phase: "extras",
			Message: fmt.Sprintf("Extra video %d of %d — the %s of %s", w.extras, total, todo[0].name, d.stamp)})
	}
	if !present && !d.room {
		d.room = true
		if err := d.roomForExtras(); err != nil {
			for _, x := range d.lacks(p) {
				d.tried[x.kind] = true
			}
			d.failed = true
			emit(ProgressEvent{Type: "error", Route: d.route, Message: err.Error()})
			return
		}
	}
	stopped, err := renderExtras(todo, d.outdir, d.stamp, "", func(next plan) bool {
		s, _, _ := w.next(next)
		return s != stepExtras
	})
	for _, x := range todo {
		d.tried[x.kind] = true
	}
	for _, x := range stopped {
		delete(d.tried, x.kind)
		w.extras = max(0, w.extras-1)
	}
	if err != nil {
		d.failed = true
		emit(ProgressEvent{Type: "error", Route: d.route, Message: err.Error()})
	}
}

// roomForExtras checks there is space for a drive's extra videos, going by its length.
func (d *drive) roomForExtras() error {
	if d.secs == 0 {
		return nil
	}
	return enoughSpace(d.outdir, extrasBytes(int(d.secs/60)+1), "for the extra videos of "+d.stamp)
}

// length is how many seconds a drive's videos last. 0: there are none that can be read.
func (at stitched) length() float64 {
	for _, l := range knownCamLabels {
		if secs := mp4Duration(filepath.Join(at.outdir, at.stamp+"__"+l+".mp4")); secs > 0 {
			return secs
		}
	}
	return 0
}

// videosDone announces that every drive can be watched and only extra videos are left. n is how
// many got their individual videos in this run: ones that had them already are no news.
func videosDone(n, total int) {
	said := "==> Making the extra videos now, from the videos that were there already."
	if n > 0 {
		said = fmt.Sprintf("==> %d drive(s) ready to watch. Making the extra videos now.", n)
	}
	emit(ProgressEvent{Type: "phasedone", Phase: "videos", Index: n, Total: total, Message: said})
}
