//go:build windows

package main

import (
	"runtime"

	"golang.org/x/sys/windows"
)

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// keepAwakeNative asks Windows not to go to sleep by itself. The request belongs to the
// thread that made it and ends with it, so one is kept for as long as it is needed.
func keepAwakeNative() func() {
	const continuous, systemRequired = 0x80000000, 0x00000001
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if setThreadExecutionState.Find() != nil {
			return
		}
		_, _, _ = setThreadExecutionState.Call(continuous | systemRequired)
		<-done
		_, _, _ = setThreadExecutionState.Call(continuous)
	}()
	return func() { close(done) }
}
