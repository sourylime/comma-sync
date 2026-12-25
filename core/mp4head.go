package main

import (
	"encoding/binary"
	"os"
)

// Indexing only needs three facts about a finished video: that it's whole, how long it is,
// and whether it has sound. ffprobe answers that too, but reads the video's entire frame
// table to do it (about 2.4 MB for an hour of driving), which over WiFi from a network
// drive took seconds per video and minutes per library. The facts themselves sit in a few
// hundred bytes at known places, so they are read directly here: a few KB per video.

// boxWindow is how much is read at a time: enough for everything needed from one track.
const boxWindow = 4096

type boxReader struct {
	f    *os.File
	size int64
	at   int64 // where buf starts in the file
	buf  []byte
}

// bytes returns n bytes at off, or nil if the file doesn't have them.
func (r *boxReader) bytes(off int64, n int) []byte {
	if off < 0 || n > boxWindow || off+int64(n) > r.size {
		return nil
	}
	if off < r.at || off+int64(n) > r.at+int64(len(r.buf)) {
		want := min(int64(boxWindow), r.size-off)
		b := make([]byte, want)
		if m, err := r.f.ReadAt(b, off); int64(m) < want {
			_ = err
			return nil
		}
		r.at, r.buf = off, b
	}
	i := off - r.at
	return r.buf[i : i+int64(n)]
}

// boxes calls fn for each MP4 box in [off, end). It returns false when they don't add up —
// a box running past the end is a file cut short, or not an MP4 at all.
func (r *boxReader) boxes(off, end int64, fn func(kind string, body, end int64) bool) bool {
	for n := 0; off < end; n++ {
		h := r.bytes(off, 8)
		if h == nil || n > 1000 {
			return false
		}
		size, body, kind := int64(binary.BigEndian.Uint32(h)), off+8, string(h[4:8])
		switch size {
		case 0: // runs to the end
			size = end - off
		case 1: // the real size follows, in 64 bits
			b := r.bytes(off+8, 8)
			if b == nil {
				return false
			}
			size, body = int64(binary.BigEndian.Uint64(b)), off+16
		}
		if size < body-off || size > end-off {
			return false
		}
		if !fn(kind, body, off+size) {
			return false
		}
		off += size
	}
	return true
}

// readMP4Head reports a video's length in seconds and whether it has an audio track.
// ok=false means this reader can't say (not a plain, complete MP4); ask ffprobe then.
func readMP4Head(path string) (dur float64, audio bool, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, false, false
	}
	r := &boxReader{f: f, size: fi.Size()}

	media := func(kind string, body, _ int64) bool {
		if kind != "hdlr" {
			return true
		}
		b := r.bytes(body, 12)
		if b != nil && string(b[8:12]) == "soun" {
			audio = true
		}
		return b != nil
	}
	track := func(kind string, body, end int64) bool {
		return kind != "mdia" || r.boxes(body, end, media)
	}
	movie := func(kind string, body, end int64) bool {
		switch kind {
		case "mvhd":
			b := r.bytes(body, 32)
			if b == nil {
				return false
			}
			scale, length := uint64(binary.BigEndian.Uint32(b[12:])), uint64(binary.BigEndian.Uint32(b[16:]))
			unknown := uint64(1<<32 - 1)
			if b[0] == 1 {
				scale, length = uint64(binary.BigEndian.Uint32(b[20:])), binary.BigEndian.Uint64(b[24:])
				unknown = 1<<64 - 1
			}
			if scale == 0 || length == unknown {
				return false
			}
			dur = float64(length) / float64(scale)
		case "trak":
			return r.boxes(body, end, track)
		case "mvex":
			return false // fragmented: its length isn't kept here
		}
		return true
	}
	whole := r.boxes(0, r.size, func(kind string, body, end int64) bool {
		return kind != "moov" || r.boxes(body, end, movie)
	})
	if !whole || dur <= 0 {
		return 0, false, false
	}
	return dur, audio, true
}
