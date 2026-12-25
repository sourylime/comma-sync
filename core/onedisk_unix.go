//go:build unix

package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

// oneFastDisk reports whether all the folders are on the same disk, and that isn't known to be a
// spinning one. Then a drive's cameras are worked on at the same time. Between two disks, or over
// the network, one after another is the safe choice: several streams at once can slow those down.
func oneFastDisk(dirs ...string) bool {
	var first uint64
	for i, d := range dirs {
		var st unix.Stat_t
		if unix.Stat(d, &st) != nil {
			return false
		}
		dev := uint64(st.Dev)
		if i > 0 && dev != first {
			return false
		}
		first = dev
	}
	if runtime.GOOS == "linux" {
		at := fmt.Sprintf("/sys/dev/block/%d:%d/", unix.Major(first), unix.Minor(first))
		for _, p := range []string{"queue/rotational", "../queue/rotational"} { // a disk, or a part of one
			if b, err := os.ReadFile(at + p); err == nil {
				return strings.TrimSpace(string(b)) == "0"
			}
		}
	}
	return true
}
