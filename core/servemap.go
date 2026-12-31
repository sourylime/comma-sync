package main

import (
	"compress/gzip"
	"errors"
	"math"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"
)

// The map under a drive in the viewer. The page asks for the piece it shows, at the size and the
// zoom it shows it, and gets it as drawing commands (pdf.go), as the trip maps are made of. So it fills
// any screen, has more streets the closer one looks, and lines and names are never blown up. The route
// isn't on it: the page draws that on top.

type viewMaps struct {
	mu     sync.Mutex // one at a time: the map service asks for few requests at once
	tiles  map[tileID]*keptTile
	packed time.Time // when the folder of the downloaded maps last changed
}

type keptTile struct {
	t    *mapTile
	used time.Time
}

const (
	sheetMost = 2600 // points, across or down
	sheetZoom = 19.0
	tilesMost = 160 // kept unpacked
)

type sheetAsk struct {
	Stamp string
	X, Y  float64 // the middle, as a place in the world from 0 to 1
	Zoom  float64
	W, H  float64
	Dark  bool
}

func (s *viewer) mapSheet(w http.ResponseWriter, r *http.Request) {
	var in sheetAsk
	if err := readJSON(r, &in); err != nil || !isStamp(in.Stamp) || !(in.X >= 0 && in.X <= 1 && in.Y >= 0 && in.Y <= 1) ||
		!(in.Zoom >= 1 && in.Zoom <= sheetZoom) || !(in.W >= 50 && in.W <= sheetMost && in.H >= 50 && in.H <= sheetMost) {
		http.Error(w, "no such map", http.StatusBadRequest)
		return
	}
	pts := readTrack(tripPath(s.folder(in.Stamp), in.Stamp))
	v := sheetView(in)
	var tiles map[tileID]*mapTile
	var why error
	if s.streets {
		tiles, why = s.maps.get(v.tiles())
	}
	head := map[string]any{"streets": len(tiles) > 0}
	if len(tiles) > 0 {
		head["credit"] = v.credit(tiles)
	}
	if why != nil {
		head["why"] = why.Error()
	}
	w.Header().Set("Content-Type", "text/plain; charset=iso-8859-1")
	w.Header().Set("Content-Encoding", "gzip")
	z, _ := gzip.NewWriterLevel(w, 5)
	_, _ = z.Write(append(mustJSON(head), '\n'))
	_, _ = z.Write(v.drawSheet(pts, tiles))
	_ = z.Close()
}

func sheetView(in sheetAsk) *mapView {
	v := &mapView{dark: in.Dark, page: pdfPage{w: in.W, h: in.H}, w: in.W, h: in.H, zoom: in.Zoom, scale: 512 * math.Exp2(in.Zoom)}
	v.page.halo = v.shade(0xffffff, 0x1b1e23)
	v.left, v.top = in.X-v.w/2/v.scale, in.Y-v.h/2/v.scale
	return v
}

// drawSheet is the map without the route, but with room for it among the names.
func (v *mapView) drawSheet(pts []gpsPoint, tiles map[tileID]*mapTile) []byte {
	p := &v.page
	p.op("1 J 1 j")
	p.fillColor(v.shade(0xf5f3ee, 0x22252a))
	p.rect(0, 0, p.w, p.h)
	p.op("f")
	if len(tiles) == 0 {
		v.drawGrid()
		return p.b.Bytes()
	}
	v.drawGround(tiles)
	v.drawRoads(tiles)
	names := &mapLabels{v: v}
	for i, q := range pts {
		at := v.at(toWorld(q))
		names.route = append(names.route, at)
		if i == 0 || i == len(pts)-1 {
			names.take(at[0]-9, at[1]-9, 18, 18)
		}
	}
	names.draw(tiles)
	return p.b.Bytes()
}

func (v *mapView) credit(tiles map[tileID]*mapTile) string {
	for _, t := range tiles {
		if t.offline {
			return "VersaTiles, © OpenStreetMap contributors"
		}
	}
	return "OpenFreeMap © OpenMapTiles, data from OpenStreetMap"
}

// get gives the streets: from the maps that were downloaded, else from the internet.
func (m *viewMaps) get(ids []tileID) (map[tileID]*mapTile, error) {
	if len(ids) > 80 {
		return nil, errors.New("too much of the map at once")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if fi, err := os.Stat(mapsDir()); err == nil && !fi.ModTime().Equal(m.packed) { // some came or went
		if !m.packed.IsZero() {
			for _, p := range offlinePacks() {
				p.f.Close()
			}
			offlinePacks = sync.OnceValue(openPacks)
			m.tiles = nil
		}
		m.packed = fi.ModTime()
	}
	if m.tiles == nil {
		m.tiles = map[tileID]*keptTile{}
	}
	out := map[tileID]*mapTile{}
	var missing []tileID
	for _, id := range ids {
		if k := m.tiles[id]; k != nil {
			k.used = time.Now()
			out[id] = k.t
		} else {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	got, all := offlineTiles(missing)
	var why error
	if !all {
		missing = slices.DeleteFunc(missing, func(id tileID) bool { return got[id] != nil })
		var more map[tileID]*mapTile
		more, why = fetchTiles(missing)
		if errors.Is(why, errNoArea) { // open sea, next to what there is a map of
			why = nil
			for _, id := range missing {
				got[id] = &mapTile{}
			}
		}
		if why == nil {
			for id, t := range more {
				got[id] = t
			}
		}
	}
	for id, t := range got {
		if t != nil {
			out[id] = t
			m.tiles[id] = &keptTile{t, time.Now()}
		}
	}
	for len(m.tiles) > tilesMost {
		var old tileID
		when := time.Now()
		for id, k := range m.tiles {
			if !k.used.After(when) {
				old, when = id, k.used
			}
		}
		delete(m.tiles, old)
	}
	return out, why
}
