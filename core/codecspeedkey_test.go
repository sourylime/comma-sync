package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// An AppImage is unpacked somewhere new each time it runs. The test of its ffmpeg counts from then on all the same.
func TestCodecSpeedIsKeptForAnAppImage(t *testing.T) {
	name := "ffmpeg"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	at := func() string {
		app := t.TempDir()
		dir := filepath.Join(app, "usr", "lib", "ffmpeg")
		must(t, os.MkdirAll(dir, 0o755))
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 1\n"), 0o755))
		when := time.Unix(1700000000, 0)
		must(t, os.Chtimes(filepath.Join(dir, name), when, when))
		t.Setenv("APPDIR", app)
		t.Setenv("PATH", dir)
		return codecSpeedKey()
	}
	if a, b := at(), at(); a != b {
		t.Errorf("%q, then %q", a, b)
	}
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	before := codecSpeedKey()
	t.Setenv("APPDIR", "")
	t.Setenv("PATH", dir)
	if codecSpeedKey() == before {
		t.Error("another ffmpeg counts as the same")
	}
}
