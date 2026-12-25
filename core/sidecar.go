package main

import (
	"encoding/json"
	"io"
	mrand "math/rand"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// Every segment folder this version downloads gets a small sidecar, ".csync.json",
// recording for each file what was proven about it: its size and modification time as
// written, its SHA-256 (computed while downloading, re-read from the drive, and compared
// with the comma's own sha256sum), and its picture count. A later run can then trust a
// chunk without re-reading it — but only while its size and time still match, so a file
// changed or damaged since is noticed and checked again.
//
// Chunks with no sidecar were downloaded by an older version. They are treated exactly as
// before (present and non-empty) until they can be checked against the comma.

const sidecarName = ".csync.json"

type sidecarEntry struct {
	Size     int64  `json:"size"`
	MtimeNs  int64  `json:"mtime_ns"`
	SHA256   string `json:"sha256"`
	Pics     int    `json:"pics,omitempty"`
	Verified bool   `json:"verified"`
}

type sidecarFile struct {
	Files map[string]sidecarEntry `json:"files"`
	// Expected lists the camera files the comma had in this segment — of the cameras
	// chosen for download — when the transfer started. A segment is complete only when
	// all of them are here. (A camera the comma never recorded is therefore not
	// "missing", and one that failed to arrive is.)
	Expected []string `json:"expected,omitempty"`
}

// sidecarMu serialises read-modify-write of sidecars: the transfer writes them and the
// frame counter writes counts back, possibly at the same time for the same folder.
var sidecarMu sync.Mutex

func readSidecar(segDir string) sidecarFile {
	var sc sidecarFile
	if b, err := os.ReadFile(filepath.Join(segDir, sidecarName)); err == nil {
		_ = json.Unmarshal(b, &sc)
	}
	if sc.Files == nil {
		sc.Files = map[string]sidecarEntry{}
	}
	return sc
}

// writeSidecar replaces the sidecar atomically (temp file + rename), so a reader — the
// renderer, while the next drive downloads — never sees half of one.
func writeSidecar(segDir string, sc sidecarFile) error {
	b, err := json.MarshalIndent(sc, "", " ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(segDir, sidecarName+".tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(segDir, sidecarName))
}

// updateSidecar applies f to one folder's sidecar under the lock and saves it.
func updateSidecar(segDir string, f func(*sidecarFile)) error {
	sidecarMu.Lock()
	defer sidecarMu.Unlock()
	sc := readSidecar(segDir)
	f(&sc)
	return writeSidecar(segDir, sc)
}

// entryFor returns the sidecar entry for a file and whether it still describes the file
// on disk (same size and modification time).
func entryFor(path string) (sidecarEntry, bool) {
	sidecarMu.Lock()
	e, ok := readSidecar(filepath.Dir(path)).Files[filepath.Base(path)]
	sidecarMu.Unlock()
	if !ok {
		return e, false
	}
	st, err := os.Stat(path)
	if err != nil {
		return e, false
	}
	return e, st.Size() == e.Size && st.ModTime().UnixNano() == e.MtimeNs
}

// verifiedEntry reports a sidecar entry that is verified and still matches the file.
func verifiedEntry(path string) (sidecarEntry, bool) {
	e, matches := entryFor(path)
	return e, matches && e.Verified
}

// chunkTrust classifies one chunk: proven good, legacy/unproven (no usable record), or
// contradicted (a verified record whose size or time no longer match the file).
type chunkTrust int

const (
	chunkUnverified chunkTrust = iota
	chunkVerified
	chunkChanged
)

func trustOf(path string) chunkTrust {
	e, matches := entryFor(path)
	switch {
	case e.Verified && matches:
		return chunkVerified
	case e.Verified && !matches:
		return chunkChanged
	}
	return chunkUnverified
}

// ---------------------------------------------------------------------------------------
// Picture counts. Rendering needs every chunk's frame count; reading each chunk end to end
// with ffprobe to get it is the slowest part of starting a render from an external drive.
// The download already counted them (HEVCCounter, in the same pass that wrote the file),
// so they are taken from the sidecar whenever it still matches the file.
//
// COUNT_MODE=ffprobe turns this off. And it is never trusted blindly: for every drive one
// chunk per camera, chosen at random, is counted again with ffprobe; any disagreement is
// logged, that drive is counted with ffprobe throughout, and recorded counts are not used
// again for the rest of the run.
// ---------------------------------------------------------------------------------------

var counterOff atomic.Bool

func countTrust() bool { return envOr("COUNT_MODE", "trust") != "ffprobe" && !counterOff.Load() }

// sidecarPics returns the recorded picture count of a chunk, if the record still matches it.
func sidecarPics(p string) (int, bool) {
	e, matches := entryFor(p)
	return e.Pics, matches && e.Pics > 0
}

// countChunk counts a chunk's pictures by reading it. sure is false when it was our own counter
// that did it, so that spotCheckCounts has a look at it too.
func countChunk(p string) (n int, sure bool) {
	if countTrust() {
		if f, err := os.Open(p); err == nil {
			defer f.Close()
			c := &HEVCCounter{}
			if _, err := io.Copy(c, f); err == nil && c.Pics > 0 {
				return c.Pics, false
			}
		}
	}
	return countPackets(p), true
}

// recordPics saves a count so the next render can skip it. It never replaces a
// verified record that no longer matches the file — that mismatch is what tells the
// completeness check the chunk changed.
func recordPics(p string, n int) {
	if n <= 0 {
		return
	}
	st, err := os.Stat(p)
	if err != nil {
		return
	}
	_ = updateSidecar(filepath.Dir(p), func(s *sidecarFile) {
		name := filepath.Base(p)
		e, ok := s.Files[name]
		matches := ok && e.Size == st.Size() && e.MtimeNs == st.ModTime().UnixNano()
		switch {
		case matches:
			e.Pics = n
		case ok && e.Verified:
			return
		default:
			e = sidecarEntry{Size: st.Size(), MtimeNs: st.ModTime().UnixNano(), Pics: n}
		}
		s.Files[name] = e
	})
}

// spotCheckCounts re-counts one trusted chunk per camera with ffprobe. It returns false —
// and switches recorded counts off for the rest of the run — on any disagreement.
func spotCheckCounts(pathOf, camOf func(int) string, counts []int, trusted []bool) bool {
	byCam := map[string][]int{}
	for i, t := range trusted {
		if t {
			byCam[camOf(i)] = append(byCam[camOf(i)], i)
		}
	}
	var wg sync.WaitGroup
	var wrong atomic.Bool
	for cam, idx := range byCam {
		i := idx[mrand.Intn(len(idx))]
		wg.Go(func() {
			got := countPackets(pathOf(i))
			if got == counts[i] {
				return
			}
			wrong.Store(true)
			counterOff.Store(true)
			logf("      !! recorded frame count for %s was %d but ffprobe counts %d — counting every chunk with ffprobe from now on",
				filepath.Join(filepath.Base(filepath.Dir(pathOf(i))), cam), counts[i], got)
		})
	}
	wg.Wait()
	return !wrong.Load()
}
