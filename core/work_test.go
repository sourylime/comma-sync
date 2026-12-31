package main

import (
	"bytes"
	"context"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// workDrive is a drive with its three camera videos, worked on as if it were on a network drive.
func workDrive(t *testing.T) (dir, stamp string) {
	t.Helper()
	needFFmpeg(t)
	stamp = "2026-10-20_08-00-00"
	dir = filepath.Join(t.TempDir(), stamp)
	must(t, os.MkdirAll(dir, 0o755))
	clearLive(t, "WITH_COMBINED=1", "WITH_VERTICAL=1", "WITH_360=1", "VR_QUALITY=low")
	t.Setenv("ROOT", filepath.Dir(dir))
	t.Setenv("CHUNKS_DIR", t.TempDir())
	t.Setenv("EXTRAS_LOCAL", "1")
	t.Setenv("HWENC", "0")
	for _, c := range []string{"road", "wide", "driver"} {
		makeAV(t, filepath.Join(dir, stamp+"__"+c+".mp4"), 40, "2")
	}
	forget := func() {
		if work.stop != nil {
			work.stop()
		}
		work.copying.Wait()
		work.mu.Lock()
		work.copies, work.ctx, work.stop, work.next, work.active, holdsWork, work.sends, work.failed = nil, nil, nil, nil, "", false, nil, nil
		work.mu.Unlock()
	}
	forget()
	t.Cleanup(forget)
	return dir, stamp
}

// sent waits until every finished video has gone over, or didn't get there.
func sent() {
	for waitSent(context.Background()) {
	}
}

func filesIn(dir string) (names []string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, filepath.Base(p))
		}
		return nil
	})
	return names
}

func TestExtrasAreMadeHere(t *testing.T) {
	dir, stamp := workDrive(t)
	keep := filepath.Join(chunksDir(), "r--0", "fcamera.hevc")
	must(t, os.MkdirAll(filepath.Dir(keep), 0o755))
	must(t, os.WriteFile(keep, []byte("footage"), 0o644))
	made := func() map[string]string {
		if _, err := renderExtras(wantedExtras(os.Getenv), dir, stamp, "", nil); err != nil {
			t.Fatal(err)
		}
		sent()
		out := map[string]string{}
		for _, k := range []string{"combined", "vertical", "vr360"} {
			p := filepath.Join(dir, stamp+"__"+k+".mp4")
			b, err := exec.Command("ffmpeg", "-v", "error", "-i", p, "-map", "0", "-f", "framemd5", "-").Output()
			if err != nil {
				t.Fatalf("%s: %v", k, err)
			}
			out[k] = string(b)
			if k != "vr360" { // its index is first, as it is made in place
				b, _ := os.ReadFile(p)
				if bytes.Index(b, []byte("moov")) > bytes.Index(b, []byte("mdat")) {
					t.Errorf("%s has its index at the end", k)
				}
			}
			os.Remove(p)
		}
		return out
	}
	here := made()
	if n := filesIn(workDir()); len(n) != 3 || slices.ContainsFunc(n, func(s string) bool { return strings.HasSuffix(s, ".part") }) {
		t.Errorf("after three extra videos there is %q, not one copy of each camera", n)
	}
	if n := filesIn(dir); len(n) != 3 {
		t.Errorf("left in the drive's folder: %q", n)
	}
	dropWork(dir)
	if n := filesIn(workDir()); len(n) != 0 {
		t.Errorf("the copies are still here: %q", n)
	}
	t.Setenv("EXTRAS_LOCAL", "0")
	there := made()
	for k, v := range here {
		if v != there[k] {
			t.Errorf("%s is another video when it is made here", k)
		}
	}
	if fileExists(workDir()) && len(filesIn(workDir())) != 0 {
		t.Error("something was copied although it wasn't wanted")
	}
	t.Setenv("EXTRAS_LOCAL", "1")
	if _, _, err := workInputs(t.Context(), []string{filepath.Join(dir, stamp+"__road.mp4")}, 1, nil); err != nil {
		t.Fatal(err)
	}
	clearWork()
	if fileExists(workDir()) || !fileExists(keep) {
		t.Error("clearing up took too little, or the footage")
	}
}

// Copies of other drives make way, and without room the work is done in place.
func TestWorkNeedsRoom(t *testing.T) {
	dir, stamp := workDrive(t)
	other := filepath.Join(filepath.Dir(dir), "2026-10-21_08-00-00")
	must(t, os.MkdirAll(other, 0o755))
	road := filepath.Join(other, "2026-10-21_08-00-00__road.mp4")
	must(t, os.WriteFile(road, []byte("one"), 0o644))
	if _, here, err := workInputs(t.Context(), []string{road}, 1, nil); !here || err != nil {
		t.Fatal(here, err)
	}
	copied := workPath(road)
	free := int64(5 << 30)
	workFree = func(string) (int64, bool) { return free, true }
	t.Cleanup(func() { workFree = freeBytes })
	in := []string{filepath.Join(dir, stamp+"__road.mp4")}
	if use, here, err := workInputs(t.Context(), in, 1<<30, nil); !here || err != nil || use[0] != workPath(in[0]) {
		t.Fatal(use, here, err)
	}
	if fileExists(copied) {
		t.Error("the other drive's copy should have made way")
	}
	dropWork(dir)
	free = 1 << 30
	if use, here, err := workInputs(t.Context(), in, 1<<30, nil); here || err != nil || use[0] != in[0] {
		t.Error("without room:", use, here, err)
	}
	if n := filesIn(workDir()); len(n) != 0 {
		t.Errorf("left behind: %q", n)
	}
	free = 100 << 20
	if err := combineVideo(t.Context(), dir, stamp, "", nil); err != nil || !mp4OK(filepath.Join(dir, stamp+"__combined.mp4")) {
		t.Error("it wasn't made in place:", err)
	}
}

func TestWorkIsStopped(t *testing.T) {
	dir, stamp := workDrive(t)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := combineVideo(ctx, dir, stamp, "", nil); err != errExtraStopped {
		t.Errorf("%v", err)
	}
	if n := filesIn(dir); len(n) != 3 {
		t.Errorf("in the drive's folder: %q", n)
	}
	stopWork() // this isn't the run that may work there
	if work.copying.Wait(); !fileExists(workDir()) {
		t.Error("another run's files were deleted")
	}
	clearWork()
	if _, here, err := workInputs(t.Context(), []string{filepath.Join(dir, stamp+"__road.mp4")}, 1, nil); !here || err != nil {
		t.Error("copies that are gone are made again:", here, err)
	}
	stopWork()
	if fileExists(workDir()) {
		t.Error("something is left at the end")
	}
}

// While one drive's extra video is made, the videos of the next are on their way already.
func TestNextDriveIsCopiedAhead(t *testing.T) {
	dir, stamp := workDrive(t)
	second := "2026-10-21_08-00-00"
	next := filepath.Join(filepath.Dir(dir), second)
	must(t, os.MkdirAll(next, 0o755))
	for _, c := range []string{"road", "wide", "driver"} {
		makeAV(t, filepath.Join(next, second+"__"+c+".mp4"), 60, "3")
	}
	mk := func(dir, stamp string, secs float64) *drive {
		return &drive{stitched: stitched{route: stamp, outdir: dir, stamp: stamp}, mapped: true, tried: map[string]bool{}, secs: secs}
	}
	w := &syncRun{drives: []*drive{mk(dir, stamp, 2), mk(next, second, 3)}, last: nil}
	p := currentPlan(os.Getenv)
	_, d, todo := w.next(p)
	if d != w.drives[0] {
		t.Fatal("the shorter drive goes first")
	}
	here := func() int { return len(filesIn(filepath.Join(workDir(), second))) }
	w.copyAhead(d, todo, p)
	if len(d.tried) != 0 || here() != 0 {
		t.Error("it began before this drive's own videos were here", d.tried)
	}
	if _, err := renderExtras(todo, dir, stamp, "", nil); err != nil {
		t.Fatal(err)
	}
	if work.copying.Wait(); here() != 3 {
		t.Errorf("%d videos of the next drive are here", here())
	}
	free := int64(5 << 30) // enough for this one, but not plenty
	workFree = func(string) (int64, bool) { return free, true }
	t.Cleanup(func() { workFree = freeBytes })
	dropWork(next)
	w.copyAhead(d, todo, p)
	os.Remove(filepath.Join(dir, stamp+"__"+todo[0].kind+".mp4"))
	if _, err := renderExtras(todo, dir, stamp, "", nil); err != nil {
		t.Fatal(err)
	}
	if work.copying.Wait(); here() != 0 {
		t.Error("it was copied ahead with little room")
	}
	workFree = freeBytes
	w.do() // the rest, to the end
	for _, x := range w.drives {
		if ok, lacks := extrasPresent(x.outdir, x.stamp); !ok || !x.finished {
			t.Errorf("%s lacks %s", x.stamp, lacks)
		}
	}
	if n := filesIn(workDir()); len(n) != 0 {
		t.Errorf("left behind: %q", n)
	}
}

// A drive that is gone for a moment as the video is copied over doesn't cost the video.
func TestDeliveryIsTriedAgain(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder that can't be written to")
	}
	dir, stamp := workDrive(t)
	was := workRetries
	workRetries = []time.Duration{200 * time.Millisecond, 300 * time.Millisecond}
	t.Cleanup(func() { workRetries = was; os.Chmod(dir, 0o755) })
	must(t, os.Chmod(dir, 0o555))
	time.AfterFunc(1500*time.Millisecond, func() { os.Chmod(dir, 0o755) })
	workRetries = append(workRetries, 2*time.Second)
	if err := combineVideo(t.Context(), dir, stamp, "", nil); err != nil {
		t.Error(err)
	}
	if n, _ := unsent(dir); n != 1 {
		t.Errorf("%d on the way: the next one should be able to begin already", n)
	}
	if sent(); !mp4OK(filepath.Join(dir, stamp+"__combined.mp4")) {
		t.Error("it didn't arrive in the end")
	}
	if _, failed := unsent(dir); len(failed) != 0 {
		t.Error(failed)
	}
	workRetries = workRetries[:1]
	must(t, os.Chmod(dir, 0o555))
	if err := verticalVideo(t.Context(), dir, stamp, "", nil); err != nil {
		t.Error(err)
	}
	sent()
	if _, failed := unsent(dir); !slices.Equal(failed, []string{"vertical video"}) {
		t.Errorf("it can't have arrived: %q", failed)
	}
	if n := filesIn(workDir()); slices.ContainsFunc(n, func(s string) bool { return strings.HasSuffix(s, ".part") }) {
		t.Errorf("left behind: %q", n)
	}
}

// A drive's copies are gone before the next but one is begun, also when one of its videos couldn't be made.
func TestCopiesDontPileUp(t *testing.T) {
	first, _ := workDrive(t)
	root := filepath.Dir(first)
	w := &syncRun{}
	for i, stamp := range []string{"2026-10-20_08-00-00", "2026-10-21_08-00-00", "2026-10-22_08-00-00", "2026-10-23_08-00-00"} {
		dir := filepath.Join(root, stamp)
		must(t, os.MkdirAll(dir, 0o755))
		for _, c := range []string{"road", "wide", "driver"} {
			makeAV(t, filepath.Join(dir, stamp+"__"+c+".mp4"), 40+10*i, "2")
		}
		w.drives = append(w.drives, &drive{stitched: stitched{route: stamp, outdir: dir, stamp: stamp}, mapped: true, tried: map[string]bool{}, secs: float64(2 + i)})
	}
	bad := w.drives[1]
	must(t, os.MkdirAll(filepath.Join(bad.outdir, bad.stamp+"__vr360.mp4", "x"), 0o755)) // nothing can be put there
	was := workRetries
	workRetries = nil
	t.Cleanup(func() { workRetries = was })
	most, over := 0, make(chan struct{})
	seen := make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-over:
				seen <- n
				return
			case <-time.After(5 * time.Millisecond):
				roads, _ := filepath.Glob(filepath.Join(workDir(), "*", "*__road.mp4"))
				n = max(n, len(roads))
			}
		}
	}()
	w.do()
	close(over)
	if most = <-seen; most > 2 {
		t.Errorf("copies of %d drives at once", most)
	}
	if !bad.failed {
		t.Error("the one that couldn't be made wasn't noticed")
	}
	if n := filesIn(workDir()); len(n) != 0 {
		t.Errorf("left behind: %q", n)
	}
}

func TestArrivedIsTheSame(t *testing.T) {
	needFFmpeg(t)
	a, b := filepath.Join(t.TempDir(), "a.mp4"), filepath.Join(t.TempDir(), "b.mp4")
	makeAV(t, a, 100, "5")
	whole, _ := os.ReadFile(a)
	for what, c := range map[string][]byte{"": whole, "cut short": whole[:len(whole)-1],
		"a byte in the middle": append(append(slices.Clone(whole[:len(whole)/2]), whole[len(whole)/2]^1), whole[len(whole)/2+1:]...),
		"empty at the end":     append(slices.Clone(whole[:len(whole)-50]), make([]byte, 50)...)} {
		must(t, os.WriteFile(b, c, 0o644))
		if err := arrived(a, b); (err == nil) != (what == "") {
			t.Errorf("%q: %v", what, err)
		}
	}
}

func TestCopyAcross(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, size := range []int{0, 5, 4 << 20, 37<<20 + 3} {
		b := make([]byte, size)
		r := rand.NewChaCha8([32]byte{byte(size)})
		_, _ = r.Read(b)
		must(t, os.WriteFile(from, b, 0o644))
		var told int64
		if err := copyAcross(t.Context(), from, to, 4, func(n int64) { told += n }); err != nil || told != int64(size) {
			t.Fatal(size, told, err)
		}
		if got, _ := os.ReadFile(to); !bytes.Equal(got, b) {
			t.Errorf("%d bytes came out differently", size)
		}
	}
	if err := copyAcross(t.Context(), from, to, 4, func(int64) { _ = os.WriteFile(from, []byte("short"), 0o644) }); err == nil || fileExists(to) {
		t.Error("a file that changed meanwhile was kept:", err)
	}
	if onNetwork(dir) || onNetwork(filepath.Join(dir, "not", "there")) {
		t.Error("the temporary folder isn't on the network")
	}
}

// What is there already isn't made, and isn't counted either.
func TestOnlyMissingExtrasCount(t *testing.T) {
	dir, stamp := workDrive(t)
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	if err := combineVideo(t.Context(), dir, stamp, "", nil); err != nil {
		t.Fatal(err)
	}
	sent()
	d := &drive{stitched: stitched{route: stamp, outdir: dir, stamp: stamp}, mapped: true, tried: map[string]bool{}, secs: 2}
	p := currentPlan(os.Getenv)
	d.passOver(p)
	var left []string
	for _, x := range d.lacks(p) {
		left = append(left, x.kind)
	}
	if !slices.Equal(left, []string{"360", "vertical"}) {
		t.Errorf("still to make: %q", left)
	}
	road := filepath.Join(dir, stamp+"__road.mp4")
	later := time.Now().Add(time.Hour)
	must(t, os.Chtimes(road, later, later))
	d = &drive{stitched: d.stitched, tried: map[string]bool{}}
	d.passOver(p)
	if len(d.lacks(p)) != 3 {
		t.Error("the combined video is older than what it is made of")
	}
	must(t, os.Remove(filepath.Join(dir, stamp+"__driver.mp4")))
	d = &drive{stitched: d.stitched, tried: map[string]bool{}}
	d.passOver(p)
	if n := len(d.lacks(p)); n != 1 { // two cameras are enough for a combined one
		t.Errorf("%d to make without the driver camera", n)
	}
}

// While someone watches, a copy goes on slowly, and the viewer takes a run's copy where there is one.
func TestWatchingGoesFirst(t *testing.T) {
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	marked.when = nil
	if goesOn(markWatching) {
		t.Fatal("nobody watches yet")
	}
	began := time.Now()
	letWatch(nil)
	if time.Since(began) > 50*time.Millisecond {
		t.Error("it waited for nobody")
	}
	mark(markWatching)
	began = time.Now()
	letWatch(nil)
	if d := time.Since(began); d < time.Second || d > 3*time.Second {
		t.Errorf("it waited %v", d)
	}
	dir, stamp := workDrive(t)
	road := filepath.Join(dir, stamp+"__road.mp4")
	fi, err := os.Stat(road)
	must(t, err)
	if copyHere(road, fi) != nil {
		t.Error("there is no copy")
	}
	must(t, os.MkdirAll(filepath.Dir(workPath(road)), 0o755))
	must(t, os.WriteFile(workPath(road), []byte("half of it"), 0o644))
	if copyHere(road, fi) != nil {
		t.Error("one that is still coming was taken")
	}
	b, _ := os.ReadFile(road)
	must(t, os.WriteFile(workPath(road), b, 0o644))
	f := copyHere(road, fi)
	if f == nil {
		t.Fatal("the copy wasn't taken")
	}
	f.Close()
}

// What is known about the videos lasts from one run to the next.
func TestFactsAreKept(t *testing.T) {
	dir, stamp := workDrive(t)
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	knownFacts.m, knownFacts.news = nil, false
	t.Cleanup(func() { knownFacts.m = nil })
	readAhead([]string{stamp, "2026-10-29_08-00-00"})
	if n := len(knownFacts.m); n != 3 {
		t.Fatalf("%d are known", n)
	}
	saveFacts()
	road := filepath.Join(dir, stamp+"__road.mp4")
	want := knownFacts.m[road].v
	knownFacts.m = nil
	fi, _ := os.Stat(road)
	b, _ := os.ReadFile(road)
	must(t, os.WriteFile(road, make([]byte, len(b)), 0o644)) // it can't be read any more, but looks the same
	must(t, os.Chtimes(road, fi.ModTime(), fi.ModTime()))
	if v, ok := readVideoFacts(road); !ok || v != want {
		t.Errorf("%v %v, not %v", ok, v, want)
	}
	must(t, os.Chtimes(road, time.Now().Add(time.Minute), time.Now().Add(time.Minute)))
	if _, ok := readVideoFacts(road); ok {
		t.Error("it was changed")
	}
}
