package main

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Listing the comma's drives used to run a shell loop that started a separate `stat`
// and `basename` process for every camera file plus `du` per drive — thousands of
// process launches on a CPU that is also running openpilot. remoteIndexScript gets the
// same facts from ONE process: a single `find` that prints every segment folder and file
// with its time and size, and the totals are worked out here instead.
//
// If that `find` isn't the GNU one (no -printf), the script falls back to the original
// loop, so the comma is never left unlisted. Everything it runs is read-only.
var remoteIndexScript = `cd /data/media/0/realdata 2>/dev/null || exit 0
echo "#DF $(stat -f -c '%a %b %S' . 2>/dev/null)"
if find . -maxdepth 0 -printf '' >/dev/null 2>&1; then
  echo '#FAST1'
  exec find . -mindepth 1 -maxdepth 2 -printf '%y|%P|%T@|%s|%k\n' 2>/dev/null
fi
echo '#LEGACY1'
` + strings.SplitN(remoteListScript, "\n", 2)[1]

// devListing is one drive on the comma, however it was listed.
type devListing struct {
	route  string
	mt     int64            // recording start (earliest sane .hevc mtime); 0 = unknown
	cams   []string         // camera file names, sorted
	cnt    int              // segment folders
	kb     int64            // disk usage, as du -sk reports it
	camKB  map[string]int64 // per camera label (and "audio" for qcamera.ts); nil when unknown
	newest int64            // newest camera file's time; 0 = unknown
}

// devRoute accumulates one drive while reading the find output.
type devRoute struct {
	segs   map[int]bool
	kb     int64
	camKB  map[string]int64
	cams   map[string]bool
	mtimes []int64
	qcams  map[int]qcamFile
}

type qcamFile struct {
	path string
	size int64
}

// parseFastListing reads `find -printf '%y|%P|%T@|%s|%k'` output. Depth-1 directories
// named <route>--<n> are segments; depth-2 entries are the files inside them.
func parseFastListing(lines []string) map[string]*devRoute {
	routes := map[string]*devRoute{}
	get := func(r string) *devRoute {
		d := routes[r]
		if d == nil {
			d = &devRoute{segs: map[int]bool{}, cams: map[string]bool{}, qcams: map[int]qcamFile{}, camKB: map[string]int64{}}
			routes[r] = d
		}
		return d
	}
	for _, line := range lines {
		f := strings.Split(line, "|")
		if len(f) != 5 {
			continue
		}
		typ, rel := f[0], f[1]
		kb, _ := strconv.ParseInt(f[4], 10, 64)
		dir, name, deeper := strings.Cut(rel, "/")
		m := segRe.FindStringSubmatch(dir)
		if m == nil || m[1] == "boot" {
			continue
		}
		d := get(m[1])
		seg, _ := strconv.Atoi(m[2])
		if !deeper {
			if typ == "d" {
				d.segs[seg] = true
				d.kb += kb
			}
			continue
		}
		d.kb += kb
		if typ != "f" {
			continue
		}
		if strings.HasSuffix(name, ".hevc") {
			d.cams[name] = true
			d.camKB[labelFor(name)] += kb
			secs, _, _ := strings.Cut(f[2], ".")
			if t, err := strconv.ParseInt(secs, 10, 64); err == nil {
				d.mtimes = append(d.mtimes, t)
			}
		} else if name == "qcamera.ts" {
			size, _ := strconv.ParseInt(f[3], 10, 64)
			d.qcams[seg] = qcamFile{path: rel, size: size}
			d.camKB["audio"] += kb
		}
	}
	return routes
}

func fastListings(routes map[string]*devRoute) []devListing {
	var out []devListing
	for r, d := range routes {
		if len(d.segs) == 0 {
			continue // matches the original: a drive is its segment folders
		}
		l := devListing{route: r, cnt: len(d.segs), kb: d.kb, camKB: d.camKB}
		// Earliest .hevc time within a day of the newest — the same rule the original
		// awk applied, so a stale-clock first segment can't date the whole drive.
		if len(d.mtimes) > 0 {
			sort.Slice(d.mtimes, func(i, j int) bool { return d.mtimes[i] < d.mtimes[j] })
			mx := d.mtimes[len(d.mtimes)-1]
			l.newest = mx
			for _, t := range d.mtimes {
				if mx-t < 86400 {
					l.mt = t
					break
				}
			}
		}
		for c := range d.cams {
			l.cams = append(l.cams, c)
		}
		sort.Strings(l.cams)
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].route < out[j].route })
	return out
}

// parseLegacyListing reads the original loop's "route|mt|cams|cnt|kb" lines.
func parseLegacyListing(lines []string) []devListing {
	var out []devListing
	for _, line := range lines {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) < 5 || f[0] == "" {
			continue
		}
		l := devListing{route: f[0]}
		l.mt, _ = strconv.ParseInt(f[1], 10, 64)
		for _, c := range strings.Split(f[2], ",") {
			if c != "" {
				l.cams = append(l.cams, c)
			}
		}
		l.cnt, _ = strconv.Atoi(f[3])
		l.kb, _ = strconv.ParseInt(f[4], 10, 64)
		out = append(out, l)
	}
	return out
}

// splitListing finds the script's marker and returns the lines after it. Searching for
// it (rather than expecting it on line one) keeps a stray shell warning from making the
// whole listing unreadable.
func splitListing(out string) (mode string, lines []string) {
	all := strings.Split(out, "\n")
	for i, l := range all {
		switch strings.TrimSpace(l) {
		case "#FAST1", "#LEGACY1":
			return strings.TrimSpace(l), all[i+1:]
		}
	}
	return "", nil
}

// parseStorage reads the "#DF <free blocks> <total blocks> <block size>" line the index
// script prints from `stat -f` on the footage folder.
func parseStorage(out string) *commaStorage {
	for _, l := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(l), "#DF ")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) != 3 {
			return nil
		}
		free, e1 := strconv.ParseInt(f[0], 10, 64)
		total, e2 := strconv.ParseInt(f[1], 10, 64)
		bs, e3 := strconv.ParseInt(f[2], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil || total <= 0 || bs <= 0 {
			return nil
		}
		st := &commaStorage{FreeKB: free * bs / 1024, TotalKB: total * bs / 1024}
		// openpilot's deleter removes the oldest drives whenever less than 5 GB or 10% of
		// the storage is free, whichever is more.
		st.ReserveKB = max(5<<20, st.TotalKB/10)
		return st
	}
	return nil
}

// markDeleteSoon flags the drives the comma will delete to make room within about an
// hour of driving, oldest first, as its deleter does. The hour is measured from this
// comma's own drives (KB per one-minute segment), so it follows the cameras it records.
func markDeleteSoon(st *commaStorage, listings []devListing, drives []Drive) {
	if st == nil {
		return
	}
	var kb, segs int64
	for _, l := range listings {
		kb += l.kb
		segs += int64(l.cnt)
	}
	st.HourKB = 6_800_000 // ~6.5 GB: three cameras plus the low-res copy, when nothing is known
	if segs > 0 {
		st.HourKB = kb / segs * 60
	}
	deficit := st.HourKB - (st.FreeKB - st.ReserveKB)
	if deficit <= 0 {
		return
	}
	idx := make([]int, len(drives))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return drives[idx[a]].Stamp < drives[idx[b]].Stamp })
	var freed int64
	for _, i := range idx {
		if freed >= deficit {
			break
		}
		drives[i].DeleteSoon = true
		freed += drives[i].SizeKB
	}
}

// lastStorage is the comma storage seen by the most recent listing (nil = unknown).
var lastStorage *commaStorage

// Whether a drive was recorded with the mic can't change once it is recorded, so it is
// remembered per drive. Previously every index pulled a 24 KB sample of every drive off
// the comma to work it out again — about 8 seconds for 17 drives.
const deviceAudioCacheName = "device-audio.json"

type deviceAudioCache struct {
	Version int             `json:"version"`
	Routes  map[string]bool `json:"routes"`
}

var safeQcamPath = regexp.MustCompile(`^[A-Za-z0-9_-]+--[0-9]+/qcamera\.ts$`)

// probeAudioFiles reads the head of each named qcamera.ts in one round trip and reports
// which drives carry an audio stream. Paths come from the comma's own listing and are
// checked against a strict pattern before they are put in a command.
func probeAudioFiles(c *ssh.Client, files []string) map[string]bool {
	var quoted []string
	for _, f := range files {
		if safeQcamPath.MatchString(f) {
			quoted = append(quoted, "'"+f+"'")
		}
	}
	if len(quoted) == 0 {
		return nil
	}
	script := fmt.Sprintf(`cd /data/media/0/realdata 2>/dev/null || exit 0
for f in %s; do
  b=$(head -c %d "$f" 2>/dev/null | base64 | tr -d '\n')
  [ -n "$b" ] && echo "${f%%%%/*}|$b"
done`, strings.Join(quoted, " "), qcamHeadBytes)
	out, err := runCmd(c, script)
	if err != nil && out == "" {
		return nil
	}
	res := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		dir, b64, ok := strings.Cut(strings.TrimSpace(line), "|")
		m := segRe.FindStringSubmatch(dir)
		if !ok || m == nil {
			continue
		}
		buf, derr := base64.StdEncoding.DecodeString(b64)
		if derr != nil {
			continue
		}
		if audio, known := tsHasAudio(buf); known {
			res[m[1]] = audio
		}
	}
	return res
}

// resolveDeviceAudio answers "does this drive have audio?" for every listed drive, asking
// the comma only about drives it hasn't been asked about before. Drives it can't judge
// stay unknown and are asked about again next time — never remembered as silent.
func resolveDeviceAudio(c *ssh.Client, listings []devListing, fast map[string]*devRoute) map[string]bool {
	var cache deviceAudioCache
	readCacheJSON(deviceAudioCacheName, &cache)
	if cache.Version != 1 || cache.Routes == nil {
		cache = deviceAudioCache{Version: 1, Routes: map[string]bool{}}
	}
	changed := false

	var missing []string
	for _, l := range listings {
		if _, ok := cache.Routes[l.route]; !ok {
			missing = append(missing, l.route)
		}
	}
	if len(missing) > 0 {
		var probed map[string]bool
		if fast != nil {
			// Read the newest segment big enough to judge: the newest segment of a drive
			// still recording can be a stub, and a stub would read as "no audio".
			var files []string
			for _, r := range missing {
				best := -1
				for seg, q := range fast[r].qcams {
					if q.size >= qcamHeadBytes && seg > best {
						best = seg
					}
				}
				if best >= 0 {
					files = append(files, fast[r].qcams[best].path)
				}
			}
			probed = probeAudioFiles(c, files)
		} else {
			probed = deviceAudio(c) // original path: one script that samples every drive
		}
		for _, r := range missing {
			if a, ok := probed[r]; ok {
				cache.Routes[r] = a
				changed = true
			}
		}
	}

	res := map[string]bool{}
	listed := map[string]bool{}
	for _, l := range listings {
		listed[l.route] = true
		if a, ok := cache.Routes[l.route]; ok {
			res[l.route] = a
		}
	}
	// Drop drives the comma no longer has — but only when it actually listed some, so a
	// failed listing can't wipe what is known.
	if len(listings) > 0 {
		for r := range cache.Routes {
			if !listed[r] {
				delete(cache.Routes, r)
				changed = true
			}
		}
	}
	if changed {
		writeCacheJSON(deviceAudioCacheName, cache)
	}
	return res
}
