package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// `maps <drive>...` makes the trip maps of finished drives again. A drive's track is in its .gpx, so
// that is all it takes. Only a drive without one, or with one from before the start and the end were
// right (2.0.2 and older), needs its logs: those among its raw chunks if they are still here, or else
// the comma's. Then it fetches the logs and nothing else, a few hundred KB a minute of driving, reads
// them and throws them away. The drive's videos aren't touched.
func cmdMaps(routes []string) error {
	defer keepAwake()()
	sweepStaleTemps()
	_ = os.Setenv("WITH_TRIPS", "1") // it was asked for
	comma := &lateComma{}
	defer comma.close()
	beginPlan(len(routes), 0)
	made := 0
	mapsUnderWay.total = len(routes)
	for i, r := range routes {
		mapsUnderWay.index = i
		emit(ProgressEvent{Type: "drive", Route: r, Phase: "maps", Index: i + 1, Total: len(routes),
			Message: fmt.Sprintf("Map %d of %d — making the map of %s", i+1, len(routes), r)})
		if err := redoMap(comma.dial, r); err != nil {
			emit(ProgressEvent{Type: "error", Route: r, Message: fmt.Sprintf("no new map for %s: %v", r, err)})
			continue
		}
		made++
		emit(ProgressEvent{Type: "routedone", Route: r})
	}
	emit(ProgressEvent{Type: "done", Message: fmt.Sprintf("Done. %d of %d trip map(s) are up to date.", made, len(routes))})
	return nil
}

// lateComma is a connection to the comma that is only made once something needs it, and tried once.
type lateComma struct {
	c     *ssh.Client
	err   error
	tried bool
	after func()
}

func (l *lateComma) dial() (*ssh.Client, error) {
	if l.tried {
		return l.c, l.err
	}
	l.tried = true
	host, port, cleanup, err := target()
	if err != nil {
		l.err = fmt.Errorf("the comma couldn't be reached: %w", err)
		return nil, l.err
	}
	l.after = cleanup
	if l.c, err = dial(host, port, 12*time.Second); err != nil {
		l.c, l.err = nil, fmt.Errorf("couldn't connect to the comma: %w", err)
		return nil, l.err
	}
	logf("==> Comma found at %s", host)
	return l.c, nil
}

func (l *lateComma) close() {
	if l.c != nil {
		l.c.Close()
	}
	if l.after != nil {
		l.after()
	}
}

func redoMap(comma func() (*ssh.Client, error), route string) error {
	curRoute = route
	stamp := recordedStamp(route)
	if stamp == "" && route == filepath.Base(route) && !strings.HasPrefix(route, ".") {
		stamp = route // a drive that is only known by its folder
	}
	outdir := filepath.Join(rootDir(), stamp)
	gpx := tripPath(outdir, stamp)
	if stamp == "" || !fileExists(gpx) && len(stitchedCameras(stamp)) == 0 {
		return errors.New("it isn't on this computer")
	}
	mapStep(0, "Reading the GPS track")
	if !trackIsCurrent(gpx) {
		makeTrack(localSegs(route), outdir, stamp)
	}
	if !trackIsCurrent(gpx) {
		if err := trackFromComma(comma, route, outdir, stamp); err != nil {
			if !fileExists(gpx) {
				return fmt.Errorf("it has no GPS track yet, and that is made from the comma's logs: %w", err)
			}
			if trackVersion(gpx) >= 2 {
				return drawTripMaps(outdir, stamp, true)
			}
			logf("      %s: an older version made this track, so its start or end may be a little off. It can be made anew when the comma has the drive's logs and is on the network.", stamp)
		}
	}
	return drawTripMaps(outdir, stamp, true)
}

func trackFromComma(comma func() (*ssh.Client, error), route, outdir, stamp string) error {
	c, err := comma()
	if err != nil {
		return err
	}
	all, err := listRemoteRoute(c, route)
	if err != nil {
		return fmt.Errorf("couldn't list the drive: %w", err)
	}
	return fetchTrack(c, all, outdir, stamp)
}

// fetchTrack makes a drive's track from the logs among its files on the comma.
func fetchTrack(c *ssh.Client, all []remoteFile, outdir, stamp string) error {
	var logs []remoteFile
	for _, f := range all {
		if isQlog(path.Base(f.rel)) {
			logs = append(logs, f)
		}
	}
	if len(logs) == 0 {
		return errors.New("the comma doesn't have its logs any more")
	}
	dir, err := os.MkdirTemp(tempDir(), "logs-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	sc, err := sftp.NewClient(c)
	if err != nil {
		return err
	}
	defer sc.Close()
	var here []string
	for i, f := range logs {
		p := filepath.Join(dir, fmt.Sprintf("%d-%s", i, path.Base(f.rel)))
		if err := copyLog(sc, f, p); err != nil {
			return fmt.Errorf("couldn't fetch its logs: %w", err)
		}
		here = append(here, p)
		mapStep(0.4*float64(i+1)/float64(len(logs)), "Fetching the GPS logs")
	}
	first := -1 // when the comma has deleted the drive's beginning, the videos may still have it
	if slices.ContainsFunc(all, func(f remoteFile) bool { return segNum(path.Dir(f.rel)) == 0 }) {
		first = 0
	}
	return trackFromLogs(here, first, outdir, stamp)
}

func copyLog(sc *sftp.Client, f remoteFile, to string) error {
	in, err := sc.Open(remotePath + f.rel)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n < f.size {
		err = errors.New("it stopped early")
	}
	return err
}
