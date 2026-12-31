package main

import (
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The run that makes videos and the viewer are two programs, and on a network drive they share one
// slow way to it. Each leaves a mark while it uses that, so that what someone is watching can go first.

const (
	markCopying  = "copying"  // a run copies to or from a network drive
	markWatching = "watching" // the viewer reads from one
)

func markFile(name string) string { return filepath.Join(cacheDir(), "viewer", name) }

var marked struct {
	sync.Mutex
	when map[string]time.Time
}

// mark says that this goes on now. It is written down twice a second at most.
func mark(name string) {
	marked.Lock()
	defer marked.Unlock()
	now := time.Now()
	if now.Sub(marked.when[name]) < 500*time.Millisecond {
		return
	}
	if marked.when == nil {
		marked.when = map[string]time.Time{}
	}
	marked.when[name] = now
	p := markFile(name)
	if os.Chtimes(p, now, now) != nil {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, nil, 0o600)
	}
}

// goesOn: it was marked a moment ago, by any program.
func goesOn(name string) bool {
	fi, err := os.Stat(markFile(name))
	return err == nil && time.Since(fi.ModTime()) < 2*time.Second
}

// letWatch holds a copy back for a moment while someone watches a video from the same drive. It goes
// on slowly even then: a video that plays takes a part of what the network can do, not all.
func letWatch(stop <-chan struct{}) {
	for range 12 {
		if !goesOn(markWatching) {
			return
		}
		select {
		case <-stop:
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// watched marks what is read through it.
type watched struct{ io.ReadSeeker }

func (w watched) Read(p []byte) (int, error) {
	mark(markWatching)
	return w.ReadSeeker.Read(p)
}
