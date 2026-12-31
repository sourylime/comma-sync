package main

import (
	"os"
	"testing"
)

// The tests never read or write what the app on this computer remembers: they have a cache folder of
// their own, unless they are given one.
func TestMain(m *testing.M) {
	dir := ""
	if os.Getenv("COMMA_SYNC_CACHE_DIR") == "" {
		var err error
		if dir, err = os.MkdirTemp("", "comma-sync-tests-"); err != nil {
			panic(err)
		}
		os.Setenv("COMMA_SYNC_CACHE_DIR", dir)
	}
	code := m.Run()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
	os.Exit(code)
}
