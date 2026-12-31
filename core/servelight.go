package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The largest 360 videos (8192x4096) are more than a web view plays smoothly. For watching here they are
// made smaller, a few seconds at a time, from where one watches on, faster than they play (HTTP Live
// Streaming, which players on Apple's systems take as it is). The videos themselves stay as they are.
// What was made is kept for the last few of them. It stops when nobody asks for more: the video encoder
// may have other work. Web views that can't play H.265 at all get H.264 in the same way ("plain").

const (
	lightSecs = 2  // of each piece: the shorter, the sooner it begins
	lightKept = 5  // videos
	lightRate = 20 // Mbit/s
	lightJobs = 2  // at a time: when the camera is changed, the one before plays on until the next is there
	lightLead = 90 // pieces ahead of the one that was asked for last; players don't ask for more at a time
)

var (
	lightSize = [2]int{5760, 2880}
	lightIdle = 40 * time.Second // without anyone asking, and it stops
	lightTry  = 9 * time.Second  // after so long it has to have made at least as much
	lightTurn = 8 * time.Second  // the longest that one question holds up another
)

type lights struct {
	ctx context.Context
	dir string
	mu  sync.Mutex
	job map[string]*lightJob // by dir
	// Until then this computer is taken to be too slow. Not for good: it may have been busy.
	slow time.Time
}

func (l *lights) tooSlow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Now().Before(l.slow)
}

type lightJob struct {
	video, dir string
	plain      bool // H.264, for a web view that can't play the video itself
	pieces     int
	from, to   int // the pieces that are being made, up to but not to
	stop       context.CancelFunc
	over       chan struct{}
	asked      int       // the last one a player wanted
	when       time.Time // that was
	failed     int       // times in a row
	began      time.Time
	waits      map[*int]bool // for one of its pieces that isn't there yet
}

// needsLight: a 360 video that is wider than web views can keep up with.
func needsLight(path, kind string) bool {
	return strings.HasPrefix(kind, "vr360") && videoHeight(path) > 3000
}

func (s *viewer) light(w http.ResponseWriter, r *http.Request) {
	stamp, name, part := r.PathValue("stamp"), r.PathValue("file"), r.PathValue("part")
	video := filepath.Join(s.folder(stamp), name)
	if !isStamp(stamp) || !driveFile.MatchString(name) || !strings.HasPrefix(name, stamp+"__") || !lightPart.MatchString(part) {
		http.NotFound(w, r)
		return
	}
	fi, err := os.Stat(video)
	secs := mp4Duration(video)
	if err != nil || secs <= 0 {
		http.NotFound(w, r)
		return
	}
	dir := filepath.Join(s.lights.dir, stamp+"-"+strconv.FormatInt(fi.Size(), 36)+"-"+strconv.FormatInt(fi.ModTime().Unix(), 36))
	if strings.HasPrefix(r.URL.Path, "/plain/") {
		dir += plainEnd
	}
	pieces := int((secs + lightSecs - 0.05) / lightSecs)
	if part == "index.m3u8" {
		s.lights.use(dir)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n#EXT-X-MAP:URI=\"init.mp4\"\n", lightSecs)
		for i := range pieces {
			fmt.Fprintf(w, "#EXTINF:%.3f,\n%d.m4s\n", min(lightSecs, secs-float64(i*lightSecs)), i)
		}
		fmt.Fprint(w, "#EXT-X-ENDLIST\n")
		return
	}
	n := 0
	if part == "init.mp4" { // the page may say which piece it wants after it
		n, _ = strconv.Atoi(r.FormValue("then"))
		n = max(0, min(n, pieces-1))
	} else {
		if n, _ = strconv.Atoi(strings.TrimSuffix(part, ".m4s")); n >= pieces {
			http.NotFound(w, r)
			return
		}
	}
	file := filepath.Join(dir, part)
	if !s.lights.wait(r.Context(), file, video, dir, n, pieces, part == "init.mp4") {
		http.Error(w, "it couldn't be made", http.StatusServiceUnavailable)
		return
	}
	serveNew(w, r, file)
}

// serveNew sends a video that may have been put in place just now. Windows can refuse to open it for
// a moment more, which http.ServeFile would call "not found".
func serveNew(w http.ResponseWriter, r *http.Request, file string) {
	f, err := os.Open(file)
	for i := 0; err != nil && i < 40 && pause(r.Context(), r.Context()); i++ {
		f, err = os.Open(file)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, "", time.Time{}, f)
}

// plainEnd marks the folders with pieces in H.264.
const plainEnd = "-plain"

var lightPart = regexp.MustCompile(`^(index\.m3u8|init\.mp4|[0-9]{1,6}\.m4s)$`)

// use notes that this one is watched now, and throws away those beyond the last few.
func (l *lights) use(dir string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now) // pieces that are made later change it, too, but only of the one that is watched
	es, _ := os.ReadDir(l.dir)
	type old struct {
		path string
		when time.Time
	}
	var all []old
	for _, e := range es {
		if fi, err := e.Info(); err == nil && e.IsDir() {
			all = append(all, old{filepath.Join(l.dir, e.Name()), fi.ModTime()})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].when.After(all[j].when) })
	for i, o := range all {
		if i >= lightKept && o.path != dir {
			l.end(o.path)
			_ = os.RemoveAll(o.path)
		}
	}
}

// wait has a piece made, if it isn't there, and says whether it is.
func (l *lights) wait(ctx context.Context, file, video, dir string, n, pieces int, first bool) bool {
	me := new(int) // this question
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if j := l.job[dir]; j != nil {
			delete(j.waits, me)
		}
	}()
	for {
		l.mu.Lock()
		if fileExists(file) {
			if j := l.job[dir]; j != nil {
				j.when = time.Now()
				if !first {
					j.asked = n
				}
			} else if !first { // it was given up when nobody asked: on from the next that is missing
				l.goOn(video, dir, n, pieces, 0)
			}
			l.mu.Unlock()
			return true
		}
		if time.Now().Before(l.slow) && !strings.HasSuffix(dir, plainEnd) {
			l.mu.Unlock()
			return false
		}
		j := l.job[dir]
		if j != nil && j.failed > 2 {
			l.end(dir)
			l.mu.Unlock()
			return false
		}
		// What is made now, or right after it, is worth waiting for; else it goes on from here. But first
		// those who wait for what is made now get it: a player may ask for the beginning and for the middle
		// at the same time, and if each began anew for itself, neither would ever get anything.
		away := j != nil && !first && (n < j.from || n > j.next()+1 || n >= j.to)
		if away && len(j.waits) > 0 && !j.waits[me] && time.Since(j.began) < lightTurn {
			l.mu.Unlock()
			if !pause(ctx, l.ctx) {
				return false
			}
			continue
		}
		if j == nil || away {
			failed := 0
			if j != nil {
				failed = j.failed
				l.end(dir)
			}
			l.begin(video, dir, n, pieces, failed)
		}
		if j = l.job[dir]; !first {
			j.asked = n
		}
		j.when = time.Now()
		j.waits[me] = true
		l.mu.Unlock()
		if !pause(ctx, l.ctx) {
			return false
		}
	}
}

func pause(a, b context.Context) bool {
	select {
	case <-a.Done():
		return false
	case <-b.Done():
		return false
	case <-time.After(80 * time.Millisecond):
		return true
	}
}

func piece(dir string, n int) string { return filepath.Join(dir, strconv.Itoa(n)+".m4s") }

// next is the first of its pieces that isn't there yet.
func (j *lightJob) next() int {
	n := j.from
	for n < j.to && fileExists(piece(j.dir, n)) {
		n++
	}
	return n
}

// end stops what is being made of one; the lock is held.
func (l *lights) end(dir string) {
	if j := l.job[dir]; j != nil {
		j.stop()
		<-j.over
		delete(l.job, dir)
	}
}

// begin makes the pieces from n to the next that is there already, though not too far ahead; the lock is held.
func (l *lights) begin(video, dir string, n, pieces, failed int) {
	if l.job == nil {
		l.job = map[string]*lightJob{}
	}
	for len(l.job) >= lightJobs { // the one that was asked for longest ago makes way
		oldest := ""
		for d, j := range l.job {
			if oldest == "" || j.when.Before(l.job[oldest].when) {
				oldest = d
			}
		}
		l.end(oldest)
	}
	to := n + 1
	for to < pieces && to-n < lightLead && !fileExists(piece(dir, to)) {
		to++
	}
	ctx, stop := context.WithCancel(l.ctx)
	j := &lightJob{video: video, dir: dir, plain: strings.HasSuffix(dir, plainEnd), pieces: pieces, from: n, to: to, stop: stop, over: make(chan struct{}), asked: n, when: time.Now(), failed: failed, began: time.Now(), waits: map[*int]bool{}}
	l.job[dir] = j
	go func() {
		go func() { // nobody watches any more
			tick := time.NewTicker(min(time.Second, lightTry/3))
			defer tick.Stop()
			began, tried := time.Now(), false
			for {
				select {
				case <-j.over:
					return
				case <-tick.C:
					l.mu.Lock()
					idle := time.Since(j.when) > lightIdle
					// The video itself plays better then. For the plain one there is nothing better.
					if ran := time.Since(began); !tried && !j.plain && ran > lightTry {
						tried = true
						if made := j.next() - j.from; made < j.to-j.from && float64(made*lightSecs) < ran.Seconds() {
							l.slow, idle = time.Now().Add(time.Hour), true
							fmt.Fprintf(os.Stderr, "the smaller video: %d s made in %.0f s, so this computer is too slow for it\n", made*lightSecs, ran.Seconds())
						}
					}
					l.mu.Unlock()
					if idle {
						stop()
						return
					}
				}
			}
		}()
		err := makeLight(ctx, j)
		close(j.over)
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.job[dir] != j {
			return
		}
		if ctx.Err() != nil {
			delete(l.job, dir)
			return
		}
		if err != nil || j.next() < j.to {
			fmt.Fprintf(os.Stderr, "the smaller video: %v\n", err)
			if j.failed++; j.failed > 2 {
				return
			}
		} else {
			j.failed = 0
		}
		delete(l.job, dir)
		l.goOn(video, dir, j.asked, pieces, j.failed)
	}()
}

// goOn makes what is missing after the piece that was asked for last, if it is soon needed; the lock is held.
func (l *lights) goOn(video, dir string, asked, pieces, failed int) {
	for k := asked + 1; k < pieces && k < asked+lightLead/2; k++ {
		if !fileExists(piece(dir, k)) {
			l.begin(video, dir, k, pieces, failed)
			return
		}
	}
}

// plainScale: as large as it is, up to what H.264 players everywhere take.
func plainScale(h int) string {
	if h > 1440 {
		return "scale=-2:1440:flags=fast_bilinear"
	}
	return "scale=trunc(iw/2)*2:trunc(ih/2)*2"
}

// wholeHead: the beginning of a video in pieces, with its index, and all of it.
func wholeHead(b []byte) bool {
	has := false
	for len(b) >= 8 {
		n := binary.BigEndian.Uint32(b)
		if n < 8 || int64(n) > int64(len(b)) {
			return false
		}
		has = has || string(b[4:8]) == "moov"
		b = b[n:]
	}
	return has && len(b) == 0
}

func makeLight(ctx context.Context, j *lightJob) error {
	w, h, rate, crf := lightSize[0], lightSize[1], fmt.Sprintf("%dM", lightRate), "24"
	var encode encodeArgs
	var scale string
	if j.plain {
		encode, scale, rate, crf = videoEncodeArgs, plainScale(videoHeight(j.video)), "10M", "23"
	} else {
		if encode = hevcEncoder(w, h); encode == nil { // as much as H.264 can hold
			w, h = 4096, 2048
			encode = extraEncoder(w, h)
		}
		scale = fmt.Sprintf("scale=%d:%d:flags=fast_bilinear", w, h)
	}
	run := filepath.Join(j.dir, "run")
	_ = os.RemoveAll(run)
	if err := os.MkdirAll(run, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(run)
	at := strconv.Itoa(j.from * lightSecs)
	pre, fc, label, enc := encode("[0:v]"+scale+",setsar=1[v]", rate, crf)
	args := append([]string{"-y", "-v", "error", "-nostdin"}, pre...)
	args = append(args, inputHWArgs(j.video)...)
	args = append(args, "-ss", at, "-i", j.video, "-t", strconv.Itoa((j.to-j.from)*lightSecs), "-filter_complex", fc, "-map", label, "-map", "0:a?")
	args = append(args, enc...)
	if j.plain && slices.Contains(enc, "veryfast") { // it only has to last while it is watched
		args = append(args, "-preset", "superfast")
	}
	// No pictures out of order: they would move each run of pieces by a moment, so that they don't join.
	args = append(args, "-bf", "0", "-c:a", "copy", "-g", strconv.Itoa(lightSecs*20), "-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", lightSecs),
		"-f", "hls", "-hls_time", strconv.Itoa(lightSecs), "-hls_playlist_type", "vod", "-hls_segment_type", "fmp4",
		"-hls_flags", "independent_segments", "-hls_fmp4_init_filename", "init.mp4", "-start_number", strconv.Itoa(j.from),
		"-hls_segment_filename", filepath.ToSlash(filepath.Join(run, "%d.m4s")), filepath.ToSlash(filepath.Join(run, "index.m3u8"))) // ffmpeg looks for a / to know where init.mp4 goes
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	tail := &strings.Builder{}
	cmd.Stderr = tail
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var scales map[uint32]uint32
	// A piece is whole once the next one has been begun, or all is over.
	take := func(over bool) {
		// Read and not moved: ffmpeg has it open to the end, and Windows moves no open files.
		if first := filepath.Join(j.dir, "init.mp4"); !fileExists(first) {
			if b, err := os.ReadFile(filepath.Join(run, "init.mp4")); err == nil && wholeHead(b) {
				_ = writeWhole(first, b)
			}
		}
		for n := j.from; n < j.to; n++ {
			at := filepath.Join(run, strconv.Itoa(n)+".m4s")
			if fileExists(at) && (over || fileExists(filepath.Join(run, strconv.Itoa(n+1)+".m4s"))) {
				b, err := os.ReadFile(at)
				if err != nil {
					continue
				}
				if scales == nil {
					head, _ := os.ReadFile(filepath.Join(j.dir, "init.mp4"))
					scales = timescales(head)
				}
				laterBy(b, scales, uint64(j.from*lightSecs))
				if os.WriteFile(at, b, 0o600) == nil {
					_ = os.Rename(at, piece(j.dir, n))
				}
			}
		}
	}
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("%w: %s", err, strings.TrimSpace(tail.String()))
			}
			take(true)
			return nil
		case <-tick.C:
			take(false)
		}
	}
}

// eachBox calls f for every box in b, and for those in the kinds that only hold others.
func eachBox(b []byte, f func(kind string, body []byte)) {
	for off := 0; off < len(b); {
		kind, size, hdr, ok := boxHeader(b, off)
		if !ok {
			return
		}
		body := b[off+hdr : off+size]
		f(kind, body)
		switch kind {
		case "moov", "trak", "mdia", "moof", "traf":
			eachBox(body, f)
		}
		off += size
	}
}

// timescales says how many parts a second has in each track of a video whose head this is.
func timescales(head []byte) map[uint32]uint32 {
	out, track := map[uint32]uint32{}, uint32(0)
	eachBox(head, func(kind string, d []byte) {
		at := 12 // after two dates of four bytes each, or eight
		if len(d) > 0 && d[0] == 1 {
			at = 20
		}
		if len(d) < at+4 {
			return
		}
		switch v := binary.BigEndian.Uint32(d[at:]); kind {
		case "tkhd":
			track = v
		case "mdhd":
			out[track] = v
		}
	})
	return out
}

// laterBy moves a piece to where it belongs: ffmpeg has each run begin at zero.
func laterBy(b []byte, scales map[uint32]uint32, secs uint64) {
	track := uint32(0)
	eachBox(b, func(kind string, d []byte) {
		switch {
		case kind == "tfhd" && len(d) >= 8:
			track = binary.BigEndian.Uint32(d[4:])
		case kind == "tfdt" && len(d) >= 12 && d[0] == 1:
			binary.BigEndian.PutUint64(d[4:], binary.BigEndian.Uint64(d[4:])+secs*uint64(scales[track]))
		case kind == "tfdt" && len(d) >= 8 && d[0] == 0:
			binary.BigEndian.PutUint32(d[4:], binary.BigEndian.Uint32(d[4:])+uint32(secs)*scales[track])
		case kind == "sidx" && len(d) >= 20 && d[0] == 1:
			binary.BigEndian.PutUint64(d[12:], binary.BigEndian.Uint64(d[12:])+secs*uint64(binary.BigEndian.Uint32(d[8:])))
		case kind == "sidx" && len(d) >= 16 && d[0] == 0:
			binary.BigEndian.PutUint32(d[12:], binary.BigEndian.Uint32(d[12:])+uint32(secs)*binary.BigEndian.Uint32(d[8:]))
		}
	})
}
