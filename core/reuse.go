package main

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// New extra videos are made from a drive's finished individual videos. Its raw chunks are only
// downloaded again when those can't be used.

// finishedVideos is the folder name of a drive whose individual videos can be used as they are:
// all the wanted cameras, all the footage, the same length, and with sound that lines up. When
// not, why says what is wrong with them, or is empty when there are none.
// files is what the comma has of the drive; nil when it can't be asked or has nothing.
func finishedVideos(route string, files []remoteFile) (stamp, why string) {
	stamp = recordedStamp(route)
	if stamp == "" {
		return "", ""
	}
	have := stitchedCameras(stamp)
	if len(have) == 0 {
		return "", ""
	}
	if len(files) == 0 {
		return stamp, "" // they are all there is
	}
	onComma, minutes := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if name := path.Base(f.rel); strings.HasSuffix(name, ".hevc") {
			onComma[labelFor(name)] = true
			minutes[path.Dir(f.rel)] = true
		}
	}
	// A camera that didn't record can't be missing.
	need := slices.DeleteFunc(wantedLabels(), func(l string) bool { return !onComma[l] })
	outdir := filepath.Join(rootDir(), stamp)
	segs := 0
	for _, l := range need {
		if !slices.Contains(have, l) {
			return "", "the " + l + " video isn't there"
		}
		p := filepath.Join(outdir, stamp+"__"+l+".mp4")
		n := individualSegs(p)
		switch {
		case n < len(minutes):
			return "", "the comma has more of this drive"
		case segs != 0 && n != segs:
			return "", "they don't cover the same footage"
		case withAudio() && !individualAudioCurrent(p):
			return "", "their sound was made by an older version"
		}
		segs = n
	}
	var cams []string
	for _, c := range allCameras {
		if slices.Contains(have, labelFor(c)) {
			cams = append(cams, c)
		}
	}
	if spread, _, _ := angleSpread(outdir, stamp, "", cams); spread > 0.5 {
		return "", "they aren't the same length"
	}
	return stamp, ""
}

// reuseFinished looks whether what is asked of a drive can be made from its finished videos,
// and if so returns its folder's name. A trip map that is wanted too gets its small logs from
// the comma by itself. Asked for with no extra video switched on, a drive is made all over.
func reuseFinished(route, host string, port int) (stamp string) {
	if len(wantedExtras(os.Getenv)) == 0 || localRouteLooksComplete(route) {
		return ""
	}
	if s := recordedStamp(route); s == "" || len(stitchedCameras(s)) == 0 {
		return ""
	}
	var c *ssh.Client
	var files []remoteFile
	if host != "" && !commaGone.Load() {
		var err error
		if c, err = dialOrParked(host, port, 12*time.Second); err == nil {
			if files, err = listRemoteRoute(c, route); err != nil {
				c.Close()
				files = nil
			} else {
				defer parkConn(c)
			}
		}
	}
	stamp, why := finishedVideos(route, files)
	if stamp == "" {
		if why != "" {
			logf("==> %s: its finished videos can't be used (%s), so its footage is needed again", route, why)
		}
		return ""
	}
	logf("==> %s: its finished videos are used, so nothing has to be downloaded for the extra ones", route)
	outdir := filepath.Join(rootDir(), stamp)
	if withTrips() && len(files) > 0 && !trackIsCurrent(tripPath(outdir, stamp)) {
		if err := fetchTrack(c, files, outdir, stamp); err != nil {
			logf("      trip map: %v", err)
		}
	}
	return stamp
}
