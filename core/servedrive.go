package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A drive as the viewer (viewer.go) shows it: its videos, its map with the car on it, and its files.

// isStamp: a drive's name is also its folder's. Anything that could lead elsewhere is refused.
func isStamp(v string) bool {
	return v != "" && v[0] != '.' && strings.Trim(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") == ""
}

// ---- the files -----------------------------------------------------------------

var driveFile = regexp.MustCompile(`^[A-Za-z0-9_.-]+__[A-Za-z0-9_-]+( \([0-9]+\))?\.(mp4|pdf|gpx)$`)

type viewFile struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // road, wide, combined, vr360, map, map_dark, track…
	Size int64  `json:"size"`
	// Light: too large for a web view to play smoothly. There is a smaller one to watch (servelight.go).
	Light bool `json:"light,omitempty"`
	// Hevc: H.265, which not every web view plays. Then it is made playable while it is watched.
	Hevc bool `json:"hevc,omitempty"`
}

func (s *viewer) driveInfo(r *http.Request) (any, error) {
	stamp := r.FormValue("stamp")
	if !isStamp(stamp) {
		return nil, errors.New("not a drive")
	}
	dir := s.folder(stamp)
	files := []viewFile{}
	if s.far() {
		mark(markWatching)
	}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		kind, ok := strings.CutPrefix(e.Name(), stamp+"__")
		if fi, err := e.Info(); ok && err == nil && driveFile.MatchString(e.Name()) {
			f := viewFile{Name: e.Name(), Kind: strings.TrimSuffix(kind, filepath.Ext(kind)), Size: fi.Size()}
			if at := filepath.Join(dir, e.Name()); strings.HasSuffix(at, ".mp4") {
				v, _ := readVideoFacts(at)
				f.Light, f.Hevc = needsLight(at, kind) && !s.lights.tooSlow(), v.hevc
			}
			files = append(files, f)
		}
	}
	out := map[string]any{"stamp": stamp, "files": files}
	pts := readTrack(tripPath(dir, stamp))
	if t := trackOnMap(pts); t != nil {
		s.fits.place(dir, stamp, pts, t)
		out["track"] = t
	}
	return out, nil
}

// viewTrack is where the car was, as places in the world from 0 to 1 (toWorld), for the page to draw
// on the map (servemap.go) while the video plays.
type viewTrack struct {
	Points [][4]float64 `json:"points"` // seconds since the track began, x, y, km/h
	Km     float64      `json:"km"`
	At     float64      `json:"at"`  // the second of the video at which the track begins
	Fit    string       `json:"fit"` // how that is known: logs, pictures, or not yet (wait) or not at all (guess)
}

func trackOnMap(pts []gpsPoint) *viewTrack {
	if len(pts) < 2 || pts[0].t == 0 {
		return nil
	}
	t := &viewTrack{}
	step := max(1, len(pts)/3000)
	for i, p := range pts {
		if i > 0 {
			t.Km += haversineKm(pts[i-1], p)
		}
		if i%step != 0 && i != len(pts)-1 {
			continue
		}
		a, b := pts[max(0, i-2)], pts[min(len(pts)-1, i+2)]
		speed := 0.0
		if d := float64(b.t-a.t) / 3.6e6; d > 0 {
			speed = haversineKm(a, b) / d
		}
		at := toWorld(p)
		t.Points = append(t.Points, [4]float64{math.Round(float64(p.t-pts[0].t)/10) / 100, math.Round(at[0]*1e9) / 1e9, math.Round(at[1]*1e9) / 1e9, math.Round(speed)})
	}
	return t
}

// ---- the track and the video ---------------------------------------------------

// fits are the beginnings that were worked out from the pictures (trackfit.go), by drive and track.
// Each takes a while, so they are kept, and made one at a time.
type fits struct {
	ctx  context.Context
	mu   sync.Mutex
	file string
	Done map[string]fitted `json:"done"`
	busy map[string]bool
	turn chan struct{}
}

type fitted struct {
	At    float64 `json:"at"`
	Agree float64 `json:"agree"`
	Sure  bool    `json:"sure"`
}

func newFits(ctx context.Context, file string) *fits {
	f := &fits{ctx: ctx, file: file, turn: make(chan struct{}, 1), busy: map[string]bool{}}
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, f)
	}
	if f.Done == nil {
		f.Done = map[string]fitted{}
	}
	return f
}

// place says when in the video a drive's track begins.
func (f *fits) place(dir, stamp string, pts []gpsPoint, t *viewTrack) {
	gpx := tripPath(dir, stamp)
	if at := videoStart(gpx); at != 0 {
		t.At, t.Fit = float64(pts[0].t-at)/1000, "logs"
		return
	}
	video := filepath.Join(dir, stamp+"__road.mp4") // turns show best in the narrow view ahead
	if !fileExists(video) {
		video = filepath.Join(dir, stamp+"__wide.mp4")
	}
	fi, err := os.Stat(gpx)
	if err != nil || !fileExists(video) {
		t.Fit = "guess"
		return
	}
	key := stamp + " " + strconv.FormatInt(fi.Size(), 36) + " " + strconv.FormatInt(fi.ModTime().Unix(), 36)
	known := func() bool { // or on its way; the lock is held
		if d, ok := f.Done[key]; ok {
			t.At, t.Fit = d.At, "guess"
			if d.Sure {
				t.Fit = "pictures"
			}
			return true
		}
		t.Fit = "wait"
		return f.busy[key]
	}
	f.mu.Lock()
	is := known()
	f.mu.Unlock()
	if is {
		return
	}
	// Asked without the lock: a network drive can take long to answer, and every drive's page needs the lock.
	if v, err := os.Stat(video); err == nil {
		if here := copyHere(video, v); here != nil {
			here.Close()
			video = workPath(video)
		} else if goesOn(markCopying) && onNetwork(dir) {
			return // it reads most of the video: not beside a run that copies. The page asks again.
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if known() { // meanwhile
		return
	}
	f.busy[key] = true
	go func() {
		f.turn <- struct{}{}
		defer func() { <-f.turn }()
		ctx, done := context.WithTimeout(f.ctx, 20*time.Minute)
		defer done()
		long := mp4Duration(video)
		at, agree, sure := fitTrack(lookAt(ctx, video, long), long, pts)
		if !sure { // most of what is missing is missing at the start
			at = math.Max(0, math.Min(60, long-float64(pts[len(pts)-1].t-pts[0].t)/1000))
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.busy, key)
		if ctx.Err() != nil {
			return
		}
		f.Done[key] = fitted{math.Round(at*100) / 100, math.Round(agree*100) / 100, sure}
		_ = writeWhole(f.file, mustJSON(f))
	}()
}

func (s *viewer) media(w http.ResponseWriter, r *http.Request) {
	stamp, name := r.PathValue("stamp"), r.PathValue("file")
	if !isStamp(stamp) || !driveFile.MatchString(name) || !strings.HasPrefix(name, stamp+"__") {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.folder(stamp), name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", map[string]string{".mp4": "video/mp4", ".pdf": "application/pdf", ".gpx": "application/gpx+xml"}[filepath.Ext(name)])
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", `"`+strconv.FormatInt(fi.Size(), 36)+"-"+strconv.FormatInt(fi.ModTime().Unix(), 36)+`"`)
	h.Set("X-From", "folder")
	if here := copyHere(f.Name(), fi); here != nil { // a run works on this drive: its copy is on this computer
		defer here.Close()
		f = here
		h.Set("X-From", "copy")
	}
	var out io.ReadSeeker = f
	if filepath.Ext(name) == ".mp4" && r.FormValue("save") == "" {
		out = quickVideo(f.Name(), f, fi)
		h.Set("ETag", strings.TrimSuffix(h.Get("ETag"), `"`)+`-q"`)
	}
	if r.FormValue("save") != "" {
		h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	if h.Get("X-From") == "folder" && s.far() {
		out = watched{out}
	}
	http.ServeContent(w, r, name, fi.ModTime(), out)
}

// copyHere opens the copy a run has made of a video on a network drive (work.go), if it is whole. It
// can be deleted meanwhile: what is open can still be read, and the next question goes to the original.
func copyHere(original string, fi os.FileInfo) *os.File {
	f, err := os.Open(workPath(original))
	if err != nil {
		return nil
	}
	if have, err := f.Stat(); err != nil || have.Size() != fi.Size() {
		f.Close()
		return nil
	}
	return f
}
