//go:build !darwin

package main

import "os"

// noCache is macOS-only (F_NOCACHE). Elsewhere the read-back still re-reads the file
// from the file system, which may answer from its cache.
func noCache(f *os.File) {}
