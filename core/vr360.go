package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// vrView is one way to make the 360/180 video: which cameras are in it, and where.
type vrView struct {
	id    string   // VR_VIEW
	what  string   // for people, with the view
	name  string   // for people, in progress and errors
	label string   // the file is <stamp>__<label>.mp4; players look for "_180" at the end
	cams  []string // what it's made from; all of them are needed
}

// The first one is the default.
var vrViews = []vrView{
	{"360", "360° (all three cameras)", "360 video", "vr360", []string{"wide", "driver", "road"}},
	{"driver", "180° (driver)", "180 video", "driver_180", []string{"driver"}},
	{"wide", "180° (wide)", "180 video", "wide_180", []string{"wide"}},
	{"wide-road", "180° (road over wide)", "180 video", "wide_road_180", []string{"wide", "road"}},
}

func vrViewFor(id string) vrView {
	for _, v := range vrViews {
		if v.id == id {
			return v
		}
	}
	return vrViews[0]
}

// vrQuality is how large the picture is and how much room it gets. The front half is a
// square of front x front pixels, which is the whole of a 180 video and half of a 360 one.
//
// The sizes come from what headsets can play and what the cameras see (1928x1208). Meta's
// limits are about 8192x4096 for 360 and 5760x5760 for a flat 180, in H.265. The road camera
// only covers the middle quarter, so it is the one that gains from a larger picture: it gets
// 472 pixels across with a front of 2048, 943 with 4096 and 1326 with 5760.
type vrQuality struct {
	id    string // VR_QUALITY
	front int
	hevc  bool // H.264 can't hold more than about 9 million pixels, and nothing plays that much of it
	mbit  int  // for a 360 video; see vrView.mbit
}

// The first one is the default.
var vrQualities = []vrQuality{
	{"best", 4096, true, 100},
	{"high", 2880, true, 50},
	{"standard", 2048, false, 30}, // what 1.3.0 made
	{"low", 1440, false, 12},
}

func vrQualityFor(id string) vrQuality {
	for _, q := range vrQualities {
		if q.id == id {
			return q
		}
	}
	return vrQualities[0]
}

// cost is how long a video of this quality takes, in the measure of extra.cost.
func (q vrQuality) cost() float64 { return 0.13 + 0.77*float64(q.front*q.front)/(1440*1440) }

// size is the picture's, in pixels. The best 180 video with the road camera on top is larger
// than the others: the road picture is the one that still gains from it.
func (v vrView) size(q vrQuality) (w, h int) {
	switch {
	case v.id == "360":
		return 2 * q.front, q.front
	case v.id == "wide-road" && q.id == "best":
		return 5760, 5760
	}
	return q.front, q.front
}

// mbit is the bitrate to aim for, in Mbit/s. The wide camera, already shown at its full size,
// gains more from this than from a larger picture.
func (v vrView) mbit(q vrQuality) int {
	switch v.id {
	case "360":
		return q.mbit
	case "wide-road":
		return q.mbit * 8 / 10
	}
	return q.mbit * 6 / 10
}

// render makes the video for a VR headset, in the equirectangular projection.
//
// 360: a picture of everything around, twice as wide as it is high. The wide camera fills the front half, the
// driver camera wraps the rear, and the sharp road camera is laid over the center of the
// front, lined up from that drive's own footage so trees and cars match across the edge.
//
// 180: only the front half, square, with the driver camera, the wide one, or the wide one
// with the road camera over its center. A camera covers it just as it does its half of the
// 360 video.
//
// Like the other outputs: hardware-decodes on macOS, writes atomically to a ".part" file it
// only renames once ffprobe confirms it's playable, and skips if it already exists, unless a
// better quality is asked for now. A drive without the cameras it needs is skipped. Each
// view has its own file, so choosing another one adds a video and leaves the earlier one alone.
func (v vrView) render(ctx context.Context, q vrQuality, outdir, stamp, suffix string, pg *progressGroup) error {
	at := func(cam string) string { return filepath.Join(outdir, stamp+"__"+cam+suffix+".mp4") }
	var inputs []string
	for _, c := range v.cams {
		if !mp4OK(at(c)) {
			logf("      %s: needs %s — skipped for %s", v.what, strings.Join(v.cams, " + "), stamp)
			return nil
		}
		inputs = append(inputs, at(c))
	}

	w, h := v.size(q)
	if q.hevc && hevcEncoder(w, h) == nil {
		q = vrQualityFor("standard")
		logf("      %s: nothing here can encode %dx%d H.265, so it's made in standard quality", v.what, w, h)
		w, h = v.size(q)
	}
	out := at(v.label)
	if mp4OK(out) && outputFresh(out, inputs) {
		if videoHeight(out) >= h {
			logf("      %s already rendered — skipped re-encode: %s", v.what, filepath.Base(out))
			return nil
		}
		logf("      %s: making it again, in %s quality", v.what, q.id)
	}
	size := int64(mp4Duration(inputs[0]) * float64(v.mbit(q)) * 1e6 / 8)
	inputs, here, err := workInputs(ctx, inputs, size, pg)
	if err != nil {
		return extraFailed(ctx, v.name, out, stamp, err)
	}
	original := at
	at = func(cam string) string {
		if i := slices.Index(v.cams, cam); i >= 0 {
			return inputs[i]
		}
		return original(cam)
	}
	part := workPart(out, here)
	os.Remove(part)

	// The audio travels with the ROAD camera (qcamera.ts is the road view), so the road
	// is the reference and the others move onto its timeline. Shifting the road instead
	// would leave the sound trailing the picture.
	maxShift := 0.0 // the largest time shift applied, for the output check
	shift := func(cam string) string {
		if !mp4OK(at("road")) {
			return ""
		}
		lag := camLagSecs(at("road"), at(cam), "road", cam)
		if lag == 0 {
			return ""
		}
		maxShift = math.Max(maxShift, math.Abs(lag))
		return fmt.Sprintf("setpts=PTS-%.4f/TB,", lag)
	}
	// The road overlay for a front half of n x n pixels. Its place is measured per drive in
	// native wide space; the road region is square here because the wide is stretched
	// non-uniformly.
	road := func(n int) (size, x, y int) {
		a := calibrateRoadOverlay(at("wide"), at("road"))
		f := float64(n)
		return even(f * a.scale), int(a.x*f/1928 + 0.5), int(a.y*f/1208 + 0.5)
	}

	// Lanczos where a picture gets smaller, to keep what detail there is room for.
	over := func(under, cam string, n, left int) string {
		rs, rx, ry := road(n)
		return fmt.Sprintf("[%s:v]scale=%d:%d:flags=lanczos[road];[%s][road]overlay=%d:%d:shortest=1,setsar=1[v]",
			cam, rs, rs, under, left+rx, ry)
	}
	var fc string
	switch v.id {
	case "360":
		wideShift, drvShift := shift("wide"), shift("driver")
		// The driver camera looks backward, so its middle is where the picture's two ends meet.
		fc = fmt.Sprintf("[0:v]%[1]sscale=%[3]d:%[3]d,setsar=1[front];"+
			"[1:v]%[2]sscale=%[3]d:%[3]d,setsar=1,split[d1][d2];"+
			"[d1]crop=%[4]d:%[3]d:0:0[right];[d2]crop=%[4]d:%[3]d:%[4]d:0[left];"+
			"[left][front][right]hstack=inputs=3[all];", wideShift, drvShift, h, h/2) +
			over("all", "2", h, h/2)
	case "wide-road":
		fc = fmt.Sprintf("[0:v]%sscale=%d:%d[front];", shift("wide"), w, h) + over("front", "1", h, 0)
	default:
		fc = fmt.Sprintf("[0:v]%sscale=%d:%d,setsar=1[v]", shift(v.cams[0]), w, h)
	}

	args := []string{"-y", "-loglevel", "error"}
	for _, p := range inputs {
		args = append(args, inputHWArgs(p)...)
		args = append(args, "-i", p)
	}
	encode, bitrate := extraEncoder(w, h), fmt.Sprintf("%dM", v.mbit(q))
	if q.hevc {
		encode = hevcEncoder(w, h)
	}
	pre, encFC, vLabel, encArgs := encode(fc, bitrate, "20")
	args = append(pre, args...)
	args = append(args, "-filter_complex", encFC, "-map", vLabel, "-map", "0:a?")
	args = append(args, encArgs...)
	// No +faststart on purpose: we keep moov at the END of the file so addSpherical can
	// grow it without shifting mdat (which would invalidate the sample chunk offsets).
	args = append(args, "-c:a", "copy", "-f", "mp4", part)

	err = runFFmpegProgress(ctx, args, mp4Duration(inputs[0]), 0, v.name, pg)
	if err := extraRenderOK(err, part, inputs, maxShift); err != nil {
		return extraFailed(ctx, v.name, out, stamp, err)
	}
	if err := addSpherical(part, v.id != "360"); err != nil {
		// The picture is still right; players just can't tell by themselves what it is.
		logf("      %s: metadata injection skipped (%v) — set the projection to equirectangular in your viewer", v.what, err)
	}
	if err := deliver(part, out, v.name); err != nil {
		return extraFailed(ctx, v.name, out, stamp, err)
	}
	logf("      %s, %dx%d, headset-ready: %s", v.what, w, h, filepath.Base(out))
	return nil
}

// sphericalXML is the Google Spherical Video V1 payload (equirectangular, mono) that
// VR players read to auto-detect a 360 clip — byte-for-byte the metadata verified
// working in a headset.
const sphericalXML = "<rdf:SphericalVideo\n" +
	" xmlns:rdf='http://www.w3.org/1999/02/22-rdf-syntax-ns#'\n" +
	" xmlns:GSpherical='http://ns.google.com/videos/1.0/spherical/'>\n" +
	"  <GSpherical:ProjectionType>equirectangular</GSpherical:ProjectionType>\n" +
	"  <GSpherical:SourceCount>3</GSpherical:SourceCount>\n" +
	"  <GSpherical:Spherical>True</GSpherical:Spherical>\n" +
	"  <GSpherical:Stitched>True</GSpherical:Stitched>\n" +
	"  <GSpherical:StitchingSoftware>Comma Sync</GSpherical:StitchingSoftware>\n" +
	"</rdf:SphericalVideo>"

// sphericalUUID is the fixed box UUID for Spherical Video V1.
var sphericalUUID = []byte{0xff, 0xcc, 0x82, 0x63, 0xf8, 0x55, 0x4a, 0x93, 0x88, 0x14, 0x58, 0x7a, 0x02, 0x52, 0x1f, 0xdd}

// boxHeader reads the size/type of the MP4 box at off within b.
func boxHeader(b []byte, off int) (typ string, size, hdr int, ok bool) {
	if off+8 > len(b) {
		return "", 0, 0, false
	}
	size = int(binary.BigEndian.Uint32(b[off : off+4]))
	typ = string(b[off+4 : off+8])
	hdr = 8
	if size == 1 {
		if off+16 > len(b) {
			return "", 0, 0, false
		}
		size = int(binary.BigEndian.Uint64(b[off+8 : off+16]))
		hdr = 16
	} else if size == 0 {
		size = len(b) - off
	}
	if size < hdr || off+size > len(b) {
		return "", 0, 0, false
	}
	return typ, size, hdr, true
}

// findChild returns the [start,size,hdr] of the first direct child box of the given
// type within b[start+hdr : start+size].
func findChild(b []byte, parentStart, parentSize, parentHdr int, want string) (start, size, hdr int, ok bool) {
	off := parentStart + parentHdr
	end := parentStart + parentSize
	for off < end {
		t, s, h, k := boxHeader(b, off)
		if !k {
			break
		}
		if t == want {
			return off, s, h, true
		}
		off += s
	}
	return 0, 0, 0, false
}

// isVideoTrak reports whether the trak box (at trakStart) has a video media handler.
func isVideoTrak(b []byte, trakStart, trakSize, trakHdr int) bool {
	ms, mz, mh, ok := findChild(b, trakStart, trakSize, trakHdr, "mdia")
	if !ok {
		return false
	}
	hs, _, hh, ok := findChild(b, ms, mz, mh, "hdlr")
	if !ok {
		return false
	}
	// hdlr payload: version+flags(4), pre_defined(4), handler_type(4)
	ht := hs + hh + 8
	return ht+4 <= len(b) && string(b[ht:ht+4]) == "vide"
}

// setBoxSize rewrites a box's size field in place (handles 32- and 64-bit).
func setBoxSize(b []byte, boxStart, hdr, newSize int) {
	if hdr == 16 {
		binary.BigEndian.PutUint32(b[boxStart:boxStart+4], 1)
		binary.BigEndian.PutUint64(b[boxStart+8:boxStart+16], uint64(newSize))
	} else {
		binary.BigEndian.PutUint32(b[boxStart:boxStart+4], uint32(newSize))
	}
}

// mp4Box makes a box from its type and contents.
func mp4Box(typ string, parts ...[]byte) []byte {
	b := append(make([]byte, 4), typ...)
	for _, p := range parts {
		b = append(b, p...)
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	return b
}

// spherical360Box says that the picture is all of the sphere, in the older (V1) form that
// every player knows. It goes at the end of the video track.
func spherical360Box() []byte { return mp4Box("uuid", sphericalUUID, []byte(sphericalXML)) }

// spherical180Boxes say that the picture is only the front half of the sphere: a quarter of
// the full width is missing on either side. That takes the newer (V2) form, in the video's
// sample description. There is no V1 box next to it, because a player that reads only V1
// tends to ignore the missing part and would stretch the picture all the way around; without
// it such a player goes by the "_180" in the file name.
// https://github.com/google/spatial-media/blob/master/docs/spherical-video-v2-rfc.md
func spherical180Boxes() []byte {
	version := make([]byte, 4) // and flags: none
	quarter := []byte{0x40, 0, 0, 0}
	none := make([]byte, 4)
	return append(
		mp4Box("st3d", version, []byte{0}), // one picture for both eyes
		mp4Box("sv3d",
			mp4Box("svhd", version, []byte("Comma Sync\x00")),
			mp4Box("proj",
				mp4Box("prhd", version, none, none, none),                  // looking straight ahead
				mp4Box("equi", version, none, none, quarter, quarter)))..., // top, bottom, left, right
	)
}

// addSpherical writes into an MP4 what headsets and YouTube need to know to show it as a
// 360 or 180 video. It requires the file to have moov at the END (no faststart) so growing
// moov never shifts mdat.
func addSpherical(path string, half bool) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	fileSize := int(fi.Size())

	// Walk top-level boxes to locate moov (and anything after it).
	moovOff := -1
	for off := 0; off+8 <= fileSize; {
		var hdr [16]byte
		if _, err := f.ReadAt(hdr[:8], int64(off)); err != nil {
			return err
		}
		size := int(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		if size == 1 {
			if _, err := f.ReadAt(hdr[8:16], int64(off+8)); err != nil {
				return err
			}
			size = int(binary.BigEndian.Uint64(hdr[8:16]))
		} else if size == 0 {
			size = fileSize - off
		}
		if size < 8 {
			return fmt.Errorf("bad box %q at %d", typ, off)
		}
		if typ == "moov" {
			moovOff = off
			break
		}
		off += size
	}
	if moovOff < 0 {
		return fmt.Errorf("moov not found")
	}

	// Read moov + everything after it into memory (moov is small; mdat is before it).
	tail := make([]byte, fileSize-moovOff)
	if _, err := f.ReadAt(tail, int64(moovOff)); err != nil {
		return err
	}
	tail, err = insertSpherical(tail, half)
	if err != nil {
		return err
	}
	if _, err := f.WriteAt(tail, int64(moovOff)); err != nil {
		return err
	}
	return f.Truncate(int64(moovOff + len(tail)))
}

type boxAt struct{ start, size, hdr int }

// insertSpherical returns b, which starts with moov, with the right box added to its video
// track and every box around that one made larger to match.
func insertSpherical(b []byte, half bool) ([]byte, error) {
	typ, size, hdr, ok := boxHeader(b, 0)
	if !ok || typ != "moov" {
		return nil, fmt.Errorf("moov parse failed")
	}
	around := []boxAt{{0, size, hdr}} // the boxes the new one goes into, outermost first
	for off := hdr; off < size; {
		t, s, h, ok := boxHeader(b, off)
		if !ok {
			break
		}
		if t == "trak" && isVideoTrak(b, off, s, h) {
			around = append(around, boxAt{off, s, h})
			break
		}
		off += s
	}
	if len(around) == 1 {
		return nil, fmt.Errorf("video trak not found")
	}

	trak := around[1]
	at, box := trak.start+trak.size, spherical360Box()
	if half {
		in := trak
		for _, want := range []string{"mdia", "minf", "stbl", "stsd"} {
			start, size, hdr, ok := findChild(b, in.start, in.size, in.hdr, want)
			if !ok {
				return nil, fmt.Errorf("%s not found", want)
			}
			in = boxAt{start, size, hdr}
			around = append(around, in)
		}
		// stsd: version and flags, a count, then the entry that describes the video.
		start := in.start + in.hdr + 8
		_, size, hdr, ok := boxHeader(b, start)
		if !ok || start+size > in.start+in.size {
			return nil, fmt.Errorf("video sample description not found")
		}
		around = append(around, boxAt{start, size, hdr})
		// The entry has 78 bytes of its own, then the decoder's configuration, which the new
		// boxes come right after. Others, such as pasp, have to stay behind them.
		at, box = 0, spherical180Boxes()
		for _, want := range []string{"avcC", "hvcC"} {
			if s, z, _, ok := findChild(b, start, size, hdr+78, want); ok {
				at = s + z
			}
		}
		if at == 0 {
			return nil, fmt.Errorf("decoder configuration not found")
		}
	}

	out := make([]byte, 0, len(b)+len(box))
	out = append(append(append(out, b[:at]...), box...), b[at:]...)
	for _, p := range around {
		setBoxSize(out, p.start, p.hdr, p.size+len(box))
	}
	return out, nil
}
