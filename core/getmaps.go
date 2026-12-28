package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sourylime/comma-sync/core/internal/brotli"
)

// Downloading the maps of regions (offlinemaps.go), from VersaTiles: OpenStreetMap's map of the
// world in one file, free, and made to be fetched in parts (docs.versatiles.org, "Partial
// download"). Its index says where each tile is, so only the region's are asked for.
var mapsFrom = "https://download.versatiles.org/osm-vector/osm-vector.versatiles"

const (
	rangeMost = 4 << 20   // how much is asked for at once
	rangeSkip = 32 << 10  // tiles this close together come in one go, with what is between them
	rangeJobs = 6         // at a time
	indexMost = 256 << 20 // no index is anywhere near this
)

// The whole answer may take long on a slow connection, but not to begin.
var mapsHTTP = &http.Client{Timeout: 10 * time.Minute, Transport: mapHTTP.Transport}

// mapSourceFile is the file of the whole world, as it was when this run began.
type mapSourceFile struct {
	edition string // its ETag, or noEdition: when that changes, the places in it have too
	blocks  map[tileID]mapBlock
	mu      sync.Mutex
	indexes map[tileID][]byte
}

// mapBlock is up to 256 by 256 tiles, with an index of their own.
type mapBlock struct {
	x0, y0, x1, y1  int
	at, size, index int64
}

const noEdition = "unknown"

var errNewEdition = errors.New("a new edition of the map came out just now")

// part fetches some of the file, trying again when the connection drops. got is told of each
// piece that comes in, and of what has to come again as less than nothing.
func (s *mapSourceFile) part(ctx context.Context, at, size int64, got func(int)) ([]byte, error) {
	for try := 1; ; try++ {
		b, again, err := s.ask(ctx, at, size, got)
		if err == nil || !again || try >= mapTries+2 || ctx.Err() != nil {
			return b, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(mapWait << (try - 1)):
		}
	}
}

func (s *mapSourceFile) ask(ctx context.Context, at, size int64, got func(int)) (b []byte, again bool, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", mapsFrom, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", mapAgent)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", at, at+size-1))
	resp, err := mapsHTTP.Do(req)
	if err != nil {
		if e := (*url.Error)(nil); errors.As(err, &e) {
			err = e.Err
		}
		return nil, true, fmt.Errorf("the map service couldn't be reached: %w", err)
	}
	defer resp.Body.Close()
	if c := resp.StatusCode; c != http.StatusPartialContent {
		return nil, c == http.StatusTooManyRequests || c >= 500, fmt.Errorf("the map service answered %d", c)
	}
	if e := strings.Trim(strings.TrimPrefix(resp.Header.Get("ETag"), "W/"), `"`); s.edition == "" {
		s.edition = cmp.Or(e, noEdition)
	} else if e != "" && e != s.edition {
		return nil, false, errNewEdition
	}
	b = make([]byte, size)
	n := 0
	for n < len(b) {
		m, rerr := resp.Body.Read(b[n:])
		n += m
		if got != nil && m > 0 {
			got(m)
		}
		if rerr != nil && n < len(b) {
			if got != nil {
				got(-n)
			}
			return nil, true, errors.New("the map service stopped answering")
		}
	}
	return b, false, nil
}

// head fetches the start of the file, which also tells its edition.
func (s *mapSourceFile) head(ctx context.Context) ([]byte, error) {
	h, err := s.part(ctx, 0, 66, nil)
	// The kind of tile (0x20, vector), and how each is packed (2, Brotli).
	if err == nil && (string(h[:14]) != "versatiles_v02" || h[14] != 0x20 || h[15] != 2) {
		err = errors.New("the map service has changed its format. A newer Comma Sync may know it")
	}
	return h, err
}

func openMapSource(ctx context.Context) (*mapSourceFile, error) {
	s := &mapSourceFile{blocks: map[tileID]mapBlock{}, indexes: map[tileID][]byte{}}
	h, err := s.head(ctx)
	if err != nil {
		return nil, err
	}
	at, size := int64(binary.BigEndian.Uint64(h[50:])), int64(binary.BigEndian.Uint64(h[58:]))
	if at <= 0 || size <= 0 || size > indexMost {
		return nil, errors.New("the map service gave an answer that makes no sense")
	}
	b, err := s.part(ctx, at, size, nil)
	if err == nil {
		b, err = brotli.Decode(b, indexMost)
	}
	if err != nil {
		return nil, err
	}
	for ; len(b) >= 33; b = b[33:] {
		id := tileID{int(b[0]), int(binary.BigEndian.Uint32(b[1:])), int(binary.BigEndian.Uint32(b[5:]))}
		m := mapBlock{int(b[9]), int(b[10]), int(b[11]), int(b[12]),
			int64(binary.BigEndian.Uint64(b[13:])), int64(binary.BigEndian.Uint64(b[21:])), int64(binary.BigEndian.Uint32(b[29:]))}
		if m.x1 < m.x0 || m.y1 < m.y0 || m.at < 0 || m.size < 0 || m.index > indexMost {
			return nil, errors.New("the index of the map is damaged")
		}
		s.blocks[id] = m
	}
	noteEdition(s.edition)
	return s, nil
}

// wantTile is a tile to fetch, and where it is.
type wantTile struct {
	id   tileID
	at   int64
	size int64
}

// find looks up where a region's tiles are, in the order they are in the file. Every zoom level
// is wanted: long drives are drawn from the coarse ones.
func (s *mapSourceFile) find(ctx context.Context, cells []cellRun, seen func(share float64)) ([]wantTile, error) {
	byBlock := map[tileID][]tileID{}
	for z := 0; z <= mapMaxZoom; z++ {
		up, down := max(0, z-regionZoom), max(0, regionZoom-z)
		had := map[tileID]bool{}
		for _, c := range cells {
			for y := c.y >> down << up; y < (c.y>>down+1)<<up; y++ {
				for x := c.x >> down << up; x < ((c.end-1)>>down+1)<<up; x++ {
					id := tileID{z, x, y}
					if down > 0 {
						if had[id] {
							continue
						}
						had[id] = true
					}
					b := tileID{z, x >> 8, y >> 8}
					byBlock[b] = append(byBlock[b], id)
				}
			}
		}
	}
	var out []wantTile
	var mu sync.Mutex
	done := 0
	ids := make([]tileID, 0, len(byBlock))
	for id := range byBlock {
		ids = append(ids, id)
	}
	err := inJobs(ctx, len(ids), func(ctx context.Context, i int) error {
		m, ok := s.blocks[ids[i]]
		if !ok {
			return nil
		}
		ix, err := s.index(ctx, ids[i], m)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		done++
		seen(float64(done) / float64(len(ids)))
		for _, id := range byBlock[ids[i]] {
			x, y := id.x&255, id.y&255
			if x < m.x0 || x > m.x1 || y < m.y0 || y > m.y1 {
				continue
			}
			e := ix[((y-m.y0)*(m.x1-m.x0+1)+x-m.x0)*12:]
			at, size := int64(binary.BigEndian.Uint64(e)), int64(binary.BigEndian.Uint32(e[8:]))
			if size == 0 {
				continue
			}
			if at < 0 || size > mapTileSize || at+size > m.size {
				return errors.New("the index of the map is damaged")
			}
			out = append(out, wantTile{id, m.at + at, size})
		}
		return nil
	})
	slices.SortFunc(out, func(a, b wantTile) int {
		return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(tileKey(a.id), tileKey(b.id)))
	})
	return out, err
}

func (s *mapSourceFile) index(ctx context.Context, id tileID, m mapBlock) ([]byte, error) {
	s.mu.Lock()
	b := s.indexes[id]
	s.mu.Unlock()
	if b != nil {
		return b, nil
	}
	b, err := s.part(ctx, m.at+m.size, m.index, nil)
	if err == nil {
		b, err = brotli.Decode(b, 1<<20)
	}
	if err == nil && len(b) != (m.x1-m.x0+1)*(m.y1-m.y0+1)*12 {
		err = errors.New("the index of the map is damaged")
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.indexes) > 200 { // neighbouring regions share some; the rest needn't stay
		clear(s.indexes)
	}
	s.indexes[id] = b
	return b, nil
}

// inJobs does n things, a few at a time, until one fails.
func inJobs(ctx context.Context, n int, do func(ctx context.Context, i int) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(rangeJobs, n) {
		wg.Go(func() {
			for i := range next {
				if err := do(ctx, i); err != nil {
					stop(err)
					return
				}
			}
		})
	}
	for i := range n {
		select {
		case next <- i:
			continue
		case <-ctx.Done():
		}
		break
	}
	close(next)
	wg.Wait()
	return context.Cause(ctx)
}

// A region's download goes into <id>.map.part: its first line says what it is of, then come the
// tiles as they arrive, each with its key and length. One that is broken off goes on from there.
type partHead struct {
	Source string `json:"source"`
	Cells  string `json:"cells"`
}

type partFile struct {
	f     *os.File
	at    int64
	index map[uint64][2]int64
}

func openPart(path string, head partHead) (*partFile, error) {
	want, _ := json.Marshal(head)
	want = append(want, '\n')
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	p := &partFile{f: f, index: map[uint64][2]int64{}}
	have := make([]byte, len(want))
	if _, err := io.ReadFull(f, have); err != nil || !bytes.Equal(have, want) {
		if err = f.Truncate(0); err == nil {
			_, err = f.WriteAt(want, 0)
		}
		if err != nil {
			f.Close()
			return nil, err
		}
		p.at = int64(len(want))
		return p, nil
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	p.at = int64(len(want))
	var h [12]byte
	for {
		if _, err := f.ReadAt(h[:], p.at); err != nil {
			break
		}
		n := int64(binary.BigEndian.Uint32(h[8:]))
		if p.at+12+n > fi.Size() {
			break
		}
		p.index[binary.BigEndian.Uint64(h[:])] = [2]int64{p.at + 12, n}
		p.at += 12 + n
	}
	return p, f.Truncate(p.at)
}

// finish turns it into the region's map.
func (p *partFile) finish(info packInfo, path string) error {
	keys := make([]uint64, 0, len(p.index))
	for k := range p.index {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b []byte
	for _, k := range keys {
		e := p.index[k]
		b = binary.BigEndian.AppendUint64(b, k)
		b = binary.BigEndian.AppendUint64(b, uint64(e[0]))
		b = binary.BigEndian.AppendUint32(b, uint32(e[1]))
	}
	info.Index, info.Tiles = p.at, len(keys)
	j, _ := json.Marshal(info)
	b = append(b, j...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(j)))
	b = append(b, mapFileTag...)
	_, err := p.f.WriteAt(b, p.at)
	if err == nil {
		err = p.f.Sync()
	}
	if cerr := p.f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return replaceFile(path+".part", path)
}

// mapsProgress is how far a run of downloads is, in bytes.
type mapsProgress struct {
	mu          sync.Mutex
	name        string // the region now
	done, total int64
	came        []struct {
		at time.Time
		n  int64
	}
	sum int64
}

func (p *mapsProgress) add(n int, fetched bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done += int64(n)
	if fetched {
		now := time.Now()
		p.sum += int64(n)
		p.came = append(p.came, struct {
			at time.Time
			n  int64
		}{now, p.sum})
		for len(p.came) > 2 && now.Sub(p.came[0].at) > 6*time.Second {
			p.came = p.came[1:]
		}
	}
	p.say()
}

func (p *mapsProgress) say() {
	e := ProgressEvent{Type: "progress", Phase: "getmaps", Message: p.name, DoneBytes: min(p.done, p.total), TotalBytes: p.total}
	if p.total > 0 {
		e.Percent = min(99.8, max(0, float64(p.done)/float64(p.total)*100))
	}
	if n := len(p.came); n > 1 {
		if secs := p.came[n-1].at.Sub(p.came[0].at).Seconds(); secs > 0.3 {
			e.RateMBps = max(0, float64(p.came[n-1].n-p.came[0].n)/secs/1e6)
		}
	}
	emit(e)
}

// cmdGetMaps downloads the maps of regions. What is here already is made anew only when it is
// asked for by itself (that is how a map is brought up to date), not as part of a country. The id
// "updates" stands for all that there is a newer map of.
func cmdGetMaps(ids []string) error {
	ctx := context.Background()
	var src *mapSourceFile
	if slices.Equal(ids, []string{"updates"}) {
		var err error
		if src, err = openMapSource(ctx); err != nil {
			return err
		}
		ids = nil
		for _, r := range mapRegions().Regions {
			if r.Cells != "" && oldMap(r.ID, src.edition) {
				ids = append(ids, r.ID)
			}
		}
	}
	maps, err := regionMaps(ids)
	if err != nil {
		return err
	}
	defer keepAwake()()
	dir := mapsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("the folder for maps can't be made: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR|os.O_CREATE, 0o644)
	if err == nil {
		defer lock.Close()
		if errors.Is(tryLock(lock), errBusy) {
			return errors.New("maps are being downloaded already")
		}
	}
	maps = slices.DeleteFunc(maps, func(r mapRegion) bool { return !slices.Contains(ids, r.ID) && fileExists(mapFile(r.ID)) })
	p := &mapsProgress{}
	for _, r := range maps {
		p.total += int64(r.Get * 1e6)
	}
	left := int64(float64(p.total) * mapRegions().Kept)
	most := int64(0) // the old map goes once the new one is whole
	for _, r := range maps {
		if fi, err := os.Stat(mapFile(r.ID) + ".part"); err == nil {
			left -= fi.Size()
		}
		if fi, err := os.Stat(mapFile(r.ID)); err == nil {
			left -= fi.Size()
			most = max(most, fi.Size())
		}
	}
	left += most
	if err := enoughSpace(dir, left, "for the maps"); err != nil {
		return err
	}
	for i, r := range maps {
		p.mu.Lock()
		p.name = r.Name
		p.mu.Unlock()
		emit(ProgressEvent{Type: "drive", Route: r.ID, Phase: "getmaps", Index: i + 1, Total: len(maps), Message: "Downloading the map of " + r.Name})
		for try := 1; ; try++ {
			if src == nil {
				if src, err = openMapSource(ctx); err != nil {
					return err
				}
			}
			err = getMap(ctx, src, r, p)
			if !errors.Is(err, errNewEdition) || try == 3 {
				break
			}
			src = nil // begin again with the new one
		}
		if err != nil {
			return fmt.Errorf("the map of %s isn't complete: %w. What came is kept, and the next try goes on from there", r.Name, err)
		}
		emit(ProgressEvent{Type: "routedone", Route: r.ID, Phase: "getmaps"})
	}
	emit(ProgressEvent{Type: "done", Message: "The maps are here."})
	return nil
}

func getMap(ctx context.Context, src *mapSourceFile, r mapRegion, p *mapsProgress) error {
	cells, err := readCells(r.Cells)
	if err != nil {
		return err
	}
	// The bar counts what a region should take until it's known.
	guess := int64(r.Get * 1e6)
	p.mu.Lock()
	began := p.done
	p.say()
	p.mu.Unlock()
	want, err := src.find(ctx, cells, func(float64) {})
	if err != nil {
		return err
	}
	path := mapFile(r.ID)
	part, err := openPart(path+".part", partHead{src.edition, r.Cells})
	if err != nil {
		return err
	}
	defer part.f.Close()
	var all, here int64
	last := int64(-1)
	want = slices.DeleteFunc(want, func(t wantTile) bool {
		_, have := part.index[tileKey(t.id)]
		if t.at != last { // plain sea is in the file once, for many tiles
			last = t.at
			all += t.size
			if have {
				here += t.size
			}
		}
		return have
	})
	p.mu.Lock()
	p.total += all - guess
	p.mu.Unlock()
	p.add(int(here), false)

	// What lies together is fetched together.
	var groups [][]wantTile
	var from, to int64
	for _, t := range want {
		if n := len(groups); n > 0 && t.at <= to+rangeSkip && max(to, t.at+t.size)-from <= rangeMost {
			groups[n-1] = append(groups[n-1], t)
			to = max(to, t.at+t.size)
		} else {
			groups = append(groups, []wantTile{t})
			from, to = t.at, t.at+t.size
		}
	}
	busy := make(chan struct{}, max(1, runtime.NumCPU()-2))
	var mu sync.Mutex
	err = inJobs(ctx, len(groups), func(ctx context.Context, i int) error {
		g := groups[i]
		at := g[0].at
		size := int64(0)
		for _, t := range g {
			size = max(size, t.at+t.size-at)
		}
		b, err := src.part(ctx, at, size, func(n int) { p.add(n, true) })
		if err != nil {
			return err
		}
		busy <- struct{}{}
		defer func() { <-busy }()
		var out []byte
		was, packed := int64(-1), []byte(nil)
		for _, t := range g {
			if t.at != was {
				was = t.at
				if packed, err = repack(b[t.at-at : t.at-at+t.size]); err != nil {
					return fmt.Errorf("a piece of the map is damaged (%w)", err)
				}
			}
			out = binary.BigEndian.AppendUint64(out, tileKey(t.id))
			out = binary.BigEndian.AppendUint32(out, uint32(len(packed)))
			out = append(out, packed...)
		}
		mu.Lock()
		defer mu.Unlock()
		if _, err := part.f.WriteAt(out, part.at); err != nil {
			return fmt.Errorf("it can't be saved: %w", err)
		}
		for rest := out; len(rest) > 0; {
			n := int64(binary.BigEndian.Uint32(rest[8:]))
			part.index[binary.BigEndian.Uint64(rest)] = [2]int64{part.at + 12, n}
			part.at += 12 + n
			rest = rest[12+n:]
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := part.finish(packInfo{ID: r.ID, Cells: r.Cells, Source: src.edition, Made: time.Now().Unix()}, path); err != nil {
		return fmt.Errorf("it can't be saved: %w", err)
	}
	p.mu.Lock() // what lay between the tiles came too
	p.done = began + all
	p.say()
	p.mu.Unlock()
	return nil
}

// repack turns a tile as it comes into one as it is kept.
func repack(b []byte) ([]byte, error) {
	b, err := brotli.Decode(b, 8*mapTileSize)
	if err == nil {
		b, err = keepLayers(b)
	}
	if err != nil {
		return nil, err
	}
	if _, err := readTile(b); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	z, _ := gzip.NewWriterLevel(&out, 6)
	_, _ = z.Write(b)
	_ = z.Close()
	return out.Bytes(), nil
}
