package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Extra videos of drives on a network drive are made on this computer. Made in place, each of them
// reads all the camera videos over the network again, and its index, which goes to the front at the
// end, has the whole new video read back and written a second time; over Wi-Fi that is most of the
// work. So the camera videos are copied here once for all of a drive's extra ones, those are made
// here, and only the finished video goes over. The copies are in the folder for the raw footage and
// don't outlive the run.

const workFolder = "Extra videos in progress"

// workKeepFree is left on the disk before copies of other drives are kept for later.
const workKeepFree = 10 << 30

// workCopy is a camera video that is here, or on its way.
type workCopy struct {
	path string
	size int64
	mod  time.Time // of the original: another one is copied anew
	used time.Time
	got  atomic.Int64
	over chan struct{} // closed when it is here, or failed
	err  error
}

func (c *workCopy) underWay() bool {
	select {
	case <-c.over:
		return false
	default:
		return true
	}
}

var workFree = freeBytes // tests say otherwise

var holdsWork bool // this program is the run that may work there

var work struct {
	mu      sync.Mutex
	copies  map[string]*workCopy // by the original
	active  string               // the drive whose extra video is being made
	next    func()               // begins to copy the drive after it, once this one's videos are here
	stop    context.CancelFunc
	ctx     context.Context
	copying sync.WaitGroup
	shown   atomic.Bool // the main bar is about the copies that are coming in

	sends   []*workSend         // finished videos on their way to the drives' folders, the first under way
	failed  map[string][]string // by drive: those that didn't get there
	waiting atomic.Bool         // the main bar is about these
	telling bool
}

// workSend is a finished video that goes to its place while the next is made.
type workSend struct {
	route, name, part, out string
	size                   int64
	got                    atomic.Int64
	over                   chan struct{}
}

// onNetwork: whether a folder is on a network drive. One that isn't there yet goes by the nearest above it.
func onNetwork(path string) bool {
	for p := path; ; {
		if network, ok := onNetworkAt(p); ok {
			return network
		}
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		p = up
	}
}

func workDir() string { return filepath.Join(chunksDir(), workFolder) }

func workPath(original string) string {
	return filepath.Join(workDir(), filepath.Base(filepath.Dir(original)), filepath.Base(original))
}

// worksHere: whether a drive's extra videos are made on this computer and copied over.
// EXTRAS_LOCAL=0 or 1 decides it.
func worksHere(outdir string) bool {
	switch os.Getenv("EXTRAS_LOCAL") {
	case "0":
		return false
	case "1":
		return true
	}
	return onNetwork(outdir) && !onNetwork(chunksDir())
}

// workInputs gives copies on this computer of the videos an extra one is made from, and says that it
// is to be made here too. When that isn't wanted, or there's no room, it is the originals and false.
// size is about how large the new video gets.
func workInputs(ctx context.Context, inputs []string, size int64, pg *progressGroup) (use []string, here bool, err error) {
	if len(inputs) == 0 || !worksHere(filepath.Dir(inputs[0])) {
		return inputs, false, nil
	}
	var copies []*workCopy
	var room bool
	for {
		work.mu.Lock()
		work.active = filepath.Dir(inputs[0])
		copies, room, err = workFetch(inputs, size, true)
		work.mu.Unlock()
		if err != nil {
			return nil, false, err
		}
		if room || !waitSent(ctx) { // a finished video that has gone over leaves some
			break
		}
	}
	work.mu.Lock()
	next := work.next
	work.next = nil
	work.mu.Unlock()
	if !room {
		logf("      there isn't enough room in %s to work there, so this one is made in the drive's own folder, which takes longer", chunksDir())
		return inputs, false, nil
	}
	var all int64
	for _, c := range copies {
		all += c.size
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for i, c := range copies {
		for c.underWay() {
			var got int64
			for _, o := range copies {
				got += o.got.Load()
			}
			workStep(pg, got, all, "Copying the videos to this computer")
			work.shown.Store(true)
			select {
			case <-c.over:
			case <-tick.C:
			case <-ctx.Done():
				work.shown.Store(false)
				return nil, false, ctx.Err()
			}
		}
		work.shown.Store(false)
		if c.err != nil {
			return nil, false, fmt.Errorf("%s couldn't be copied to this computer: %w", filepath.Base(inputs[i]), c.err)
		}
		use = append(use, c.path)
	}
	if next != nil {
		next()
	}
	return use, true, nil
}

// workAhead begins to copy the videos the next drive needs while the one before it is worked on, if
// there is plenty of room.
func workAhead(inputs []string) {
	if len(inputs) == 0 || !worksHere(filepath.Dir(inputs[0])) {
		return
	}
	work.mu.Lock()
	defer work.mu.Unlock()
	_, _, _ = workFetch(inputs, 0, false) // what goes wrong is said when they are needed
}

// workFetch begins to copy those of the videos that aren't here yet; the lock is held. room is false
// when there isn't enough for them. Only for the drive that is up now others make way.
func workFetch(inputs []string, size int64, now bool) (copies []*workCopy, room bool, err error) {
	if work.copies == nil {
		work.copies = map[string]*workCopy{}
	}
	if work.ctx == nil {
		work.ctx, work.stop = context.WithCancel(context.Background())
	}
	type todo struct {
		from string
		c    *workCopy
	}
	var missing []todo
	var bytes int64
	for _, p := range inputs {
		fi, err := os.Stat(p)
		if err != nil {
			return nil, false, err
		}
		c := work.copies[p]
		if c != nil && c.size == fi.Size() && c.mod.Equal(fi.ModTime()) && (c.underWay() || c.err == nil && fileExists(c.path)) {
			c.used = time.Now()
		} else {
			c = &workCopy{path: workPath(p), size: fi.Size(), mod: fi.ModTime(), used: time.Now(), over: make(chan struct{})}
			missing = append(missing, todo{p, c})
			bytes += c.size
		}
		copies = append(copies, c)
	}
	if !workRoom(inputs, bytes+size, now) {
		return nil, false, nil
	}
	if len(missing) == 0 {
		return copies, true, nil
	}
	for _, m := range missing {
		work.copies[m.from] = m.c
	}
	ctx := work.ctx
	ahead := 4
	if !now {
		ahead = 1 // the drive that is up may have to ask for something meanwhile
	}
	workTell()
	work.copying.Go(func() {
		for _, m := range missing {
			if m.c.err = os.MkdirAll(filepath.Dir(m.c.path), 0o755); m.c.err == nil {
				m.c.err = copyAcross(ctx, m.from, m.c.path, ahead, func(n int64) { m.c.got.Add(n) })
			}
			close(m.c.over)
		}
	})
	return copies, true, nil
}

// workRoom says whether there is room for so many bytes, and for the drive that is up now makes some by
// giving up copies that aren't needed, the longest unused first.
func workRoom(needed []string, bytes int64, now bool) bool {
	for {
		free, ok := workFree(chunksDir())
		if !ok {
			return true
		}
		oldest := ""
		for p, c := range work.copies {
			if c.underWay() {
				free -= c.size - c.got.Load() // it is still going to take this
			} else if !slices.Contains(needed, p) && filepath.Dir(p) != work.active && (oldest == "" || c.used.Before(work.copies[oldest].used)) {
				oldest = p
			}
		}
		if free >= bytes+workKeepFree {
			return true
		}
		if !now {
			return false
		}
		if oldest == "" {
			return free >= bytes+spareBytes
		}
		os.Remove(work.copies[oldest].path)
		delete(work.copies, oldest)
	}
}

func workStep(pg *progressGroup, done, all int64, doing string) {
	if pg == nil {
		emit(ProgressEvent{Type: "progress", Route: curRoute, Phase: "analyze", Percent: share(done, all), Message: doing})
	}
}

// workPart is where a new video is written until it is finished.
func workPart(out string, here bool) string {
	if !here {
		return out + ".part"
	}
	p := workPath(out) + ".part"
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	return p
}

// How long to wait before a finished video that couldn't be copied over is tried again.
var workRetries = []time.Duration{5 * time.Second, 20 * time.Second, time.Minute}

// deliver puts a finished video in its place under its real name. One made here goes over while the
// next is made already; waitSent and unsent say how that went.
func deliver(part, out, name string) error {
	if part == out+".part" {
		if err := os.Rename(part, out); err != nil {
			return err
		}
		tellExtra(curRoute, out)
		return nil
	}
	fi, err := os.Stat(part)
	if err != nil {
		return err
	}
	x := &workSend{route: curRoute, name: name, part: part, out: out, size: fi.Size(), over: make(chan struct{})}
	work.mu.Lock()
	defer work.mu.Unlock()
	if work.ctx == nil {
		work.ctx, work.stop = context.WithCancel(context.Background())
	}
	work.sends = append(work.sends, x)
	workTell()
	if len(work.sends) == 1 {
		ctx := work.ctx
		work.copying.Go(func() { sendAll(ctx) })
	}
	return nil
}

// tellExtra: the apps can show it at once, whatever is still being made.
func tellExtra(route, out string) {
	emit(ProgressEvent{Type: "extra", Route: route, Phase: extraKind(filepath.Base(filepath.Dir(out)), filepath.Base(out))})
}

func sendAll(ctx context.Context) {
	for {
		work.mu.Lock()
		if len(work.sends) == 0 {
			work.mu.Unlock()
			return
		}
		x := work.sends[0]
		work.mu.Unlock()
		err := x.send(ctx)
		os.Remove(x.part)
		os.Remove(filepath.Dir(x.part)) // only if nothing else is in it
		if err != nil && ctx.Err() == nil {
			emit(ProgressEvent{Type: "error", Route: x.route, Message: fmt.Sprintf("the %s couldn't be copied to the drive's folder (%s): %v", x.name, filepath.Base(x.out), err)})
		} else if err == nil {
			logf("      the %s is in its place: %s", x.name, filepath.Base(x.out))
			tellExtra(x.route, x.out)
		}
		work.mu.Lock()
		if err != nil {
			if work.failed == nil {
				work.failed = map[string][]string{}
			}
			dir := filepath.Dir(x.out)
			work.failed[dir] = append(work.failed[dir], x.name)
		}
		last := len(work.sends) == 1
		work.sends = work.sends[1:]
		close(x.over)
		work.mu.Unlock()
		if last {
			return
		}
	}
}

// send copies the video over, and it has to be whole there. A network that is gone for a moment
// doesn't cost the video.
func (x *workSend) send(ctx context.Context) error {
	there := x.out + ".part"
	for try := 0; ; try++ {
		x.got.Store(0)
		err := copyAcross(ctx, x.part, there, 4, func(n int64) { x.got.Add(n) })
		if err == nil {
			err = arrived(x.part, there)
		}
		if err == nil {
			err = os.Rename(there, x.out)
		}
		if err == nil {
			return nil
		}
		os.Remove(there)
		if ctx.Err() != nil || try >= len(workRetries) {
			return err
		}
		logf("      the %s couldn't be copied over (%v) — trying again", x.name, err)
		select {
		case <-time.After(workRetries[try]):
		case <-ctx.Done():
		}
	}
}

// waitSent waits for the finished video that is on its way now. false: there is none, or no waiting for it.
func waitSent(ctx context.Context) bool {
	work.mu.Lock()
	if len(work.sends) == 0 {
		work.mu.Unlock()
		return false
	}
	x := work.sends[0]
	work.mu.Unlock()
	work.waiting.Store(true)
	defer work.waiting.Store(false)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		emit(ProgressEvent{Type: "progress", Route: x.route, Phase: "analyze", Percent: share(x.got.Load(), x.size), Message: x.doing()})
		select {
		case <-x.over:
			return true
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

func (x *workSend) doing() string { return "Copying the finished " + x.name + " over" }

// unsent: how many of a drive's finished videos are still on their way (of all drives with ""), and
// which didn't get there.
func unsent(outdir string) (onTheWay int, failed []string) {
	work.mu.Lock()
	defer work.mu.Unlock()
	for _, x := range work.sends {
		if outdir == "" || filepath.Dir(x.out) == outdir {
			onTheWay++
		}
	}
	return onTheWay, work.failed[outdir]
}

func sameOnItsWay(outdir, name string) bool {
	work.mu.Lock()
	defer work.mu.Unlock()
	return slices.ContainsFunc(work.sends, func(x *workSend) bool { return x.name == name && filepath.Dir(x.out) == outdir })
}

func share(done, all int64) float64 {
	if all <= 0 {
		return 100
	}
	return min(100, float64(done)/float64(all)*100)
}

// workTell says what is copied beside the main work, for a bar of its own, as long as there is
// anything; the lock is held. "side" events: phase out or in, and without a message that one is over.
func workTell() {
	if work.telling {
		return
	}
	work.telling = true
	ctx := work.ctx
	go func() {
		type last struct {
			got  int64
			when time.Time
			rate float64
		}
		was := map[string]*last{}
		for {
			work.mu.Lock()
			now := map[string]ProgressEvent{}
			busy := len(work.sends) > 0
			if busy && !work.waiting.Load() {
				x := work.sends[0]
				e := ProgressEvent{Type: "side", Route: x.route, Phase: "out", DoneBytes: x.got.Load(), TotalBytes: x.size, Message: x.doing()}
				if n := len(work.sends) - 1; n > 0 {
					e.Message += fmt.Sprintf(" (%d more after it)", n)
				}
				now["out"] = e
			}
			var got, all int64
			for p, c := range work.copies {
				if c.underWay() {
					busy = true
				}
				if filepath.Dir(p) != work.active {
					got, all = got+c.got.Load(), all+c.size
				}
			}
			if all > got && !work.shown.Load() {
				now["in"] = ProgressEvent{Type: "side", Phase: "in", DoneBytes: got, TotalBytes: all, Message: "Copying the next drive's videos to this computer"}
			}
			if !busy || ctx.Err() != nil {
				now, work.telling = nil, false
			}
			work.mu.Unlock()
			for _, k := range []string{"out", "in"} {
				e, on := now[k]
				l := was[k]
				switch {
				case on && (l == nil || e.DoneBytes < l.got):
					was[k] = &last{got: e.DoneBytes, when: time.Now()}
				case on:
					if d := time.Since(l.when).Seconds(); d >= 2 {
						r := float64(e.DoneBytes-l.got) / 1e6 / d
						if l.rate > 0 {
							r = 0.5*l.rate + 0.5*r
						}
						l.got, l.when, l.rate = e.DoneBytes, time.Now(), r
					}
					e.RateMBps = l.rate
				case l != nil:
					delete(was, k)
					emit(ProgressEvent{Type: "side", Phase: k})
				}
				if on {
					e.Percent = share(e.DoneBytes, e.TotalBytes)
					emit(e)
				}
			}
			if now == nil {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
	}()
}

// arrived says what is wrong with a copy, if anything: it has to be as long as the original, playable,
// and the same in pieces from all over it, read from the drive and not from this computer's memory.
// Reading all of it back would take as long as copying it.
func arrived(from, to string) error {
	a, err := os.Open(from)
	if err != nil {
		return err
	}
	defer a.Close()
	b, err := os.Open(to)
	if err != nil {
		return err
	}
	defer b.Close()
	noCache(b)
	fa, err := a.Stat()
	if err != nil {
		return err
	}
	fb, err := b.Stat()
	if err != nil {
		return err
	}
	if fa.Size() != fb.Size() {
		return fmt.Errorf("%d of %d bytes arrived", fb.Size(), fa.Size())
	}
	const pieces, long = 32, 1 << 20
	x, y := make([]byte, long), make([]byte, long)
	for i := range int64(pieces) {
		at := max(0, fa.Size()-long) * i / (pieces - 1) // the first is the beginning, the last the end
		n, err := a.ReadAt(x, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		m, err := b.ReadAt(y, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if !bytes.Equal(x[:n], y[:m]) {
			return errors.New("the copy is different from the original")
		}
	}
	if !mp4OK(to) {
		return errors.New("the copy can't be played")
	}
	return nil
}

// copyAcross copies a file, reading a few pieces ahead at the same time: over a network, asking for one
// after the other mostly waits. What goes to a network drive counts once it is there: the system takes
// it all in at once and sends it later, and a bar would stand at 100 % for minutes. What is there of
// the copy goes away when it fails.
func copyAcross(ctx context.Context, from, to string, ahead int, told func(int64)) (err error) {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	defer func() {
		if e := out.Close(); err == nil {
			err = e
		}
		if err != nil {
			os.Remove(to)
		}
	}()
	const block, inOneGo = 4 << 20, 16 << 20
	limit := rateOf("EXTRAS_COPY_LIMIT")
	far, unsaid := onNetwork(filepath.Dir(to)), int64(0)
	overNetwork := far || onNetwork(filepath.Dir(from))
	type piece struct {
		b   []byte
		err error
	}
	line, stop := make(chan chan piece, ahead), make(chan struct{})
	defer close(stop)
	go func() {
		defer close(line)
		for at := int64(0); at < fi.Size(); at += block {
			c := make(chan piece, 1)
			select {
			case line <- c:
			case <-stop:
				return
			}
			go func() {
				b := make([]byte, min(block, fi.Size()-at))
				n, err := in.ReadAt(b, at)
				if n == len(b) {
					err = nil
				} else if err == nil || errors.Is(err, io.EOF) {
					err = io.ErrUnexpectedEOF
				}
				c <- piece{b, err}
			}()
		}
	}()
	for c := range line {
		var p piece
		select {
		case p = <-c:
		case <-ctx.Done():
			return ctx.Err()
		}
		if p.err != nil {
			return p.err
		}
		if _, err := out.Write(p.b); err != nil {
			return err
		}
		if overNetwork {
			mark(markCopying)
			letWatch(ctx.Done())
		}
		if limit > 0 {
			time.Sleep(time.Duration(len(p.b)) * time.Second / time.Duration(limit))
		}
		if unsaid += int64(len(p.b)); far && unsaid < inOneGo {
			continue
		}
		if far {
			if err := out.Sync(); err != nil {
				return err
			}
		}
		told(unsaid)
		unsaid = 0
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	told(unsaid)
	if now, err := os.Stat(from); err != nil || now.Size() != fi.Size() || !now.ModTime().Equal(fi.ModTime()) {
		return errors.New("it changed while it was copied")
	}
	return nil
}

// dropWork deletes the copies of a drive that has everything.
func dropWork(outdir string) {
	work.mu.Lock()
	defer work.mu.Unlock()
	for p, c := range work.copies {
		if filepath.Dir(p) == outdir && !c.underWay() {
			os.Remove(c.path)
			delete(work.copies, p)
		}
	}
	os.Remove(filepath.Join(workDir(), filepath.Base(outdir))) // only if nothing is in it
}

// clearWork deletes everything that was made here. Only for the run that holds the folder lock.
func clearWork() {
	_ = os.RemoveAll(workDir())
	holdsWork = true
}

// stopWork does so at the end, however it came. A run that was refused, or a command that isn't one,
// leaves another's files alone.
func stopWork() {
	if !holdsWork {
		return
	}
	work.mu.Lock()
	if work.stop != nil {
		work.stop()
	}
	work.mu.Unlock()
	still := make(chan struct{})
	go func() { work.copying.Wait(); close(still) }()
	select {
	case <-still:
	case <-time.After(3 * time.Second): // a network drive that doesn't answer mustn't hold up the end
	}
	clearWork()
}
