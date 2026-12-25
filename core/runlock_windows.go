//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// tryLock takes an exclusive, non-blocking lock on f. errBusy means someone else has it.
// Windows keeps others from reading a locked part of a file, so what is locked is one byte
// far past the end: the holder's process id at the start stays readable.
func tryLock(f *os.File) error {
	at := &windows.Overlapped{OffsetHigh: 1}
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, at)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return errBusy
	}
	return err
}

// processAlive reports whether a process with this id is running.
func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED) // it is, it just isn't ours
	}
	defer windows.CloseHandle(h)
	var code uint32
	const stillActive = 259
	return windows.GetExitCodeProcess(h, &code) != nil || code == stillActive
}

func diskSpaceAt(path string) (free, total int64, ok bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, false
	}
	var f, t uint64
	if windows.GetDiskFreeSpaceEx(p, &f, &t, nil) != nil {
		return 0, 0, false
	}
	return int64(f), int64(t), true
}

// missingVolume reports the drive (E:) or share (\\server\share) a path needs when it
// isn't connected.
func missingVolume(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	vol := filepath.VolumeName(abs)
	if vol == "" {
		return ""
	}
	if _, err := os.Stat(vol + `\`); err != nil {
		return vol
	}
	return ""
}
