//go:build windows

package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// stopChildren ends every process this one started (ffmpeg…). Windows has no polite way to
// ask a windowless program to stop; whatever it was writing is a .part file, which the next
// run redoes.
func stopChildren() {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)
	me := uint32(os.Getpid())
	born := startTime(windows.CurrentProcess())
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ParentProcessID != me {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		// Windows reuses process ids, so an older process can name ours as its parent
		// without being our child. A real child started after we did.
		if startTime(h) >= born {
			_ = windows.TerminateProcess(h, 1)
		}
		_ = windows.CloseHandle(h)
	}
}

func startTime(h windows.Handle) int64 {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0
	}
	return created.Nanoseconds()
}
