//go:build linux || windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// pretendNvidia puts an nvidia-smi on the PATH that knows two cards, the first too old to
// decode H.265.
func pretendNvidia(t *testing.T, works bool) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the pretend tool is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nexit 9\n"
	if works {
		script = `#!/bin/sh
case "$*" in
*compute_cap*GPU-bbbb*) echo 8.6 ;;
*compute_cap*) echo 3.0; echo 8.6 ;;
*uuid*) echo "GPU-aaaa, Example Card 600"; echo "GPU-bbbb, Example Card 3000" ;;
esac
`
	}
	if err := os.WriteFile(filepath.Join(dir, "nvidia-smi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("CUDA_VISIBLE_DEVICES", "")
	t.Setenv("CUDA_DEVICE_ORDER", "")
	was := nvidiaPresent
	nvidiaPresent = func() bool { return true }
	t.Cleanup(func() { nvidiaPresent = was })
}

func TestChooseNvidia(t *testing.T) {
	for _, c := range []struct {
		name, want       string
		works            bool
		gpu, card, shown string
	}{
		{"nothing chosen", "", true, "0", "", ""},
		{"by id", "GPU-bbbb", true, "0", "Example Card 3000", "GPU-bbbb"},
		{"by number", "1", true, "0", "Example Card 3000", "GPU-bbbb"},
		{"a card that was taken out", "GPU-cccc", true, "0", "", ""},
		{"a number there is no card for", "7", true, "0", "", ""},
		{"by number without nvidia-smi", "1", false, "1", "", ""},
		{"by id without nvidia-smi", "GPU-bbbb", false, "0", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			pretendNvidia(t, c.works)
			t.Setenv("NVENC_GPU", c.want)
			got := chooseNvidia()
			if got.gpu != c.gpu || got.Name != c.card || os.Getenv("CUDA_VISIBLE_DEVICES") != c.shown {
				t.Errorf("%+v, ffmpeg sees %q", got, os.Getenv("CUDA_VISIBLE_DEVICES"))
			}
		})
	}
}

func TestNvidiaCards(t *testing.T) {
	pretendNvidia(t, true)
	c := nvidiaCards()
	if len(c) != 2 || c[1] != (nvCard{"GPU-bbbb", "Example Card 3000"}) {
		t.Errorf("%+v", c)
	}
	if s := nvidiaSMI("--query-gpu=compute_cap"); !strings.HasPrefix(s, "3.0\n") {
		t.Errorf("%q", s)
	}
	pretendNvidia(t, false)
	if c := nvidiaCards(); c == nil || len(c) != 0 {
		t.Errorf("%+v: the apps need an empty list, not null", c)
	}
}

// The chosen card has to be the one every ffmpeg gets, for decoding and encoding alike.
func TestChosenCardReachesFFmpeg(t *testing.T) {
	pretendNvidia(t, true)
	log := filepath.Join(t.TempDir(), "log")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("#!/bin/sh\necho \"$CUDA_VISIBLE_DEVICES $*\" >> "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("NVENC_GPU", "GPU-bbbb")
	t.Setenv("HWENC", "")
	t.Setenv("NVDEC", "")
	reset := func() { chosenNvidia, nvdecOnce, nvdecHEVC = sync.OnceValue(chooseNvidia), sync.Once{}, false }
	reset()
	t.Cleanup(reset)
	hw := detectHWEnc()
	if hw.kind != "nvenc" || hw.gpu != "0" || hw.name != "Example Card 3000 · h264_nvenc + nvdec" {
		t.Errorf("%+v", hw)
	}
	if b, _ := os.ReadFile(log); !strings.HasPrefix(string(b), "GPU-bbbb ") || !strings.Contains(string(b), "h264_nvenc -gpu 0") {
		t.Errorf("ffmpeg got %q", b)
	}
	// Left to the driver, the old card might be the one: then decoding stays on the processor.
	t.Setenv("NVENC_GPU", "")
	reset()
	if hw := detectHWEnc(); hw.name != "NVIDIA card · h264_nvenc" {
		t.Errorf("%+v", hw)
	}
}
