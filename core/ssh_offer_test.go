package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// offerServer is an SSH server that accepts only `accept` and records every public key a
// client offered it.
type offerServer struct {
	addr    string
	mu      sync.Mutex
	offered []string
}

func newOfferServer(t *testing.T, accept ssh.PublicKey) *offerServer {
	t.Helper()
	os := &offerServer{}
	_, hpriv, _ := ed25519.GenerateKey(rand.Reader)
	hs, _ := ssh.NewSignerFromKey(hpriv)
	want := ssh.FingerprintSHA256(accept)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		fp := ssh.FingerprintSHA256(k)
		os.mu.Lock()
		os.offered = append(os.offered, fp)
		os.mu.Unlock()
		if fp == want {
			return nil, nil
		}
		return nil, errBusy // any error: not this key
	}}
	cfg.AddHostKey(hs)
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
				sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					nch.Reject(ssh.Prohibited, "no")
				}
			}()
		}
	}()
	os.addr = ln.Addr().String()
	return os
}

func (o *offerServer) hostPort() (string, int) {
	h, p, _ := net.SplitHostPort(o.addr)
	var port int
	for _, c := range p {
		port = port*10 + int(c-'0')
	}
	return h, port
}

func (o *offerServer) offeredFPs() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.offered...)
}

func pubOf(k ed25519.PrivateKey) ssh.PublicKey {
	s, _ := ssh.NewSignerFromKey(k)
	return s.PublicKey()
}

// A host found by sweeping the network must be offered only the comma's key — not every
// key in the agent.
func TestScanOffersOnlyTheCommaKey(t *testing.T) {
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	comma := writeKey(t, "secret") // the comma's key: passphrase-protected, held by the agent
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	serveAgent(t, other, comma)
	// Its .pub sits next to it, as ssh-keygen leaves it.
	writePub(t, comma)

	stranger := newOfferServer(t, pubOf(other)) // would accept the OTHER key
	h, p := stranger.hostPort()
	if c, err := dialAs(h, p, 3*time.Second, true); err == nil {
		c.Close()
		t.Fatal("a scanned stranger got in with a key that isn't the comma's")
	}
	for _, fp := range stranger.offeredFPs() {
		if fp == ssh.FingerprintSHA256(pubOf(other)) {
			t.Fatal("the agent's other key was offered to a scanned host")
		}
	}
}

// The comma's accepted key is remembered, and later only that key is offered — even with
// no key file at all.
func TestAcceptedKeyIsRememberedAndPreferred(t *testing.T) {
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	t.Setenv("SSH_KEY", "/nonexistent/id")
	_, a, _ := ed25519.GenerateKey(rand.Reader)
	_, b, _ := ed25519.GenerateKey(rand.Reader)
	serveAgent(t, a, b)

	srv := newOfferServer(t, pubOf(b))
	h, p := srv.hostPort()
	c, err := dialAs(h, p, 3*time.Second, false) // nothing known yet: every key is tried
	if err != nil {
		t.Fatal(err)
	}
	v, _ := connInfos.Load(c)
	info := v.(connInfo)
	if info.keyFP != ssh.FingerprintSHA256(pubOf(b)) {
		t.Fatalf("recorded %q as the accepted key", info.keyFP)
	}
	writeCacheJSON(commaMemoryName, commaMemory{KeyFP: info.keyFP, HostFP: info.hostFP})
	c.Close()

	srv2 := newOfferServer(t, pubOf(b))
	h2, p2 := srv2.hostPort()
	c2, err := dialAs(h2, p2, 3*time.Second, true)
	if err != nil {
		t.Fatal(err)
	}
	c2.Close()
	for _, fp := range srv2.offeredFPs() {
		if fp != ssh.FingerprintSHA256(pubOf(b)) {
			t.Fatal("a key other than the remembered one was offered")
		}
	}
}

// A comma (not a scanned host) whose authorized key changed still connects: the
// remembered key is turned down, and every key is tried once.
func TestKnownCommaFallsBackToEveryKey(t *testing.T) {
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	t.Setenv("SSH_KEY", "/nonexistent/id")
	_, a, _ := ed25519.GenerateKey(rand.Reader)
	_, b, _ := ed25519.GenerateKey(rand.Reader)
	serveAgent(t, a, b)
	writeCacheJSON(commaMemoryName, commaMemory{KeyFP: ssh.FingerprintSHA256(pubOf(a))})

	srv := newOfferServer(t, pubOf(b))
	h, p := srv.hostPort()
	c, err := dialAs(h, p, 3*time.Second, false)
	if err != nil {
		t.Fatalf("a known comma that now wants another key couldn't connect: %v", err)
	}
	c.Close()
	// And a scanned host gets no such second chance.
	if c, err := dialAs(h, p, 3*time.Second, true); err == nil {
		c.Close()
		t.Fatal("a scanned host was retried with every key")
	}
}

// RSA keys must still sign with rsa-sha2 through the recording wrapper.
func TestRecordingSignerKeepsAlgorithms(t *testing.T) {
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	s, _ := ssh.NewSignerFromKey(k)
	marked := false
	w := recordingSigner(s, func() { marked = true })
	if _, ok := s.(ssh.AlgorithmSigner); ok {
		if _, ok := w.(ssh.AlgorithmSigner); !ok {
			t.Fatal("wrapper lost AlgorithmSigner")
		}
	}
	if _, err := w.Sign(rand.Reader, []byte("x")); err != nil || !marked {
		t.Fatal("wrapper didn't sign or didn't record it")
	}
}
