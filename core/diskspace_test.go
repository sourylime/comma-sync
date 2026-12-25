package main

import (
	"path/filepath"
	"testing"
)

func TestDiskSpace(t *testing.T) {
	dir := t.TempDir()
	free, total, ok := diskSpace(dir)
	if !ok || free <= 0 || total < free {
		t.Fatalf("free %d, total %d, ok %v", free, total, ok)
	}
	if _, inner, ok := diskSpace(filepath.Join(dir, "not", "made", "yet")); !ok || inner != total {
		t.Fatalf("a folder that doesn't exist yet: total %d, ok %v, want %d", inner, ok, total)
	}
}
