package main

import (
	"bytes"
	"compress/bzip2"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sourylime/comma-sync/core/internal/zstd"
)

// Trip tracks: a GPX file of where each drive went, from the GPS fixes in the comma's
// qlogs (small per-segment logs — tens of KB to a few hundred KB a minute), and a map of it
// to look at (tripmap.go).
//
// WITH_TRIPS=1 downloads each segment's qlog with the cameras and writes
// <stamp>__track.gpx next to the drive's videos when it is stitched. The track is
// best-effort: a drive with no GPS fix, or a qlog that can't be read, simply has no track,
// and never fails or holds up the drive.
//
// Reading the logs without openpilot's schema. They are Cap'n Proto messages, one Event
// each, whose active member is the struct the first pointer leads to. GPS fixes are
// GpsLocationData structs, recognised by their layout (Cap'n Proto places fields by fixed
// rules, so their positions don't change between openpilot versions):
//
//	bytes 4  speed (Float32, m/s)          bytes 8  latitude (Float64)
//	bytes 16 longitude (Float64)           bytes 24 altitude (Float64, m)
//	bytes 36 horizontal accuracy (Float32) bytes 40 Unix time (Int64, ms)
//	byte 60, first bit: whether there was a fix. Without one the comma logs a guess, which
//	can be hundreds of meters off. Old versions never set it.
//
// and plausibility (coordinates in range and off "null island", a time in 2014–2100, a
// sane speed and accuracy). Both GPS services the comma logs carry the same fixes; repeats
// within half a second are dropped, as are jumps no car could make.

func withTrips() bool { return os.Getenv("WITH_TRIPS") == "1" }

// isQlog names the comma's per-segment qlog in any of its compressions.
func isQlog(name string) bool {
	return name == "qlog" || name == "qlog.bz2" || name == "qlog.zst"
}

// tripSummary is what the apps show for a drive's GPS track.
type tripSummary struct {
	Points     int        `json:"points"`
	DistanceKm float64    `json:"distanceKm"`
	Start      [2]float64 `json:"start"` // lat, lon
	End        [2]float64 `json:"end"`
	File       string     `json:"file"` // the .gpx, relative to the drive's output folder
}

type gpsPoint struct {
	lat, lon, alt float64
	t             int64 // unix ms

	mono   float64 // s, the log's own clock
	fixed  bool    // the comma says it had a fix
	worked bool    // worked out from the car's motion, not measured
}

// qlogBytes returns a segment qlog's decompressed bytes. The last log of a drive is often cut
// short, when the car switched the comma off: what could be read comes back with the error.
func qlogBytes(path string) ([]byte, error) {
	switch {
	case strings.HasSuffix(path, ".bz2"):
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return io.ReadAll(io.LimitReader(bzip2.NewReader(f), qlogMost))
	case strings.HasSuffix(path, ".zst"):
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return io.ReadAll(io.LimitReader(zstd.NewReader(f), qlogMost))
	default:
		return os.ReadFile(path)
	}
}

// qlogMost is more than a minute's log ever unpacks to; a damaged one could claim anything.
const qlogMost = 256 << 20

// tripFromLog returns the GPS fixes in a log, and how the car moved.
func tripFromLog(b []byte) (pts []gpsPoint, ms []motion) {
	eachEvent(b, func(seg []byte) bool {
		if p, ok := gpsFromEvent(seg); ok {
			pts = append(pts, p)
		} else if m, ok := motionFromEvent(seg); ok {
			ms = append(ms, m)
		}
		return true
	})
	return pts, ms
}

// eachEvent walks a stream of Cap'n Proto messages, until told not to go on.
func eachEvent(b []byte, f func(seg []byte) bool) {
	for len(b) >= 8 {
		nseg := int(binary.LittleEndian.Uint32(b)) + 1
		if nseg <= 0 || nseg > 512 {
			break
		}
		hdr := 4 + 4*nseg
		if hdr%8 != 0 {
			hdr += 4
		}
		if len(b) < hdr {
			break
		}
		total := hdr
		var seg0 int
		for i := 0; i < nseg; i++ {
			w := int(binary.LittleEndian.Uint32(b[4+4*i:]))
			if i == 0 {
				seg0 = w * 8
			}
			total += w * 8
		}
		if total > len(b) || seg0 < 8 {
			break
		}
		if !f(b[hdr : hdr+seg0]) {
			return
		}
		b = b[total:]
	}
}

// The events that say which frame went into the video when: the road, driver and wide cameras'
// EncodeIndex. All three begin within a thirtieth of a second.
var encodeEvents = map[uint16]bool{14: true, 74: true, 75: true}

// filmedFrom is the segment a log is of, and when its first frame was filmed, on the log's clock.
func filmedFrom(b []byte) (segment int, at float64, ok bool) {
	eachEvent(b, func(seg []byte) bool {
		ev, dw, pw, is := structAt(seg, 0)
		if !is || dw < 2 || pw == 0 || !encodeEvents[binary.LittleEndian.Uint16(seg[ev*8+8:])] {
			return true
		}
		st, sdw, _, is := structAt(seg, ev+dw)
		if !is || sdw < 4 {
			return true
		}
		d := seg[st*8:]
		num, frame := int32(binary.LittleEndian.Uint32(d[12:])), binary.LittleEndian.Uint32(d[16:])
		filmed, said := float64(binary.LittleEndian.Uint64(d[24:]))/1e9, float64(binary.LittleEndian.Uint64(seg[ev*8:]))/1e9
		if num < 0 || num > 10000 || frame > 2000 || math.Abs(said-filmed) > 5 { // the layout has changed
			return true
		}
		segment, at, ok = int(num), filmed-float64(frame)/20, true
		return false
	})
	return segment, at, ok
}

// structAt follows the struct pointer in word w of seg; ok=false for anything else.
func structAt(seg []byte, w int) (start, dataWords, ptrWords int, ok bool) {
	if (w+1)*8 > len(seg) {
		return 0, 0, 0, false
	}
	v := binary.LittleEndian.Uint64(seg[w*8:])
	if v&3 != 0 || v == 0 {
		return 0, 0, 0, false
	}
	off := int(int32(uint32(v)) >> 2)
	dataWords = int(uint16(v >> 32))
	ptrWords = int(uint16(v >> 48))
	start = w + 1 + off
	if start < 0 || (start+dataWords+ptrWords)*8 > len(seg) {
		return 0, 0, 0, false
	}
	return start, dataWords, ptrWords, true
}

func gpsFromEvent(seg []byte) (gpsPoint, bool) {
	ev, dw, pw, ok := structAt(seg, 0)
	if !ok || pw == 0 {
		return gpsPoint{}, false
	}
	// The event's active member: its first pointer.
	st, sdw, _, ok := structAt(seg, ev+dw)
	if !ok || sdw < 6 {
		return gpsPoint{}, false
	}
	d := seg[st*8 : (st+sdw)*8]
	f32 := func(o int) float64 { return float64(math.Float32frombits(binary.LittleEndian.Uint32(d[o:]))) }
	f64 := func(o int) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(d[o:])) }
	p := gpsPoint{lat: f64(8), lon: f64(16), alt: f64(24), t: int64(binary.LittleEndian.Uint64(d[40:]))}
	speed, acc := f32(4), f32(36)
	switch {
	case math.IsNaN(p.lat) || math.IsNaN(p.lon) || p.lat < -90 || p.lat > 90 || p.lon < -180 || p.lon > 180:
		return gpsPoint{}, false
	case math.Abs(p.lat) < 1e-4 && math.Abs(p.lon) < 1e-4:
		return gpsPoint{}, false // no fix yet ("null island")
	case p.t < 1_400_000_000_000 || p.t > 4_100_000_000_000:
		return gpsPoint{}, false
	case math.IsNaN(speed) || speed < 0 || speed > 150, math.IsNaN(acc) || acc < 0 || acc > 1000:
		return gpsPoint{}, false
	}
	if math.IsNaN(p.alt) || math.Abs(p.alt) > 20000 {
		p.alt = 0
	}
	if dw > 0 {
		p.mono = float64(binary.LittleEndian.Uint64(seg[ev*8:])) / 1e9
	}
	p.fixed = len(d) > 60 && d[60]&1 != 0
	return p, true
}

// cleanTrack sorts fixes by time, drops repeats and impossible jumps.
func cleanTrack(pts []gpsPoint) []gpsPoint {
	sort.SliceStable(pts, func(i, j int) bool { return pts[i].t < pts[j].t })
	if slices.ContainsFunc(pts, func(p gpsPoint) bool { return p.fixed }) {
		pts = slices.DeleteFunc(pts, func(p gpsPoint) bool { return !p.fixed })
	}
	var out []gpsPoint
	for _, p := range pts {
		if n := len(out); n > 0 {
			last := out[n-1]
			dt := float64(p.t-last.t) / 1000
			if dt < 0.5 {
				continue
			}
			if km := haversineKm(last, p); km/dt*3600 > 400 { // faster than 400 km/h: a bad fix
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func haversineKm(a, b gpsPoint) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dLat := (b.lat - a.lat) * rad
	dLon := (b.lon - a.lon) * rad
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(a.lat*rad)*math.Cos(b.lat*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(h)))
}

func summarize(pts []gpsPoint, file string) *tripSummary {
	if len(pts) == 0 {
		return nil
	}
	s := &tripSummary{Points: len(pts), File: file,
		Start: [2]float64{pts[0].lat, pts[0].lon}, End: [2]float64{pts[len(pts)-1].lat, pts[len(pts)-1].lon}}
	for i := 1; i < len(pts); i++ {
		s.DistanceKm += haversineKm(pts[i-1], pts[i])
	}
	s.DistanceKm = math.Round(s.DistanceKm*100) / 100
	return s
}

func tripPath(outdir, stamp string) string {
	return filepath.Join(outdir, stamp+"__track.gpx")
}

// makeTrip writes the drive's track and its map, when trips are on. Never fails the drive.
func makeTrip(segs []string, outdir, stamp string) {
	if !withTrips() {
		return
	}
	if tripIsCurrent(segs, outdir, stamp) {
		return
	}
	defer mapStep(1, "Drawing the map") // whatever came of it: the bar mustn't stop halfway
	mapStep(0, "Reading the GPS logs")
	makeTrack(segs, outdir, stamp)
	if fileExists(tripPath(outdir, stamp)) {
		if err := makeTripMap(outdir, stamp); err != nil {
			logf("      trip map couldn't be made: %v", err)
		}
	}
}

// tripIsCurrent: the drive's track and maps are there, and nothing would make them better. A drive
// that has neither a track nor logs for one has nothing to be made either.
func tripIsCurrent(segs []string, outdir, stamp string) bool {
	if logs := qlogsOf(segs); len(logs) > 0 && !trackIsMade(tripPath(outdir, stamp), logs) {
		return false
	}
	return !fileExists(tripPath(outdir, stamp)) || len(mapsToDraw(outdir, stamp, false)) == 0
}

func trackIsMade(gpx string, logs []string) bool {
	return outputFresh(gpx, logs) && trackIsCurrent(gpx)
}

func qlogsOf(segs []string) (logs []string) {
	for _, s := range segs {
		for _, n := range []string{"qlog.zst", "qlog.bz2", "qlog"} {
			if p := filepath.Join(chunksDir(), s, n); fileExists(p) {
				logs = append(logs, p)
				break
			}
		}
	}
	return logs
}

// makeTrack writes the drive's GPX track from its segments' qlogs, when it isn't already
// there and newer than the logs.
func makeTrack(segs []string, outdir, stamp string) {
	logs := qlogsOf(segs)
	if len(logs) == 0 || trackIsMade(tripPath(outdir, stamp), logs) {
		return
	}
	first := -1
	if len(segs) > 0 {
		first = segNum(segs[0])
	}
	if err := trackFromLogs(logs, first, outdir, stamp); err != nil {
		logf("      GPS track: %v", err)
	}
}

// trackFromLogs writes the track of a drive whose logs are these, in order. When they give none,
// a track that is there already stays. first is the segment its videos begin with, or -1.
func trackFromLogs(logs []string, first int, outdir, stamp string) error {
	out := tripPath(outdir, stamp)
	var pts []gpsPoint
	var ms []motion
	var bad int
	var why error
	filmed := 0.0 // when the videos begin, on the logs' clock
	for i, l := range logs {
		mapStep(0.4*float64(i)/float64(len(logs)), "Reading the GPS logs")
		b, err := qlogBytes(l)
		if err != nil && len(b) == 0 {
			bad, why = bad+1, err
			continue
		}
		p, m := tripFromLog(b)
		pts, ms = append(pts, p...), append(ms, m...)
		if n, at, ok := filmedFrom(b); ok && filmed == 0 && first >= 0 && n >= first {
			filmed = at - 60*float64(n-first)
		}
	}
	if bad > 0 {
		logf("      GPS track: %d of %d logs couldn't be read (%v)", bad, len(logs), why)
	}
	pts = cleanTrack(pts)
	if len(pts) < 2 {
		return errors.New("no GPS fix in this drive's logs")
	}
	var begins time.Time
	if filmed != 0 {
		begins = time.UnixMilli(int64((filmed + clockAhead(pts)) * 1000))
	}
	pts = fillEnds(pts, ms)
	if err := writeTrack(out, stamp, pts, begins); err != nil {
		return fmt.Errorf("it couldn't be written: %w", err)
	}
	s := summarize(pts, filepath.Base(out))
	logf("      GPS track: %s (%.1f km, %d points)", filepath.Base(out), s.DistanceKm, s.Points)
	return nil
}

// clockAhead is how far the time of day is ahead of the logs' clock, in seconds.
func clockAhead(pts []gpsPoint) float64 {
	var ds []float64
	for _, p := range pts {
		if !p.worked {
			ds = append(ds, float64(p.t)/1000-p.mono)
		}
	}
	slices.Sort(ds)
	return ds[len(ds)/2]
}

// trackMaker is written into each track. One without a number is from before the start and the end
// were right, and before 3 it doesn't say when the videos begin. Those are made again when their logs
// are at hand.
const trackMaker = "Comma Sync, track 3"

func trackIsCurrent(gpx string) bool { return trackVersion(gpx) >= 3 }

func trackVersion(gpx string) int {
	f, err := os.Open(gpx)
	if err != nil {
		return 0
	}
	defer f.Close()
	b := make([]byte, 200)
	n, _ := io.ReadFull(f, b)
	_, v, _ := strings.Cut(string(b[:n]), `creator="Comma Sync, track `)
	v, _, _ = strings.Cut(v, `"`)
	num, _ := strconv.Atoi(v)
	return num
}

const videoStartTag = "videoStart"

// videoStart is when the drive's videos begin, as its track says, in unix milliseconds; 0 if it doesn't.
func videoStart(gpx string) int64 {
	f, err := os.Open(gpx)
	if err != nil {
		return 0
	}
	defer f.Close()
	b := make([]byte, 1000)
	n, _ := io.ReadFull(f, b)
	_, v, _ := strings.Cut(string(b[:n]), "<"+videoStartTag+" ")
	_, v, _ = strings.Cut(v, ">")
	v, _, _ = strings.Cut(v, "<")
	at, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return 0
	}
	return at.UnixMilli()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func writeGPX(out, name string, pts []gpsPoint) error { return writeTrack(out, name, pts, time.Time{}) }

// writeTrack writes the track, and when the videos begin if that's known: the comma films before the
// GPS knows where it is, and the viewer shows the two together.
func writeTrack(out, name string, pts []gpsPoint, begins time.Time) error {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<gpx version="1.1" creator="` + trackMaker + `" xmlns="http://www.topografix.com/GPX/1/1">` + "\n")
	fmt.Fprintf(&b, "<trk><name>%s</name>", xmlEscape(name))
	if !begins.IsZero() {
		fmt.Fprintf(&b, `<extensions><%s xmlns="https://github.com/%s">%s</%[1]s></extensions>`, videoStartTag, defaultRepo, begins.UTC().Format(time.RFC3339Nano))
	}
	b.WriteString("<trkseg>\n")
	for _, p := range pts {
		fmt.Fprintf(&b, `<trkpt lat="%.7f" lon="%.7f"><ele>%.1f</ele><time>%s</time></trkpt>`+"\n",
			p.lat, p.lon, p.alt, time.UnixMilli(p.t).UTC().Format(time.RFC3339Nano))
	}
	b.WriteString("</trkseg></trk>\n</gpx>\n")
	part := out + ".part"
	if err := os.WriteFile(part, b.Bytes(), 0o644); err != nil {
		os.Remove(part)
		return err
	}
	return os.Rename(part, out)
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// readTrip summarises an existing GPX track (for the index).
func readTrip(path string) *tripSummary { return summarize(readTrack(path), filepath.Base(path)) }

// readTrack reads the points of a GPX track this app wrote.
func readTrack(path string) []gpsPoint {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var g struct {
		Pts []struct {
			Lat  float64   `xml:"lat,attr"`
			Lon  float64   `xml:"lon,attr"`
			Time time.Time `xml:"time"`
		} `xml:"trk>trkseg>trkpt"`
	}
	if xml.NewDecoder(f).Decode(&g) != nil {
		return nil
	}
	pts := make([]gpsPoint, len(g.Pts))
	for i, p := range g.Pts {
		pts[i] = gpsPoint{lat: p.Lat, lon: p.Lon}
		if !p.Time.IsZero() {
			pts[i].t = p.Time.UnixMilli()
		}
	}
	return pts
}

// Trip summaries are remembered by file size and time, like the video facts, so an index
// reads each track once.
const tripCacheName = "trips.json"

type tripCacheEntry struct {
	Size  int64        `json:"size"`
	MTime int64        `json:"mtime"`
	Trip  *tripSummary `json:"trip"`
}

// tripsFor reads the summaries of every drive folder's track in one pass over the cache. A
// track in a folder that hasn't changed (unmoved) is taken from the cache as it is.
func tripsFor(root string, stamps []string, unmoved map[string]bool) map[string]*tripSummary {
	out := map[string]*tripSummary{}
	cache := map[string]tripCacheEntry{}
	readCacheJSON(tripCacheName, &cache)
	changed := false
	var look []string
	for _, st := range stamps {
		e, ok := cache[tripPath(filepath.Join(root, st), st)]
		if !ok || !unmoved[st] {
			look = append(look, st)
		} else if e.Trip != nil {
			out[st] = e.Trip
		}
	}
	var mu sync.Mutex
	inParallel("trips", len(look), func(i int) {
		st := look[i]
		p := tripPath(filepath.Join(root, st), st)
		fi, err := os.Stat(p)
		if err != nil {
			return
		}
		mu.Lock()
		e, ok := cache[p]
		mu.Unlock()
		fresh := ok && e.Size == fi.Size() && e.MTime == fi.ModTime().UnixNano()
		if !fresh {
			e = tripCacheEntry{Size: fi.Size(), MTime: fi.ModTime().UnixNano(), Trip: readTrip(p)}
		}
		mu.Lock()
		defer mu.Unlock()
		if !fresh {
			cache[p] = e
			changed = true
		}
		if e.Trip != nil {
			out[st] = e.Trip
		}
	})
	if changed {
		writeCacheJSON(tripCacheName, cache)
	}
	return out
}
