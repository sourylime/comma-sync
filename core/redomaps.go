package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// `maps <drive>...` makes the trip maps of drives that are finished again, from the logs the
// comma still has: for maps made before the start and the end were right, and for drives from
// before there were maps. It fetches those logs and nothing else, a few hundred KB a minute of
// driving, where stitching a drive again would download all of it. They are read and thrown
// away; the drive's videos aren't touched.
func cmdMaps(routes []string) error {
	defer keepAwake()()
	sweepStaleTemps()
	_ = os.Setenv("WITH_TRIPS", "1") // it was asked for
	host, port, cleanup, err := target()
	if err != nil {
		return fmt.Errorf("the maps are made from the comma's logs, and it couldn't be reached: %w", err)
	}
	defer cleanup()
	c, err := dial(host, port, 12*time.Second)
	if err != nil {
		return fmt.Errorf("couldn't connect to the comma: %w", err)
	}
	defer c.Close()
	logf("==> Comma found at %s", host)
	beginPlan(len(routes), 0)
	made := 0
	for i, r := range routes {
		driveStep("maps", "making the map of", r, i+1, len(routes))
		if err := redoMap(c, r); err != nil {
			emit(ProgressEvent{Type: "error", Route: r, Message: fmt.Sprintf("no new map for %s: %v", r, err)})
			continue
		}
		made++
		emit(ProgressEvent{Type: "routedone", Route: r})
	}
	mendMaps()
	emit(ProgressEvent{Type: "done", Message: fmt.Sprintf("Done. %d of %d map(s) made again.", made, len(routes))})
	return nil
}

func redoMap(c *ssh.Client, route string) error {
	curRoute = route
	stamp := recordedStamp(route)
	if stamp == "" || len(stitchedCameras(stamp)) == 0 {
		return errors.New("its videos aren't on this computer")
	}
	all, err := listRemoteRoute(c, route)
	if err != nil {
		return fmt.Errorf("couldn't list the drive: %w", err)
	}
	outdir := filepath.Join(rootDir(), stamp)
	if err := fetchTrack(c, all, outdir, stamp); err != nil {
		return err
	}
	return makeTripMap(outdir, stamp)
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
		emit(ProgressEvent{Type: "progress", Route: curRoute, Phase: "maps", Percent: float64(i+1) / float64(len(logs)) * 100, Message: "Fetching the GPS logs"})
	}
	return trackFromLogs(here, outdir, stamp)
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
