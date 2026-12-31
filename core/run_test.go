package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// clearLive gives a test its own settings, and makes a change count at once.
func clearLive(t *testing.T, env ...string) {
	t.Helper()
	for k := range liveKeys {
		t.Setenv(k, "")
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	settle := liveSettle
	liveSettle, live.next = 0, nil
	t.Cleanup(func() { liveSettle, live.next = settle, nil })
}

// walk plays a run through without doing any of its work, and returns the steps in order:
// d for a download, s for a stitch, m for a map (M for the older maps), x for extra videos. at switches settings before a step.
func walk(w *syncRun, at map[int]string) string {
	var out []string
	for n := 0; n < 100; n++ {
		if line, ok := at[n]; ok {
			setLive([]byte(line))
		}
		applyLive()
		p := currentPlan(os.Getenv)
		switch s, d, todo := w.next(p); s {
		case stepDownload:
			r := pop(&w.toDownload)
			w.toStitch = append(w.toStitch, r)
			out = append(out, "d"+r)
		case stepStitch:
			r := pop(&w.toStitch)
			w.last = &drive{stitched: stitched{route: r}, mapped: !withTrips(), tried: map[string]bool{}}
			w.drives = append(w.drives, w.last)
			out = append(out, "s"+r)
		case stepMaps:
			if d == nil {
				w.mend = nil
				out = append(out, "M")
				continue
			}
			d.mapped = true
			out = append(out, "m"+d.route)
		case stepExtras:
			for _, x := range todo {
				d.tried[x.kind] = true
			}
			out = append(out, "x"+d.route)
		default:
			return strings.Join(out, " ")
		}
	}
	return "never ends: " + strings.Join(out, " ")
}

func TestRunOrder(t *testing.T) {
	const allFirst, perDrive = `{"SYNC_ORDER":"all-first"}`, `{"SYNC_ORDER":"per-drive"}`
	const last, right = `{"EXTRAS_LAST":"1"}`, `{"EXTRAS_LAST":"0"}`
	for _, c := range []struct {
		name string
		env  []string
		at   map[int]string
		want string
	}{
		{"no extras", []string{"SYNC_ORDER=per-drive"}, nil, "d1 s1 d2 s2 d3 s3"},
		{"download first", nil, nil, "d1 d2 d3 s1 s2 s3"},
		{"extras last", []string{"WITH_360=1"}, nil, "d1 d2 d3 s1 s2 s3 x1 x2 x3"},
		{"extras right away", []string{"WITH_360=1", "EXTRAS_LAST=0"}, nil, "d1 d2 d3 s1 x1 s2 x2 s3 x3"},
		{"per drive, extras last", []string{"WITH_360=1", "SYNC_ORDER=per-drive"}, nil, "d1 s1 d2 s2 d3 s3 x1 x2 x3"},
		{"per drive, extras right away", []string{"WITH_360=1", "SYNC_ORDER=per-drive", "EXTRAS_LAST=0"}, nil, "d1 s1 x1 d2 s2 x2 d3 s3 x3"},

		{"switched to download first", []string{"SYNC_ORDER=per-drive"}, map[int]string{2: allFirst}, "d1 s1 d2 d3 s2 s3"},
		{"switched before the stitch", []string{"SYNC_ORDER=per-drive"}, map[int]string{1: allFirst}, "d1 d2 d3 s1 s2 s3"},
		{"switched to per drive", nil, map[int]string{2: perDrive}, "d1 d2 s1 s2 d3 s3"},
		{"extras put off", []string{"WITH_360=1", "EXTRAS_LAST=0"}, map[int]string{5: last}, "d1 d2 d3 s1 x1 s2 s3 x2 x3"},
		{"extras no longer put off", []string{"WITH_360=1"}, map[int]string{5: right}, "d1 d2 d3 s1 s2 x2 s3 x3 x1"},
		{"an extra switched on late", []string{"EXTRAS_LAST=0"}, map[int]string{5: `{"WITH_VERTICAL":"1"}`}, "d1 d2 d3 s1 s2 x2 s3 x3 x1"},
		{"a second extra switched on at the end", []string{"WITH_360=1"}, map[int]string{8: `{"WITH_COMBINED":"1"}`}, "d1 d2 d3 s1 s2 s3 x1 x2 x1 x2 x3 x3"},
		{"extras switched off", []string{"WITH_360=1"}, map[int]string{7: `{"WITH_360":"0"}`}, "d1 d2 d3 s1 s2 s3 x1"},

		{"maps before the extras", []string{"WITH_360=1", "WITH_TRIPS=1"}, nil, "d1 d2 d3 s1 s2 s3 m1 m2 m3 M x1 x2 x3"},
		{"maps and no extras", []string{"WITH_TRIPS=1"}, nil, "d1 d2 d3 s1 s2 s3 m1 m2 m3 M"},
		{"maps, extras right away", []string{"WITH_360=1", "WITH_TRIPS=1", "EXTRAS_LAST=0"}, nil, "d1 d2 d3 s1 m1 x1 s2 m2 x2 s3 m3 x3 M"},
		{"maps per drive", []string{"WITH_360=1", "WITH_TRIPS=1", "SYNC_ORDER=per-drive"}, nil, "d1 s1 m1 d2 s2 m2 d3 s3 m3 M x1 x2 x3"},
		{"maps per drive, extras right away", []string{"WITH_360=1", "WITH_TRIPS=1", "SYNC_ORDER=per-drive", "EXTRAS_LAST=0"}, nil, "d1 s1 m1 x1 d2 s2 m2 x2 d3 s3 m3 x3 M"},
		{"maps, switched to download first", []string{"WITH_TRIPS=1", "SYNC_ORDER=per-drive"}, map[int]string{2: allFirst}, "d1 s1 d2 d3 s2 s3 m1 m2 m3 M"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("WITH_TRIPS", "")
			clearLive(t, c.env...)
			w := &syncRun{toDownload: []string{"1", "2", "3"}}
			if withTrips() {
				w.mend = func() {}
			}
			if got := walk(w, c.at); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestLiveSettings(t *testing.T) {
	clearLive(t, "WITH_360=1")
	root := os.Getenv("ROOT")
	setLive([]byte(`{"WITH_360":"0","WITH_VERTICAL":"1","ROOT":"/somewhere/else"}`))
	if os.Getenv("WITH_360") != "1" || liveEnv("WITH_360") != "0" {
		t.Error("a change has to wait for the next step")
	}
	setLive([]byte("not a setting"))
	setLive([]byte(`{"WITH_360":1}`))
	applyLive()
	if with360() || !withVertical() {
		t.Error("the changes didn't take effect")
	}
	if os.Getenv("ROOT") != root || liveEnv("ROOT") != root {
		t.Error("only the listed settings may be switched")
	}
	if liveSettled() {
		t.Error("nothing is waiting any more")
	}
}

func TestLiveSettingsLongLine(t *testing.T) {
	clearLive(t)
	done := make(chan bool)
	go func() {
		readLiveSettings(strings.NewReader("{\"WITH_360\":\"1\"}\n" + strings.Repeat("x", 200_000) + "\n"))
		done <- true
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("never saw the end")
	}
	if liveEnv("WITH_360") != "1" {
		t.Error("the first line was lost")
	}
}

func TestPlanChanges(t *testing.T) {
	clearLive(t)
	old := currentPlan(os.Getenv)
	if c := old.changesFrom(old); len(c) != 0 {
		t.Errorf("nothing changed, but: %q", c)
	}
	setLive([]byte(`{"SYNC_ORDER":"per-drive","EXTRAS_LAST":"0","WITH_360":"1","CLEAN_RAW":"1"}`))
	if c := currentPlan(liveEnv).changesFrom(old); len(c) != 4 {
		t.Errorf("four things changed, but: %q", c)
	}
}

// waiting is an extra that renders until it is stopped, or for a moment if it isn't.
func waiting(spec string) extra {
	return extra{kind: spec, spec: spec, name: spec + " video", render: func(ctx context.Context, _, _, _ string, _ *progressGroup) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
			return nil
		}
	}}
}

func TestExtraStopsWhenSwitchedOff(t *testing.T) {
	clearLive(t, "WITH_360=1", "WITH_VERTICAL=1")
	todo := []extra{waiting("360 360 best"), waiting("vertical bottom")}
	time.AfterFunc(100*time.Millisecond, func() { setLive([]byte(`{"WITH_360":"0"}`)) })
	stopped, err := renderExtras(todo, t.TempDir(), "x", "", nil)
	if err != nil {
		t.Errorf("stopping isn't failing: %v", err)
	}
	if len(stopped) != 1 || stopped[0].spec != "360 360 best" {
		t.Errorf("only the 360 video should have stopped, but: %v", specs(stopped))
	}
}

func TestExtrasStopWhenPutOff(t *testing.T) {
	clearLive(t, "WITH_360=1", "WITH_VERTICAL=1", "EXTRAS_LAST=0")
	todo := []extra{waiting("360 360 best"), waiting("vertical bottom")}
	time.AfterFunc(100*time.Millisecond, func() { setLive([]byte(`{"EXTRAS_LAST":"1"}`)) })
	stopped, err := renderExtras(todo, t.TempDir(), "x", "", func(p plan) bool { return p.extrasLast })
	if err != nil || len(stopped) != 2 {
		t.Errorf("both should have stopped without an error: %v, %v", specs(stopped), err)
	}
}

func TestExtraFailureIsNotAStop(t *testing.T) {
	clearLive(t, "WITH_360=1")
	bad := waiting("360 360 best")
	bad.render = func(context.Context, string, string, string, *progressGroup) error { return os.ErrInvalid }
	stopped, err := renderExtras([]extra{bad}, t.TempDir(), "x", "", nil)
	if err == nil || len(stopped) != 0 {
		t.Errorf("a failure has to be reported: %v, %v", specs(stopped), err)
	}
}

func specs(xs []extra) []string {
	var out []string
	for _, x := range xs {
		out = append(out, x.spec)
	}
	return out
}

func TestWantedExtras(t *testing.T) {
	clearLive(t, "WITH_COMBINED=1", "TERTIARY_CAM=none", "WITH_VERTICAL=1", "VERTICAL_DRIVER_POS=top")
	if got := specs(wantedExtras(os.Getenv)); !slices.Equal(got, []string{"combined road,wide", "vertical top"}) {
		t.Errorf("got %q", got)
	}
}
