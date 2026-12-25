package main

import (
	"path/filepath"
	"strings"
)

// oneFastDisk: see onedisk_unix.go. Here it goes by the drive letter.
func oneFastDisk(dirs ...string) bool {
	first := ""
	for i, d := range dirs {
		abs, err := filepath.Abs(d)
		v := strings.ToUpper(filepath.VolumeName(abs))
		if err != nil || len(v) != 2 || i > 0 && v != first { // "C:"; a network folder is longer
			return false
		}
		first = v
	}
	return len(dirs) > 0
}
