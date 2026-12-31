package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// videoFacts is what a finished video's own index says about it. Making a drive's videos asks
// for these a few dozen times, and starting ffprobe for each took longer than the reading.
type videoFacts struct {
	dur      float64 // seconds
	videoDur float64 // of the video stream alone; 0 = not known
	frames   int     // 0 = not known
	height   int     // in pixels; 0 = not known
	hevc     bool    // the video stream is H.265
	comment  string  // the comment tag, where we note what a video was made from
}

// They are remembered from one run to the next, by the file's size and time: on a network drive reading
// them takes a dozen questions for each video.
type keptFact struct {
	Size     int64   `json:"size"`
	Mod      int64   `json:"mod"`
	Dur      float64 `json:"dur"`
	VideoDur float64 `json:"videoDur,omitempty"`
	Frames   int     `json:"frames,omitempty"`
	Height   int     `json:"height,omitempty"`
	Hevc     bool    `json:"hevc,omitempty"`
	Comment  string  `json:"comment,omitempty"`
}

const (
	factsName = "video-facts-2.json"
	factsMost = 4000
)

// loadFacts fills knownFacts from the file, once; its lock is held.
func loadFacts() {
	if knownFacts.m != nil {
		return
	}
	knownFacts.m = map[string]knownFact{}
	kept := map[string]keptFact{}
	readCacheJSON(factsName, &kept)
	for p, k := range kept {
		knownFacts.m[p] = knownFact{k.Size, time.Unix(0, k.Mod), videoFacts{k.Dur, k.VideoDur, k.Frames, k.Height, k.Hevc, k.Comment}}
	}
}

// saveFacts keeps what was learned about the videos in the footage folder.
func saveFacts() {
	knownFacts.Lock()
	defer knownFacts.Unlock()
	if !knownFacts.news {
		return
	}
	knownFacts.news = false
	kept, root := map[string]keptFact{}, rootDir()+string(os.PathSeparator)
	for p, k := range knownFacts.m {
		if len(kept) < factsMost && strings.HasPrefix(p, root) && strings.HasSuffix(p, ".mp4") {
			kept[p] = keptFact{k.size, k.mod.UnixNano(), k.v.dur, k.v.videoDur, k.v.frames, k.v.height, k.v.hevc, k.v.comment}
		}
	}
	writeCacheJSON(factsName, kept)
}

// readAhead learns about all videos of these drives at the same time, instead of one after the other
// as they are asked for.
func readAhead(stamps []string) {
	var mu sync.Mutex
	var all []string
	inParallel("", len(stamps), func(i int) {
		dir := filepath.Join(rootDir(), stamps[i])
		es, _ := os.ReadDir(dir)
		mu.Lock()
		defer mu.Unlock()
		for _, e := range es {
			if strings.HasSuffix(e.Name(), ".mp4") {
				all = append(all, filepath.Join(dir, e.Name()))
			}
		}
	})
	inParallel("", len(all), func(i int) { readVideoFacts(all[i]) })
}

type boxSpan struct{ body, end int64 }

// children gives the first box of each kind inside b.
func (r *boxReader) children(b boxSpan) (map[string]boxSpan, bool) {
	m := map[string]boxSpan{}
	ok := r.boxes(b.body, b.end, func(kind string, body, end int64) bool {
		if _, had := m[kind]; !had {
			m[kind] = boxSpan{body, end}
		}
		return true
	})
	return m, ok
}

// inside follows a path of boxes down from b.
func (r *boxReader) inside(b boxSpan, path ...string) (boxSpan, bool) {
	for _, kind := range path {
		m, ok := r.children(b)
		if b, ok = m[kind], ok && m[kind].end > 0; !ok {
			return boxSpan{}, false
		}
	}
	return b, true
}

// seconds reads a length from an mvhd or mdhd box, which begin alike.
func (r *boxReader) seconds(b boxSpan) (float64, bool) {
	d := r.bytes(b.body, 32)
	if d == nil {
		return 0, false
	}
	scale, n, unknown := uint64(binary.BigEndian.Uint32(d[12:])), uint64(binary.BigEndian.Uint32(d[16:])), uint64(1<<32-1)
	if d[0] == 1 {
		scale, n, unknown = uint64(binary.BigEndian.Uint32(d[20:])), binary.BigEndian.Uint64(d[24:]), 1<<64-1
	}
	if scale == 0 || n == unknown {
		return 0, false
	}
	return float64(n) / float64(scale), true
}

// readVideoFacts reads them from the file itself, a few KB of it. ok=false means it isn't a
// plain, complete MP4 with a length: ask ffprobe then.
func readVideoFacts(path string) (v videoFacts, ok bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return v, false
	}
	// They are asked for again and again in a run, and on a busy network drive each time takes seconds.
	knownFacts.Lock()
	loadFacts()
	k, had := knownFacts.m[path]
	knownFacts.Unlock()
	if had && k.size == fi.Size() && k.mod.Equal(fi.ModTime()) {
		return k.v, true
	}
	if v, ok = readFacts(path); ok {
		if now, err := os.Stat(path); err == nil && now.Size() == fi.Size() && now.ModTime().Equal(fi.ModTime()) {
			knownFacts.Lock()
			knownFacts.news = true
			knownFacts.m[path] = knownFact{fi.Size(), fi.ModTime(), v}
			knownFacts.Unlock()
		}
	}
	return v, ok
}

type knownFact struct {
	size int64
	mod  time.Time
	v    videoFacts
}

var knownFacts struct {
	sync.Mutex
	m    map[string]knownFact
	news bool
}

func readFacts(path string) (v videoFacts, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return v, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return v, false
	}
	r := &boxReader{f: f, size: fi.Size()}
	top, whole := r.children(boxSpan{0, r.size})
	moov, has := top["moov"]
	if !whole || !has {
		return v, false
	}
	seen := false // only the first video stream counts
	whole = r.boxes(moov.body, moov.end, func(kind string, body, end int64) bool {
		b := boxSpan{body, end}
		switch kind {
		case "mvhd":
			var ok bool
			v.dur, ok = r.seconds(b)
			return ok
		case "mvex":
			return false // fragmented: its length isn't kept here
		case "trak":
			hdlr, ok := r.inside(b, "mdia", "hdlr")
			if !ok {
				return false
			}
			h := r.bytes(hdlr.body, 12)
			if h == nil {
				return false
			}
			if seen || string(h[8:12]) != "vide" {
				return true
			}
			seen = true
			if m, ok := r.inside(b, "mdia", "mdhd"); ok {
				v.videoDur, _ = r.seconds(m)
			}
			if m, ok := r.inside(b, "mdia", "minf", "stbl", "stsz"); ok {
				if d := r.bytes(m.body, 12); d != nil {
					v.frames = int(binary.BigEndian.Uint32(d[8:]))
				}
			}
			if m, ok := r.inside(b, "mdia", "minf", "stbl", "stsd"); ok {
				if d := r.bytes(m.body, 44); d != nil { // 8 bytes, then the first entry
					v.height = int(binary.BigEndian.Uint16(d[8+34:]))
					v.hevc = string(d[12:16]) == "hvc1" || string(d[12:16]) == "hev1"
				}
			}
		case "udta":
			meta, ok := r.inside(b, "meta")
			if !ok {
				return true
			}
			meta.body += 4 // version and flags
			if d, ok := r.inside(meta, "ilst", "\xa9cmt", "data"); ok && d.end-d.body > 8 {
				text := r.bytes(d.body+8, int(min(d.end-d.body-8, boxWindow)))
				v.comment = string(text)
			}
		}
		return true
	})
	return v, whole && v.dur > 0
}
