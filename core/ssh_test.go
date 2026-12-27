package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// writeKey writes an ed25519 key, optionally passphrase-protected, and returns its key.
func writeKey(t *testing.T, passphrase string) ed25519.PrivateKey {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	var blk *pem.Block
	var err error
	if passphrase == "" {
		blk, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		blk, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "id")
	os.WriteFile(p, pem.EncodeToMemory(blk), 0o600)
	t.Setenv("SSH_KEY", p)
	return priv
}

// Tests must never load the user's real keychain keys into anything.
func init() { keychainLoader = func() {} }

// serveAgent runs an in-process SSH agent holding keys and points SSH_AUTH_SOCK at it.
// The socket lives in a short /tmp path: unix socket paths are limited to ~104 bytes.
func serveAgent(t *testing.T, keys ...ed25519.PrivateKey) {
	t.Helper()
	tmp := "/tmp"
	if runtime.GOOS == "windows" {
		tmp = ""
	}
	dir, err := os.MkdirTemp(tmp, "ag")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	kr := agent.NewKeyring()
	for _, k := range keys {
		kr.Add(agent.AddedKey{PrivateKey: k})
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go agent.ServeAgent(kr, c)
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)
}

func TestKeySignersPlainKeyFile(t *testing.T) {
	writeKey(t, "")
	t.Setenv("SSH_AUTH_SOCK", "")
	s, done, err := keySigners()
	defer done()
	if err != nil || len(s) != 1 {
		t.Fatalf("plain key: %d signers, %v", len(s), err)
	}
}

// The failure that made a reachable comma look offline: the key gained a passphrase.
func TestKeySignersPassphraseKeyUsesAgent(t *testing.T) {
	priv := writeKey(t, "secret")
	serveAgent(t, priv)
	s, done, err := keySigners()
	defer done()
	if err != nil || len(s) != 1 {
		t.Fatalf("passphrase key held by the agent: %d signers, %v", len(s), err)
	}
	want, _ := ssh.NewSignerFromKey(priv)
	if string(s[0].PublicKey().Marshal()) != string(want.PublicKey().Marshal()) {
		t.Fatal("the agent's key was not the one offered")
	}
}

func TestKeySignersPassphraseKeyNoAgentSaysWhy(t *testing.T) {
	writeKey(t, "secret")
	serveAgent(t) // an agent, but empty
	_, done, err := keySigners()
	defer done()
	if !errors.Is(err, errNoUsableKey) || !strings.Contains(err.Error(), "passphrase") || !strings.Contains(err.Error(), "ssh-add") {
		t.Fatalf("want a clear 'passphrase, load it into the agent' error, got %v", err)
	}
}

// End to end: a passphrase-protected key, held by the agent, logs in to the stand-in comma.
func TestDialWithAgentKey(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	priv := writeKey(t, "secret") // after newFakeComma, which sets its own SSH_KEY
	serveAgent(t, priv)
	c := fc.dialT()
	c.Close()
}

// writePub writes the .pub next to SSH_KEY for k, as ssh-keygen does.
func writePub(t *testing.T, k ed25519.PrivateKey) {
	t.Helper()
	s, _ := ssh.NewSignerFromKey(k)
	os.WriteFile(os.Getenv("SSH_KEY")+".pub", ssh.MarshalAuthorizedKey(s.PublicKey()), 0o644)
}

// A device that accepts the connection and then says nothing must not hold up a search.
func TestSilentDeviceIsGivenUpOn(t *testing.T) {
	writeKey(t, "")
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("COMMA_SYNC_CACHE_DIR", t.TempDir())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	for _, scan := range []bool{true, false} {
		done := make(chan error, 1)
		began := time.Now()
		go func() {
			c, err := dialAs("127.0.0.1", ln.Addr().(*net.TCPAddr).Port, 500*time.Millisecond, scan)
			if c != nil {
				c.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("scan %v: %v", scan, err)
			}
			if d := time.Since(began); d > 3*time.Second {
				t.Errorf("scan %v: it took %s", scan, d)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("scan %v: still waiting", scan)
		}
	}
}

// The time limit is for the login only: a connection that is used afterwards keeps going.
func TestLoginLimitEndsWithTheLogin(t *testing.T) {
	fc := newFakeComma(t, testRoute)
	h, p := fc.hostPort()
	c, err := dial(h, p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	time.Sleep(1300 * time.Millisecond)
	if !alive(c) {
		t.Fatal("the connection was cut by the login's time limit")
	}
}
