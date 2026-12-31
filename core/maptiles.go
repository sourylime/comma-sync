package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Streets for the trip maps (tripmap.go), from OpenFreeMap: a free public service for
// OpenStreetMap's map that asks for no account and lets apps save the map of an area. Its
// terms ask for an identifying User-Agent and at most 4 requests at a time. A map takes up
// to about ten tiles, and what was fetched is kept, so the same streets aren't asked for
// again. The service sees which tiles are asked for, never the track itself.
var (
	mapSource = "https://tiles.openfreemap.org/planet" // says where the current tiles are
	mapAgent  = "CommaSync/" + coreVersion + " (+https://github.com/" + defaultRepo + ")"
)

const (
	mapMaxZoom   = 14 // the most detailed tiles there are
	mapTileDays  = 60 // how long a tile is used before it is fetched again
	mapCacheSize = 200 << 20
	mapTileSize  = 8 << 20 // no tile is anywhere near this
)

// mapStreets (default on; MAP_STREETS=0 turns it off): draw the streets under a trip.
func mapStreets() bool { return os.Getenv("MAP_STREETS") != "0" }

type tileID struct{ z, x, y int }

// A connection that can't be made is given up on early; one that works may be slow, as the
// comma's videos can be coming over the same Wi-Fi.
var mapHTTP = &http.Client{Timeout: time.Minute, Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 20 * time.Second,
	ForceAttemptHTTP2:     true,
}}

// How often a request is made before it counts as failed, and the wait after the first time
// (then twice that, and so on). One dropped connection must not cost a map its streets.
var (
	mapTries = 4
	mapWait  = time.Second
)

// mapGet fetches from the map service and hands what came to use, which says whether it is
// any good.
func mapGet(ctx context.Context, url string, use func([]byte) error) error {
	for try := 1; ; try++ {
		b, again, err := mapAsk(ctx, url)
		if err == nil {
			err, again = use(b), true
		}
		if err == nil || !again || try >= mapTries || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(mapWait << (try - 1)):
		}
	}
}

// mapAsk makes one request. again: it may work when asked again.
func mapAsk(ctx context.Context, address string) (b []byte, again bool, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", mapAgent)
	resp, err := mapHTTP.Do(req)
	if err != nil {
		// Without the address: it says roughly where the drive was, and logs get shared.
		if e := (*url.Error)(nil); errors.As(err, &e) {
			err = e.Err
		}
		return nil, true, fmt.Errorf("the map service couldn't be reached: %w", err)
	}
	defer resp.Body.Close()
	switch c := resp.StatusCode; {
	case c == http.StatusOK:
	case c == http.StatusNoContent, c == http.StatusNotFound:
		return nil, false, nil // nothing there
	default:
		return nil, c == http.StatusTooManyRequests || c == http.StatusRequestTimeout || c >= 500, fmt.Errorf("the map service answered %d", c)
	}
	b, err = io.ReadAll(io.LimitReader(resp.Body, mapTileSize+1))
	if err != nil {
		return nil, true, fmt.Errorf("the map service stopped answering: %w", err)
	}
	if len(b) > mapTileSize {
		return nil, false, errors.New("the map service sent too much")
	}
	return b, false, nil
}

var errNoArea = errors.New("the map service has no map of this area")

func mapCacheDir() string { return filepath.Join(cacheDir(), "maptiles") }

// mapTileURL is the address the tiles are at now, with {z}, {x} and {y} in it. It changes
// with every week's new map; a day-old answer is still good.
func mapTileURL(ctx context.Context) (string, error) {
	saved := filepath.Join(mapCacheDir(), "source.json")
	at := func(b []byte) (string, error) {
		var src struct {
			Tiles []string `json:"tiles"`
		}
		if json.Unmarshal(b, &src) != nil || len(src.Tiles) == 0 || !strings.Contains(src.Tiles[0], "{z}") {
			return "", errors.New("the map service gave an answer that makes no sense")
		}
		return src.Tiles[0], nil
	}
	if fi, err := os.Stat(saved); err == nil && time.Since(fi.ModTime()) < 24*time.Hour {
		if b, err := os.ReadFile(saved); err == nil {
			if tiles, err := at(b); err == nil {
				return tiles, nil
			}
		}
	}
	var tiles string
	err := mapGet(ctx, mapSource, func(b []byte) (err error) {
		if tiles, err = at(b); err == nil {
			keepMapFile(saved, b)
		}
		return err
	})
	return tiles, err
}

// keepMapFile saves something for next time. A map can be drawn without that.
func keepMapFile(path string, b []byte) {
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = os.WriteFile(path, b, 0o600)
	}
}

// fetchTiles returns the given tiles, from the cache where it has them. What did come is kept
// even when the rest doesn't, so the next try has less to fetch.
func fetchTiles(ids []tileID) (map[tileID]*mapTile, error) {
	dir := mapCacheDir()
	name := func(id tileID) string {
		return filepath.Join(dir, fmt.Sprintf("%d-%d-%d.pbf", id.z, id.x, id.y))
	}
	tiles := make([]*mapTile, len(ids))
	var missing []int
	for i, id := range ids {
		if fi, err := os.Stat(name(id)); err == nil && fi.Size() > 0 && time.Since(fi.ModTime()) < mapTileDays*24*time.Hour {
			if b, err := os.ReadFile(name(id)); err == nil {
				if tiles[i], err = readTile(b); err == nil {
					continue
				}
			}
		}
		missing = append(missing, i)
	}
	var empty, came atomic.Int32
	if len(missing) > 0 {
		ctx, stop := context.WithCancelCause(context.Background())
		defer stop(nil)
		from, err := mapTileURL(ctx)
		if err != nil {
			return nil, err
		}
		slots := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, i := range missing {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				id := ids[i]
				at := strings.NewReplacer("{z}", strconv.Itoa(id.z), "{x}", strconv.Itoa(id.x), "{y}", strconv.Itoa(id.y))
				err := mapGet(ctx, at.Replace(from), func(b []byte) (err error) {
					if tiles[i], err = readTile(b); err != nil {
						return fmt.Errorf("a piece of the map can't be read: %w", err)
					}
					if len(b) == 0 {
						empty.Add(1)
					} else {
						keepMapFile(name(id), b)
					}
					return nil
				})
				if err != nil {
					stop(err) // the others needn't go on trying
				}
				mapStep(0.4+0.4*float64(came.Add(1))/float64(len(missing)), "Getting the streets")
			})
		}
		wg.Wait()
		trimMapCache(dir)
		err = context.Cause(ctx)
		if err == nil && int(empty.Load()) == len(ids) { // even open sea isn't nothing at all
			err = errNoArea
		}
		if err != nil {
			os.Remove(filepath.Join(dir, "source.json")) // in case the tiles have moved
			return nil, err
		}
	}
	out := map[tileID]*mapTile{}
	for i, id := range ids {
		out[id] = tiles[i]
	}
	return out, nil
}

// trimMapCache drops the oldest tiles once there are too many.
func trimMapCache(dir string) {
	es, _ := os.ReadDir(dir)
	type file struct {
		name string
		size int64
		at   time.Time
	}
	var fs []file
	var total int64
	for _, e := range es {
		if fi, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".pbf") {
			fs = append(fs, file{e.Name(), fi.Size(), fi.ModTime()})
			total += fi.Size()
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].at.Before(fs[j].at) })
	for _, f := range fs {
		if total <= mapCacheSize && time.Since(f.at) < mapTileDays*24*time.Hour {
			break
		}
		os.Remove(filepath.Join(dir, f.name))
		total -= f.size
	}
}

// Tiles are Mapbox Vector Tiles: protocol buffers with, per layer, features that have a
// shape (in whole units of the tile's extent) and properties. Only what the maps use is read.
type mapTile struct {
	layers  map[string][]mapFeature
	offline bool // from a downloaded map
}

type mapFeature struct {
	kind  int            // 1 points, 2 lines, 3 areas
	props map[string]any // string, float64 or bool
	parts [][][2]float64 // in fractions of the tile, y down
}

func (f *mapFeature) str(k string) string { s, _ := f.props[k].(string); return s }
func (f *mapFeature) num(k string) float64 {
	n, _ := f.props[k].(float64)
	return n
}

var errTile = errors.New("damaged tile")

// pbField reads one protocol-buffer field: its number, and its value or its bytes.
func pbField(b []byte) (num int, val uint64, data, rest []byte, err error) {
	key, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, nil, nil, errTile
	}
	b = b[n:]
	num = int(key >> 3)
	switch key & 7 {
	case 0:
		v, n := binary.Uvarint(b)
		if n <= 0 {
			return 0, 0, nil, nil, errTile
		}
		return num, v, nil, b[n:], nil
	case 1:
		if len(b) < 8 {
			return 0, 0, nil, nil, errTile
		}
		return num, binary.LittleEndian.Uint64(b), nil, b[8:], nil
	case 2:
		l, n := binary.Uvarint(b)
		if n <= 0 || l > uint64(len(b)-n) {
			return 0, 0, nil, nil, errTile
		}
		return num, 0, b[n : n+int(l)], b[n+int(l):], nil
	case 5:
		if len(b) < 4 {
			return 0, 0, nil, nil, errTile
		}
		return num, uint64(binary.LittleEndian.Uint32(b)), nil, b[4:], nil
	}
	return 0, 0, nil, nil, errTile
}

func pbEach(b []byte, f func(num int, val uint64, data []byte) error) error {
	for len(b) > 0 {
		num, val, data, rest, err := pbField(b)
		if err != nil {
			return err
		}
		if err := f(num, val, data); err != nil {
			return err
		}
		b = rest
	}
	return nil
}

func pbInts(b []byte) ([]uint32, error) {
	var out []uint32
	for len(b) > 0 {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			return nil, errTile
		}
		out = append(out, uint32(v))
		b = b[n:]
	}
	return out, nil
}

func readTile(b []byte) (*mapTile, error) {
	if len(b) > 2 && b[0] == 0x1f && b[1] == 0x8b {
		z, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		if b, err = io.ReadAll(io.LimitReader(z, 8*mapTileSize)); err != nil {
			return nil, err
		}
	}
	t := &mapTile{layers: map[string][]mapFeature{}}
	return t, pbEach(b, func(num int, _ uint64, data []byte) error {
		if num != 3 {
			return nil
		}
		return t.readLayer(data)
	})
}

func (t *mapTile) readLayer(b []byte) error {
	name, extent := "", 4096.0
	var keys []string
	var vals []any
	var feats [][]byte
	err := pbEach(b, func(num int, val uint64, data []byte) error {
		switch num {
		case 1:
			name = string(data)
		case 2:
			feats = append(feats, data)
		case 3:
			keys = append(keys, string(data))
		case 4:
			var v any
			err := pbEach(data, func(num int, val uint64, data []byte) error {
				switch num {
				case 1:
					v = string(data)
				case 2:
					v = float64(math.Float32frombits(uint32(val)))
				case 3:
					v = math.Float64frombits(val)
				case 4:
					v = float64(int64(val))
				case 5:
					v = float64(val)
				case 6:
					v = float64(int64(val>>1) ^ -int64(val&1))
				case 7:
					v = val != 0
				}
				return nil
			})
			vals = append(vals, v)
			return err
		case 5:
			extent = float64(val)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if extent < 1 {
		return errTile
	}
	for _, fb := range feats {
		f := mapFeature{props: map[string]any{}}
		var tags, geom []uint32
		err := pbEach(fb, func(num int, val uint64, data []byte) (err error) {
			switch num {
			case 2:
				tags, err = pbInts(data)
			case 3:
				f.kind = int(val)
			case 4:
				geom, err = pbInts(data)
			}
			return err
		})
		if err != nil {
			return err
		}
		for i := 0; i+1 < len(tags); i += 2 {
			if k, v := int(tags[i]), int(tags[i+1]); k < len(keys) && v < len(vals) {
				f.props[keys[k]] = vals[v]
			}
		}
		if f.parts, err = readShape(geom, f.kind, extent); err != nil {
			return err
		}
		t.layers[name] = append(t.layers[name], f)
	}
	return nil
}

func readShape(cmds []uint32, kind int, extent float64) ([][][2]float64, error) {
	var parts [][][2]float64
	var x, y int64
	for i := 0; i < len(cmds); {
		op, n := cmds[i]&7, int(cmds[i]>>3)
		i++
		switch op {
		case 1, 2:
			if n > (len(cmds)-i)/2 {
				return nil, errTile
			}
			for ; n > 0; n-- {
				x += int64(int32(cmds[i]>>1) ^ -int32(cmds[i]&1))
				y += int64(int32(cmds[i+1]>>1) ^ -int32(cmds[i+1]&1))
				i += 2
				if op == 1 {
					parts = append(parts, nil)
				}
				if len(parts) == 0 {
					return nil, errTile
				}
				last := len(parts) - 1
				parts[last] = append(parts[last], [2]float64{float64(x) / extent, float64(y) / extent})
			}
		case 7: // back to where the outline began; areas are filled closed anyway
		default:
			return nil, errTile
		}
	}
	return parts, nil
}
