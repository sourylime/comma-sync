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

	downloads, extras int // how many drives had their turn at each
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
	turn     int             // its number among the drives getting extra videos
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

// next is what to do now, under the given settings.
func (w *syncRun) next(p plan) (step, *drive) {
	downloads := len(w.toDownload) > 0
	// Unless they were put off, a drive's extra videos come right after its own. Drives done
	// before an extra was switched on wait for the end: going back would hold up the rest.
	if d := w.last; d != nil && !p.extrasLast && !(p.allFirst && downloads) && len(d.lacks(p)) > 0 {
		return stepExtras, d
	}
	if downloads && (p.allFirst || len(w.toStitch) == 0) {
		return stepDownload, nil
	}
	if len(w.toStitch) > 0 {
		return stepStitch, nil
	}
	for _, d := range w.drives {
		if len(d.lacks(p)) > 0 {
			return stepExtras, d
		}
	}
	return stepOver, nil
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
		switch s, d := w.next(p); s {
		case stepDownload:
			w.downloadNext()
		case stepStitch:
			w.stitchNext()
		case stepExtras:
			w.makeExtras(d, p)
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
	w.downloads++
	driveStep("download", "downloading", r, w.downloads, w.downloads+len(w.toDownload))
	keepConns(len(w.toDownload) > 0)
	moved, err := w.download(r)
	switch {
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
	driveStep("stitch", "stitching", r, n, n+len(w.toStitch)+len(w.toDownload)+w.expected)
	at, err := stitchVideos(r, w.keep)
	if err != nil {
		emit(ProgressEvent{Type: "error", Route: r, Message: err.Error()})
		return
	}
	w.last = &drive{stitched: at, tried: map[string]bool{}}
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

func (w *syncRun) makeExtras(d *drive, p plan) {
	curRoute = d.route
	todo := d.lacks(p)
	present, _ := extrasPresent(d.outdir, d.stamp)
	if p.extrasLast || d != w.last {
		if !w.saidVideos && !present {
			w.saidVideos = true
			videosDone(len(w.drives), len(w.stitching))
		}
		if d.turn == 0 {
			w.extras++
			d.turn = w.extras
		}
		total := w.extras
		for _, o := range w.drives {
			if o.turn == 0 && len(o.lacks(p)) > 0 {
				total++
			}
		}
		driveStep("extras", "making the extra videos for", d.route, d.turn, total)
	}
	if !present {
		if err := d.roomForExtras(); err != nil {
			for _, x := range todo {
				d.tried[x.kind] = true
			}
			d.failed = true
			emit(ProgressEvent{Type: "error", Route: d.route, Message: err.Error()})
			return
		}
	}
	stopped, err := renderExtras(todo, d.outdir, d.stamp, "", func(next plan) bool {
		s, _ := w.next(next)
		return s != stepExtras
	})
	for _, x := range todo {
		d.tried[x.kind] = true
	}
	for _, x := range stopped {
		delete(d.tried, x.kind)
	}
	if err != nil {
		d.failed = true
		emit(ProgressEvent{Type: "error", Route: d.route, Message: err.Error()})
	}
}

// roomForExtras checks there is space for a drive's extra videos, going by its length.
func (d *drive) roomForExtras() error {
	for _, l := range knownCamLabels {
		if secs := mp4Duration(filepath.Join(d.outdir, d.stamp+"__"+l+".mp4")); secs > 0 {
			return enoughSpace(d.outdir, extrasBytes(int(secs/60)+1), "for the extra videos of "+d.stamp)
		}
	}
	return nil
}

// videosDone announces that every drive can be watched and only extra videos are left.
func videosDone(n, total int) {
	emit(ProgressEvent{Type: "phasedone", Phase: "videos", Index: n, Total: total,
		Message: fmt.Sprintf("==> %d drive(s) ready to watch. Making the extra videos now.", n)})
}
