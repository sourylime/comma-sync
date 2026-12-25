package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func installedAs(app string) (kind, target string, err error) {
	if app == "" || !fileExists(app) {
		return "", "", errors.New("the app couldn't be found")
	}
	if fileExists(filepath.Join(filepath.Dir(app), "uninstall.exe")) {
		return "setup", app, nil
	}
	for _, v := range []string{"ProgramFiles", "ProgramW6432"} {
		if dir := os.Getenv(v); dir != "" && strings.HasPrefix(strings.ToLower(app), strings.ToLower(dir)+`\`) {
			return "msi", app, nil
		}
	}
	return "", "", errors.New("this copy wasn't installed with one of the installers")
}

// prepareUpdate: the installer does the rest once the app has closed. It gets a name that
// update-finish can find again.
func prepareUpdate(kind, file, _, _, _ string) error {
	return os.Rename(file, installerFile(kind))
}

func installerFile(kind string) string {
	if kind == "msi" {
		return filepath.Join(updateDir(), "installer.msi")
	}
	return filepath.Join(updateDir(), "installer.exe")
}

// finishUpdate runs the installer, which shows how far it is and asks nothing. It opens the
// app when it's done.
func finishUpdate(kind, target string) error {
	cmd := exec.Command(installerFile(kind), "/P", "/R", "/UPDATE")
	if kind == "msi" {
		cmd = exec.Command("msiexec", "/i", installerFile(kind), "/passive", "AUTOLAUNCHAPP=True")
	}
	if err := cmd.Run(); err != nil {
		// It was cancelled or failed; the old version is still there.
		again := exec.Command(target)
		detach(again)
		return errors.Join(err, again.Start())
	}
	return nil
}

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}

func waitForExit(pid int, limit time.Duration) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return true // gone already
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, uint32(limit.Milliseconds()))
	return err == nil && ev == windows.WAIT_OBJECT_0
}
