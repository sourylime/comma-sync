package main

import "bytes"

// HEVCCounter counts the coded pictures in a raw HEVC (Annex B) byte stream that is fed to
// it in arbitrary pieces — for example, as a file is being downloaded.
//
// A picture begins at a VCL NAL unit (types 0-31) whose first_slice_segment_in_pic_flag is
// set, so pictures made of several slices still count once. This is the same unit ffprobe
// reports as a "packet" for a raw .hevc file, which is what `ffprobe -count_packets` returns
// and what the engine uses today to size and align every camera.
//
// It never allocates per byte and keeps at most a handful of bytes between Write calls.
type HEVCCounter struct {
	carry []byte
	Pics  int // pictures seen
	NALs  int // NAL units seen (start codes), for sanity checks
}

var startCode = []byte{0, 0, 1}

func (c *HEVCCounter) Write(p []byte) (int, error) {
	buf := p
	if len(c.carry) > 0 {
		buf = make([]byte, 0, len(c.carry)+len(p))
		buf = append(append(buf, c.carry...), p...)
	}
	off := 0
	for {
		i := bytes.Index(buf[off:], startCode)
		if i < 0 {
			// No start code in what's left. Keep only the last two bytes: that is as much of
			// a start code as can be straddling this boundary.
			off = len(buf) - 2
			if off < 0 {
				off = 0
			}
			break
		}
		i += off
		// After the 3-byte start code come two NAL-header bytes, then (for slices) the first
		// byte of the slice header, whose top bit is first_slice_segment_in_pic_flag.
		if i+6 > len(buf) {
			off = i // not enough bytes yet — wait for the next piece
			break
		}
		c.NALs++
		if typ := (buf[i+3] >> 1) & 0x3f; typ < 32 && buf[i+5]&0x80 != 0 {
			c.Pics++
		}
		off = i + 3
	}
	c.carry = append(c.carry[:0], buf[off:]...)
	return len(p), nil
}
