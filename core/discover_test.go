package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func lan(t *testing.T, cidr string) lanNet {
	t.Helper()
	ip, n, err := net.ParseCIDR(cidr)
	if err != nil {
		t.Fatal(err)
	}
	return lanNet{iface: "test0", local: ip.String(), net: n}
}

func TestNetsToScan(t *testing.T) {
	home, wide, hotel := lan(t, "10.1.2.7/24"), lan(t, "10.1.4.7/22"), lan(t, "10.9.9.7/24")
	small := lan(t, "10.1.2.130/28")
	cases := []struct {
		name          string
		nets          []lanNet
		known         []string
		all           bool
		scan, skipped int
	}{
		{"never found anywhere: search everything", []lanNet{home, hotel}, nil, false, 2, 0},
		{"only the known one", []lanNet{hotel, home}, []string{"10.1.2.0/24"}, false, 1, 1},
		{"nothing known here", []lanNet{hotel}, []string{"10.1.2.0/24"}, false, 0, 1},
		{"asked to search anyway", []lanNet{hotel}, []string{"10.1.2.0/24"}, true, 1, 0},
		{"comma remembered inside a wider home network", []lanNet{wide}, []string{"10.1.6.0/24"}, false, 1, 0},
		{"network smaller than a /24", []lanNet{small}, []string{"10.1.2.0/24"}, false, 1, 0},
		{"a damaged memory entry matches nothing", []lanNet{home}, []string{"junk"}, false, 0, 1},
	}
	for _, c := range cases {
		scan, skipped := netsToScan(c.nets, c.known, c.all)
		if len(scan) != c.scan || len(skipped) != c.skipped {
			t.Errorf("%s: scan %v, skipped %v", c.name, scan, skipped)
		}
	}
	if s := newNetworkNote([]lanNet{hotel}); !strings.Contains(s, "hasn't been found on this network before (10.9.9.0/24)") {
		t.Errorf("the apps look for this wording: %s", s)
	}
}

// commaLike is an SSH server on 127.0.0.1 that accepts key and answers every command.
func commaLike(t *testing.T, key ssh.PublicKey) int {
	t.Helper()
	_, hk, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(hk)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if bytes.Equal(k.Marshal(), key.Marshal()) {
			return nil, nil
		}
		return nil, errBusy
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					ch, rs, _ := nch.Accept()
					go func() {
						for r := range rs {
							r.Reply(true, nil)
							ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
							ch.Close()
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func sweepSetup(t *testing.T) (key ssh.PublicKey, here lanNet) {
	t.Helper()
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	t.Setenv("SSH_KEY", "/nonexistent/id")
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	serveAgent(t, k)
	here = lan(t, "127.0.0.5/29") // of these six addresses, 127.0.0.1 has the server
	return pubOf(k), here
}

// A sweep finds the comma, returns without waiting for the silent addresses, and keeps its
// login for the next dial.
func TestSweepFindsTheComma(t *testing.T) {
	key, here := sweepSetup(t)
	s := &commaSearch{port: commaLike(t, key)}
	began := time.Now()
	if ip := s.sweep(context.Background(), []lanNet{here}); ip != "127.0.0.1" {
		t.Fatalf("found %q", ip)
	}
	if took := time.Since(began); took > sweepWait*3/4 {
		t.Errorf("took %v", took)
	}
	c := takeVerified("127.0.0.1", s.port)
	if c == nil {
		t.Fatal("the login wasn't kept")
	}
	defer c.Close()
	if _, err := runCmd(c, "true"); err != nil {
		t.Fatalf("the kept login doesn't work: %v", err)
	}
}

// A device that turns our key down is counted, not mistaken for the comma.
func TestSweepCountsOtherDevices(t *testing.T) {
	_, here := sweepSetup(t)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	s := &commaSearch{port: commaLike(t, pubOf(other))}
	if ip := s.sweep(context.Background(), []lanNet{here}); ip != "" {
		t.Fatalf("found %q", ip)
	}
	if rejected, _ := s.result(); rejected != 1 {
		t.Fatalf("counted %d other devices", rejected)
	}
}

// Scanning again right away must not log in again to a device that said no, or it may
// block this computer. Once it accepts the key, it is found after a short while, and by
// name at once.
func TestRefusedLoginIsNotRepeated(t *testing.T) {
	_, here := sweepSetup(t)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	srv := newOfferServer(t, pubOf(other))
	_, port := srv.hostPort()
	scan := func() (rejected int) {
		s := &commaSearch{port: port}
		s.sweep(context.Background(), []lanNet{here})
		rejected, _ = s.result()
		return rejected
	}
	for i := range 3 {
		if n := scan(); n != 1 {
			t.Fatalf("scan %d counted %d devices", i, n)
		}
	}
	if n := len(srv.offeredFPs()); n != 1 {
		t.Fatalf("%d logins in three scans, want 1", n)
	}
	s := &commaSearch{port: port}
	if s.confirm("127.0.0.1", false); len(srv.offeredFPs()) != 2 {
		t.Fatal("a comma found by name must always be asked")
	}
	m := map[string]int64{}
	readCacheJSON(refusedCacheName, &m)
	for fp := range m {
		m[fp] -= int64(refusedFor.Seconds()) + 1
	}
	writeCacheJSON(refusedCacheName, m)
	if scan(); len(srv.offeredFPs()) != 3 {
		t.Fatal("not asked again after a while")
	}
}

// The comma can answer by name and by address at the same moment: one wins, and the other
// must not close the winner's login.
func TestOnlyOneAddressWins(t *testing.T) {
	key, _ := sweepSetup(t)
	s := &commaSearch{port: commaLike(t, key)}
	hosts := []string{"127.0.0.1", "localhost", "127.0.0.1", "localhost"}
	var mu sync.Mutex
	var winners []string
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := s.confirm(h, false); ok {
				mu.Lock()
				winners = append(winners, h)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatalf("winners: %v", winners)
	}
	c := takeVerified(winners[0], s.port)
	if c == nil {
		t.Fatal("the winner's login wasn't kept")
	}
	defer c.Close()
	if _, err := runCmd(c, "true"); err != nil {
		t.Fatalf("the winner's login was closed: %v", err)
	}
}

// While waiting for the comma to come home, a device that has taken over its address is
// asked once, not every few minutes.
func TestQuietCheckAsksAStrangerOnce(t *testing.T) {
	sweepSetup(t)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	srv := newOfferServer(t, pubOf(other))
	_, port := srv.hostPort()
	t.Setenv("REMOTE_PORT", strconv.Itoa(port))
	t.Setenv("COMMA_IP", "")
	t.Setenv("AUTO_DISCOVER", "0")
	t.Setenv("QUIET_CHECK", "1")
	t.Setenv("PATH", t.TempDir()) // no search by name
	cacheIP("127.0.0.1")
	for range 3 {
		if ip, err := discover(); err == nil {
			t.Fatalf("found %q", ip)
		}
	}
	if n := len(srv.offeredFPs()); n != 1 {
		t.Fatalf("%d logins in three checks, want 1", n)
	}
}

// The address the user gave is used when the comma is there. When it isn't, the search goes
// on, and what was wrong with the address comes first in the message.
func TestGivenAddress(t *testing.T) {
	key, _ := sweepSetup(t)
	good := commaLike(t, key)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	stranger := commaLike(t, pubOf(other))
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nobody := free.Addr().(*net.TCPAddr).Port
	free.Close()
	t.Setenv("AUTO_DISCOVER", "0")
	t.Setenv("PATH", t.TempDir()) // no search by name
	for _, c := range []struct {
		give string
		port int
		says string // "" = found
	}{
		{"127.0.0.1", good, ""},
		{" comma@127.0.0.1 ", good, ""},
		{"127.0.0.1", nobody, "nothing answered at 127.0.0.1, "},
		{"127.0.0.0", nobody, "127.0.0.0 stands for a whole network"},
		{"127.0.0.1", stranger, "the device at 127.0.0.1 didn't accept this computer's key"},
		{"192.168.1.50 please", good, "\"192.168.1.50 please\" can't be the comma's address"},
		{"-oProxyCommand", good, "\"-oProxyCommand\" can't be"},
	} {
		t.Setenv("ROOT", t.TempDir())
		t.Setenv("COMMA_IP", c.give)
		t.Setenv("REMOTE_PORT", strconv.Itoa(c.port))
		ip, err := discover()
		if c.says == "" {
			if ip != "127.0.0.1" || err != nil {
				t.Errorf("%q: %q, %v", c.give, ip, err)
			}
			if k := takeVerified(ip, c.port); k != nil {
				k.Close()
			}
		} else if err == nil || !strings.HasPrefix(err.Error(), c.says) || !strings.Contains(err.Error(), ". Searching for the comma didn't find it either: ") {
			t.Errorf("%q: %q, %v", c.give, ip, err)
		}
	}
}

// An address that is out of date must not keep the comma from being found.
func TestOldGivenAddressDoesNotStopTheSearch(t *testing.T) {
	key, _ := sweepSetup(t)
	t.Setenv("ROOT", t.TempDir())
	t.Setenv("COMMA_IP", "not a valid address")
	t.Setenv("AUTO_DISCOVER", "0")
	t.Setenv("REMOTE_PORT", strconv.Itoa(commaLike(t, key)))
	cacheIP("127.0.0.1")
	if ip, err := discover(); ip != "127.0.0.1" || err != nil {
		t.Fatalf("%q, %v", ip, err)
	}
}
