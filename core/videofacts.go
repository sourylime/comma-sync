package main

import (
	"encoding/binary"
	"os"
)

// videoFacts is what a finished video's own index says about it. Making a drive's videos asks
// for these a few dozen times, and starting ffprobe for each took longer than the reading.
type videoFacts struct {
	dur      float64 // seconds
	videoDur float64 // of the video stream alone; 0 = not known
	frames   int     // 0 = not known
	height   int     // in pixels; 0 = not known
	comment  string  // the comment tag, where we note what a video was made from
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
