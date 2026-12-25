//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"time"
)

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func waitForExit(pid int, limit time.Duration) bool {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if pid <= 0 || syscall.Kill(pid, 0) == syscall.ESRCH {
			return true
		}
	}
	return false
}
