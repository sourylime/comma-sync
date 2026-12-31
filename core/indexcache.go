package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Indexing used to re-examine every finished video on every scan: five ffprobe launches
// per stitched folder, one after another — 850 launches for a 170-drive library, most of
// the "minute or two" an index took. A finished video never changes once written, so what
// was learned about it is remembered here and only new or changed files are examined.
//
// Caches live in this Mac's own cache folder, never on the footage drive: losing them only
// costs one slower scan, and indexing writes nothing new to the drive.

// cacheDir is where the index caches live. COMMA_SYNC_CACHE_DIR overrides it (tests).
func cacheDir() string {
	if d := os.Getenv("COMMA_SYNC_CACHE_DIR"); d != "" {
		return d
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "comma-sync")
	}
	return filepath.Join(os.TempDir(), "comma-sync-cache")
}

func readCacheJSON(name string, v any) bool {
	b, err := os.ReadFile(filepath.Join(cacheDir(), name))
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// writeCacheJSON replaces the file atomically, so a scan interrupted mid-write (or two
// processes writing at once) leaves either the old cache or the new one — never half.
func writeCacheJSON(name string, v any) {
	dir := cacheDir()
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, name+".*.tmp")
	if err != nil {
		return
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return
	}
	tmp.Close()
	if os.Rename(tmp.Name(), filepath.Join(dir, name)) != nil {
		os.Remove(tmp.Name())
	}
}

// mp4Facts is what indexing needs to know about one finished video. Size and mtime identify
// the exact file it was learned from; if either differs, the file has changed and is
// examined again.
type mp4Facts struct {
	Size  int64   `json:"size"`
	MTime int64   `json:"mtime"` // UnixNano
	Dur   float64 `json:"dur"`
	Audio bool    `json:"audio"`
	Bad   int64   `json:"bad,omitempty"` // Unix time ffprobe found it isn't a playable video (Dur is 0)
}

// badFor is how long an unplayable video is left alone before it is tried again.
const badFor = 24 * time.Hour

// current reports whether f was learned from the file as it is now.
func (f mp4Facts) current(size, mtime int64) bool {
	return f.Size == size && f.MTime == mtime && (f.Bad == 0 || time.Since(time.Unix(f.Bad, 0)) < badFor)
}

const stitchedCacheName = "stitched-videos.json"

type stitchedCache struct {
	Version int                 `json:"version"`
	Files   map[string]mp4Facts `json:"files"`
	// What each drive folder held when it was last opened (foldercheck.go).
	Folders map[string]stitchedFolder `json:"folders,omitempty"`
}

type stitchedFolder struct {
	folderMemo
	Cams  []string `json:"cams"` // labels of the per-camera videos in it; their facts are in Files
	Track bool     `json:"track,omitempty"`
	// The extra videos in it. Form says that they were looked for: a memo from before that has to be
	// made again, which only takes listing the folder.
	Extras []string `json:"extras,omitempty"`
	Form   int      `json:"form,omitempty"`
}

const folderForm = 1

// extraKind is which extra video a file in a drive's folder is, or nothing. One in another arrangement
// is the same kind: "combined (2)".
func extraKind(stamp, name string) string {
	kind, ok := strings.CutPrefix(name, stamp+"__")
	kind, mp4 := strings.CutSuffix(kind, ".mp4")
	if !ok || !mp4 {
		return ""
	}
	switch {
	case strings.HasPrefix(kind, "vertical"):
		return "vertical"
	case strings.HasPrefix(kind, "combined"):
		return "combined"
	}
	kind, _, _ = strings.Cut(kind, " (")
	for _, v := range vrViews {
		if v.label == kind {
			return kind
		}
	}
	return ""
}

// probeMP4 learns everything indexing needs about a video: whether it is playable (a
// positive duration — the same test mp4OK applies), its length, and whether it has an
// audio track. It reads that straight from the file (mp4head.go), and asks ffprobe only
// about a file it can't make sense of.
// ok=false means ffprobe could not give a definitive answer, so the result must not be
// remembered: if ffmpeg is missing or broken, every video would otherwise be cached as
// unplayable and stay hidden after ffmpeg was fixed. ok with a length of 0 means ffprobe
// works and says this isn't a playable video.
func probeMP4(path string) (dur float64, audio bool, ok bool) {
	if dur, audio, ok = readMP4Head(path); ok {
		return dur, audio, true
	}
	out, err := exec.Command("ffprobe", "-v", "error",
		"-show_entries", "format=duration:stream=codec_type", "-of", "json", path).Output()
	if err != nil {
		var ee *exec.ExitError
		bad := errors.As(err, &ee) && (strings.Contains(string(ee.Stderr), "moov atom not found") ||
			strings.Contains(string(ee.Stderr), "Invalid data found"))
		return 0, false, bad
	}
	var r struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if json.Unmarshal(out, &r) != nil {
		return 0, false, false
	}
	dur, _ = strconv.ParseFloat(strings.TrimSpace(r.Format.Duration), 64)
	for _, s := range r.Streams {
		if s.CodecType == "audio" {
			audio = true
		}
	}
	return dur, audio, dur > 0
}

// listStitched finds drives we only have as stitched per-camera videos: output folders
// holding individual angle MP4s whose raw chunks are gone. They can still gain new
// derived outputs (combined, 360/180, vertical), so the index surfaces them too.
//
// Only folders that changed since the last scan are opened (foldercheck.go), and in those
// only files not seen before, or changed since, are examined, many at a time. What is
// learned is saved every few seconds, so a scan that is interrupted (a network drive
// dropping out, the app closing) carries on where it was instead of starting over.
func listStitched() []Drive {
	began := time.Now()
	root := rootDir()
	folders, err := folderTimes(root)
	if err != nil {
		scanFolderProblem(err)
		return nil // drive not mounted or unreadable: leave the cache untouched
	}
	absRoot, _ := filepath.Abs(root)

	var cache stitchedCache
	readCacheJSON(stitchedCacheName, &cache)
	if cache.Version != 1 || cache.Files == nil {
		cache = stitchedCache{Version: 1, Files: map[string]mp4Facts{}}
	}
	if cache.Folders == nil {
		cache.Folders = map[string]stitchedFolder{}
	}

	type video struct {
		path        string // "" when that camera is absent
		size, mtime int64
	}
	type cand struct {
		stamp, dir string
		videos     [3]video // one per knownCamLabels entry
		track      bool     // has a trip map
		extras     []string
	}
	var cands []cand
	var memos []folderMemo
	var mtimes []int64
	for _, name := range sortedKeys(folders) {
		if !stampDirRe.MatchString(name) {
			continue
		}
		c := cand{stamp: name, dir: filepath.Join(absRoot, name)}
		memo := cache.Folders[c.dir]
		if memo.Form != folderForm {
			memo = stitchedFolder{}
		}
		for _, lbl := range memo.Cams {
			// Without the facts about its videos, knowing the folder is the same is no use.
			p := filepath.Join(c.dir, name+"__"+lbl+".mp4")
			if f, ok := cache.Files[p]; !ok || !f.current(f.Size, f.MTime) {
				memo = stitchedFolder{}
				break
			}
		}
		cands = append(cands, c)
		memos = append(memos, memo.folderMemo)
		mtimes = append(mtimes, folders[name])
	}

	var mu sync.Mutex
	var unread error              // a folder that couldn't be listed
	need := map[string]mp4Facts{} // files to examine this scan, as they are now
	seen := map[string]bool{}
	changed := false
	opened := map[string]stitchedFolder{} // folders quiet enough to remember
	same := unchanged(memos, mtimes)
	var open []int
	for i := range cands {
		c := &cands[i]
		if !same[i] {
			open = append(open, i)
			continue
		}
		memo := cache.Folders[c.dir]
		c.track, c.extras = memo.Track, memo.Extras
		for k, lbl := range knownCamLabels {
			if slices.Contains(memo.Cams, lbl) {
				p := filepath.Join(c.dir, c.stamp+"__"+lbl+".mp4")
				c.videos[k] = video{p, cache.Files[p].Size, cache.Files[p].MTime}
				seen[p] = true
			}
		}
	}
	inParallel("folders", len(open), func(n int) {
		i := open[n]
		c := &cands[i]
		files, err := os.ReadDir(c.dir)
		if err != nil {
			mu.Lock()
			unread = err
			mu.Unlock()
			return
		}
		names := map[string]bool{}
		for _, f := range files {
			names[f.Name()] = true
			if k := extraKind(c.stamp, f.Name()); k != "" && !slices.Contains(c.extras, k) {
				c.extras = append(c.extras, k)
			}
		}
		slices.Sort(c.extras)
		c.track = names[filepath.Base(tripPath(c.dir, c.stamp))]
		memo := stitchedFolder{folderMemo: folderMemo{MTime: mtimes[i], Checked: time.Now().Unix()}, Track: c.track, Extras: c.extras, Form: folderForm}
		quiet := settled(mtimes[i])
		for k, lbl := range knownCamLabels {
			name := c.stamp + "__" + lbl + ".mp4"
			if !names[name] {
				continue
			}
			p := filepath.Join(c.dir, name)
			fi, err := os.Stat(p)
			if err != nil || fi.Size() == 0 {
				quiet = false
				continue // same precondition mp4OK applies before probing
			}
			v := video{p, fi.Size(), fi.ModTime().UnixNano()}
			c.videos[k] = v
			memo.Cams = append(memo.Cams, lbl)
			quiet = quiet && settled(v.mtime)
			mu.Lock()
			seen[p] = true
			if f, ok := cache.Files[p]; !ok || !f.current(v.size, v.mtime) {
				need[p] = mp4Facts{Size: v.size, MTime: v.mtime}
			}
			mu.Unlock()
		}
		mu.Lock()
		defer mu.Unlock()
		if quiet {
			opened[c.dir] = memo
		}
	})
	scanFolderProblem(unread)
	for _, i := range open {
		// Forgotten until its videos have been read, so a scan cut short can't leave a
		// folder looking up to date.
		if _, had := cache.Folders[cands[i].dir]; had {
			delete(cache.Folders, cands[i].dir)
			changed = true
		}
	}

	var todo []string
	for p := range need {
		todo = append(todo, p)
	}
	saved := time.Now()
	inParallel("videos", len(todo), func(i int) {
		p := todo[i]
		dur, audio, ok := probeMP4(p)
		if !ok {
			return // not definitive — probe again next scan rather than remember it
		}
		f := need[p]
		f.Dur, f.Audio = dur, audio
		if dur <= 0 {
			f.Bad = time.Now().Unix()
		}
		mu.Lock()
		defer mu.Unlock()
		cache.Files[p] = f
		changed = true
		if time.Since(saved) > 3*time.Second {
			writeCacheJSON(stitchedCacheName, cache)
			saved = time.Now()
		}
	})

	for _, i := range open {
		c := cands[i]
		memo, ok := opened[c.dir]
		for _, v := range c.videos {
			ok = ok && (v.path == "" || cache.Files[v.path].current(v.size, v.mtime))
		}
		if ok {
			cache.Folders[c.dir] = memo
			changed = true
		}
	}

	var stamps []string
	unmoved := map[string]bool{}
	for i, c := range cands {
		if c.track {
			stamps = append(stamps, c.stamp)
			unmoved[c.stamp] = same[i]
		}
	}
	trips := tripsFor(absRoot, stamps, unmoved)

	var drives []Drive
	for _, c := range cands {
		var cams []string
		var sizeKB int64
		first := ""
		for i, lbl := range knownCamLabels {
			v := c.videos[i]
			if v.path == "" {
				continue
			}
			// Only a remembered entry for THIS exact file counts. A stale entry for a file
			// that has since changed but couldn't be re-probed must not vouch for it.
			if f, ok := cache.Files[v.path]; !ok || !f.current(v.size, v.mtime) || f.Dur <= 0 {
				continue
			}
			cams = append(cams, lbl)
			sizeKB += v.size / 1024
			if first == "" {
				first = v.path
			}
		}
		if len(cams) == 0 {
			continue
		}
		f := cache.Files[first]
		audio := f.Audio
		drives = append(drives, Drive{
			Route: c.stamp, Stamp: c.stamp, Cameras: cams, HasAudio: &audio,
			SizeKB: sizeKB, Segments: int(f.Dur/60 + 0.5), Location: "stitched",
			Trip: trips[c.stamp], Extras: c.extras,
		})
	}

	// Forget files and folders under this footage folder that no longer exist (deleted or
	// replaced), so the cache tracks the library instead of growing forever. Entries for
	// other footage folders are left alone, and nothing is forgotten when part of this one
	// couldn't be read.
	prefix := absRoot + string(os.PathSeparator)
	if unread == nil {
		for p := range cache.Files {
			if strings.HasPrefix(p, prefix) && !seen[p] {
				delete(cache.Files, p)
				changed = true
			}
		}
		for d := range cache.Folders {
			if _, there := folders[filepath.Base(d)]; filepath.Dir(d) == absRoot && !there {
				delete(cache.Folders, d)
				changed = true
			}
		}
	}
	if changed {
		writeCacheJSON(stitchedCacheName, cache)
	}
	scanNote("footage folder: %d drive folders, %d opened, %d videos read, %.2fs", len(cands), len(open), len(todo), time.Since(began).Seconds())
	return drives
}
