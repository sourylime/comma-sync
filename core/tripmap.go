package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Trip maps: a picture of where a drive went, <stamp>__map.pdf (light) or
// <stamp>__map_dark.pdf, next to the .gpx track it is drawn from. Every computer can open a PDF, and as it is drawn with lines rather than dots
// it stays sharp however far it is zoomed in.
//
// The streets come from the maps downloaded in Settings (offlinemaps.go), or else from the internet
// (maptiles.go). Without them (MAP_STREETS=0, or neither to be had) the map is the route alone, and
// it is drawn again with them when they can be had.

func mapPath(outdir, stamp string, dark bool) string {
	if dark {
		return filepath.Join(outdir, stamp+"__map_dark.pdf")
	}
	return filepath.Join(outdir, stamp+"__map.pdf")
}

// mapStyles (MAP_STYLE: light, dark or both): which maps to draw, as whether each is dark.
func mapStyles() []bool {
	switch os.Getenv("MAP_STYLE") {
	case "dark":
		return []bool{true}
	case "both":
		return []bool{false, true}
	}
	return []bool{false}
}

// The note in a map file: how it was drawn, so that it's known when to draw it again. Part: some of
// it lies outside the downloaded maps, and the internet couldn't be reached.
const mapNote, mapNotePart, mapNoteStreets = "comma-sync-map 1", "comma-sync-map 1 part", "comma-sync-map 1 streets"

// streetsDown is why there were no streets from the internet when they were last asked for in this
// run, and when that was. The drives right after that don't wait for them as well; mendMaps adds
// them later.
var streetsDown struct {
	why   error
	until time.Time
}

func onlineStreets() bool { return streetsDown.why == nil || time.Now().After(streetsDown.until) }

func streetsWanted() bool { return mapStreets() && (onlineStreets() || len(offlinePacks()) > 0) }

// mapTiles gets the streets for a map: from the downloaded maps when they have all of it, else from
// the internet, else what the downloaded ones do have. note says which it came to.
func mapTiles(ids []tileID) (tiles map[tileID]*mapTile, note string) {
	if !mapStreets() {
		return nil, mapNote
	}
	here, all := offlineTiles(ids)
	if all {
		return here, mapNoteStreets
	}
	if onlineStreets() {
		got, err := fetchTiles(ids)
		streetsDown.why, streetsDown.until = err, time.Now().Add(2*time.Minute)
		if err == nil {
			return got, mapNoteStreets
		}
		if len(here) == 0 {
			logf("      trip map: no streets for it now (%v)", err)
			if len(offlinePacks()) > 0 {
				logf("      The drive is outside the maps you downloaded.")
			} else {
				tellOfOfflineMaps()
			}
		} else {
			logf("      trip map: part of the drive is outside the maps you downloaded, and has no streets for now (%v)", err)
		}
	}
	if len(here) == 0 {
		return nil, mapNote
	}
	return here, mapNotePart
}

var tellOfOfflineMaps = sync.OnceFunc(func() {
	logf("      Settings, Maps can download whole states and countries, to have the streets without the internet.")
})

// mapsUnderWay is which of how many maps is being made, so that one bar shows them all.
var mapsUnderWay = struct{ index, total int }{0, 1}

var noMapSteps bool // in the viewer, whose maps are no part of a run

// mapStep moves the bar: share is how much of this drive's map is done.
func mapStep(share float64, doing string) {
	if noMapSteps {
		return
	}
	w := mapsUnderWay
	emit(ProgressEvent{Type: "progress", Route: curRoute, Phase: "maps", Percent: (float64(w.index) + share) / float64(max(1, w.total)) * 100, Message: doing})
}

// makeTripMap draws the maps of a drive that has a track, except those that are good already.
func makeTripMap(outdir, stamp string) error { return drawTripMaps(outdir, stamp, false) }

// mapsToDraw is which maps of a drive that has a track are missing, out of date or without their
// streets: dark or not, and the note in the one there is now. again: all of them.
func mapsToDraw(outdir, stamp string, again bool) map[bool]string {
	gpx := tripPath(outdir, stamp)
	todo := map[bool]string{}
	styles := mapStyles()
	// One in the other style, from before the track changed, would go on showing the old one.
	if other := !styles[0]; len(styles) == 1 && fileExists(mapPath(outdir, stamp, other)) && !outputFresh(mapPath(outdir, stamp, other), []string{gpx}) {
		styles = append(styles, other)
	}
	for _, dark := range styles {
		note, out := "", mapPath(outdir, stamp, dark)
		if outputFresh(out, []string{gpx}) {
			note = noteOf(out)
		}
		if again || note != mapNoteStreets && (note != mapNote && note != mapNotePart || streetsWanted()) {
			todo[dark] = note
		}
	}
	return todo
}

// drawTripMaps does that. again: also the good ones, but never one with streets as one without.
func drawTripMaps(outdir, stamp string, again bool) error {
	gpx := tripPath(outdir, stamp)
	todo := mapsToDraw(outdir, stamp, again)
	if len(todo) == 0 {
		return nil
	}
	pts := readTrack(gpx)
	if len(pts) < 2 {
		return errors.New("the track has no points in it")
	}
	mapStep(0.4, "Getting the streets")
	tiles, kind := mapTiles(newMapView(pts, false).tiles())
	mapStep(0.8, "Drawing the map")
	for dark, note := range todo {
		if mapStreets() && kind != mapNoteStreets && note == mapNoteStreets {
			logf("      trip map: the one there is stays, as a new one would lack streets")
			continue
		}
		if note == kind && !again {
			continue // it would be no better than the one there is
		}
		out := mapPath(outdir, stamp, dark)
		part := out + ".part"
		err := os.WriteFile(part, newMapView(pts, dark).draw(pts, tiles).bytes("Trip map", kind), 0o644)
		if err == nil {
			err = os.Rename(part, out)
		}
		if err != nil {
			os.Remove(part)
			return err
		}
		logf("      trip map: %s", filepath.Base(out))
	}
	mapStep(1, "Drawing the map")
	return nil
}

// mendMaps adds the streets to the maps in the footage folder that were made without them, or
// without some of them, because they couldn't be had then. It comes after the maps of the run's own
// drives; when those couldn't get them just now, the older ones have to wait for the next run.
func mendMaps() {
	if !withTrips() || !mapStreets() {
		return
	}
	es, _ := os.ReadDir(rootDir())
	found := make([]bool, len(es))
	inParallel("", len(es), func(i int) { // one after the other, each would wait for a network drive's answer
		name := es[i].Name()
		outdir := filepath.Join(rootDir(), name)
		if !es[i].IsDir() || strings.HasPrefix(name, ".") {
			return
		}
		for _, dark := range mapStyles() {
			if n := noteOf(mapPath(outdir, name, dark)); (n == mapNote || n == mapNotePart) && fileExists(tripPath(outdir, name)) {
				found[i] = true
				return
			}
		}
	})
	var bare []string
	for i, e := range es {
		if found[i] {
			bare = append(bare, e.Name())
		}
	}
	if len(bare) == 0 {
		return
	}
	if !onlineStreets() && len(offlinePacks()) == 0 {
		logf("      %d map(s) without all their streets, which can't be had now. The next sync tries again, and so does opening one from the list of drives.", len(bare))
		return
	}
	streetsDown.why = nil
	curRoute = ""
	defer func() { mapsUnderWay.index, mapsUnderWay.total = 0, 1 }()
	better := 0
	for i, stamp := range bare {
		mapsUnderWay.index, mapsUnderWay.total = i, len(bare)
		emit(ProgressEvent{Type: "drive", Phase: "maps", Index: i + 1, Total: len(bare),
			Message: fmt.Sprintf("Map %d of %d — adding the streets to the map of %s", i+1, len(bare), stamp)})
		outdir := filepath.Join(rootDir(), stamp)
		if err := makeTripMap(outdir, stamp); err != nil {
			logf("      %s: %v", stamp, err)
		} else if noteOf(mapPath(outdir, stamp, mapStyles()[0])) == mapNoteStreets {
			better++
		}
		if streetsDown.why != nil && len(offlinePacks()) == 0 {
			break // the others would fare no better
		}
	}
	if left := len(bare) - better; left > 0 {
		logf("      %d map(s) still without all their streets. The next sync tries again, and so does opening one from the list of drives.", left)
	}
}

func noteOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 80)
	n, _ := f.Read(b)
	lines := bytes.Split(b[:n], []byte("\n"))
	if len(lines) < 3 || len(lines[1]) < 6 {
		return ""
	}
	return string(lines[1][6:])
}

// cmdTripMap makes sure a drive's map is there and says where: {"file":"…"}, and with both
// kinds the dark one as well, {"file":"…","dark":"…"}. "noStreets" says why the streets that
// should be on it aren't. The apps ask when the map is opened,
// so that drives from before there were maps get one too.
func cmdTripMap(stamp string) error {
	if stamp != filepath.Base(stamp) || strings.HasPrefix(stamp, ".") {
		return errors.New("not a drive")
	}
	outdir := filepath.Join(rootDir(), stamp)
	if !fileExists(tripPath(outdir, stamp)) {
		return errors.New("this drive has no GPS track")
	}
	mapTries = 2 // someone is waiting for it
	if err := makeTripMap(outdir, stamp); err != nil {
		return fmt.Errorf("the map couldn't be made: %w", err)
	}
	styles := mapStyles()
	made := map[string]string{"file": mapPath(outdir, stamp, styles[0])}
	if len(styles) > 1 {
		made["dark"] = mapPath(outdir, stamp, true)
	}
	if err := streetsDown.why; err != nil && noteOf(made["file"]) == mapNote {
		made["noStreets"] = err.Error()
	}
	out, _ := json.Marshal(made)
	fmt.Println(string(out))
	return nil
}

// mapView is the piece of the world on the page. The world is a square from 0 to 1 across
// and down (web Mercator, as the tiles are).
type mapView struct {
	dark       bool
	offline    bool // the streets are from a downloaded map
	page       pdfPage
	x, y, w, h float64 // the map's place on the page
	left, top  float64 // the world position of its top left corner
	scale      float64 // points for the whole world
	zoom       float64 // the same as a zoom level
}

// shade picks a colour for the kind of map this is.
func (v *mapView) shade(light, dark uint32) uint32 {
	if v.dark {
		return dark
	}
	return light
}

func toWorld(p gpsPoint) [2]float64 {
	lat := math.Max(-85, math.Min(85, p.lat)) * math.Pi / 180
	return [2]float64{(p.lon + 180) / 360, (1 - math.Asinh(math.Tan(lat))/math.Pi) / 2}
}

const mapMargin, mapHead, mapFoot = 30, 46, 24

func newMapView(pts []gpsPoint, dark bool) *mapView {
	lo, hi := toWorld(pts[0]), toWorld(pts[0])
	for _, p := range pts {
		q := toWorld(p)
		for i := range q {
			lo[i], hi[i] = math.Min(lo[i], q[i]), math.Max(hi[i], q[i])
		}
	}
	dx, dy := math.Max(hi[0]-lo[0], 1e-9), math.Max(hi[1]-lo[1], 1e-9)
	v := &mapView{dark: dark, page: pdfPage{w: 792, h: 612}}
	v.page.halo = v.shade(0xffffff, 0x1b1e23)
	if dy > dx*1.1 {
		v.page.w, v.page.h = 612, 792
	}
	v.x, v.y = mapMargin, mapMargin+mapHead
	v.w, v.h = v.page.w-2*mapMargin, v.page.h-2*mapMargin-mapHead-mapFoot
	v.scale = math.Min((v.w-90)/dx, (v.h-90)/dy)
	// A drive around the block still gets its neighbourhood: at least 1.2 km across.
	v.scale = math.Min(v.scale, math.Max(v.w, v.h)/(1200/v.metres(pts[0].lat)))
	v.left = (lo[0]+hi[0])/2 - v.w/2/v.scale
	v.top = (lo[1]+hi[1])/2 - v.h/2/v.scale
	v.zoom = math.Log2(v.scale / 512)
	return v
}

// metres is how many metres the whole world is across at this latitude.
func (v *mapView) metres(lat float64) float64 {
	return 40_075_017 * math.Cos(math.Max(-85, math.Min(85, lat))*math.Pi/180)
}

func (v *mapView) at(q [2]float64) [2]float64 {
	return [2]float64{v.x + (q[0]-v.left)*v.scale, v.y + (q[1]-v.top)*v.scale}
}

func (v *mapView) tileZoom() int {
	return max(0, min(mapMaxZoom, int(math.Round(v.zoom))))
}

func (v *mapView) tiles() []tileID {
	z := v.tileZoom()
	n := float64(int(1) << z)
	var out []tileID
	for y := int(v.top * n); y <= int((v.top+v.h/v.scale)*n); y++ {
		for x := int(math.Floor(v.left * n)); x <= int((v.left+v.w/v.scale)*n); x++ {
			if y >= 0 && y < int(n) && x >= 0 && x < int(n) {
				out = append(out, tileID{z, x, y})
			}
		}
	}
	return out
}

// shapes gives every feature of a layer with its points placed on the page, leaving out the
// ones that aren't on the map.
func (v *mapView) shapes(tiles map[tileID]*mapTile, layer string, f func(mapFeature)) {
	ids := make([]tileID, 0, len(tiles))
	for id := range tiles {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b tileID) int { return (a.y-b.y)<<20 + a.x - b.x })
	for _, id := range ids {
		n := float64(int(1) << id.z)
		for _, ft := range tiles[id].layers[layer] {
			out := ft
			out.parts = nil
			seen := false
			for _, part := range ft.parts {
				lo, hi := [2]float64{1e9, 1e9}, [2]float64{-1e9, -1e9}
				pts := make([][2]float64, len(part))
				for i, q := range part {
					p := v.at([2]float64{(float64(id.x) + q[0]) / n, (float64(id.y) + q[1]) / n})
					pts[i] = p
					for k := range p {
						lo[k], hi[k] = math.Min(lo[k], p[k]), math.Max(hi[k], p[k])
					}
				}
				seen = seen || (hi[0] >= v.x && lo[0] <= v.x+v.w && hi[1] >= v.y && lo[1] <= v.y+v.h)
				out.parts = append(out.parts, pts)
			}
			if seen {
				f(out)
			}
		}
	}
}

// between reads a width off a list of (zoom, width) pairs.
func between(zoom float64, stops ...float64) float64 {
	if zoom <= stops[0] {
		return stops[1]
	}
	for i := 2; i < len(stops); i += 2 {
		if zoom <= stops[i] {
			t := (zoom - stops[i-2]) / (stops[i] - stops[i-2])
			return stops[i-1] + t*(stops[i+1]-stops[i-1])
		}
	}
	return stops[len(stops)-1]
}

type roadStyle struct {
	classes     []string
	width       []float64
	fill, edge  [2]uint32 // on a light map, on a dark one
	from, label float64   // from which zoom it is drawn, and named
}

// From the least to the most important, which is the order they are drawn in. Thin ones are
// all edge, so on a dark map that has to be lighter than the ground too.
var roadStyles = []roadStyle{
	{[]string{"service", "track"}, []float64{13, 0.4, 16, 2}, [2]uint32{0xffffff, 0x3a3e47}, [2]uint32{0xdfdad2, 0x2f333a}, 13.2, 99},
	{[]string{"minor", "raceway"}, []float64{11.5, 0.35, 13, 1.3, 16, 4.5}, [2]uint32{0xffffff, 0x434852}, [2]uint32{0xd8d3ca, 0x353941}, 11.5, 13.6},
	{[]string{"tertiary"}, []float64{10, 0.4, 13, 2, 16, 5.5}, [2]uint32{0xffffff, 0x4d535e}, [2]uint32{0xcfc9bf, 0x3c414a}, 10, 12.6},
	{[]string{"secondary"}, []float64{9, 0.4, 11, 1.2, 13, 2.6, 16, 6.5}, [2]uint32{0xfffbe6, 0x5e5b4e}, [2]uint32{0xcdc4a8, 0x48463d}, 9, 12},
	{[]string{"primary"}, []float64{7, 0.4, 11, 1.7, 13, 3.2, 16, 7.5}, [2]uint32{0xfdeeb5, 0x776a45}, [2]uint32{0xd9bf6e, 0x574e36}, 7, 11.4},
	{[]string{"trunk"}, []float64{5, 0.4, 11, 2, 13, 3.6, 16, 8}, [2]uint32{0xfbdc96, 0x8f7740}, [2]uint32{0xd9ab52, 0x655431}, 5, 11},
	{[]string{"motorway"}, []float64{4, 0.5, 10, 2, 13, 4, 16, 9}, [2]uint32{0xf8c879, 0xab823d}, [2]uint32{0xd3913a, 0x745a30}, 4, 11},
}

func (v *mapView) draw(pts []gpsPoint, tiles map[tileID]*mapTile) *pdfPage {
	p := &v.page
	for _, t := range tiles {
		v.offline = v.offline || t.offline
	}
	p.op("1 J 1 j")
	p.fillColor(v.shade(0xffffff, 0x16181c))
	p.rect(0, 0, p.w, p.h)
	p.op("f")

	// The map itself, kept inside its frame.
	p.op("q")
	p.rect(v.x, v.y, v.w, v.h)
	p.op("W n")
	p.fillColor(v.shade(0xf5f3ee, 0x22252a))
	p.rect(v.x, v.y, v.w, v.h)
	p.op("f")
	if tiles != nil {
		v.drawGround(tiles)
		v.drawRoads(tiles)
	} else {
		v.drawGrid()
	}

	route := make([][2]float64, len(pts))
	for i, q := range pts {
		route[i] = v.at(toWorld(q))
	}
	for _, s := range []struct {
		w float64
		c uint32
	}{{6.5, v.shade(0xffffff, 0x0f1114)}, {3.8, v.shade(0x1f5fd6, 0x5b9bff)}} {
		p.lineColor(s.c)
		p.op("%s w", num(s.w))
		p.path(route, false)
		p.op("S")
	}
	start, end := route[0], route[len(route)-1]
	labels := &mapLabels{v: v, route: route}
	labels.take(start[0]-9, start[1]-9, 18, 18)
	labels.take(end[0]-9, end[1]-9, 18, 18)
	if tiles != nil {
		labels.draw(tiles)
	}
	v.pin(end, finishColor)
	v.pin(start, startColor)
	p.op("Q")
	p.lineColor(v.shade(0xb9b4aa, 0x454a54))
	p.op("0.6 w")
	p.rect(v.x, v.y, v.w, v.h)
	p.op("S")

	v.drawText(pts, tiles != nil)
	return p
}

const startColor, finishColor = 0x1f9d55, 0xd63031

func (v *mapView) pin(at [2]float64, color uint32) {
	v.page.fillColor(0xffffff)
	v.page.dot(at[0], at[1], 7)
	v.page.op("f")
	v.page.fillColor(color)
	v.page.dot(at[0], at[1], 5)
	v.page.op("f")
}

// drawText is everything around the map: when, how far, the scale, and whose map it is.
func (v *mapView) drawText(pts []gpsPoint, streets bool) {
	p := &v.page
	first, last := pts[0], pts[len(pts)-1]
	km := summarize(pts, "").DistanceKm
	title, line := "Trip map", fmt.Sprintf("%.1f km (%.1f mi)", km, km/1.609344)
	if first.t > 0 && last.t >= first.t {
		a, b := time.UnixMilli(first.t).Local(), time.UnixMilli(last.t).Local()
		title = a.Format("Monday, January 2, 2006")
		line = fmt.Sprintf("%s – %s  ·  %s  ·  %s", a.Format("3:04 PM"), b.Format("3:04 PM"), minutes(b.Sub(a)), line)
	}
	p.text(title, fontBold, 17, v.x, mapMargin+15, 1, 0, v.shade(0x22252b, 0xf0f2f5), 0)
	p.text(line, fontPlain, 10.5, v.x, mapMargin+32, 1, 0, v.shade(0x565b66, 0xa9aeb9), 0)

	y := v.y + v.h + 16
	x := v.x + 4
	for _, m := range []struct {
		color uint32
		name  string
	}{{startColor, "Start"}, {finishColor, "Finish"}} {
		p.fillColor(m.color)
		p.dot(x, y-3, 4)
		p.op("f")
		p.text(m.name, fontPlain, 9, x+8, y, 1, 0, v.shade(0x3a3f4a, 0xc6cad3), 0)
		x += 20 + textWidth(m.name, fontPlain, 9)
	}
	// A scale: the longest round distance that fits.
	perKm := v.scale / v.metres(first.lat) * 1000
	unit := 0.1
	for _, u := range []float64{0.2, 0.5, 1, 2, 5, 10, 20, 50, 100, 200, 500, 1000} {
		if u*perKm <= 110 {
			unit = u
		}
	}
	x += 10
	p.lineColor(v.shade(0x3a3f4a, 0xc6cad3))
	p.op("1 w")
	p.path([][2]float64{{x, y - 6}, {x, y - 1}, {x + unit*perKm, y - 1}, {x + unit*perKm, y - 6}}, false)
	p.op("S")
	name := num(unit) + " km"
	if unit < 1 {
		name = num(unit*1000) + " m"
	}
	p.text(name, fontPlain, 9, x+unit*perKm+6, y, 1, 0, v.shade(0x3a3f4a, 0xc6cad3), 0)

	if streets {
		who := "OpenFreeMap © OpenMapTiles  Data from OpenStreetMap"
		if v.offline {
			who = "VersaTiles  Data © OpenStreetMap contributors"
		}
		w := textWidth(who, fontPlain, 8)
		x := v.x + v.w - w
		p.text(who, fontPlain, 8, x, y, 1, 0, v.shade(0x7a7f89, 0x8b909b), 0)
		p.links = append(p.links, pdfLink{x, y - 9, w, 12, "https://www.openstreetmap.org/copyright"})
	}
}

func minutes(d time.Duration) string {
	m := int(d.Round(time.Minute).Minutes())
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

func (v *mapView) drawGrid() {
	v.page.lineColor(v.shade(0xe6e2da, 0x30343b))
	v.page.op("0.5 w")
	for x := v.x + 36; x < v.x+v.w; x += 36 {
		v.page.path([][2]float64{{x, v.y}, {x, v.y + v.h}}, false)
	}
	for y := v.y + 36; y < v.y+v.h; y += 36 {
		v.page.path([][2]float64{{v.x, y}, {v.x + v.w, y}}, false)
	}
	v.page.op("S")
}

func (v *mapView) drawGround(tiles map[tileID]*mapTile) {
	p := &v.page
	area := func(layer string, color uint32, want func(mapFeature) bool) {
		p.fillColor(color)
		v.shapes(tiles, layer, func(f mapFeature) {
			if f.kind != 3 || !want(f) {
				return
			}
			for _, ring := range f.parts {
				p.path(ring, true)
			}
			p.op("f*")
		})
	}
	class := func(names ...string) func(mapFeature) bool {
		return func(f mapFeature) bool { return slices.Contains(names, f.str("class")) }
	}
	any := func(mapFeature) bool { return true }
	area("landuse", v.shade(0xeeebe4, 0x272a30), class("residential", "suburb", "neighbourhood"))
	area("landuse", v.shade(0xe9e6e2, 0x2b2d34), class("commercial", "industrial", "retail", "railway"))
	area("landcover", v.shade(0xf3ecd2, 0x33302a), class("sand"))
	area("landcover", v.shade(0xe3ecd4, 0x232d27), class("grass", "farmland"))
	area("landcover", v.shade(0xd3e3c3, 0x20302a), class("wood"))
	area("landcover", v.shade(0xfafcfd, 0x343a42), class("ice"))
	area("park", v.shade(0xd9e8c9, 0x223329), any)
	area("landuse", v.shade(0xdbe7cd, 0x253229), class("cemetery", "pitch", "playground", "stadium", "golf_course"))
	area("water", v.shade(0xabd0e6, 0x1c4258), func(f mapFeature) bool { return f.str("brunnel") != "tunnel" })
	area("aeroway", v.shade(0xdedbe2, 0x2f2d36), any)

	p.lineColor(v.shade(0xabd0e6, 0x1c4258))
	p.op("%s w", num(between(v.zoom, 9, 0.4, 13, 1, 16, 2.5)))
	v.lines(tiles, "waterway", func(f mapFeature) bool { return f.str("brunnel") != "tunnel" })
	if v.zoom > 10 {
		p.lineColor(v.shade(0xd3cfd9, 0x3f3c47))
		p.op("%s w", num(between(v.zoom, 10, 0.8, 13, 3, 16, 10)))
		v.lines(tiles, "aeroway", any)
	}
}

func (v *mapView) lines(tiles map[tileID]*mapTile, layer string, want func(mapFeature) bool) {
	n := 0
	v.shapes(tiles, layer, func(f mapFeature) {
		if f.kind == 2 && want(f) {
			for _, l := range f.parts {
				v.page.path(l, false)
				n++
			}
		}
	})
	if n > 0 {
		v.page.op("S")
	}
}

func (v *mapView) drawRoads(tiles map[tileID]*mapTile) {
	p := &v.page
	if v.zoom > 9 {
		p.lineColor(v.shade(0xc3bfc8, 0x4f4b57))
		p.op("%s w", num(between(v.zoom, 9, 0.4, 14, 0.9)))
		v.lines(tiles, "transportation", func(f mapFeature) bool { return f.str("class") == "rail" })
	}
	if v.zoom > 14 {
		p.lineColor(v.shade(0xcfc6b6, 0x4c483f))
		p.op("0.7 w [2 2] 0 d")
		v.lines(tiles, "transportation", func(f mapFeature) bool { return f.str("class") == "path" })
		p.op("[] 0 d")
	}
	for _, edge := range []bool{true, false} {
		for _, s := range roadStyles {
			if v.zoom < s.from {
				continue
			}
			w := between(v.zoom, s.width...)
			for _, ramp := range []bool{true, false} {
				rw := w
				if ramp {
					rw *= 0.6
				}
				switch {
				case edge:
					p.lineColor(v.shade(s.edge[0], s.edge[1]))
					p.op("%s w", num(rw+math.Min(1.1, rw*0.5)))
				case rw < 0.8:
					continue // too thin for more than its edge
				default:
					p.lineColor(v.shade(s.fill[0], s.fill[1]))
					p.op("%s w", num(rw))
				}
				v.lines(tiles, "transportation", func(f mapFeature) bool {
					return slices.Contains(s.classes, f.str("class")) && (f.num("ramp") == 1) == ramp
				})
			}
		}
	}
	if v.zoom < 12 {
		p.lineColor(v.shade(0xb3a8bd, 0x75698a))
		p.op("0.7 w [3 2] 0 d")
		v.lines(tiles, "boundary", func(f mapFeature) bool { return f.num("admin_level") <= 4 && f.num("maritime") == 0 })
		p.op("[] 0 d")
	}
}

// mapLabels puts names on the map, the important ones first, where nothing else is yet.
type mapLabels struct {
	v     *mapView
	route [][2]float64
	taken [][4]float64
}

// takeRoute keeps names off the route from here on.
func (m *mapLabels) takeRoute() {
	last := [2]float64{-99, -99}
	for i, q := range m.route {
		if i > 0 { // long steps are filled in
			p := m.route[i-1]
			for n := int(math.Hypot(q[0]-p[0], q[1]-p[1]) / 8); n > 0; n-- {
				t := float64(n) * 8 / math.Hypot(q[0]-p[0], q[1]-p[1])
				m.take(p[0]+t*(q[0]-p[0])-3, p[1]+t*(q[1]-p[1])-3, 6, 6)
			}
		}
		if math.Hypot(q[0]-last[0], q[1]-last[1]) >= 6 {
			m.take(q[0]-3, q[1]-3, 6, 6)
			last = q
		}
	}
}

func (m *mapLabels) take(x, y, w, h float64) {
	if v := m.v; x > v.x+v.w || y > v.y+v.h || x+w < v.x || y+h < v.y {
		return // no name goes there anyway
	}
	m.taken = append(m.taken, [4]float64{x, y, x + w, y + h})
}

func (m *mapLabels) free(x, y, w, h float64) bool {
	v := m.v
	if x < v.x+2 || y < v.y+2 || x+w > v.x+v.w-2 || y+h > v.y+v.h-2 {
		return false
	}
	for _, t := range m.taken {
		if x < t[2] && x+w > t[0] && y < t[3] && y+h > t[1] {
			return false
		}
	}
	return true
}

func nameOf(f mapFeature) string {
	for _, k := range []string{"name", "name:latin", "name_int", "name_en"} {
		if s := f.str(k); s != "" && pdfText(s) != nil {
			return s
		}
	}
	return ""
}

// flat puts a level name with its middle at a place.
func (m *mapLabels) flat(s string, f pdfFont, size float64, at [2]float64, color uint32) bool {
	w := textWidth(s, f, size)
	if size >= 11 && !m.free(at[0]-w/2-2, at[1]-size/2-1, w+4, size+3) { // a town may step aside
		for _, dy := range []float64{size * 1.4, -size * 1.4} {
			if m.free(at[0]-w/2-2, at[1]+dy-size/2-1, w+4, size+3) {
				at[1] += dy
				break
			}
		}
	}
	if !m.free(at[0]-w/2-2, at[1]-size/2-1, w+4, size+3) {
		return false
	}
	m.take(at[0]-w/2-2, at[1]-size/2-1, w+4, size+3)
	m.v.page.text(s, f, size, at[0]-w/2, at[1]+size*0.35, 1, 0, color, size*0.28)
	return true
}

func (m *mapLabels) draw(tiles map[tileID]*mapTile) {
	v := m.v
	type place struct {
		name  string
		order float64
		size  float64
		font  pdfFont
		color uint32
		at    [2]float64
	}
	var ps []place
	kinds := []struct {
		class string
		size  float64
		font  pdfFont
		color uint32
		from  float64
	}{
		{"city", 14, fontBold, v.shade(0x2b2f38, 0xeef0f4), 0}, {"town", 11, fontBold, v.shade(0x363b45, 0xe0e3e9), 7}, {"village", 9.5, fontBold, v.shade(0x4a4f5a, 0xc9cdd6), 9.5},
		{"suburb", 9, fontPlain, v.shade(0x666b76, 0xa6abb7), 11}, {"quarter", 8.5, fontPlain, v.shade(0x747985, 0x989daa), 12.5}, {"neighbourhood", 8, fontPlain, v.shade(0x747985, 0x989daa), 13},
		{"hamlet", 8, fontPlain, v.shade(0x666b76, 0xa6abb7), 11.5}, {"island", 9, fontItalic, v.shade(0x666b76, 0xa6abb7), 10},
	}
	v.shapes(tiles, "place", func(f mapFeature) {
		for i, k := range kinds {
			if f.str("class") == k.class && v.zoom >= k.from && f.kind == 1 {
				if n := nameOf(f); n != "" {
					ps = append(ps, place{n, float64(i)*100 + f.num("rank"), k.size, k.font, k.color, f.parts[0][0]})
				}
			}
		}
	})
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].order < ps[j].order })
	said := map[string]bool{}
	routeTaken := false
	for _, q := range ps {
		if !routeTaken && q.order >= 200 { // only cities and towns may cover some of it
			m.takeRoute()
			routeTaken = true
		}
		if !said[q.name] && m.flat(q.name, q.font, q.size, q.at, q.color) {
			said[q.name] = true
		}
	}
	if !routeTaken {
		m.takeRoute()
	}
	m.shields(tiles)
	m.roads(tiles)
	v.shapes(tiles, "water_name", func(f mapFeature) {
		if n := nameOf(f); n != "" && !said[n] && len(f.parts) > 0 && len(f.parts[0]) > 0 {
			said[n] = m.flat(n, fontItalic, 8.5, f.parts[0][len(f.parts[0])/2], v.shade(0x4b7f9f, 0x86bbd8))
		}
	})
}

// shields puts the numbers of the big roads on them.
func (m *mapLabels) shields(tiles map[tileID]*mapTile) {
	v := m.v
	put := map[string][][2]float64{}
	v.shapes(tiles, "transportation_name", func(f mapFeature) {
		ref, class := f.str("ref"), f.str("class")
		if f.kind != 2 || ref == "" || len(ref) > 8 || pdfText(ref) == nil || !slices.Contains([]string{"motorway", "trunk", "primary"}, class) {
			return
		}
		for _, l := range f.parts {
			at := l[len(l)/2]
			w := textWidth(ref, fontBold, 6.5) + 6
			near := slices.ContainsFunc(put[ref], func(q [2]float64) bool { return math.Hypot(q[0]-at[0], q[1]-at[1]) < 220 })
			if near || !m.free(at[0]-w/2-2, at[1]-7, w+4, 14) {
				continue
			}
			put[ref] = append(put[ref], at)
			m.take(at[0]-w/2-2, at[1]-7, w+4, 14)
			v.page.fillColor(v.shade(0xffffff, 0x31353d))
			v.page.lineColor(v.shade(0x8a8f99, 0x7b818d))
			v.page.op("0.6 w")
			v.page.rect(at[0]-w/2, at[1]-5, w, 10)
			v.page.op("B")
			v.page.text(ref, fontBold, 6.5, at[0]-w/2+3, at[1]+2.3, 1, 0, v.shade(0x3a3f4a, 0xe4e7ec), 0)
		}
	})
}

// roads writes street names along the longest straight piece of each street.
func (m *mapLabels) roads(tiles map[tileID]*mapTile) {
	v := m.v
	type street struct {
		name  string
		class int
		a, b  [2]float64
		long  float64
	}
	var all []street
	v.shapes(tiles, "transportation_name", func(f mapFeature) {
		class := slices.IndexFunc(roadStyles, func(s roadStyle) bool { return slices.Contains(s.classes, f.str("class")) })
		if f.kind != 2 || class < 0 || v.zoom < roadStyles[class].label {
			return
		}
		name := nameOf(f)
		if name == "" {
			return
		}
		for _, l := range f.parts {
			a, b, long := straightest(l, 1.6)
			if long > textWidth(name, fontPlain, 7)+6 {
				all = append(all, street{name, class, a, b, long})
			}
		}
	})
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].class != all[j].class {
			return all[i].class > all[j].class
		}
		return all[i].long > all[j].long
	})
	put := map[string][][2]float64{}
	for _, s := range all {
		size := 7.0
		w := textWidth(s.name, fontPlain, size)
		a, b := s.a, s.b
		if a[0] > b[0] {
			a, b = b, a // never upside down
		}
		mid := [2]float64{(a[0] + b[0]) / 2, (a[1] + b[1]) / 2}
		if slices.ContainsFunc(put[s.name], func(q [2]float64) bool { return math.Hypot(q[0]-mid[0], q[1]-mid[1]) < 260 }) {
			continue
		}
		cos, sin := (b[0]-a[0])/s.long, -(b[1]-a[1])/s.long // up is positive on the page
		bw, bh := w*math.Abs(cos)+size*math.Abs(sin), w*math.Abs(sin)+size*math.Abs(cos)
		if !m.free(mid[0]-bw/2, mid[1]-bh/2, bw, bh) {
			continue
		}
		m.take(mid[0]-bw/2, mid[1]-bh/2, bw, bh)
		put[s.name] = append(put[s.name], mid)
		// Back half the name along the street, and down a third of its height.
		x := mid[0] - cos*w/2 + sin*size*0.35
		y := mid[1] + sin*w/2 + cos*size*0.35
		v.page.text(s.name, fontPlain, size, x, y, cos, sin, v.shade(0x50555f, 0xb7bbc6), 1.8)
	}
}

// straightest finds the longest piece of a line that never strays further than off from
// straight.
func straightest(l [][2]float64, off float64) (a, b [2]float64, long float64) {
	for i := 0; i < len(l)-1; i++ {
		for j := i + 1; j < len(l); j++ {
			d := math.Hypot(l[j][0]-l[i][0], l[j][1]-l[i][1])
			if d == 0 {
				continue
			}
			if slices.ContainsFunc(l[i+1:j], func(q [2]float64) bool {
				return math.Abs((l[j][0]-l[i][0])*(q[1]-l[i][1])-(l[j][1]-l[i][1])*(q[0]-l[i][0]))/d > off
			}) {
				break
			}
			if d > long {
				a, b, long = l[i], l[j], d
			}
		}
	}
	return a, b, long
}
