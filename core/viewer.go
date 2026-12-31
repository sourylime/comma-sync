package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// `comma-sync viewer` shows drives in the app: it gives the app's own web view the pages in viewer/,
// a drive's videos, the piece of the map that is on screen, and clips. It answers on this computer
// only, at an address with a key in it that is new every time, so no other program or website can
// find the footage. It ends when the app closes its standard input, or goes away.

//go:embed viewer
var viewerFiles embed.FS

type viewer struct {
	out     string // the folder of the finished drives
	dir     string // what is kept: where tracks begin, clips, what was chosen on the page
	streets bool
	key     string
	host    string // the only name it answers to, once it listens
	assets  fs.FS
	fits    *fits
	maps    viewMaps
	lights  lights
	mu      sync.Mutex // kept.json
	isFar   sync.Once
	farAway bool
}

func newViewer(ctx context.Context, out, dir string) (*viewer, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	assets, err := fs.Sub(viewerFiles, "viewer")
	if err != nil {
		return nil, err
	}
	v := &viewer{out: out, dir: dir, streets: os.Getenv("MAP_STREETS") != "0", key: rand.Text(), assets: assets,
		fits: newFits(ctx, filepath.Join(dir, "beginnings.json"))}
	v.lights.ctx, v.lights.dir = ctx, filepath.Join(dir, "light")
	return v, nil
}

func cmdViewer() error {
	v, err := newViewer(context.Background(), rootDir(), filepath.Join(cacheDir(), "viewer"))
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	v.host = ln.Addr().String()
	mapTries, noMapSteps = 2, true // someone is waiting for it
	v.dropClips(24 * time.Hour)
	address := "http://" + v.host + "/" + v.key + "/"
	if jsonProgress {
		emit(ProgressEvent{Type: "viewer", Message: address, Phase: v.dir}) // clips are in there
	} else {
		fmt.Println(address)
	}
	srv := &http.Server{Handler: v.handler(), ReadHeaderTimeout: 15 * time.Second}
	return srv.Serve(ln)
}

// far: the drives are on a network drive.
func (s *viewer) far() bool {
	s.isFar.Do(func() { s.farAway = onNetwork(s.out) })
	return s.farAway
}

func (s *viewer) folder(stamp string) string { return filepath.Join(s.out, stamp) }

func (s *viewer) handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/drive", answer(s.driveInfo))
	m.HandleFunc("GET /api/kept", answer(s.kept))
	m.HandleFunc("POST /api/kept", answer(s.keep))
	m.HandleFunc("POST /api/map", s.mapSheet)
	m.HandleFunc("POST /api/clip", s.makeClip)
	m.HandleFunc("GET /media/{stamp}/{file}", s.media)
	m.HandleFunc("GET /light/{stamp}/{file}/{part}", s.light)
	m.HandleFunc("GET /plain/{stamp}/{file}/{part}", s.light)
	m.HandleFunc("GET /media/clips/{key}/{file}", s.clipFile)
	m.HandleFunc("GET /", s.page)
	inside := http.StripPrefix("/"+s.key, m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// On Linux and Windows the page is shown inside the app's own, by these names.
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; frame-ancestors tauri://localhost http://tauri.localhost; object-src 'none'; base-uri 'none'; form-action 'none'")
		h.Set("Cache-Control", "no-store")
		// Another name means that a website has had its own name point here, to get around the browser's rules.
		if r.Host != s.host || !strings.HasPrefix(r.URL.Path, "/"+s.key+"/") {
			http.Error(w, "not from here", http.StatusForbidden)
			return
		}
		inside.ServeHTTP(w, r)
	})
}

func (s *viewer) page(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" {
		name = "viewer.html"
	}
	b, err := fs.ReadFile(s.assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	kind := mime.TypeByExtension(path.Ext(name))
	if path.Ext(name) == ".js" { // some computers have odd ideas about these
		kind = "text/javascript; charset=utf-8"
	}
	w.Header().Set("Content-Type", kind)
	_, _ = w.Write(b)
}

// What was chosen on the page, such as the size of the subtitles. The page's own storage goes with its
// address, which is new every time.
func (s *viewer) kept(*http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{}
	if b, err := os.ReadFile(filepath.Join(s.dir, "kept.json")); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out, nil
}

func (s *viewer) keep(r *http.Request) (any, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	var in map[string]any
	if err != nil || json.Unmarshal(b, &in) != nil {
		return nil, errors.New("that can't be kept")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil, writeWhole(filepath.Join(s.dir, "kept.json"), mustJSON(in))
}

func readJSON(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func answer(f func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := f(r)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			v = map[string]string{"error": err.Error()}
		}
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeWhole(file string, b []byte) error {
	if err := os.WriteFile(file+".part", b, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".part", file)
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
