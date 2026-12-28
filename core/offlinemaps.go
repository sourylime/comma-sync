package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Maps kept on this computer, so that trip maps have their streets without the internet. Each
// region (a state, or a country) is one file, <id>.map, fetched by getmaps.go. These are the
// tiles of OpenStreetMap's map that VersaTiles publishes, without what a trip map never shows.

const (
	regionZoom = 11 // a region is a set of squares of this zoom level
	mapFileTag = "CommaSyncMap1\n"
)

// mapsDir is not in the cache, which cleaning tools empty.
func mapsDir() string {
	if d := os.Getenv("COMMA_SYNC_MAPS_DIR"); d != "" {
		return d
	}
	base := ""
	switch runtime.GOOS {
	case "windows":
		base = os.Getenv("LOCALAPPDATA")
	case "darwin":
		base, _ = os.UserConfigDir()
	default:
		if base = os.Getenv("XDG_DATA_HOME"); base == "" {
			if h, err := os.UserHomeDir(); err == nil {
				base = filepath.Join(h, ".local", "share")
			}
		}
	}
	if base == "" {
		base = cacheDir()
	}
	return filepath.Join(base, "comma-sync", "maps")
}

func mapFile(id string) string { return filepath.Join(mapsDir(), id+".map") }

// mapRegion is a place to choose. Only the ones that aren't made up of others have a map of
// their own: cells says where it is.
type mapRegion struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	In    string  `json:"in,omitempty"`    // the region it is part of
	Get   float64 `json:"get,omitempty"`   // MB to download, roughly
	Cells string  `json:"cells,omitempty"` // see readCells
}

// Made by tools/map-regions.py.
//
//go:embed mapregions.json.gz
var mapRegionsPacked []byte

type regionList struct {
	Kept    float64     `json:"kept"` // how much of a download stays on the disk
	Regions []mapRegion `json:"regions"`
}

var mapRegions = sync.OnceValue(func() (l regionList) {
	z, err := gzip.NewReader(bytes.NewReader(mapRegionsPacked))
	if err == nil {
		err = json.NewDecoder(z).Decode(&l)
	}
	if err != nil {
		panic(err) // it is part of the program
	}
	return l
})

// regionMaps is the maps behind the given ids: a country with states stands for all of them, and
// "world" for everything.
func regionMaps(ids []string) ([]mapRegion, error) {
	all := mapRegions().Regions
	var out []mapRegion
	var add func(id string) bool
	add = func(id string) bool {
		found := false
		for _, r := range all {
			if (r.ID == id || id == "world") && r.Cells != "" {
				found = true
				if !slices.ContainsFunc(out, func(o mapRegion) bool { return o.ID == id }) {
					out = append(out, r)
				}
			} else if r.In == id && id != "" {
				found = add(r.ID) || found
			}
		}
		return found
	}
	for _, id := range ids {
		if !add(id) {
			return nil, fmt.Errorf("there is no map called %q", id)
		}
	}
	return out, nil
}

// cellRun is squares next to each other: from x up to end in row y.
type cellRun struct{ y, x, end int }

// readCells unpacks where a region is: rows of runs, as tools/map-regions.py writes them.
func readCells(s string) ([]cellRun, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	next := func() int {
		v, n := binary.Uvarint(b)
		if n <= 0 || v > 1<<regionZoom {
			err = errors.New("damaged region")
			return 0
		}
		b = b[n:]
		return int(v)
	}
	var out []cellRun
	for y := 0; len(b) > 0 && err == nil; {
		y += next()
		at := 0
		for n := next(); n > 0 && err == nil; n-- {
			x := at + next()
			at = x + next()
			out = append(out, cellRun{y, x, at})
		}
	}
	return out, err
}

// mapPack is a region's file, opened.
type mapPack struct {
	f     *os.File
	info  packInfo
	cells []cellRun
	index []byte // 20 bytes a tile, in order: tileKey, where it is, how long
}

type packInfo struct {
	ID     string `json:"id"`
	Cells  string `json:"cells"`
	Source string `json:"source"` // which edition of the map, as in mapNews
	Made   int64  `json:"made"`   // unix seconds
	Index  int64  `json:"index"`  // where the index begins
	Tiles  int    `json:"tiles"`
}

func tileKey(id tileID) uint64 { return uint64(id.z)<<56 | uint64(id.x)<<28 | uint64(id.y) }

func openPack(path string) (*mapPack, error) {
	f, err := openShared(path)
	if err != nil {
		return nil, err
	}
	p := &mapPack{f: f}
	if err = p.read(); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return p, nil
}

func (p *mapPack) read() error {
	fi, err := p.f.Stat()
	if err != nil {
		return err
	}
	tail := make([]byte, 4+len(mapFileTag))
	if _, err := p.f.ReadAt(tail, fi.Size()-int64(len(tail))); err != nil || string(tail[4:]) != mapFileTag {
		return errors.New("not a finished map")
	}
	n := int64(binary.BigEndian.Uint32(tail))
	at := fi.Size() - int64(len(tail)) - n
	if at < 0 || n > 1<<24 {
		return errors.New("damaged map")
	}
	b := make([]byte, n)
	if _, err := p.f.ReadAt(b, at); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &p.info); err != nil {
		return err
	}
	if p.info.Index < 0 || p.info.Index+int64(p.info.Tiles)*20 != at {
		return errors.New("damaged map")
	}
	p.cells, err = readCells(p.info.Cells)
	return err
}

// covers says whether a tile belongs to this region, whether or not there is anything on it.
func (p *mapPack) covers(id tileID) bool {
	up, down := max(0, id.z-regionZoom), max(0, regionZoom-id.z)
	y0, x0 := id.y>>up<<down, id.x>>up<<down
	size := 1 << down
	i, _ := slices.BinarySearchFunc(p.cells, y0, func(c cellRun, y int) int { return cmp.Compare(c.y, y) })
	for ; i < len(p.cells) && p.cells[i].y < y0+size; i++ {
		if c := p.cells[i]; c.x < x0+size && c.end > x0 {
			return true
		}
	}
	return false
}

// tile reads one, or nil when there is nothing there.
func (p *mapPack) tile(id tileID) (*mapTile, error) {
	if p.index == nil {
		p.index = make([]byte, p.info.Tiles*20)
		if _, err := p.f.ReadAt(p.index, p.info.Index); err != nil {
			p.index = nil
			return nil, err
		}
	}
	key := tileKey(id)
	lo, hi := 0, p.info.Tiles
	for lo < hi {
		m := (lo + hi) / 2
		if binary.BigEndian.Uint64(p.index[m*20:]) < key {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo == p.info.Tiles || binary.BigEndian.Uint64(p.index[lo*20:]) != key {
		return nil, nil
	}
	e := p.index[lo*20+8:]
	n := binary.BigEndian.Uint32(e[8:])
	if n > mapTileSize {
		return nil, errTile
	}
	b := make([]byte, n)
	if _, err := p.f.ReadAt(b, int64(binary.BigEndian.Uint64(e))); err != nil && err != io.EOF {
		return nil, err
	}
	t, err := readTile(b)
	if err != nil {
		return nil, err
	}
	return fromShortbread(t), nil
}

// numberRoads gives a coarse tile the numbers of its big roads, which are only in the finer ones.
func (p *mapPack) numberRoads(id tileID, t *mapTile) {
	down := regionZoom - id.z
	n := 1 << down
	for y := range n {
		for x := range n {
			fine, err := p.tile(tileID{regionZoom, id.x<<down + x, id.y<<down + y})
			if err != nil || fine == nil {
				continue
			}
			for _, f := range fine.layers["transportation_name"] {
				if c := f.str("class"); f.str("ref") == "" || c != "motorway" && c != "trunk" {
					continue
				}
				// Only the number: a name would be tried along a piece far too short for it.
				g := mapFeature{kind: f.kind, props: map[string]any{"class": f.str("class"), "ref": f.str("ref")}}
				for _, part := range f.parts {
					l := make([][2]float64, len(part))
					for i, q := range part {
						l[i] = [2]float64{(float64(x) + q[0]) / float64(n), (float64(y) + q[1]) / float64(n)}
					}
					g.parts = append(g.parts, l)
				}
				t.layers["transportation_name"] = append(t.layers["transportation_name"], g)
			}
		}
	}
}

// The maps that are here, opened once. A damaged one counts as not being here.
var offlinePacks = sync.OnceValue(openPacks)

func openPacks() []*mapPack {
	var out []*mapPack
	files, _ := filepath.Glob(filepath.Join(mapsDir(), "*.map"))
	for _, f := range files {
		if p, err := openPack(f); err == nil {
			out = append(out, p)
		} else {
			logf("      a downloaded map can't be used (%v). Download it again in Settings.", err)
		}
	}
	return out
}

// offlineTiles gives those of the tiles that are in a downloaded map, and whether that is all
// of them.
func offlineTiles(ids []tileID) (tiles map[tileID]*mapTile, all bool) {
	tiles, all = map[tileID]*mapTile{}, true
	for _, id := range ids {
		for _, p := range offlinePacks() {
			if !p.covers(id) {
				continue
			}
			t, err := p.tile(id)
			if err != nil {
				logf("      part of the downloaded map %s can't be read: %v", p.info.ID, err)
				continue
			}
			if t == nil {
				t = &mapTile{offline: true} // nothing there: open sea, say
			} else if id.z >= 7 && id.z < regionZoom && t.layers["transportation_name"] == nil {
				p.numberRoads(id, t)
			}
			tiles[id] = t
			break
		}
		if tiles[id] == nil {
			all = false
		}
	}
	return tiles, all
}

// shortbreadLayers is what a downloaded map keeps. The rest (buildings, shops, house numbers) is
// more than half of it, and isn't drawn.
var shortbreadLayers = map[string]bool{
	"ocean": true, "land": true, "water_polygons": true, "water_lines": true, "streets": true,
	"street_labels": true, "street_polygons": true, "boundaries": true, "place_labels": true,
	"water_polygons_labels": true,
}

// keepLayers takes the other layers out of a tile, as it is written.
func keepLayers(b []byte) ([]byte, error) {
	out := make([]byte, 0, len(b)/2)
	for len(b) > 0 {
		num, _, data, rest, err := pbField(b)
		if err != nil {
			return nil, err
		}
		if num == 3 {
			name := ""
			if err := pbEach(data, func(n int, _ uint64, d []byte) error {
				if n == 1 {
					name = string(d)
				}
				return nil
			}); err != nil {
				return nil, err
			}
			if shortbreadLayers[name] {
				out = append(out, b[:len(b)-len(rest)]...)
			}
		}
		b = rest
	}
	return out, nil
}

// VersaTiles names things by the Shortbread schema, OpenFreeMap by OpenMapTiles'. The maps are
// drawn by the second, so the first is put into its words.
var landWords = func() map[string][2]string {
	m := map[string][2]string{}
	for to, kinds := range map[[2]string]string{
		{"landuse", "residential"}: "residential garages",
		{"landuse", "industrial"}:  "industrial commercial retail railway brownfield landfill quarry farmyard",
		{"landuse", "cemetery"}:    "cemetery grave_yard golf_course playground pitch miniature_golf",
		{"landcover", "sand"}:      "sand beach",
		{"landcover", "grass"}:     "grass grassland meadow wet_meadow farmland orchard vineyard heath scrub allotments greenfield plant_nursery",
		{"landcover", "wood"}:      "forest wood",
		{"landcover", "ice"}:       "glacier",
		{"park", "public_park"}:    "park garden village_green recreation_ground",
	} {
		for k := range strings.FieldsSeq(kinds) {
			m[k] = to
		}
	}
	return m
}()

var streetWords = map[string]string{
	"motorway": "motorway", "trunk": "trunk", "primary": "primary", "secondary": "secondary", "tertiary": "tertiary",
	"unclassified": "minor", "residential": "minor", "living_street": "minor", "busway": "service", "service": "service", "track": "track",
	"pedestrian": "path", "footway": "path", "path": "path", "steps": "path", "cycleway": "path",
	"rail": "rail", "narrow_gauge": "rail", "light_rail": "rail",
}

func fromShortbread(t *mapTile) *mapTile {
	out := &mapTile{layers: map[string][]mapFeature{}, offline: true}
	put := func(layer string, f mapFeature, props map[string]any) {
		out.layers[layer] = append(out.layers[layer], mapFeature{kind: f.kind, props: props, parts: f.parts})
	}
	yes := func(f mapFeature, k string) bool { b, _ := f.props[k].(bool); return b }
	tunnel := func(f mapFeature) string {
		if yes(f, "tunnel") {
			return "tunnel"
		}
		return ""
	}
	for _, f := range t.layers["ocean"] {
		put("water", f, nil)
	}
	for _, f := range t.layers["land"] {
		if to, ok := landWords[f.str("kind")]; ok {
			put(to[0], f, map[string]any{"class": to[1]})
		}
	}
	for _, f := range t.layers["water_polygons"] {
		if f.str("kind") == "glacier" {
			put("landcover", f, map[string]any{"class": "ice"})
		} else {
			put("water", f, map[string]any{"brunnel": tunnel(f)})
		}
	}
	for _, f := range t.layers["water_lines"] {
		if k := f.str("kind"); k == "river" || k == "canal" || k == "stream" {
			put("waterway", f, map[string]any{"brunnel": tunnel(f)})
		}
	}
	for _, layer := range []string{"streets", "street_polygons"} {
		for _, f := range t.layers[layer] {
			k := f.str("kind")
			if k == "runway" || k == "taxiway" {
				put("aeroway", f, map[string]any{"class": k})
				continue
			}
			class := streetWords[strings.TrimSuffix(k, "_link")]
			if class == "" || f.kind != 2 || class == "rail" && yes(f, "tunnel") {
				continue
			}
			ramp := 0.0
			if yes(f, "link") || strings.HasSuffix(k, "_link") {
				ramp = 1
			}
			put("transportation", f, map[string]any{"class": class, "ramp": ramp})
		}
	}
	for _, f := range t.layers["street_labels"] {
		class := streetWords[strings.TrimSuffix(f.str("kind"), "_link")]
		if class == "" || class == "rail" {
			continue
		}
		ref, _, _ := strings.Cut(f.str("ref"), "\n") // a road with two numbers has them under each other
		put("transportation_name", f, names(f, map[string]any{"class": class, "ref": ref}))
	}
	for _, f := range t.layers["boundaries"] {
		sea := 0.0
		if yes(f, "maritime") {
			sea = 1
		}
		put("boundary", f, map[string]any{"admin_level": f.num("admin_level"), "maritime": sea})
	}
	for _, f := range t.layers["place_labels"] {
		class := f.str("kind")
		if class == "capital" || class == "state_capital" {
			class = "city"
		}
		// The more people, the earlier it gets its name on the map.
		rank := 20.0
		for n := f.num("population"); n >= 2; n /= 2 {
			rank--
		}
		put("place", f, names(f, map[string]any{"class": class, "rank": rank}))
	}
	for _, f := range t.layers["water_polygons_labels"] {
		put("water_name", f, names(f, map[string]any{}))
	}
	return out
}

// names carries over what nameOf looks for.
func names(f mapFeature, to map[string]any) map[string]any {
	for _, k := range []string{"name", "name_en"} {
		if s := f.str(k); s != "" {
			to[k] = s
		}
	}
	return to
}

// mapNews is which edition of the map there is to download, as of when the service was last asked.
type mapNews struct {
	Edition string `json:"edition"`
	Asked   int64  `json:"asked"` // unix seconds
}

const mapNewsName = "map-edition.json"

func noteEdition(edition string) {
	if edition != "" && edition != noEdition {
		writeCacheJSON(mapNewsName, mapNews{edition, time.Now().Unix()})
	}
}

// oldMap says whether the map of a region is here and there is a newer one, or it is damaged.
func oldMap(id, edition string) bool {
	p, err := openPack(mapFile(id))
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	defer p.f.Close()
	return edition != "" && edition != noEdition && p.info.Source != edition
}

// cmdMapUpdates asks the map service whether it has a newer edition than the maps here; that shows
// in cmdMapRegions from then on. With no maps here there is nothing to ask.
func cmdMapUpdates() error {
	if files, _ := filepath.Glob(mapFile("*")); len(files) == 0 {
		return nil
	}
	defer func(n int) { mapTries = n }(mapTries)
	mapTries = 0 // two, that is: it is asked again before long
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	src := &mapSourceFile{}
	if _, err := src.head(ctx); err != nil {
		return err
	}
	noteEdition(src.edition)
	return nil
}

// cmdMapRegions prints the regions there are, and which of them are here.
func cmdMapRegions() {
	type place struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		In   string `json:"in,omitempty"`
		Get  int64  `json:"get,omitempty"`  // bytes to download, roughly
		Disk int64  `json:"disk,omitempty"` // what it takes once it's here, roughly
		Have int64  `json:"have,omitempty"` // what it takes now
		Made int64  `json:"made,omitempty"` // when it was downloaded, unix seconds
		Part bool   `json:"part,omitempty"` // a download of it was broken off
		Old  bool   `json:"old,omitempty"`  // there is a newer one
		// Of the drives on this computer, how many begin or end here.
		Drives int `json:"drives,omitempty"`
	}
	list := mapRegions()
	out := struct {
		Folder string  `json:"folder"`
		Free   int64   `json:"free"`
		Asked  int64   `json:"asked"` // when it was last known which edition is the newest, or 0
		Places []place `json:"places"`
	}{Folder: mapsDir()}
	var news mapNews
	readCacheJSON(mapNewsName, &news)
	out.Asked = news.Asked
	out.Free, _ = freeBytes(mapsDir())
	trips := map[string]tripCacheEntry{}
	readCacheJSON(tripCacheName, &trips)
	for _, r := range list.Regions {
		p := place{ID: r.ID, Name: r.Name, In: r.In, Get: int64(r.Get * 1e6), Disk: int64(r.Get * 1e6 * list.Kept)}
		if r.Cells != "" {
			if fi, err := os.Stat(mapFile(r.ID)); err == nil {
				p.Have, p.Made, p.Old = fi.Size(), fi.ModTime().Unix(), oldMap(r.ID, news.Edition)
			} else if fileExists(mapFile(r.ID) + ".part") {
				p.Part = true
			}
			if cells, err := readCells(r.Cells); err == nil {
				in := func(at [2]float64) bool {
					q := toWorld(gpsPoint{lat: at[0], lon: at[1]})
					n := float64(int(1) << regionZoom)
					return (&mapPack{cells: cells}).covers(tileID{regionZoom, int(q[0] * n), int(q[1] * n)})
				}
				for _, e := range trips {
					if e.Trip != nil && (in(e.Trip.Start) || in(e.Trip.End)) {
						p.Drives++
					}
				}
			}
		}
		out.Places = append(out.Places, p)
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}

// cmdDropMaps removes downloaded maps, and what a broken-off download left.
func cmdDropMaps(ids []string) error {
	maps, err := regionMaps(ids)
	if err != nil {
		return err
	}
	for _, r := range maps {
		for _, f := range []string{mapFile(r.ID), mapFile(r.ID) + ".part", mapFile(r.ID) + ".old"} {
			if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("the map of %s couldn't be removed: %w", r.Name, err)
			}
		}
	}
	return nil
}
