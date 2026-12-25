//go:build !unix && !windows

package main

import "os"

func tryLock(f *os.File) error                             { return nil }
func processAlive(pid int) bool                            { return true }
func diskSpaceAt(path string) (free, total int64, ok bool) { return 0, 0, false }
func missingVolume(path string) string                     { return "" }
