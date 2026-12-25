package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// One run at a time per footage folder.
//
// Two runs over the same chunks folder write the same .part files and sidecars, and
// each one's start-up cleanup used to delete the other's in-use scratch files, so its
// renders failed partway. That is easy to reach: two windows, or the release app and
// the beta pointed at the same drive. Every command that downloads or stitches takes an
// exclusive lock on the chunks folder (and the output folder, when it is elsewhere)
// before touching anything; a second run is refused with a message saying why.
//
// The lock is an OS file lock (flock), so it is released the instant its process ends,
// however it ends. A folder whose file system cannot lock (some network shares) is
// simply not locked; the chunks folder, which is the one that matters, is local.

const lockName = ".comma-sync.lock"

// errBusy is returned when another run holds the lock. main exits with exitBusy, which
// the apps recognise.
var errBusy = errors.New("another Comma Sync run is already working on this footage folder")

const exitBusy = 3

var (
	heldLocks []*os.File
	lockMu    sync.Mutex
)

// lockFolders takes the run lock on the chunks folder and, if it is elsewhere, the
// output folder. Locks are held until the process exits.
func lockFolders() error {
	dirs := []string{chunksDir()}
	root := rootDir()
	if !sameOrInside(root, chunksDir()) && !sameOrInside(chunksDir(), root) {
		dirs = append(dirs, root)
	} else if sameOrInside(chunksDir(), root) {
		dirs = []string{root} // chunks live inside the output folder: one lock covers both
	}
	lockMu.Lock()
	defer lockMu.Unlock()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("can't open %s: %w", d, err)
		}
		f, err := os.OpenFile(filepath.Join(d, lockName), os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			continue // a folder we can't create a file in fails later with a clearer error
		}
		switch err := tryLock(f); {
		case err == nil:
			_ = f.Truncate(0)
			_, _ = f.WriteAt([]byte(fmt.Sprintf("%d %s\n", os.Getpid(), time.Now().Format(time.RFC3339))), 0)
			heldLocks = append(heldLocks, f)
		case errors.Is(err, errBusy):
			who := ""
			if b, e := os.ReadFile(filepath.Join(d, lockName)); e == nil {
				if pid, _, ok := strings.Cut(strings.TrimSpace(string(b)), " "); ok {
					who = " (process " + pid + ")"
				}
			}
			f.Close()
			return fmt.Errorf("%w%s — wait for it to finish, or stop it in the app that started it", errBusy, who)
		default:
			f.Close() // this file system can't lock: carry on unlocked
		}
	}
	return nil
}

// sameOrInside reports whether p is dir or somewhere inside it.
func sameOrInside(p, dir string) bool {
	a, e1 := filepath.Abs(p)
	b, e2 := filepath.Abs(dir)
	if e1 != nil || e2 != nil {
		return false
	}
	rel, err := filepath.Rel(b, a)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Scratch files live in one folder per run, named for the process that owns it, so a
// clean-up can tell a dead run's leftovers from a live run's work by asking whether that
// process still exists, rather than by age.
const runTempPrefix = "csync-run-"

var (
	runTempOnce sync.Once
	runTemp     string
)

// tempDir is this run's scratch folder (created on first use). Falls back to the system
// temp folder if it can't be made.
func tempDir() string {
	runTempOnce.Do(func() {
		d, err := os.MkdirTemp("", fmt.Sprintf("%s%d-", runTempPrefix, os.Getpid()))
		if err == nil {
			runTemp = d
		}
	})
	if runTemp == "" {
		return os.TempDir()
	}
	return runTemp
}

// removeTempDir deletes this run's scratch folder at the end of a command.
func removeTempDir() {
	if runTemp != "" {
		_ = os.RemoveAll(runTemp)
	}
}

// sweepStaleTemps removes scratch left behind by runs that were killed (a hard kill
// skips the inline cleanup and can strand large temp files):
//   - csync-run-<pid>-* folders whose process no longer exists;
//   - loose comma_* / csync_* files from versions before per-run folders, once they are
//     old enough that no run could still be using them.
func sweepStaleTemps() {
	dir := os.TempDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	legacyCutoff := time.Now().Add(-6 * time.Hour)
	for _, e := range entries {
		name := e.Name()
		if rest, ok := strings.CutPrefix(name, runTempPrefix); ok {
			pidStr, _, _ := strings.Cut(rest, "-")
			pid, err := strconv.Atoi(pidStr)
			if err != nil || pid == os.Getpid() || processAlive(pid) {
				continue
			}
			_ = os.RemoveAll(filepath.Join(dir, name))
			continue
		}
		if !strings.HasPrefix(name, "comma_") && !strings.HasPrefix(name, "csync_") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(legacyCutoff) {
			_ = os.RemoveAll(filepath.Join(dir, name))
		}
	}
}
