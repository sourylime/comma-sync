package main

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

var segRe = regexp.MustCompile(`^(.*)--(\d+)$`)

func segNum(s string) int {
	if m := segRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[2])
		return n
	}
	return 0
}

func stampFromEpoch(epoch int64) string {
	return time.Unix(epoch, 0).Format("2006-01-02_15-04-05")
}

// qcamHeadBytes is how much of a qcamera.ts is enough to see which streams it carries.
// A transport stream repeats its program table several times a second, so this covers it
// many times over while staying small enough to pull off the comma for every drive.
const qcamHeadBytes = 24 * 1024

// tsFileHasAudio answers from the head of a transport stream; known=false if it can't.
func tsFileHasAudio(path string) (audio, known bool) {
	if !strings.HasSuffix(path, ".ts") {
		return false, false
	}
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer f.Close()
	buf := make([]byte, qcamHeadBytes)
	n, _ := io.ReadFull(f, buf)
	return tsHasAudio(buf[:n])
}

// ffprobeHasAudio asks ffprobe; known=false if it can't read the file, or isn't there.
func ffprobeHasAudio(path string) (audio, known bool) {
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "a",
		"-show_entries", "stream=codec_type", "-of", "csv=p=0", path).Output()
	if err != nil {
		return false, false
	}
	return strings.Contains(string(out), "audio"), true
}

// listDrives merges drives whose chunks are on this computer with drives still on
// the comma (only the latter are "device").
func listDrives() []Drive { return listDrivesPhased(nil) }

// listDrivesPhased runs the comma scan and the disk scan AT THE SAME TIME — one waits on
// WiFi, the other on the footage drive, and they used to run one after the other, so an
// index took the sum of the two instead of the slower of them.
//
// onLocal, when given, receives the merged view of everything on this Mac as soon as the
// disk side is done, before the comma has answered — so a UI can show a current list
// within a second and only wait on the comma for the comma's own drives.
func listDrivesPhased(onLocal func([]Drive)) []Drive {
	devCh := make(chan []Drive, 1)
	go func() { devCh <- listDevice() }()
	stitchedCh := make(chan []Drive, 1)
	go func() { stitchedCh <- listStitched() }()
	local := listLocal()
	stitched := <-stitchedCh
	if onLocal != nil {
		onLocal(mergeDrives(nil, local, stitched))
	}
	return mergeDrives(<-devCh, local, stitched)
}

// mergeDrives combines the three sources into one row per drive. It only reads its
// inputs (each row is copied before it is changed), so it can build the early on-this-Mac
// view and the final view from the same scans.
func mergeDrives(device, local, stitched []Drive) []Drive {
	devByRoute := map[string]Drive{}
	for _, d := range device {
		devByRoute[d.Route] = d
	}

	seen := map[string]bool{}
	out := []Drive{}
	for _, d := range local {
		seen[d.Route] = true
		// If the drive is still on the comma, trust the comma's recording-start stamp,
		// camera set and segment count. They describe the whole drive, so the index
		// stays correct even when the local copy is only partially downloaded — a partial
		// local copy can otherwise compute an earliest mtime off the wrong segment and
		// show a timestamp that won't match the finished output.
		if dev, ok := devByRoute[d.Route]; ok {
			d.Stamp = dev.Stamp
			if len(dev.Cameras) > len(d.Cameras) {
				d.Cameras = dev.Cameras
			}
			if dev.Segments > d.Segments {
				d.Segments = dev.Segments
			}
			// Chunks pulled without audio can't answer the audio question; the comma can.
			if d.HasAudio == nil {
				d.HasAudio = dev.HasAudio
			}
			d.CameraSizesKB = dev.CameraSizesKB
			d.DeleteSoon = dev.DeleteSoon
		}
		out = append(out, d)
	}
	for _, d := range device {
		if !seen[d.Route] {
			out = append(out, d)
		}
	}

	// Drives we only still have as stitched per-camera videos (raw chunks gone, no longer
	// on the comma). Surface them keyed by stamp so their folder isn't duplicated with a
	// local/device entry, and so you can build new derived outputs from the old videos.
	stampSeen := map[string]bool{}
	for _, d := range out {
		stampSeen[d.Stamp] = true
	}
	// A drive that's been stitched but is still on the comma keeps its "device" row — the
	// comma is the authority on what the drive contains. But its videos ARE already in the
	// output folder, and without saying so the row looks like work still to do. Mark it,
	// using the scan we already have rather than re-probing the output folder per drive.
	doneStamps := map[string]bool{}
	for _, d := range stitched {
		doneStamps[d.Stamp] = true
	}
	trips, extras := map[string]*tripSummary{}, map[string][]string{}
	sound := map[string]*bool{}
	for _, d := range stitched {
		// A video only gets a sound track when the drive has sound. One without may have been made
		// with the microphone switched off, so that says nothing.
		if d.HasAudio != nil && *d.HasAudio {
			sound[d.Stamp] = d.HasAudio
		}
		extras[d.Stamp] = d.Extras
		if d.Trip != nil {
			trips[d.Stamp] = d.Trip
		}
	}
	for i := range out {
		if doneStamps[out[i].Stamp] {
			out[i].Synced = true
			out[i].Trip, out[i].Extras = trips[out[i].Stamp], extras[out[i].Stamp]
			if a := sound[out[i].Stamp]; a != nil {
				out[i].HasAudio = a
			}
		}
	}
	for _, d := range stitched {
		if !stampSeen[d.Stamp] {
			d.Synced = true
			out = append(out, d)
			stampSeen[d.Stamp] = true
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Stamp > out[j].Stamp })
	return out
}

// rawSegment is what a scan needs to know about one folder of raw chunks. Like the drive
// folders, those that haven't changed are remembered instead of opened (foldercheck.go).
type rawSegment struct {
	folderMemo
	SizeKB int64    `json:"sizeKB"`
	MTimes []int64  `json:"mtimes,omitempty"` // Unix times of its camera files
	Cams   []string `json:"cams,omitempty"`   // their names
	QCam   bool     `json:"qcam,omitempty"`   // has a qcamera.ts
	Audio  *bool    `json:"audio,omitempty"`  // whether that has sound, once it has been read
}

type rawCache struct {
	Version  int                   `json:"version"`
	Segments map[string]rawSegment `json:"segments"`
}

const rawCacheName = "raw-chunks.json"

func readSegment(dir string, mtime int64) (s rawSegment, quiet bool) {
	files, err := os.ReadDir(dir)
	s.folderMemo = folderMemo{MTime: mtime, Checked: time.Now().Unix()}
	quiet = err == nil && settled(mtime)
	for _, f := range files {
		info, err := f.Info()
		if err != nil {
			quiet = false
			continue
		}
		quiet = quiet && settled(info.ModTime().UnixNano())
		s.SizeKB += info.Size() / 1024
		name := f.Name()
		if strings.HasSuffix(name, ".hevc") {
			s.Cams = append(s.Cams, name)
			s.MTimes = append(s.MTimes, info.ModTime().Unix())
		}
		if name == "qcamera.ts" {
			s.QCam = true
		}
	}
	return s, quiet
}

func listLocal() []Drive {
	began := time.Now()
	dir := chunksDir()
	folders, err := folderTimes(dir)
	if err != nil {
		scanFolderProblem(err)
		return nil
	}
	absDir, _ := filepath.Abs(dir)
	var cache rawCache
	readCacheJSON(rawCacheName, &cache)
	if cache.Version != 1 || cache.Segments == nil {
		cache = rawCache{Version: 1, Segments: map[string]rawSegment{}}
	}
	changed := false

	type segment struct {
		name string
		rawSegment
		quiet bool // may be remembered
	}
	var segs []segment
	var memos []folderMemo
	var mtimes []int64
	routeSegs := map[string][]int{} // route -> its entries in segs
	for _, name := range sortedKeys(folders) {
		if m := segRe.FindStringSubmatch(name); m != nil {
			routeSegs[m[1]] = append(routeSegs[m[1]], len(segs))
			memo := cache.Segments[filepath.Join(absDir, name)]
			segs = append(segs, segment{name: name, rawSegment: memo, quiet: true})
			memos = append(memos, memo.folderMemo)
			mtimes = append(mtimes, folders[name])
		}
	}
	var open []int
	for i, same := range unchanged(memos, mtimes) {
		if !same {
			open = append(open, i)
		}
	}
	inParallel("chunks", len(open), func(n int) {
		i := open[n]
		s := &segs[i]
		s.rawSegment, s.quiet = readSegment(filepath.Join(dir, s.name), mtimes[i])
	})

	var drives []Drive
	var qsegs [][]int    // per drive, its segments that have a qcamera.ts, the last one first
	pins := loadStamps() // once: it sits in the footage folder too
	for route, idx := range routeSegs {
		sort.Slice(idx, func(i, j int) bool { return segNum(segs[idx[i]].name) < segNum(segs[idx[j]].name) })
		var mtimes []int64
		var sizeKB int64
		camSet := map[string]bool{}
		var qs []int
		for _, i := range idx {
			s := segs[i]
			sizeKB += s.SizeKB
			mtimes = append(mtimes, s.MTimes...)
			for _, c := range s.Cams {
				camSet[c] = true
			}
			if s.QCam {
				qs = append(qs, i)
			}
		}
		var cams []string
		for c := range camSet {
			cams = append(cams, labelFor(c))
		}
		sort.Strings(cams)
		// Prefer the pinned stamp (recorded from the comma or at stitch time) so the
		// listed time can't drift with local file mtimes and matches the output folder.
		stamp := pins[route]
		if stamp == "" {
			stamp = route
			if e := earliestSaneMtime(mtimes); e > 0 {
				stamp = stampFromEpoch(e)
			}
		}
		drives = append(drives, Drive{
			Route: route, Stamp: stamp, Cameras: cams,
			SizeKB: sizeKB, Segments: len(idx), Location: "local",
		})
		slices.Reverse(qs)
		qsegs = append(qsegs, qs)
	}
	// No qcamera.ts here means the chunks were pulled without audio, not that the
	// drive is silent — leave it unknown so the comma (or a later download) can say.
	//
	// The last segment that can be read answers for the drive. When the car is switched off
	// the comma can leave an empty qcamera.ts in the very last one: that isn't an answer, and
	// taking it for "no audio" put that on drives with sound in every other segment.
	inParallel("", len(drives), func(i int) {
		for _, q := range qsegs[i] {
			s := &segs[q] // each drive's own
			if s.Audio == nil {
				a, known := tsFileHasAudio(filepath.Join(dir, s.name, "qcamera.ts"))
				if !known {
					continue
				}
				s.Audio = &a
			}
			drives[i].HasAudio = s.Audio
			return
		}
		// Not one that could be read directly. ffprobe's answer isn't remembered.
		for _, q := range qsegs[i] {
			if a, known := ffprobeHasAudio(filepath.Join(dir, segs[q].name, "qcamera.ts")); known {
				drives[i].HasAudio = &a
				return
			}
		}
	})

	// Remember every segment as it is now, and forget those that are gone.
	for _, s := range segs {
		p := filepath.Join(absDir, s.name)
		old, had := cache.Segments[p]
		if s.quiet && (old.folderMemo != s.folderMemo || old.Audio != s.Audio) {
			cache.Segments[p] = s.rawSegment
			changed = true
		} else if !s.quiet && had {
			delete(cache.Segments, p)
			changed = true
		}
	}
	for p := range cache.Segments {
		if _, there := folders[filepath.Base(p)]; filepath.Dir(p) == absDir && !there {
			delete(cache.Segments, p)
			changed = true
		}
	}
	if changed {
		writeCacheJSON(rawCacheName, cache)
	}
	scanNote("raw chunks: %d folders, %d opened, %.2fs", len(segs), len(open), time.Since(began).Seconds())
	return drives
}

// remoteListScript mirrors device_drives_remote() in comma-sync.sh.
const remoteListScript = `cd /data/media/0/realdata 2>/dev/null || exit 0
for r in $(ls -1d *--*/ 2>/dev/null | sed -E "s#--[0-9]+/##" | sort -u); do
  [ "$r" = "boot" ] && continue
  cnt=$(ls -1d ${r}--*/ 2>/dev/null | wc -l | tr -d " ")
  [ "$cnt" = "0" ] && continue
  mt=$(for f in ${r}--*/*.hevc; do [ -e "$f" ] && stat -c %Y "$f"; done | sort -n | awk '{a[NR]=$1} END{if(NR==0)exit; mx=a[NR]; for(i=1;i<=NR;i++) if(mx-a[i]<86400){print a[i]; exit}}')
  cams=$(ls ${r}--*/*.hevc 2>/dev/null | xargs -n1 basename 2>/dev/null | sort -u | tr "\n" "," | sed "s/,$//")
  sz=$(du -sk ${r}--* 2>/dev/null | awk "{s+=\$1} END{print s+0}")
  echo "${r}|${mt}|${cams}|${cnt}|${sz}"
done`

// remoteAudioScript sends back the head of one qcamera.ts per drive, base64'd so it
// survives the shell. It picks the LAST segment big enough to read: the newest segment
// of a drive that's still recording can be a stub, and judging a drive by a stub would
// report "no audio" on a drive that has it.
var remoteAudioScript = fmt.Sprintf(`cd /data/media/0/realdata 2>/dev/null || exit 0
for r in $(ls -1d *--*/ 2>/dev/null | sed -E "s#--[0-9]+/##" | sort -u); do
  [ "$r" = "boot" ] && continue
  q=""
  for f in ${r}--*/qcamera.ts; do
    [ -e "$f" ] || continue
    sz=$(stat -c %%s "$f" 2>/dev/null || echo 0)
    [ "$sz" -ge %d ] && q="$f"
  done
  [ -n "$q" ] || continue
  b=$(head -c %d "$q" | base64 | tr -d "\n")
  [ -n "$b" ] && echo "${r}|${b}"
done`, qcamHeadBytes, qcamHeadBytes)

// deviceAudio reports, per route, whether the comma recorded audio for it. Drives it
// can't judge are simply absent from the map — the index shows nothing rather than
// guessing "no audio", which is the one answer that would be actively misleading.
func deviceAudio(c *ssh.Client) map[string]bool {
	out, err := runCmd(c, remoteAudioScript)
	if err != nil {
		return nil
	}
	res := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		route, b64, ok := strings.Cut(strings.TrimSpace(line), "|")
		if !ok || route == "" {
			continue
		}
		buf, derr := base64.StdEncoding.DecodeString(b64)
		if derr != nil {
			continue
		}
		if audio, known := tsHasAudio(buf); known {
			res[route] = audio
		}
	}
	return res
}

// When the comma can't be listed, the reason goes to stderr as one "comma unreachable:"
// line, so the app can show WHY (say, a key it can't use) rather than just "offline".
func listDevice() []Drive {
	host, port, cleanup, err := target()
	if err != nil {
		fmt.Fprintf(os.Stderr, "comma unreachable: %v\n", err)
		return nil
	}
	defer cleanup()
	c, err := dial(host, port, 8*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "comma unreachable: %v\n", err)
		return nil
	}
	defer c.Close()
	scanStep("comma", 0, 0)
	return listDeviceWith(c)
}

func listDeviceWith(c *ssh.Client) []Drive {
	out, err := runCmd(c, remoteIndexScript)
	if err != nil && strings.TrimSpace(out) == "" {
		// Not the same as an empty comma, which answers with its free space.
		fmt.Fprintf(os.Stderr, "comma unreachable: it stopped answering while listing its drives\n")
		return nil
	}
	storage := parseStorage(out)
	mode, lines := splitListing(out)
	var listings []devListing
	var fast map[string]*devRoute
	if mode == "#FAST1" {
		fast = parseFastListing(lines)
		listings = fastListings(fast)
	} else {
		listings = parseLegacyListing(lines)
	}
	audioByRoute := resolveDeviceAudio(c, listings, fast)

	var drives []Drive
	for _, l := range listings {
		stamp := l.route
		if l.mt > 0 {
			stamp = stampFromEpoch(l.mt)
			// Pin the device's authoritative stamp, repairing an earlier pin that was
			// poisoned by a pre-clock-sync first segment.
			pinDeviceStamp(l.route, stamp)
		}
		var cams []string
		for _, cam := range l.cams {
			cams = append(cams, labelFor(cam))
		}
		var audio *bool
		if a, ok := audioByRoute[l.route]; ok {
			audio = &a
		}
		drives = append(drives, Drive{
			Route: l.route, Stamp: stamp, Cameras: cams,
			HasAudio: audio, SizeKB: l.kb, Segments: l.cnt, Location: "device", CameraSizesKB: l.camKB,
			newest: l.newest,
		})
	}
	usePinnedStamps(drives, loadStamps())
	markDeleteSoon(storage, listings, drives)
	lastStorage = storage
	return drives
}

// usePinnedStamps shows each device drive under the stamp pinned for it, which is what its
// output folder is named. The comma's own time can differ a little from the pin (its
// clock settles after boot), and the pin is deliberately kept then — but the row used the
// comma's time anyway, so a drive already stitched never matched its folder: it showed as
// not synced, and Download All offered it again.
func usePinnedStamps(drives []Drive, pins map[string]string) {
	for i := range drives {
		if p := pins[drives[i].Route]; p != "" {
			drives[i].Stamp = p
		}
	}
}
