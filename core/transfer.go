package main

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// progressCounter throttles download progress events for one route and tracks a
// smoothed live throughput so the UIs can show MB/s (and a slowdown is visible).
type progressCounter struct {
	mu          sync.Mutex // several connections report at once
	route       string
	total, done int64
	last        time.Time
	lastDone    int64
	rateMBps    float64 // exponentially smoothed
}

func (p *progressCounter) add(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done += int64(n)
	if p.last.IsZero() {
		p.last = time.Now()
		p.lastDone = p.done
		return
	}
	elapsed := time.Since(p.last)
	if elapsed > 300*time.Millisecond {
		inst := float64(p.done-p.lastDone) / elapsed.Seconds() / 1e6 // MB/s since last emit
		if p.rateMBps == 0 {
			p.rateMBps = inst
		} else {
			p.rateMBps = p.rateMBps*0.7 + inst*0.3
		}
		p.last = time.Now()
		p.lastDone = p.done
		emit(ProgressEvent{Type: "progress", Route: p.route, Phase: "download", Percent: p.percent(), RateMBps: p.rateMBps,
			DoneBytes: p.done, TotalBytes: p.total})
	}
}

// percent never reaches 100 by itself: 100 is announced only once the drive is verified.
func (p *progressCounter) percent() float64 {
	pct := 0.0
	if p.total > 0 {
		pct = float64(p.done) / float64(p.total) * 100
	}
	if pct > 99.5 {
		pct = 99.5
	}
	return pct
}

// verifying tells the UIs the bytes are in and the drive is being checked.
func (p *progressCounter) verifying() {
	p.mu.Lock()
	defer p.mu.Unlock()
	emit(ProgressEvent{Type: "progress", Route: p.route, Phase: "download", Percent: p.percent(), Message: "verifying",
		DoneBytes: p.done, TotalBytes: p.total})
}

type countWriter struct {
	w  io.Writer
	pc *progressCounter
	lm *linkMonitor
}

func (c countWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.pc.add(n)
	if n > 0 {
		c.lm.touch()
	}
	return n, err
}

// throttleWriter caps throughput to rate bytes/sec (0 = unlimited) by sleeping —
// BWLIMIT uses it to lower the comma's power draw on a weak supply.
type throttleWriter struct {
	w       io.Writer
	rate    int64
	written int64
	start   time.Time
}

func (t *throttleWriter) Write(b []byte) (int, error) {
	n, err := t.w.Write(b)
	if t.rate > 0 {
		t.written += int64(n)
		want := float64(t.written) / float64(t.rate)
		if got := time.Since(t.start).Seconds(); want > got {
			time.Sleep(time.Duration((want - got) * float64(time.Second)))
		}
	}
	return n, err
}

// wantFile says whether a file on the comma is downloaded: the cameras chosen in CAMERAS,
// and the microphone track (qcamera.ts) when audio is on.
func wantFile(name string) bool {
	if name == "qcamera.ts" {
		return withAudio()
	}
	if isQlog(name) {
		return withTrips() // small GPS logs, for the trip map
	}
	return strings.HasSuffix(name, ".hevc") && wantCameras()[name]
}

// ---------------------------------------------------------------------------------------
// How a drive is transferred, and what proves it arrived intact
//
// The old check was "the local file has the comma's size". That passed a file whose tail
// was never written (a crash before the cache reached the drive), a resumed file whose
// kept prefix was already damaged, and a file with a flipped byte. Now:
//
//  1. A file is written as <name>.part, flushed to the drive, and only then renamed. A
//     final name always means a complete file.
//  2. Its SHA-256 and picture count are computed in the same pass that writes it.
//  3. Once the drive's files are all on disk they are re-read from the drive with the
//     cache bypassed (VERIFY_READBACK=0 skips this), proving what the drive holds.
//  4. The comma is then asked for ALL their SHA-256s in one low-priority command, and
//     every file must match. A mismatch is re-fetched once; a second is an error.
//  5. What was proven is recorded in each segment's sidecar (sidecar.go).
//
// A stalled link is cut after STALL_SECS without a byte (and SSH keepalives catch a dead
// one while nothing is flowing); the retry loop reconnects and resumes, always re-fetching
// the last 4 MiB of a partial file — a torn tail cannot survive — and re-hashing the kept
// prefix so the final hash still covers the whole file. If anything deeper was damaged the
// comma's hash catches it, the partial is discarded and the file fetched again in full.
// ---------------------------------------------------------------------------------------

// tailRedo is how much of a partial file is always fetched again on resume.
const tailRedo = 4 << 20

// errShortTransfer: the copy ended early WITHOUT a transport error — data went missing
// from the middle, so the bytes on disk are not a valid prefix and must not be resumed.
var errShortTransfer = errors.New("short transfer")

// errCommaGone: the comma stopped answering for longer than a reboot takes — it was
// unplugged or left the network. commaGone stays set for the rest of the run.
var (
	errCommaGone = errors.New("the comma disconnected")
	commaGone    atomic.Bool
)

func commaGoneAfter() time.Duration {
	if n, err := strconv.Atoi(os.Getenv("COMMA_GONE_SECS")); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 3 * time.Minute
}

// errVerifyFailed: a file still differed from the comma's copy after being fetched again.
// Retrying the whole route would only repeat that, so the retry loop stops on it.
var errVerifyFailed = errors.New("verification failed")

func stallSecs() int {
	if n, err := strconv.Atoi(os.Getenv("STALL_SECS")); err == nil && n > 0 {
		return n
	}
	return 20
}

func verifyReadback() bool { return os.Getenv("VERIFY_READBACK") != "0" }

const keepaliveEvery = 15 * time.Second

// linkMonitor watches one SSH connection. While a file is being copied it cuts the
// connection when no byte has arrived for the stall limit; for the whole life of the
// connection it sends SSH keepalives and cuts it when one goes unanswered, so the quiet
// phases (the comma hashing, the read-back) cannot hang on a dead link either. Cutting
// makes the blocked read fail, and the retry loop takes over.
type linkMonitor struct {
	c       *ssh.Client
	stall   time.Duration
	last    atomic.Int64 // unix nanos of the last byte received
	copying atomic.Bool
	fired   atomic.Value // string: why the connection was cut
	stop    chan struct{}
	once    sync.Once
}

func newLinkMonitor(c *ssh.Client, stall time.Duration) *linkMonitor {
	m := &linkMonitor{c: c, stall: stall, stop: make(chan struct{})}
	m.touch()
	go m.watch()
	go m.keepalive()
	return m
}

func (m *linkMonitor) touch() {
	if m != nil {
		m.last.Store(time.Now().UnixNano())
	}
}

// copyPhase marks whether bytes are expected to be flowing.
func (m *linkMonitor) copyPhase(on bool) {
	m.touch()
	m.copying.Store(on)
}

func (m *linkMonitor) cut(why string) {
	m.fired.CompareAndSwap(nil, why)
	m.c.Close()
}

// why returns the reason the connection was cut, or "".
func (m *linkMonitor) why() string {
	if s, ok := m.fired.Load().(string); ok {
		return s
	}
	return ""
}

func (m *linkMonitor) close() { m.once.Do(func() { close(m.stop) }) }

func (m *linkMonitor) watch() {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			if m.copying.Load() && time.Since(time.Unix(0, m.last.Load())) > m.stall {
				m.cut(fmt.Sprintf("no data for %.0fs", m.stall.Seconds()))
				return
			}
		}
	}
}

func (m *linkMonitor) keepalive() {
	t := time.NewTicker(keepaliveEvery)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
		}
		reply := make(chan error, 1)
		go func() {
			_, _, err := m.c.SendRequest("keepalive@openssh.com", true, nil)
			reply <- err
		}()
		select {
		case <-m.stop:
			return
		case err := <-reply:
			if err != nil {
				return // the connection is already gone
			}
		case <-time.After(2 * keepaliveEvery):
			m.cut("keepalive unanswered")
			return
		}
	}
}

// remoteFile is one file of a drive on the comma.
type remoteFile struct {
	rel   string // "<segment>/<name>", relative to realdata
	size  int64
	mtime time.Time
}

func (f remoteFile) lpath() string { return filepath.Join(chunksDir(), filepath.FromSlash(f.rel)) }

// safeRouteRe guards the route name before it is put in a shell command.
var safeRouteRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// routeListScript lists one drive's files with ONE process. The old listing took a round
// trip for the folder and another per segment, on every reconnect.
func routeListScript(route string) string {
	return `cd /data/media/0/realdata 2>/dev/null || exit 0
if find . -maxdepth 0 -printf '' >/dev/null 2>&1; then
  echo '#FAST1'
  set -- ` + route + `--*/
  [ -d "$1" ] || exit 0
  exec find "$@" -maxdepth 1 -type f -printf '%p|%s|%T@\n' 2>/dev/null
fi
echo '#LEGACY1'
`
}

// parseRouteListing reads "<seg>/<name>|<size>|<mtime>" lines for one route.
func parseRouteListing(route string, lines []string) []remoteFile {
	var out []remoteFile
	for _, line := range lines {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 3 {
			continue
		}
		seg, name := path.Split(f[0])
		seg = strings.TrimSuffix(seg, "/")
		if m := segRe.FindStringSubmatch(seg); m == nil || m[1] != route || strings.Contains(seg, "/") {
			continue
		}
		if !wantFile(name) {
			continue
		}
		size, err1 := strconv.ParseInt(f[1], 10, 64)
		secs, _, _ := strings.Cut(f[2], ".")
		mt, err2 := strconv.ParseInt(secs, 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		// Whole seconds, as the SFTP listing gives them: drive stamps are built from them.
		out = append(out, remoteFile{rel: seg + "/" + name, size: size, mtime: time.Unix(mt, 0)})
	}
	sortRemote(out)
	return out
}

func sortRemote(files []remoteFile) {
	sort.Slice(files, func(i, j int) bool {
		si, sj := path.Dir(files[i].rel), path.Dir(files[j].rel)
		if si != sj {
			return segNum(si) < segNum(sj)
		}
		return files[i].rel < files[j].rel
	})
}

// listRemoteRoute lists the wanted files of one drive on the comma. An empty result
// means the drive is not there.
func listRemoteRoute(c *ssh.Client, route string) ([]remoteFile, error) {
	if safeRouteRe.MatchString(route) {
		out, err := runCmd(c, routeListScript(route))
		if mode, lines := splitListing(out); mode == "#FAST1" {
			return parseRouteListing(route, lines), nil
		} else if err != nil && mode == "" && out == "" {
			return nil, err
		}
	}
	return listRemoteRouteSFTP(c, route)
}

// listRemoteRouteSFTP is the fallback for a comma without GNU find.
func listRemoteRouteSFTP(c *ssh.Client, route string) ([]remoteFile, error) {
	sc, err := sftp.NewClient(c)
	if err != nil {
		return nil, err
	}
	defer sc.Close()
	entries, err := sc.ReadDir(remotePath)
	if err != nil {
		return nil, err
	}
	var out []remoteFile
	for _, e := range entries {
		if m := segRe.FindStringSubmatch(e.Name()); !e.IsDir() || m == nil || m[1] != route {
			continue
		}
		segFiles, err := sc.ReadDir(remotePath + e.Name())
		if err != nil {
			continue
		}
		for _, fi := range segFiles {
			if fi.Mode().IsRegular() && wantFile(fi.Name()) {
				out = append(out, remoteFile{rel: e.Name() + "/" + fi.Name(), size: fi.Size(), mtime: fi.ModTime()})
			}
		}
	}
	sortRemote(out)
	return out, nil
}

// commaHashes asks the comma for the SHA-256 of every named file in ONE command, at the
// lowest CPU and disk priority so openpilot is not disturbed. Run after the transfer —
// hashing during it measurably slows the radio. Files the comma could not hash are
// simply absent from the result.
func commaHashes(c *ssh.Client, rels []string) (map[string]string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	sess.Stdin = strings.NewReader(strings.Join(rels, "\n") + "\n")
	out, err := sess.Output(`cd /data/media/0/realdata || exit 1
if command -v ionice >/dev/null 2>&1; then exec xargs nice -n 19 ionice -c 3 sha256sum
else exec xargs nice -n 19 sha256sum; fi`)
	res := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		sum, rel, ok := strings.Cut(sc.Text(), "  ")
		if ok && len(sum) == 64 {
			res[strings.TrimPrefix(rel, "./")] = sum
		}
	}
	if len(res) == 0 && err != nil {
		return nil, err
	}
	return res, nil
}

// hashDuring has the comma checksum each file while the next one downloads (default on;
// HASH_DURING=0 checksums the whole drive after the last file instead). On today's links it
// costs no measurable speed and removes the wait at the end of every drive (~30 s for a
// 30-minute drive). On 2026-11-03, at 5 MB/s, hashing during a transfer cost 3-11%,
// which is why it used to run afterwards.
func hashDuring() bool { return os.Getenv("HASH_DURING") != "0" }

// commaHasher keeps one low-priority sha256sum loop running on the comma for the whole
// drive: each file's path is handed to it the moment the file has arrived, and the
// answers are collected as they come back. A nil hasher does nothing.
type commaHasher struct {
	sess *ssh.Session
	inMu sync.Mutex // files arrive from several connections at once
	in   io.WriteCloser
	mu   sync.Mutex
	sums map[string]string
	done chan error
}

func startCommaHasher(c *ssh.Client) (*commaHasher, error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	in, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	out, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	// One file per line in, one "<sum>  <path>" line out as soon as it is hashed. Paths
	// come from the comma's own listing (validated route names); never options.
	if err := sess.Start(`cd /data/media/0/realdata || exit 1
if command -v ionice >/dev/null 2>&1; then I="ionice -c 3"; else I=""; fi
while IFS= read -r f; do nice -n 19 $I sha256sum "$f"; done`); err != nil {
		sess.Close()
		return nil, err
	}
	h := &commaHasher{sess: sess, in: in, sums: map[string]string{}, done: make(chan error, 1)}
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if sum, rel, ok := strings.Cut(sc.Text(), "  "); ok && len(sum) == 64 {
				h.mu.Lock()
				h.sums[strings.TrimPrefix(rel, "./")] = sum
				h.mu.Unlock()
			}
		}
		h.done <- sess.Wait()
	}()
	return h, nil
}

func (h *commaHasher) add(rel string) {
	if h != nil {
		h.inMu.Lock()
		io.WriteString(h.in, rel+"\n")
		h.inMu.Unlock()
	}
}

// finish waits for the files already handed over and returns every checksum received.
func (h *commaHasher) finish() (map[string]string, error) {
	h.in.Close()
	err := <-h.done
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.sums) == 0 && err != nil {
		return nil, err
	}
	return h.sums, nil
}

func (h *commaHasher) close() {
	if h != nil {
		h.sess.Close()
	}
}

// fileProof is what was established about one local file.
type fileProof struct {
	sum  string
	pics int
	err  error
}

// hashFile reads a file from the drive (cache bypassed) and returns its SHA-256 and, for
// a camera stream, its picture count if count is set.
func hashFile(p string, count bool) (string, int, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	noCache(f)
	h := sha256.New()
	cnt := &HEVCCounter{}
	var w io.Writer = h
	if count && strings.HasSuffix(p, ".hevc") {
		w = io.MultiWriter(h, cnt)
	}
	if _, err := io.Copy(w, f); err != nil {
		return "", 0, err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), cnt.Pics, nil
}

// diskChecker re-reads finished files in the background while the next one downloads —
// the link is far slower than the drive, so the read-back costs no wall time.
type diskChecker struct {
	jobs chan checkJob
	mu   sync.Mutex
	res  map[string]fileProof
	wg   sync.WaitGroup
}

type checkJob struct {
	f      remoteFile
	flight fileProof // from the download; zero for a file that was already here
	fetch  bool
}

func newDiskChecker() *diskChecker {
	d := &diskChecker{jobs: make(chan checkJob, 4096), res: map[string]fileProof{}}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		for j := range d.jobs {
			d.mu.Lock()
			d.res[j.f.rel] = checkOne(j)
			d.mu.Unlock()
		}
	}()
	return d
}

func checkOne(j checkJob) fileProof {
	if j.fetch && !verifyReadback() {
		return j.flight
	}
	sum, pics, err := hashFile(j.f.lpath(), !j.fetch)
	if err != nil {
		return fileProof{err: err}
	}
	if j.fetch {
		pics = j.flight.pics // counted as it came in, and it's the same file if the sums agree
	}
	if j.fetch && sum != j.flight.sum {
		return fileProof{sum: sum, pics: pics, err: fmt.Errorf("re-read from the drive it differs from what was downloaded")}
	}
	return fileProof{sum: sum, pics: pics}
}

func (d *diskChecker) add(j checkJob) { d.jobs <- j }

func (d *diskChecker) wait() map[string]fileProof {
	close(d.jobs)
	d.wg.Wait()
	return d.res
}

// pullRoute downloads and verifies one drive's files into chunksDir. listed, when given,
// is a listing taken moments ago on this connection (saves listing it twice).
//
// more, when given, opens another connection to the comma; with TRANSFER_CONNS > 1 that
// many connections download different files at the same time.
func pullRoute(c *ssh.Client, route string, listed []remoteFile, more func() (*ssh.Client, error)) error {
	files := listed
	if files == nil {
		var err error
		if files, err = listRemoteRoute(c, route); err != nil {
			return err
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("route %s not found on the comma", route)
	}

	recordExpected(files)

	lm := newLinkMonitor(c, time.Duration(stallSecs())*time.Second)
	defer lm.close()
	linkErr := func(err error) error {
		if why := lm.why(); why != "" {
			return fmt.Errorf("%s — connection dropped", why)
		}
		return err
	}

	// Sort every file into: already proven (skip), here at full size but unproven (check
	// it against the comma), or to be fetched (fresh, or resuming a partial).
	var total, have int64
	var fetch, check []remoteFile
	for _, f := range files {
		total += f.size
		lp := f.lpath()
		if e, ok := verifiedEntry(lp); ok && e.Size == f.size {
			have += f.size
			continue
		}
		if st, err := os.Stat(lp); err == nil {
			if st.Size() == f.size {
				check = append(check, f)
				have += f.size
				continue
			}
			// A partial file under its final name (older versions wrote in place). Its
			// tail is suspect like any partial's: resume it through the same protocol.
			_ = os.Rename(lp, lp+".part")
		}
		if st, err := os.Stat(lp + ".part"); err == nil && st.Size() <= f.size {
			have += max(0, st.Size()-tailRedo)
		}
		fetch = append(fetch, f)
	}
	if len(fetch) == 0 && len(check) == 0 {
		emit(ProgressEvent{Type: "progress", Route: route, Phase: "download", Percent: 100})
		return nil
	}
	if err := enoughSpace(chunksDir(), total-have, "to download "+route); err != nil {
		return err
	}

	sc, err := sftp.NewClient(c)
	if err != nil {
		return linkErr(err)
	}
	defer sc.Close()

	pc := &progressCounter{route: route, total: total, done: have}
	dc := newDiskChecker()
	// The comma checksums each file as soon as it has been sent, while the next one
	// downloads (HASH_DURING=0: all of them after the last one) — so the drive ends
	// without waiting for the comma to hash it.
	var ch *commaHasher
	if hashDuring() {
		if ch, err = startCommaHasher(c); err != nil {
			return linkErr(err)
		}
		defer ch.close()
	}
	for _, f := range check {
		dc.add(checkJob{f: f})
		ch.add(f.rel)
	}
	if err := fetchAll(fetch, sc, lm, more, pc, dc, ch); err != nil {
		dc.wait()
		return err // already says which connection failed and why
	}
	pc.verifying()
	proofs := dc.wait()

	// Ask the comma for the hashes of everything not yet proven, in one command. A file
	// modified in the last MIN_AGE_SECS may still be being written; it is checked like the
	// rest, but a mismatch that survives a re-fetch only leaves it unverified (to be
	// checked next time) instead of failing the drive.
	fresh := map[string]bool{}
	var rels []string
	for _, f := range append(append([]remoteFile{}, fetch...), check...) {
		if minAgeSecs() > 0 && time.Since(f.mtime) < time.Duration(minAgeSecs())*time.Second {
			fresh[f.rel] = true
		}
		rels = append(rels, f.rel)
	}
	comma := map[string]string{}
	switch {
	case ch != nil:
		if comma, err = ch.finish(); err != nil {
			return linkErr(fmt.Errorf("asking the comma for its checksums: %w", err))
		}
	case len(rels) > 0:
		if comma, err = commaHashes(c, rels); err != nil {
			return linkErr(fmt.Errorf("asking the comma for its checksums: %w", err))
		}
	}

	type outcome struct {
		f        remoteFile
		p        fileProof
		verified bool
	}
	var done []outcome
	var refetch []remoteFile
	unhashed := 0
	for _, f := range append(append([]remoteFile{}, fetch...), check...) {
		p := proofs[f.rel]
		want, haveSum := comma[f.rel]
		switch {
		case p.err != nil:
			logf("      %s: %v — fetching it again", f.rel, p.err)
			refetch = append(refetch, f)
		case !haveSum:
			unhashed++
			done = append(done, outcome{f, p, false})
		case p.sum != want:
			logf("      %s does not match the comma's copy — fetching it again", f.rel)
			refetch = append(refetch, f)
		default:
			done = append(done, outcome{f, p, true})
		}
	}
	if unhashed > 0 {
		logf("      the comma could not checksum %d file(s) — kept, but not verified", unhashed)
	}

	// One more try for each mismatch, from scratch. A second mismatch is not a flaky link.
	for _, f := range refetch {
		lp := f.lpath()
		os.Remove(lp)
		os.Remove(lp + ".part")
		p, err := pullFile(sc, f, pc, lm)
		if err != nil {
			return linkErr(err)
		}
		pc.verifying()
		if p = checkOne(checkJob{f: f, flight: p, fetch: true}); p.err != nil {
			os.Remove(lp)
			return fmt.Errorf("%w: %s: %v", errVerifyFailed, f.rel, p.err)
		}
		want, haveSum := comma[f.rel]
		if haveSum && p.sum != want {
			if fresh[f.rel] {
				logf("      %s is still being recorded — kept, and checked against the comma next time", f.rel)
				done = append(done, outcome{f, p, false})
				continue
			}
			os.Remove(lp)
			return fmt.Errorf("%w: %s still differs from the comma's copy after downloading it again", errVerifyFailed, f.rel)
		}
		done = append(done, outcome{f, p, haveSum})
	}

	// Record what was proven, one sidecar write per segment folder.
	bySeg := map[string][]outcome{}
	for _, o := range done {
		dir := filepath.Dir(o.f.lpath())
		bySeg[dir] = append(bySeg[dir], o)
	}
	for dir, outs := range bySeg {
		err := updateSidecar(dir, func(s *sidecarFile) {
			for _, o := range outs {
				st, err := os.Stat(o.f.lpath())
				if err != nil {
					continue
				}
				e := sidecarEntry{Size: st.Size(), MtimeNs: st.ModTime().UnixNano(), SHA256: o.p.sum, Verified: o.verified}
				if strings.HasSuffix(o.f.rel, ".hevc") {
					e.Pics = o.p.pics
				}
				s.Files[filepath.Base(o.f.rel)] = e
			}
		})
		if err != nil {
			logf("      could not write the verification record in %s: %v", filepath.Base(dir), err)
		}
	}

	// Every listed file must be here at its full size; leftovers of earlier attempts go.
	for _, f := range files {
		st, err := os.Stat(f.lpath())
		if err != nil {
			return fmt.Errorf("incomplete: %s is missing", f.rel)
		}
		if st.Size() != f.size {
			return fmt.Errorf("incomplete: %s is %d/%d bytes", f.rel, st.Size(), f.size)
		}
	}
	removeStrayParts(route)
	emit(ProgressEvent{Type: "progress", Route: route, Phase: "download", Percent: 100})
	return nil
}

// recordExpected notes, per segment, which camera files the comma has for this drive, so
// the offline completeness check knows what "all of it" means (see sidecarFile.Expected).
func recordExpected(files []remoteFile) {
	bySeg := map[string][]string{}
	for _, f := range files {
		if strings.HasSuffix(f.rel, ".hevc") {
			seg := path.Dir(f.rel)
			bySeg[seg] = append(bySeg[seg], path.Base(f.rel))
		}
	}
	for seg, cams := range bySeg {
		dir := filepath.Join(chunksDir(), seg)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		sort.Strings(cams)
		_ = updateSidecar(dir, func(s *sidecarFile) { s.Expected = cams })
	}
}

// transferConns is how many connections download a drive at once (TRANSFER_CONNS, 1-4,
// default 3). Measured on a busy home network (2026-11-22, real comma, real drive): three
// connections finished a 1.14 GB drive in 97.6 s against 110.7 s for one, and won 9 of 11
// interleaved benchmark rounds; on a quiet link they tie. With BWLIMIT (the weak-power
// cap, applied per connection) it stays at one, or the cap would multiply.
func transferConns() int {
	if bwLimitBytesPerSec() > 0 {
		return 1
	}
	if n, err := strconv.Atoi(os.Getenv("TRANSFER_CONNS")); err == nil && n >= 1 {
		return min(n, 4)
	}
	return 3
}

// fetchAll downloads the files, over TRANSFER_CONNS connections at once when it can get
// them. On a busy or lossy WiFi link several streams keep more data moving than one —
// each recovers from a lost packet on its own, and together they hold a larger share of
// the air against other traffic. Every file still goes through the same checks: it is
// hashed as it is written, re-read from disk (dc) and checked against the comma (ch).
// The first failure cuts every connection at once — on a WiFi link one dropping almost
// always means the link is bad — so the retry loop takes over without waiting for each
// one to time out on its own. Partial files resume (only their last 4 MiB re-fetched).
func fetchAll(fetch []remoteFile, sc *sftp.Client, lm *linkMonitor, more func() (*ssh.Client, error),
	pc *progressCounter, dc *diskChecker, ch *commaHasher) error {
	// Biggest first, the small audio tracks last ("longest job first"). Otherwise the end
	// of every drive was one 75 MB camera file finishing alone on one connection while the
	// others sat idle — on the separate network, ~15-20 s per drive at reduced speed.
	order := append([]remoteFile{}, fetch...)
	sort.SliceStable(order, func(i, j int) bool {
		hi, hj := strings.HasSuffix(order[i].rel, ".hevc"), strings.HasSuffix(order[j].rel, ".hevc")
		if hi != hj {
			return hi
		}
		return order[i].size > order[j].size
	})

	jobs := make(chan remoteFile)
	stop := make(chan struct{})
	var stopOnce sync.Once
	var mu sync.Mutex // guards firstErr, monitors
	var firstErr error
	monitors := []*linkMonitor{lm}
	var wg sync.WaitGroup
	run := func(wsc *sftp.Client, wlm *linkMonitor) {
		defer wg.Done()
		for f := range jobs {
			p, err := pullFile(wsc, f, pc, wlm)
			if err != nil {
				if why := wlm.why(); why != "" {
					err = fmt.Errorf("%s — connection dropped", why)
				}
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				ms := append([]*linkMonitor{}, monitors...)
				mu.Unlock()
				stopOnce.Do(func() {
					close(stop)
					for _, m := range ms {
						m.cut("another connection failed")
					}
				})
				return
			}
			dc.add(checkJob{f: f, flight: p, fetch: true})
			ch.add(f.rel)
		}
	}
	// The first connection starts at once; the others join as soon as each is open
	// (opened in parallel), instead of everything waiting for them one after another.
	wg.Add(1)
	go run(sc, lm)
	var opening sync.WaitGroup
	var cleanup []func()
	for i := 1; i < transferConns() && i < len(order) && more != nil; i++ {
		opening.Add(1)
		go func() {
			defer opening.Done()
			xc, xs, ok := openExtra(more, lm.stall)
			if !ok {
				return // carry on with the connections we have
			}
			xlm := newLinkMonitor(xc, lm.stall)
			mu.Lock()
			monitors = append(monitors, xlm)
			cleanup = append(cleanup, func() {
				xlm.close()
				xs.Close()
				if firstErr != nil {
					xc.Close()
				} else {
					parkConn(xc)
				}
			})
			stopped := firstErr != nil
			if !stopped {
				wg.Add(1) // before jobs can close: see the opening.Wait below
			}
			mu.Unlock()
			if stopped {
				xlm.cut("transfer already stopped")
				return
			}
			go run(xs, xlm)
		}()
	}

feed:
	for _, f := range order {
		select {
		case jobs <- f:
		case <-stop:
			break feed
		}
	}
	opening.Wait() // every worker that will exist has been counted before jobs closes
	close(jobs)
	wg.Wait()
	for _, c := range cleanup {
		c()
	}
	return firstErr
}

// openExtra opens one more connection and its SFTP session, giving up after the stall
// limit — on a link that is going down, a handshake can otherwise wait forever.
func openExtra(more func() (*ssh.Client, error), limit time.Duration) (*ssh.Client, *sftp.Client, bool) {
	type res struct {
		c *ssh.Client
		s *sftp.Client
	}
	got := make(chan res, 1)
	go func() {
		c, err := more()
		if err != nil {
			got <- res{}
			return
		}
		s, err := sftp.NewClient(c)
		if err != nil {
			c.Close()
			got <- res{}
			return
		}
		got <- res{c, s}
	}()
	select {
	case r := <-got:
		return r.c, r.s, r.c != nil
	case <-time.After(limit):
		go func() { // whatever it was waiting on, close it when it returns
			if r := <-got; r.c != nil {
				r.s.Close()
				r.c.Close()
			}
		}()
		return nil, nil, false
	}
}

// removeStrayParts deletes unfinished downloads left in a drive's folders.
func removeStrayParts(route string) {
	for _, s := range localSegs(route) {
		ents, _ := os.ReadDir(filepath.Join(chunksDir(), s))
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".part") || e.Name() == sidecarName+".tmp" {
				os.Remove(filepath.Join(chunksDir(), s, e.Name()))
			}
		}
	}
}

// pullFile fetches one file into <name>.part, resuming a partial one, then flushes it and
// renames it into place with the comma's modification time (drive stamps depend on it).
// It returns the SHA-256 and picture count of the WHOLE file, computed as it was written.
func pullFile(sc *sftp.Client, f remoteFile, pc *progressCounter, lm *linkMonitor) (fileProof, error) {
	lp := f.lpath()
	part := lp + ".part"
	if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
		return fileProof{}, err
	}
	h := sha256.New()
	cnt := &HEVCCounter{}
	sink := io.Writer(h)
	if strings.HasSuffix(lp, ".hevc") {
		sink = io.MultiWriter(h, cnt)
	}

	// Resume: drop the last 4 MiB of what is here (it may never have reached the drive),
	// and re-hash the rest so the final hash still covers the whole file.
	var keep int64
	if st, err := os.Stat(part); err == nil && st.Size() <= f.size {
		keep = max(0, st.Size()-tailRedo)
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if keep > 0 {
		if err := os.Truncate(part, keep); err != nil {
			return fileProof{}, err
		}
		pf, err := os.Open(part)
		if err != nil {
			return fileProof{}, err
		}
		n, err := io.Copy(sink, pf)
		pf.Close()
		if err != nil || n != keep {
			keep = 0 // could not re-read the prefix: start the file over
		} else {
			flags = os.O_WRONLY | os.O_APPEND
		}
		if keep == 0 {
			h.Reset()
			*cnt = HEVCCounter{}
		}
	}

	// Watch for a dead link from the first request on: opening the file can hang on a
	// frozen connection just as the copy can.
	lm.copyPhase(true)
	defer lm.copyPhase(false)
	rf, err := sc.Open(remotePath + f.rel)
	if err != nil {
		return fileProof{}, err
	}
	defer rf.Close()
	if keep > 0 {
		if _, err := rf.Seek(keep, io.SeekStart); err != nil {
			return fileProof{}, err
		}
	}
	lf, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return fileProof{}, err
	}
	var dst io.Writer = io.MultiWriter(lf, sink)
	if rate := bwLimitBytesPerSec(); rate > 0 {
		dst = &throttleWriter{w: dst, rate: rate, start: time.Now()}
	}
	n, err := io.Copy(countWriter{dst, pc, lm}, rf)
	lm.copyPhase(false)
	if err != nil {
		lf.Close()
		return fileProof{}, err // a transport error: the .part is a valid prefix, resume it next time
	}
	if keep+n != f.size {
		// EOF without an error, short: bytes went missing from the middle. Not a prefix.
		lf.Close()
		os.Remove(part)
		return fileProof{}, fmt.Errorf("%w: %s delivered %d of %d bytes", errShortTransfer, f.rel, keep+n, f.size)
	}
	if err := lf.Sync(); err != nil { // on macOS a full flush to the drive
		lf.Close()
		return fileProof{}, err
	}
	if err := lf.Close(); err != nil {
		return fileProof{}, err
	}
	if err := os.Rename(part, lp); err != nil {
		return fileProof{}, err
	}
	_ = os.Chtimes(lp, f.mtime, f.mtime)
	return fileProof{sum: fmt.Sprintf("%x", h.Sum(nil)), pics: cnt.Pics}, nil
}

func backoff(attempt int) time.Duration {
	s := attempt * 4
	if s > 30 {
		s = 30
	}
	return time.Duration(s) * time.Second
}

// alive reports whether an SSH connection still answers.
func alive(c *ssh.Client) bool { return answers(c, 10*time.Second) }

func answers(c *ssh.Client, within time.Duration) bool {
	if c == nil {
		return false
	}
	reply := make(chan error, 1)
	go func() {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
		reply <- err
	}()
	select {
	case err := <-reply:
		return err == nil
	case <-time.After(within):
		return false
	}
}

// pullRouteResilient downloads a route with automatic reconnect + resume: on a dropped
// connection it redials — re-discovering the comma every few tries in case a reboot
// moved it to a new IP — and continues where it left off. It only returns nil once
// pullRoute has verified every file, so a partial transfer never looks like success.
//
// reuse, when given, is an open connection to try first instead of logging in again (the
// caller keeps ownership unless it fails, in which case it is closed); listed is a
// listing of the route just taken on it.
//
// The retries are there to ride out the comma rebooting mid-transfer (it comes back in a
// minute or two). A comma that has been unplugged never comes back, and the retries used
// to keep going for half an hour per drive — for every drive still queued — before any
// rendering began. So once the comma has been unreachable for COMMA_GONE_SECS (default
// 3 minutes) straight, it counts as disconnected: this returns errCommaGone and the rest
// of the run skips straight to rendering what already transferred.
func pullRouteResilient(route, host string, port int, reuse *ssh.Client, listed []remoteFile) error {
	const maxAttempts = 40
	var lastErr error
	var unreachableSince time.Time
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		var c *ssh.Client
		owned := true
		if reuse != nil && alive(reuse) {
			c, owned = reuse, false
		} else {
			var err error
			c, err = dial(host, port, 15*time.Second)
			if err != nil {
				lastErr = err
				if unreachableSince.IsZero() {
					unreachableSince = time.Now()
				}
			}
		}
		reuse = nil // used at most once, and never again after a failure
		if c != nil {
			unreachableSince = time.Time{}
			h, p := host, port
			lastErr = pullRoute(c, route, listed, func() (*ssh.Client, error) { return dialOrParked(h, p, 15*time.Second) })
			listed = nil
			if owned || lastErr != nil {
				c.Close()
			}
			if lastErr == nil || errors.Is(lastErr, errVerifyFailed) || errors.Is(lastErr, errNoSpace) {
				return lastErr
			}
		}
		if attempt >= maxAttempts {
			break
		}
		if !unreachableSince.IsZero() && time.Since(unreachableSince) >= commaGoneAfter() {
			commaGone.Store(true)
			logf("==> The comma hasn't answered for %s — it looks disconnected. Moving on to render the drives that finished transferring; %s and anything after it are left for the next sync.",
				commaGoneAfter().Round(time.Second), route)
			return fmt.Errorf("%w (%v)", errCommaGone, lastErr)
		}
		logf("   ...transfer of %s dropped (%v); reconnecting (attempt %d/%d)…", route, lastErr, attempt, maxAttempts)
		time.Sleep(backoff(attempt))
		if attempt%3 == 0 && !useUSB() {
			if h, p, cl, e := target(); e == nil {
				host, port = h, p
				cl()
			}
		}
	}
	return lastErr
}

// fetchFromComma downloads a route if the comma has it, on a single login: the same
// connection answers "is it there?" and starts the transfer. onDevice is false when the
// comma could not be reached or no longer has the drive.
//
// When the drive isn't confirmed to be on the comma, onDevice is false and err (if set)
// is why it couldn't be checked — so a caller can say "couldn't reach the comma" rather
// than "not on the comma" when it was the connection that failed.
func fetchFromComma(route, host string, port int) (onDevice bool, err error) {
	if commaGone.Load() {
		// It disconnected earlier in this run: don't wait on it again.
		return false, fmt.Errorf("the comma disconnected earlier in this run")
	}
	c, err := dialOrParked(host, port, 12*time.Second)
	if err != nil {
		return false, fmt.Errorf("couldn't connect: %w", err)
	}
	reportLink(c)
	files, err := listRemoteRoute(c, route)
	if err != nil || len(files) == 0 {
		c.Close()
		if err != nil {
			return false, fmt.Errorf("couldn't list the drive: %w", err)
		}
		return false, nil
	}
	if err = pullRouteResilient(route, host, port, c, files); err != nil {
		c.Close()
	} else {
		parkConn(c)
	}
	return true, err
}

// remoteNewestMtime returns the newest hevc mtime for a route (for the
// "still recording?" check), or 0.
func remoteNewestMtime(c *ssh.Client, route string) int64 {
	if !safeRouteRe.MatchString(route) {
		return 0 // never put an unexpected name into a shell command
	}
	cmd := fmt.Sprintf(`for f in %s%s--*/*.hevc; do [ -e "$f" ] && stat -c %%Y "$f"; done | sort -n | tail -1`, remotePath, route)
	out, _ := runCmd(c, cmd)
	n, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	return n
}
