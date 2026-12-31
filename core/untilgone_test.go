//go:build darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The search for the comma's name uses a program that never ends by itself. It mustn't outlive us, even
// if we are killed in the middle of it.
func TestSearchIsNotLeftRunning(t *testing.T) {
	if os.Getenv("SEARCH_NOW") == "1" {
		discoverMDNS()
		return
	}
	dir := t.TempDir()
	pretend, began := filepath.Join(dir, "dns-sd"), filepath.Join(dir, "began")
	must(t, os.WriteFile(pretend, []byte("#!/bin/sh\necho $$ > '"+began+"'\nexec sleep 60\n"), 0o755))
	running := func(pid string) bool { return exec.Command("kill", "-0", pid).Run() == nil }
	for _, how := range []string{"to its end", "-KILL", "-TERM"} {
		_ = os.Remove(began)
		cmd := exec.Command(os.Args[0], "-test.run", "^TestSearchIsNotLeftRunning$")
		cmd.Env = append(os.Environ(), "SEARCH_NOW=1", "PATH="+dir+":/usr/bin:/bin")
		must(t, cmd.Start())
		pid := ""
		for end := time.Now().Add(5 * time.Second); pid == "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			b, _ := os.ReadFile(began)
			pid = strings.TrimSpace(string(b))
		}
		if pid == "" || !running(pid) {
			t.Fatalf("%s: it didn't begin", how)
		}
		if strings.HasPrefix(how, "-") {
			must(t, exec.Command("kill", how, strconv.Itoa(cmd.Process.Pid)).Run())
		}
		_ = cmd.Wait()
		for end := time.Now().Add(2 * time.Second); running(pid) && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		}
		if running(pid) {
			t.Errorf("%s: it is still running", how)
			_ = exec.Command("kill", pid).Run()
		}
	}
}
