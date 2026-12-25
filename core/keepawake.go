package main

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
)

// keepAwake holds an OS assertion that stops the machine from idle-sleeping for the
// lifetime of a sync/stitch. A long drive can take a while to stitch, and if the Mac
// idle-sleeps part way through, ffmpeg is killed and leaves half-written, unplayable
// MP4s (no moov atom). On macOS this runs `caffeinate -i -m -w <pid>`, which releases
// on its own when this process exits. Returns a stop func (safe to call always); it's
// a no-op if caffeinate isn't available.
//
// On Linux the same is done with a logind inhibitor (elogind-inhibit or systemd-inhibit,
// whichever this system runs) holding "sleep:idle" for as long as this process lives:
// the held command is `tail --pid` on us, so it lets go even if we are killed.
func keepAwake() func() {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		path, err := exec.LookPath("caffeinate")
		if err != nil {
			return func() {}
		}
		cmd = exec.Command(path, "-i", "-m", "-w", strconv.Itoa(os.Getpid()))
	case "linux":
		for _, name := range []string{"elogind-inhibit", "systemd-inhibit"} {
			if path, err := exec.LookPath(name); err == nil {
				cmd = exec.Command(path, "--what=sleep:idle", "--who=Comma Sync",
					"--why=Transferring and stitching drives", "--mode=block",
					"tail", "--pid="+strconv.Itoa(os.Getpid()), "-f", "/dev/null")
				break
			}
		}
		if cmd == nil {
			return func() {}
		}
	default:
		return keepAwakeNative()
	}
	if err := cmd.Start(); err != nil {
		return func() {}
	}
	return func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}
