package main

import (
	"os"
	"syscall"
)

// noCache asks macOS not to serve (or keep) this file's reads from its cache, so a
// read-back hashes what the drive actually holds rather than what was just written from
// memory. F_NOCACHE is 48; x/sys is not a dependency, hence the raw call.
func noCache(f *os.File) {
	const fNoCache = 48
	syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), fNoCache, 1)
}
