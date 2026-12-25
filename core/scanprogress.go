package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"
)

// While `list --json --stream` works it also says how far it is, one JSON line at a time,
// so the app can show a bar, and can tell a slow network drive from one that has stopped
// answering:
//
//	{"phase":"progress","stage":"videos","done":120,"total":512}
//	{"phase":"problem","message":"..."}
//
// Stages: "folders", "chunks" and "videos" read the footage folder; "comma" looks for the
// comma and lists it. A total of 0 means there's no telling how much is left.

var (
	scanMu   sync.Mutex
	scanOut  func(line []byte) // nil unless streaming
	scanLast = map[string]time.Time{}
)

type scanLine struct {
	Phase   string `json:"phase"`
	Stage   string `json:"stage,omitempty"`
	Done    int    `json:"done,omitempty"`
	Total   int    `json:"total,omitempty"`
	Message string `json:"message,omitempty"`
}

func writeScanLine(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	scanMu.Lock()
	defer scanMu.Unlock()
	if scanOut != nil {
		scanOut(b)
	}
}

// scanStep reports progress. The first and last of a stage always go out; the rest at most
// ten times a second.
func scanStep(stage string, done, total int) {
	scanMu.Lock()
	on := scanOut != nil && (done == 0 || done == total || time.Since(scanLast[stage]) >= progressInterval)
	if on {
		scanLast[stage] = time.Now()
	}
	scanMu.Unlock()
	if on {
		writeScanLine(scanLine{Phase: "progress", Stage: stage, Done: done, Total: total})
	}
}

// scanNote records what a scan did, and how long it took, in the app's index log.
func scanNote(format string, args ...any) {
	if scanOut != nil {
		fmt.Fprintf(os.Stderr, "==> "+format+"\n", args...)
	}
}

// scanFolderProblem reports a footage folder that is there but can't be read. One that
// doesn't exist yet is normal before the first sync.
func scanFolderProblem(err error) {
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return
	}
	msg := "The footage folder couldn't be read: " + err.Error()
	if errors.Is(err, fs.ErrPermission) {
		msg = "This computer isn't letting Comma Sync read the footage folder."
	}
	fmt.Fprintf(os.Stderr, "%s (%v)\n", msg, err)
	writeScanLine(scanLine{Phase: "problem", Message: msg})
}

// scanWorkers is how many files are looked at together. Each look is mostly waiting for the
// drive to answer, over a network above all, so many can wait at the same time.
const scanWorkers = 16

// inParallel runs fn(0..n-1) on up to scanWorkers goroutines, reporting each as a step of
// stage ("" = don't).
func inParallel(stage string, n int, fn func(i int)) {
	if n == 0 {
		return
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		done int
	)
	jobs := make(chan int)
	if stage != "" {
		scanStep(stage, 0, n)
	}
	for range min(n, scanWorkers) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				fn(i)
				if stage != "" {
					mu.Lock()
					done++
					scanStep(stage, done, n) // under mu, so the count never goes backwards
					mu.Unlock()
				}
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}
