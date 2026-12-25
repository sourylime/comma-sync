//go:build unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// tryLock takes an exclusive, non-blocking lock on f. errBusy means someone else has it;
// any other error means this file system can't lock at all.
func tryLock(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errBusy
	}
	return err
}

// processAlive reports whether a process with this id exists (EPERM: it does, it just
// isn't ours).
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func diskSpaceAt(path string) (free, total int64, ok bool) {
	var st unix.Statfs_t
	if unix.Statfs(path, &st) != nil {
		return 0, 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), true
}

// missingVolume reports the drive a path needs when it lives on a drive under /Volumes
// that isn't connected. With the drive unplugged, /Volumes/<name> either doesn't exist or
// is a leftover empty folder on the startup disk — and creating folders there would
// quietly fill the internal disk with what belongs on the external one.
func missingVolume(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	parts := strings.Split(abs, string(filepath.Separator))
	if len(parts) < 3 || parts[1] != "Volumes" || parts[2] == "" {
		return ""
	}
	vol := "/Volumes/" + parts[2]
	var v, root unix.Stat_t
	if unix.Stat(vol, &v) != nil || unix.Stat("/", &root) != nil {
		return parts[2]
	}
	if v.Dev == root.Dev {
		return parts[2] // a plain folder on the startup disk, not a mounted drive
	}
	return ""
}

// stopChildren asks every process this one started (ffmpeg, caffeinate…) to stop.
func stopChildren() {
	_ = exec.Command("pkill", "-TERM", "-P", strconv.Itoa(os.Getpid())).Run()
}
