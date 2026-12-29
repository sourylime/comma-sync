package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// discoverMDNS finds the comma by name via mDNS — no subnet scan, gentle on weak
// WiFi, and it keeps working when the DHCP IP changes. The comma's avahi advertises
// an _ssh._tcp service named like "comma SSH - tizi - [comma-XXXX]". Returns its
// .local hostname, or "" if not found / no mDNS tool is available.
func discoverMDNS() string {
	if path, err := exec.LookPath("dns-sd"); err == nil { // macOS
		cmd := exec.Command(path, "-B", "_ssh._tcp", "local")
		stdout, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return ""
		}
		re := regexp.MustCompile(`\[(comma-[A-Za-z0-9]+)\]`)
		found := make(chan string, 1)
		go func() {
			sc := bufio.NewScanner(stdout)
			for sc.Scan() {
				if m := re.FindStringSubmatch(sc.Text()); m != nil {
					found <- m[1]
					return
				}
			}
			found <- ""
		}()
		var host string
		select {
		case host = <-found:
		case <-time.After(2 * time.Second):
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if host != "" {
			return host + ".local"
		}
	} else if path, err := exec.LookPath("avahi-browse"); err == nil { // Linux
		out, _ := exec.Command(path, "-rtp", "_ssh._tcp").Output()
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "=") && strings.Contains(strings.ToLower(line), "comma") {
				if f := strings.Split(line, ";"); len(f) >= 7 {
					return f[6]
				}
			}
		}
	}
	return ""
}

func portOpen(host string, port int, timeout time.Duration) bool {
	return portOpenCtx(context.Background(), host, port, timeout)
}

func portOpenCtx(ctx context.Context, host string, port int, timeout time.Duration) bool {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// commaSearch is one search for the comma. Several addresses are tried at once, and the
// first that turns out to be the comma wins; any other login is closed again, so it can't
// take the place of the winner's (see keepVerified).
type commaSearch struct {
	port       int
	mu         sync.Mutex
	won        bool
	rejected   int   // hosts with SSH that aren't, or can't be shown to be, the comma
	keyProblem error // a login that failed for want of a usable key, so the search can say so
	other      bool  // a comma that isn't one used before answered, and wasn't accepted
}

// confirm reports whether host is our device, by SSHing in and checking for openpilot, and
// if not, why. scan marks a host found by sweeping the network, which is offered only the
// comma's key (see dialAs). ok with an error of nil is given to one host only.
func (s *commaSearch) confirm(host string, scan bool) (bool, error) {
	c, err := dialAs(host, s.port, 6*time.Second, scan)
	if err != nil {
		if errors.Is(err, errNoUsableKey) {
			s.mu.Lock()
			s.keyProblem = err
			s.mu.Unlock()
		}
		return false, err
	}
	if _, err = runCmd(c, "test -d /data/openpilot"); err != nil {
		c.Close()
		return false, fmt.Errorf("SSH works but /data/openpilot isn't there")
	}
	// ACCEPT_COMMA=1 (the apps' "Use This Comma") is the user saying a new one is theirs.
	id := identityOf(c)
	if os.Getenv("ACCEPT_COMMA") != "1" && !loadCommaMemory().knows(id) {
		c.Close()
		s.mu.Lock()
		s.other = true
		s.mu.Unlock()
		return false, errOtherComma
	}
	s.mu.Lock()
	first := !s.won
	s.won = true
	s.mu.Unlock()
	if !first {
		c.Close()
		return false, errAlreadyFound
	}
	rememberComma(c, id)
	keepVerified(host, s.port, c) // the next dial to this address reuses this login
	return true, nil
}

func (s *commaSearch) sawOtherComma() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.other
}

var errAlreadyFound = errors.New("the comma was found at another address first")

func (s *commaSearch) result() (rejected int, keyProblem error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rejected, s.keyProblem
}

// keyRefused reports whether a login failed because the other side doesn't know our key.
func keyRefused(err error) bool {
	return err != nil && strings.Contains(err.Error(), "unable to authenticate")
}

// lanNet is one local network worth scanning: our own address on it, plus the subnet.
type lanNet struct {
	iface string
	local string
	net   *net.IPNet
}

func (l lanNet) String() string { return l.net.String() }

// virtualIface reports whether a name looks like a container/VPN/virtual link rather
// than a real LAN the comma could be on. Scanning those is pure waste (docker0 alone is
// a /16 of nothing).
func virtualIface(name string) bool {
	for _, p := range []string{
		"docker", "br-", "veth", "virbr", "vmnet", "vboxnet",
		"tailscale", "tun", "tap", "utun", "zt", "wg", "ham",
	} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// localNets returns every private IPv4 network this machine is actually on — not just
// the first one. A computer wired to one LAN while the comma sits on a separate WiFi is
// normal, and scanning only one interface would never find it. Networks wider than /22
// are narrowed to the /24 around our own address so a /16 isn't a 65k-host sweep.
func localNets() []lanNet {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []lanNet
	seen := map[string]bool{}
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 || virtualIface(ifi.Name) {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil || !ip4.IsPrivate() {
				continue
			}
			mask := ipnet.Mask
			if ones, bits := mask.Size(); bits == 32 && ones < 22 {
				mask = net.CIDRMask(24, 32) // keep the sweep sane
			}
			n := &net.IPNet{IP: ip4.Mask(mask), Mask: mask}
			if seen[n.String()] {
				continue
			}
			seen[n.String()] = true
			out = append(out, lanNet{iface: ifi.Name, local: ip4.String(), net: n})
		}
	}
	return out
}

// localIPv4 returns this machine's first private LAN IPv4.
func localIPv4() string {
	if nets := localNets(); len(nets) > 0 {
		return nets[0].local
	}
	return ""
}

// mdnsHeadStart is how long the comma gets to answer by name before the network is swept as
// well. A comma that answers at all usually does so at once, and then nothing is swept.
const mdnsHeadStart = 500 * time.Millisecond

// discover finds the comma's current IP: the address the user gave (COMMA_IP, the apps'
// Settings) and the cached one first (cheap), then by name, then by trying every address on
// the network. Caches and returns the winner. An address that turns out wrong doesn't end the
// search: a router can give the comma another one any day.
func discover() (string, error) {
	s := &commaSearch{port: commaPort()}
	quiet := os.Getenv("QUIET_CHECK") == "1"
	given := givenAddress()
	var wrong string
	if given != "" {
		if wrong = s.atGiven(given, quiet); wrong == "" {
			return given, nil
		}
		fmt.Fprintf(os.Stderr, "==> %s. Searching for the comma instead\n", wrong)
	}
	ip, err := s.search(given, quiet)
	// Nothing else turned out to be the comma, so say that one is there and why it wasn't used.
	if err != nil && s.sawOtherComma() {
		return ip, errOtherComma
	}
	if err != nil && wrong != "" {
		// The apps show what comes before ". Searching".
		err = fmt.Errorf("%s. Searching for the comma didn't find it either: %w", wrong, err)
	}
	return ip, err
}

// givenAddress is what the user entered as the comma's address, "" for nothing. It is often
// copied from an ssh command, user name included.
func givenAddress() string {
	a := strings.TrimSpace(os.Getenv("COMMA_IP"))
	return a[strings.LastIndex(a, "@")+1:]
}

var addressLike = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:%_-]*$`)

// atGiven tries the address the user gave and returns "" if the comma is there, or else what
// is wrong, in words that tell them what to do about it.
func (s *commaSearch) atGiven(host string, quiet bool) string {
	if !addressLike.MatchString(host) {
		return fmt.Sprintf("\"%s\" can't be the comma's address, which looks like 192.168.1.50", host)
	}
	if !portOpen(host, s.port, 2*time.Second) {
		if ip := net.ParseIP(host).To4(); ip != nil && ip[3] == 0 {
			return fmt.Sprintf("%s stands for a whole network, not one device. The comma's own address ends in another number", host)
		}
		return fmt.Sprintf("nothing answered at %s, the address you gave for the comma", host)
	}
	ok, why := s.confirm(host, quiet)
	switch {
	case ok:
		cacheIP(host)
		return ""
	case keyRefused(why):
		return fmt.Sprintf("the device at %s didn't accept this computer's key. If it is your comma, add the key to the "+
			"comma's GitHub account, then remove and re-enter the username on the comma", host)
	}
	return fmt.Sprintf("couldn't use the device at %s, the address you gave for the comma: %v", host, why)
}

// search looks for the comma everywhere but at tried, which didn't work. The apps look for
// the comma every few minutes while waiting for it to come home (quiet). Another device may
// have been given its address in the meantime, so that one is then treated like any other
// device on the network: offered the comma's key only, and not again for a while if it says no.
func (s *commaSearch) search(tried string, quiet bool) (string, error) {
	if b, err := os.ReadFile(ipCachePath()); err == nil {
		ip := strings.TrimSpace(string(b))
		if ip != "" && ip != tried && portOpen(ip, s.port, time.Second) {
			if ok, _ := s.confirm(ip, quiet); ok {
				cacheIP(ip)
				return ip, nil
			}
		}
	}

	// Preferred: mDNS by name — survives DHCP changes, and gentle on weak WiFi.
	scanStep("comma", 0, 0)
	named := make(chan string, 1)
	go func() { named <- discoverMDNS() }()

	// Sweep the networks the comma has been found on before — wired and wireless both.
	// They are often separate, with the comma on only one of them. One it has never been
	// found on (a hotel, an office) is left alone until the user asks for it.
	nets, skipped := netsToScan(localNets(), loadCommaMemory().Nets, os.Getenv("SCAN_NEW_NETWORKS") == "1")
	var noSweep error
	switch {
	case os.Getenv("AUTO_DISCOVER") == "0":
		// Skips the sweep (which can disrupt weak WiFi). Matches comma-sync.sh.
		noSweep = fmt.Errorf("comma not found (AUTO_DISCOVER off; set COMMA_IP or use mDNS)")
	case len(nets) == 0 && len(skipped) > 0:
		noSweep = errors.New(newNetworkNote(skipped))
	case len(nets) == 0:
		noSweep = fmt.Errorf("couldn't determine this machine's LAN address")
	}
	if noSweep != nil {
		if ip, err := s.byName(<-named); ip != "" || err != nil {
			return ip, err
		}
		return "", noSweep
	}
	select {
	case host := <-named:
		named = nil
		if ip, err := s.byName(host); ip != "" || err != nil {
			return ip, err
		}
	case <-time.After(mdnsHeadStart):
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	swept := make(chan string, 1)
	go func() { swept <- s.sweep(ctx, nets) }()
	for swept != nil || named != nil {
		select {
		case host := <-named:
			named = nil
			if ip, err := s.byName(host); ip != "" || err != nil {
				return ip, err
			}
		case ip := <-swept:
			swept = nil
			if ip != "" {
				cacheIP(ip)
				return ip, nil
			}
		}
	}

	var scanned []string
	for _, ln := range nets {
		scanned = append(scanned, ln.String())
	}
	also := ""
	if len(skipped) > 0 {
		also = ". Also, " + newNetworkNote(skipped)
	}
	rejected, keyProblem := s.result()
	if keyProblem != nil {
		return "", fmt.Errorf("couldn't log in to the comma: %v", keyProblem)
	}
	if rejected > 0 {
		// We did reach SSH hosts — say so, rather than just "no comma found" when the comma
		// may be sitting right there refusing our key.
		return "", fmt.Errorf("no comma found on %s. Other devices there that didn't let this computer in: %d. "+
			"If one of them is your comma, add this computer's key to the comma's GitHub account%s",
			strings.Join(scanned, ", "), rejected, also)
	}
	if tried == "" {
		also += ". If you know its address, enter it under Settings, Connection (or set COMMA_IP)"
	}
	return "", fmt.Errorf("no comma found on %s (is it powered on and on one of these networks?)%s",
		strings.Join(scanned, ", "), also)
}

// byName tries the host mDNS gave ("" = none did). An error means the comma is right there
// but can't be used, so there is no point in looking further.
func (s *commaSearch) byName(host string) (string, error) {
	if host == "" {
		return "", nil
	}
	ok, why := s.confirm(host, false)
	if ok {
		cacheIP(host)
		fmt.Fprintf(os.Stderr, "==> Comma found via mDNS (%s)\n", host)
		return host, nil
	}
	if keyRefused(why) {
		fmt.Fprintf(os.Stderr, "==> %s: %v\n", host, why)
		return "", errors.New("found your comma, but it didn't accept this computer's key. Add the key to the comma's " +
			"GitHub account, then remove and re-enter the username on the comma (Settings, Developer, SSH Keys)")
	}
	if errors.Is(why, errNoUsableKey) {
		return "", fmt.Errorf("found the comma (%s) but couldn't log in: %v", host, why)
	}
	return "", nil
}

// sweep looks for the comma at every address of nets, one network after the other, and
// returns the address it is at ("" = not found). Each host with its SSH port open is
// checked right away, while the rest are still being tried.
func (s *commaSearch) sweep(ctx context.Context, nets []lanNet) string {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	found := make(chan string, 1) // confirm says yes only once
	for _, ln := range nets {
		began := time.Now()
		fmt.Fprintf(os.Stderr, "==> Scanning %s on %s for the comma (port %d)...\n", ln.String(), ln.iface, s.port)
		var checks sync.WaitGroup
		scanSubnet(ctx, ln.net, s.port, func(ip string) {
			if ip == ln.local {
				return
			}
			checks.Add(1)
			go func() {
				defer checks.Done()
				ok, why := s.confirm(ip, true)
				if ok {
					found <- ip
					stop()
				} else if why != nil && !errors.Is(why, errNoUsableKey) && !errors.Is(why, errAlreadyFound) {
					// The details are for the log; the message only counts them.
					fmt.Fprintf(os.Stderr, "    %s has SSH but isn't confirmed as the comma: %v\n", ip, why)
					s.mu.Lock()
					s.rejected++
					s.mu.Unlock()
				}
			}()
		})
		checked := make(chan struct{})
		go func() { checks.Wait(); close(checked) }()
		select {
		case <-checked:
		case <-ctx.Done(): // found, here or by name: don't wait for the other devices
		}
		select {
		case ip := <-found:
			return ip
		default:
		}
		if ctx.Err() != nil {
			return ""
		}
		scanNote("%s searched in %.1fs", ln.String(), time.Since(began).Seconds())
	}
	return ""
}

// netsToScan splits the networks this computer is on into those to sweep and those left
// alone because the comma has never been found there. Before it has been found anywhere
// (known is empty) there is nothing to go by, so all of them are swept; all does the same
// on request (SCAN_NEW_NETWORKS=1, the apps' "Search This Network").
//
// A network is recognised by its address range, which is all there is to go by: another
// place that uses the same range counts as known. Hosts there are still offered only the
// comma's own key (see dialAs).
func netsToScan(nets []lanNet, known []string, all bool) (scan, skipped []lanNet) {
	if all || len(known) == 0 {
		return nets, nil
	}
	for _, ln := range nets {
		if knownNet(ln.net, known) {
			scan = append(scan, ln)
		} else {
			skipped = append(skipped, ln)
		}
	}
	return scan, skipped
}

// knownNet reports whether the comma has been found inside n. Networks are remembered as
// the /24 around the comma, while n is the whole network, which can be wider (a /22 is
// common at home) — so this asks whether they overlap, not whether they are equal.
func knownNet(n *net.IPNet, known []string) bool {
	for _, k := range known {
		if _, kn, err := net.ParseCIDR(k); err == nil && (n.Contains(kn.IP) || kn.Contains(n.IP)) {
			return true
		}
	}
	return false
}

// newNetworkNote says which networks weren't searched and how to search them. The apps
// look for "hasn't been found on this network before" to offer the search.
func newNetworkNote(skipped []lanNet) string {
	var names []string
	for _, ln := range skipped {
		names = append(names, ln.String())
	}
	return fmt.Sprintf("your comma hasn't been found on this network before (%s), so it wasn't searched. "+
		"To search it, click Search This Network in the app's list of drives, or set SCAN_NEW_NETWORKS=1", strings.Join(names, ", "))
}

// A sweep tries sweepWorkers addresses at once and gives each sweepWait to answer. Most are
// empty and take all of it, so the two set how long a sweep lasts: 4 s for a /22. With this
// many at once some devices need more than a second, so the wait isn't shorter.
const (
	sweepWorkers = 512
	sweepWait    = 2 * time.Second
)

// scanSubnet calls open for each host in n with the SSH port open, as they answer, until
// all have been tried or ctx ends. Works for any prefix, not just a /24 — a LAN handed out
// as a /22 is common.
func scanSubnet(ctx context.Context, n *net.IPNet, port int, open func(ip string)) {
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		done int
	)
	sem := make(chan struct{}, sweepWorkers)
	hosts := hostsIn(n)
	for _, ip := range hosts {
		sem <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			isOpen := portOpenCtx(ctx, ip, port, sweepWait)
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			if isOpen {
				open(ip)
			}
			done++
			scanStep("comma", done, len(hosts))
		}()
	}
	wg.Wait()
}

// hostsIn lists the usable host addresses in n (network and broadcast dropped).
func hostsIn(n *net.IPNet) []string {
	base := n.IP.Mask(n.Mask).To4()
	if base == nil {
		return nil
	}
	ones, bits := n.Mask.Size()
	if bits != 32 || ones > 30 {
		return nil
	}
	count := uint32(1) << uint(32-ones)
	start := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	out := make([]string, 0, count-2)
	for i := uint32(1); i < count-1; i++ {
		v := start + i
		out = append(out, fmt.Sprintf("%d.%d.%d.%d", byte(v>>24), byte(v>>16), byte(v>>8), byte(v)))
	}
	return out
}

func cacheIP(ip string) {
	_ = os.MkdirAll(rootDir(), 0o755)
	_ = os.WriteFile(ipCachePath(), []byte(ip), 0o644)
}
