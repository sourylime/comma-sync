package main

import (
	"io"
	"os"
	"sync"
	"testing"
	"time"
)

// The bug this guards against: emit() held a mutex across a blocking write to stdout, so
// ONE slow reader froze every producer (the transfer AND the render) mid-drive. With the
// extras rendering concurrently there are three or more producers, so this must hold.
// Named zz_ so it runs last: it leaves the event writer stuck on a full pipe until the
// pipe is drained at the end.
func TestEmitNeverBlocksProducers(t *testing.T) {
	r, w, _ := os.Pipe()
	writeMu.Lock()
	origJSON := jsonProgress
	eventOverride = w // nobody reads r, so the pipe fills at once — the stuck-UI case
	jsonProgress = true
	writeMu.Unlock()
	defer func() {
		go io.Copy(io.Discard, r) // let the stuck writer go, then put things back
		writeMu.Lock()
		eventOverride, jsonProgress = nil, origJSON
		writeMu.Unlock()
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for i := 0; i < 3; i++ { // the concurrent producers
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				for j := 0; j < 20000; j++ {
					emit(ProgressEvent{Type: "progress", Phase: "render", Route: string(rune('a' + n)), Percent: float64(j % 99)})
				}
			}(i)
		}
		wg.Wait()
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("emit blocked on a stalled reader — this is the freeze")
	}
}

func TestProgressGroupMergesMembers(t *testing.T) {
	g := newProgressGroup("r", "extras", []string{"vertical video", "combined video"})
	g.update("vertical video", 40)
	g.lastOut = time.Time{}
	g.update("combined video", 20)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pct["vertical video"] != 40 || g.pct["combined video"] != 20 || len(g.order) != 2 {
		t.Fatalf("group state %+v", g.pct)
	}
}
