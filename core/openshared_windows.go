//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// openShared opens a file to read that may be replaced or deleted meanwhile, as it always may be
// on the other systems. What has it open goes on reading the old one.
func openShared(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// replaceFile puts a file in the place of another, which may be open (openShared). Where Windows
// won't do that in one step, the old one is moved out of the way first.
func replaceFile(from, to string) error {
	err := os.Rename(from, to)
	if err == nil {
		return nil
	}
	old := to + ".old"
	_ = os.Remove(old)
	if os.Rename(to, old) != nil {
		return err
	}
	if err := os.Rename(from, to); err != nil {
		_ = os.Rename(old, to)
		return err
	}
	_ = os.Remove(old) // gone once nobody reads it
	return nil
}
