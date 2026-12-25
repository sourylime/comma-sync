package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// How this computer reaches the comma, said once per run ("link" event, plus a log line).
// On Wi-Fi the transfer crosses two wireless hops (comma -> router -> computer); with the
// computer on Ethernet to the same router it crosses one, which is the remaining speed-up
// the measurements point to. The apps turn a Wi-Fi link into a tip.
var linkOnce sync.Once

func reportLink(c *ssh.Client) {
	linkOnce.Do(func() {
		la, ok := c.LocalAddr().(*net.TCPAddr)
		if !ok || la.IP.IsLoopback() {
			return // the USB tunnel, or not TCP: nothing useful to say
		}
		iface := ifaceFor(la.IP)
		if iface == "" {
			return
		}
		kind, name := "wired", "a wired connection ("+iface+")"
		if isWiFi(iface) {
			kind, name = "wifi", "Wi-Fi ("+iface+")"
		}
		logf("      connected to the comma over %s", name)
		emit(ProgressEvent{Type: "link", Phase: kind, Message: name})
	})
}

// ifaceFor names the interface that owns a local address.
func ifaceFor(ip net.IP) string {
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, ifi := range ifs {
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
				return ifi.Name
			}
		}
	}
	return ""
}

// isWiFi reports whether an interface is a wireless one.
func isWiFi(iface string) bool {
	switch runtime.GOOS {
	case "darwin":
		// "Hardware Port: Wi-Fi" is followed by "Device: enN".
		out, err := exec.Command("networksetup", "-listallhardwareports").Output()
		if err != nil {
			return false
		}
		wifi := false
		for _, l := range strings.Split(string(out), "\n") {
			l = strings.TrimSpace(l)
			if v, ok := strings.CutPrefix(l, "Hardware Port: "); ok {
				wifi = v == "Wi-Fi" || v == "AirPort"
			} else if v, ok := strings.CutPrefix(l, "Device: "); ok && v == iface {
				return wifi
			}
		}
	case "linux":
		if _, err := os.Stat(filepath.Join("/sys/class/net", iface, "wireless")); err == nil {
			return true
		}
		if _, err := os.Stat(filepath.Join("/sys/class/net", iface, "phy80211")); err == nil {
			return true
		}
	case "windows":
		// Windows names the interfaces for people: "Wi-Fi", "Wi-Fi 2", "Ethernet".
		n := strings.ToLower(iface)
		return strings.Contains(n, "wi-fi") || strings.Contains(n, "wifi") || strings.Contains(n, "wireless") || strings.Contains(n, "wlan")
	}
	return false
}
