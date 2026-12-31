package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// onNetworkAt: whether an existing folder is on a network drive: \\server\share, or a letter for one.
func onNetworkAt(dir string) (network, ok bool) {
	if _, err := os.Stat(dir); err != nil {
		return false, false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false, false
	}
	v := filepath.VolumeName(abs)
	if strings.HasPrefix(v, `\\`) {
		return true, true
	}
	root, err := windows.UTF16PtrFromString(v + `\`)
	return err == nil && windows.GetDriveType(root) == windows.DRIVE_REMOTE, true
}
