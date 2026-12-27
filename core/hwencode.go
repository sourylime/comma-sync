package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Hardware video encoding for the derived outputs (combined, 360/180, vertical).
//
// WHAT THIS DOES NOT TOUCH: the per-camera road/wide/driver videos. Those are a
// stream copy (-c:v copy) of the comma's own HEVC — no encoding happens, so
// there is nothing for a GPU to accelerate. Routing them through an encoder
// would mean decoding and re-encoding many GB that are currently copied
// byte-for-byte: slower, and lossy where it is currently lossless.
//
// Encoders are tried in order and each is PROBED BY ACTUALLY RUNNING IT. That
// distinction matters: `ffmpeg -encoders` lists h264_nvenc on a machine with no
// NVIDIA driver installed at all, so trusting the list gets you a rewritten
// command that fails on every drive. A one-frame throwaway encode is the only
// answer that cannot disagree with the real render.
//
//	NVENC   — NVIDIA, when a working driver + device is present
//	VAAPI   — Intel/AMD on Linux
//	VideoToolbox — macOS
//	libx264 — everywhere else
//
// VAAPI IS OPT-IN, AND THAT IS A MEASUREMENT, NOT A GUESS. VAAPI cannot encode
// from system memory: the frames have to be converted to nv12 and hwupload-ed
// every frame. On an Ivy Bridge iGPU that round trip costs more than the encode
// saves, and it serialises work that libx264 otherwise spreads over every core.
// On the real vertical render (3 HEVC inputs, feathered road overlay, 1928x2416
// out) measured three times on an Ivy Bridge laptop:
//
//	libx264 -preset veryfast   30s   23MB
//	h264_vaapi                 48s   35MB
//
// Slower AND bigger. An isolated 2-input encode does favour VAAPI, which is
// exactly the trap — the simple benchmark is not the real pipeline. Newer Intel
// and AMD parts have far better upload paths and may well win, so the path is
// kept and probed; it just is not switched on for everyone by default.
//
// NVENC does not have this problem: it takes system-memory frames directly, so
// there is no hwupload in the graph, and NVDEC moves the decode half too. That
// is why NVENC is auto-selected and VAAPI is not.
//
// Whatever the encoder, HEVC *decode* is the floor here: 19.7s of a 20-second
// drive, with no acceleration path on this hardware at all (Ivy Bridge VAAPI
// exposes no HEVC profile; the Kepler dGPU predates NVDEC HEVC).
//
// Knobs (NVENC_* names match the comma-sync-NVENC fork so settings carry over):
//
//	HWENC=0|cpu               off (software)
//	HWENC=vaapi               opt in to VAAPI (see the measurement below)
//	HWENC=nvenc               require NVENC rather than falling back
//	NVENC_GPU=<n>|GPU-...     which card, by the number or the id nvidia-smi gives it
//	EXTRAS_CODEC=h264|h265|auto  what the extra videos are made in, on any encoder;
//	                          auto: whichever this computer makes faster (codecspeed.go)
//	NVENC_CODEC=h264|hevc     encoder family
//	NVENC_PRESET=p1..p7       NVENC speed/quality
//	NVDEC=0                   keep decode on the CPU (required on pre-Maxwell
//	                          cards, which cannot decode HEVC)

type hwEnc struct {
	kind   string // "videotoolbox" | "nvenc" | "vaapi" | ""
	device string // VAAPI render node
	gpu    string // NVENC device ordinal
	name   string // for the log
}

var (
	hwEncOnce sync.Once
	hwEncVal  hwEnc
)

func hwencMode() string { return strings.ToLower(strings.TrimSpace(os.Getenv("HWENC"))) }

func nvencCodec() string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("NVENC_CODEC")), "hevc") {
		return "hevc"
	}
	return "h264"
}

// nvCard is an NVIDIA card in this computer.
type nvCard struct {
	ID   string `json:"id"` // "GPU-...": stays the same when cards are added or moved
	Name string `json:"name"`
}

// nvidiaSMI asks the tool that comes with the NVIDIA driver. "" = there's no answer.
func nvidiaSMI(args ...string) string {
	tool := "nvidia-smi"
	if _, err := exec.LookPath(tool); err != nil && runtime.GOOS == "windows" {
		tool = filepath.Join(os.Getenv("ProgramFiles"), "NVIDIA Corporation", "NVSMI", "nvidia-smi.exe") // older drivers
	}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	out, err := exec.CommandContext(ctx, tool, append(args, "--format=csv,noheader")...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// nvidiaCards lists the NVIDIA cards in the order nvidia-smi numbers them.
func nvidiaCards() []nvCard {
	cards := []nvCard{}
	if runtime.GOOS == "darwin" || !nvidiaPresent() {
		return cards
	}
	for line := range strings.Lines(nvidiaSMI("--query-gpu=uuid,name")) {
		if id, name, ok := strings.Cut(line, ","); ok && strings.HasPrefix(id, "GPU-") {
			cards = append(cards, nvCard{strings.TrimSpace(id), strings.TrimSpace(name)})
		}
	}
	return cards
}

// printNvidiaCards is what the apps' Settings fill their list from. It doesn't try the
// encoder, which can take a while.
func printNvidiaCards() {
	out, _ := json.Marshal(nvidiaCards())
	fmt.Println(string(out))
}

// nvChoice is the card that makes the videos: gpu is its number for ffmpeg, the rest is
// empty when the driver chooses.
type nvChoice struct {
	gpu string
	nvCard
}

var chosenNvidia = sync.OnceValue(chooseNvidia)

// chooseNvidia looks up NVENC_GPU. nvidia-smi and the encoder don't number the cards alike
// (one goes by slot, the other puts the fastest first), so a number alone could mean the wrong
// one. The chosen card is therefore made the only one ffmpeg sees, by its id.
func chooseNvidia() nvChoice {
	want := strings.TrimSpace(os.Getenv("NVENC_GPU"))
	if want == "" {
		return nvChoice{gpu: "0"}
	}
	cards := nvidiaCards()
	for i, c := range cards {
		if want == strconv.Itoa(i) || strings.EqualFold(want, c.ID) {
			_ = os.Setenv("CUDA_VISIBLE_DEVICES", c.ID)
			return nvChoice{"0", c}
		}
	}
	if n, err := strconv.Atoi(want); err == nil && n >= 0 && len(cards) == 0 {
		// No nvidia-smi to ask, so count the way it does.
		_ = os.Setenv("CUDA_DEVICE_ORDER", "PCI_BUS_ID")
		return nvChoice{gpu: strconv.Itoa(n)}
	}
	logf("      the NVIDIA card chosen for the extra videos isn't in this computer, so one is picked automatically")
	return nvChoice{gpu: "0"}
}

// useNVDEC decodes the source MP4s on the same card.
//
// The inputs here are the stitched per-camera MP4s, which are HEVC. NVDEC only
// gained an HEVC decoder with Maxwell GM206 (compute capability 5.2); on
// anything older, asking for -hwaccel cuda on these files fails. A Kepler card
// is exactly the case where someone installs a driver, expects the GPU to help,
// and instead gets a broken render — so the capability is checked rather than
// assumed. NVDEC=1 forces it on anyway; NVDEC=0 forces it off.
func useNVDEC() bool {
	switch strings.TrimSpace(os.Getenv("NVDEC")) {
	case "0":
		return false
	case "1":
		return true
	}
	return nvdecCanHEVC()
}

var (
	nvdecOnce sync.Once
	nvdecHEVC bool
)

// nvdecCanHEVC reports whether the card is new enough to decode HEVC.
func nvdecCanHEVC() bool {
	nvdecOnce.Do(func() {
		args := []string{"--query-gpu=compute_cap"}
		if id := chosenNvidia().ID; id != "" {
			args = append(args, "--id="+id)
		}
		// Without a choice there's no telling which card it will be, so all of them must do.
		for line := range strings.Lines(nvidiaSMI(args...)) {
			v, err := strconv.ParseFloat(strings.TrimSpace(line), 64)
			if err != nil {
				nvdecHEVC = false
				return // can't tell — leave decode on the CPU, which always works
			}
			// Maxwell GM206 = 5.2 is the first with an HEVC decoder.
			if nvdecHEVC = v >= 5.2; !nvdecHEVC {
				logf("      note: this GPU (compute %.1f) has no HEVC decoder — "+
					"decoding stays on the CPU, encoding still runs on the card", v)
				return
			}
		}
	})
	return nvdecHEVC
}

// renderNode returns the first DRM render node, which is what VAAPI needs. The
// card* nodes require a seat; renderD* do not, so this works headless.
func renderNode() string {
	m, err := filepath.Glob("/dev/dri/renderD*")
	if err != nil || len(m) == 0 {
		return ""
	}
	return m[0]
}

// nvidiaPresent is a cheap filesystem check for an actually-loaded NVIDIA
// driver, and it guards the real probe for a sharp reason: on a machine whose
// ffmpeg was built with NVENC but has no driver, ffmpeg's CUDA loader takes
// 28 SECONDS to give up. Measured. Paying that on every core invocation — every
// index, every stitch — to rediscover that a card is still missing is not
// acceptable, so the expensive probe only runs where a driver actually exists.
// (A variable for the tests.)
var nvidiaPresent = func() bool {
	if runtime.GOOS != "linux" {
		return true // no equally cheap equivalent; probe directly
	}
	if _, err := os.Stat("/proc/driver/nvidia/version"); err == nil {
		return true
	}
	if m, _ := filepath.Glob("/dev/nvidia[0-9]*"); len(m) > 0 {
		return true
	}
	return false
}

// probeNVENC runs a real one-frame encode pinned to the requested device. This
// fails harmlessly when the encoder is listed but unusable — no device, or a
// card too old for the requested codec.
func probeNVENC() bool {
	c := exec.Command("ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:r=1:d=1", "-frames:v", "1",
		"-c:v", nvencCodec()+"_nvenc", "-gpu", chosenNvidia().gpu, "-f", "null", "-")
	return c.Run() == nil
}

func probeVAAPI(dev string) bool {
	c := exec.Command("ffmpeg", "-v", "error", "-vaapi_device", dev,
		"-f", "lavfi", "-i", "testsrc=size=128x128:duration=0.1",
		"-vf", "format=nv12,hwupload", "-c:v", "h264_vaapi", "-f", "null", "-")
	return c.Run() == nil
}

func detectHWEnc() hwEnc {
	mode := hwencMode()
	if mode == "0" || mode == "cpu" || mode == "off" {
		return hwEnc{}
	}
	if runtime.GOOS == "darwin" {
		return hwEnc{kind: "videotoolbox", name: "VideoToolbox"}
	}

	if mode == "" || mode == "nvenc" {
		if nvidiaPresent() && probeNVENC() {
			card := chosenNvidia()
			n := cmp.Or(card.Name, "NVIDIA card") + " · " + nvencCodec() + "_nvenc"
			if useNVDEC() {
				n += " + nvdec"
			}
			return hwEnc{kind: "nvenc", gpu: card.gpu, name: n}
		}
		if name := chosenNvidia().Name; name != "" {
			logf("      the chosen card (%s) can't make videos with this ffmpeg and driver", name)
		}
		if mode == "nvenc" {
			logf("      HWENC=nvenc was requested but no working NVENC device answered — using the CPU")
			return hwEnc{}
		}
	}

	// Only on request — see the measurement at the top of this file.
	if mode == "vaapi" {
		if dev := renderNode(); dev != "" && probeVAAPI(dev) {
			return hwEnc{kind: "vaapi", device: dev, name: "VAAPI (" + dev + ")"}
		}
		logf("      HWENC=vaapi was requested but no working VAAPI device answered — using the CPU")
	}
	return hwEnc{}
}

func hardwareEncoder() hwEnc {
	hwEncOnce.Do(func() { hwEncVal = detectHWEnc() })
	return hwEncVal
}

// inputHWArgs are the flags that go immediately before an -i, to decode that
// input on the GPU. Only real video files get them — a lavfi source or the
// feather-mask PNG has nothing to decode.
func inputHWArgs(path string) []string {
	hw := hardwareEncoder()
	lower := strings.ToLower(path)
	if !strings.HasSuffix(lower, ".mp4") && !strings.HasSuffix(lower, ".mov") {
		return nil
	}
	switch hw.kind {
	case "videotoolbox":
		return []string{"-hwaccel", "videotoolbox"}
	case "nvenc":
		if useNVDEC() {
			// Deliberately WITHOUT -hwaccel_output_format cuda: the decoded frames
			// stay in system memory so every existing filter (scale, overlay,
			// vstack, alphamerge for the feathered road overlay) keeps working as
			// written. Only the expensive halves — decode and encode — move.
			return []string{"-hwaccel", "cuda", "-hwaccel_device", hw.gpu}
		}
	}
	return nil
}

// videoEncodeArgs assembles the platform-appropriate encode for a renderer whose
// picture arrives on the filter label [v]. crf is the software quality target and
// is carried over to the hardware encoders so each output keeps the quality
// upstream intended for it.
func videoEncodeArgs(fc, bitrate, crf string) (pre []string, outFC, mapLabel string, enc []string) {
	hw := hardwareEncoder()
	switch hw.kind {
	case "videotoolbox":
		return nil, fc, "[v]", []string{"-c:v", "h264_videotoolbox", "-b:v", bitrate}

	case "nvenc":
		return nil, fc, "[v]", []string{
			"-c:v", nvencCodec() + "_nvenc",
			"-gpu", hw.gpu,
			"-preset", envOr("NVENC_PRESET", "p5"),
			"-rc", "vbr",
			"-cq", envOr("NVENC_CQ", crf),
			"-b:v", "0", // constant-quality VBR, no bitrate cap
		}

	case "vaapi":
		// Constant-QP rather than a bitrate cap. CBR at the VideoToolbox bitrates
		// produced files ~4x larger than the libx264 originals for no visible
		// gain; at the same QP the output is actually slightly SMALLER than
		// libx264 at the matching CRF, and just as fast.
		return []string{"-vaapi_device", hw.device},
			fc + ";[v]format=nv12,hwupload[vh]", "[vh]",
			[]string{"-c:v", "h264_vaapi", "-rc_mode", "CQP", "-qp", crf}

	default:
		return nil, fc, "[v]",
			[]string{"-c:v", "libx264", "-preset", "veryfast", "-crf", crf, "-pix_fmt", "yuv420p"}
	}
}

// encodeArgs turns a filter graph that ends in [v], a bitrate and a quality target into what
// goes before the inputs, the graph, its last label and the encoder's own options.
type encodeArgs func(fc, bitrate, crf string) (pre []string, outFC, mapLabel string, enc []string)

// extraEncoder is what an extra video of w x h pixels is encoded with: H.264, which plays on nearly
// everything, or H.265 when EXTRAS_CODEC asks for it (or "auto" finds it faster, codecspeed.go)
// and something here can make it.
func extraEncoder(w, h int) encodeArgs {
	if wantsH265(os.Getenv) {
		if e := hevcEncoder(w, h); e != nil {
			return e
		}
	}
	return videoEncodeArgs
}

func wantsH265(get func(string) string) bool {
	switch codecWanted(get) {
	case "h265":
		return true
	case "auto":
		return h265IsFaster()
	}
	return false
}

func codecWanted(get func(string) string) string {
	switch v := strings.ToLower(strings.TrimSpace(get("EXTRAS_CODEC"))); v {
	case "h265", "auto":
		return v
	case "hevc":
		return "h265"
	}
	return "h264"
}

var hevcFound sync.Map // "8192x4096" -> func() encodeArgs

// hevcEncoder is videoEncodeArgs for H.265. Pictures too large for H.264 need it. Whether it
// works depends on the size as well (older Macs and graphics cards stop at 4096), so each is
// tried by encoding one frame of that size. The processor does it when nothing else can,
// slowly. nil: nothing here can.
func hevcEncoder(w, h int) encodeArgs {
	size := fmt.Sprintf("%dx%d", w, h)
	find, _ := hevcFound.LoadOrStore(size, sync.OnceValue(func() encodeArgs {
		hw := hardwareEncoder()
		var try []encodeArgs
		with := func(pre []string, tail, label string, enc func(bitrate, crf string) []string) {
			try = append(try, func(fc, bitrate, crf string) ([]string, string, string, []string) {
				return pre, fc + tail, label, append(enc(bitrate, crf), "-tag:v", "hvc1") // Apple's players want this name
			})
		}
		switch hw.kind {
		case "videotoolbox":
			// Going for speed makes 8192x4096 nearly twice as fast, with no difference anyone
			// could see. An older ffmpeg may not know the option.
			for _, speed := range [][]string{{"-prio_speed", "1"}, nil} {
				with(nil, "", "[v]", func(bitrate, _ string) []string {
					return append([]string{"-c:v", "hevc_videotoolbox", "-b:v", bitrate}, speed...)
				})
			}
		case "nvenc":
			with(nil, "", "[v]", func(_, crf string) []string {
				return []string{"-c:v", "hevc_nvenc", "-gpu", hw.gpu, "-preset", envOr("NVENC_PRESET", "p5"),
					"-rc", "vbr", "-cq", envOr("NVENC_CQ", crf), "-b:v", "0"}
			})
		case "vaapi":
			with([]string{"-vaapi_device", hw.device}, ";[v]format=nv12,hwupload[vh]", "[vh]", func(_, crf string) []string {
				return []string{"-c:v", "hevc_vaapi", "-rc_mode", "CQP", "-qp", crf}
			})
		}
		with(nil, "", "[v]", func(_, crf string) []string {
			return []string{"-c:v", "libx265", "-preset", "ultrafast", "-crf", crf, "-x265-params", "log-level=error", "-pix_fmt", "yuv420p"}
		})
		for _, t := range try {
			pre, fc, label, enc := t("color=c=gray:s="+size+":r=20:d=1[v]", "20M", "20")
			args := append([]string{"-v", "error", "-nostdin"}, pre...)
			args = append(args, "-filter_complex", fc, "-map", label, "-frames:v", "1")
			args = append(append(args, enc...), "-f", "null", "-")
			if exec.Command("ffmpeg", args...).Run() == nil {
				logf("      video encoder for %s: %s", size, enc[1])
				return t
			}
		}
		return nil
	}))
	return find.(func() encodeArgs)()
}

// hwEncodeLabel names the encoder in the log, so "why is this slow" is
// answerable from the log rather than by guessing whether the GPU was used.
func hwEncodeLabel() string {
	if hw := hardwareEncoder(); hw.kind != "" {
		return hw.name
	}
	return "libx264 (CPU)"
}

// reportGPU prints what the renderer will actually use and why. "Is the GPU
// being used" should be answerable in one command rather than by reading a log
// mid-render and inferring.
func reportGPU() {
	fmt.Println("Comma Sync — video encoder report")
	fmt.Println()

	fmt.Printf("  platform:        %s\n", runtime.GOOS)
	if v := hwencMode(); v != "" {
		fmt.Printf("  HWENC:           %s (forced)\n", v)
	} else {
		fmt.Println("  HWENC:           unset (auto)")
	}

	// NVIDIA
	fmt.Println()
	fmt.Println("  NVIDIA / NVENC")
	if runtime.GOOS == "linux" {
		if nvidiaPresent() {
			fmt.Println("    driver:        loaded")
		} else {
			fmt.Println("    driver:        NOT LOADED — no /dev/nvidia* and no /proc/driver/nvidia/version")
			fmt.Println("                   (the encoder probe is skipped: with no driver, ffmpeg's CUDA")
			fmt.Println("                    loader takes ~28s to fail, and it would fail every time)")
		}
	}
	if out := nvidiaSMI("--query-gpu=index,name,driver_version"); out != "" {
		for line := range strings.Lines(out) {
			fmt.Printf("    card:          %s\n", strings.TrimSpace(line))
		}
	} else {
		fmt.Println("    nvidia-smi:    not available")
	}
	if name := chosenNvidia().Name; name != "" {
		fmt.Printf("    chosen:        %s (NVENC_GPU)\n", name)
	}
	if nvidiaPresent() {
		if probeNVENC() {
			fmt.Printf("    %s_nvenc:    WORKS\n", nvencCodec())
		} else {
			fmt.Printf("    %s_nvenc:    present in ffmpeg but the device rejected it\n", nvencCodec())
		}
	}

	// VAAPI
	fmt.Println()
	fmt.Println("  VAAPI (Intel/AMD)")
	if dev := renderNode(); dev != "" {
		fmt.Printf("    render node:   %s\n", dev)
		if probeVAAPI(dev) {
			fmt.Println("    h264_vaapi:    WORKS — but it is OPT-IN (HWENC=vaapi).")
			fmt.Println("                   VAAPI must hwupload every frame; on older Intel that")
			fmt.Println("                   costs more than the encode saves. Measured on this class")
			fmt.Println("                   of hardware: libx264 30s vs VAAPI 48s on the same render.")
		} else {
			fmt.Println("    h264_vaapi:    not usable")
		}
	} else {
		fmt.Println("    render node:   none found")
	}

	fmt.Println()
	fmt.Printf("  SELECTED:        %s\n", hwEncodeLabel())
	fmt.Println()
	fmt.Println("  Note: this affects the combined, 360/180 and vertical outputs only. The")
	fmt.Println("  road/wide/driver videos are a stream copy — no encoding happens, so")
	fmt.Println("  there is nothing there for any GPU to accelerate.")
}
