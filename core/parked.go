package main

import (
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Connections that are done with one drive wait here for the next one. Logging in again takes the
// comma, busy with openpilot, about a second each time, and a drive uses several connections.
// They are only kept while more drives are to be downloaded in this run (keepConns).
var parked struct {
	mu   sync.Mutex
	keep bool
	idle []*ssh.Client
}

// keepConns says whether more downloads follow the one about to start.
func keepConns(more bool) {
	parked.mu.Lock()
	defer parked.mu.Unlock()
	parked.keep = more
}

// closeParked closes the ones that wait: the downloads are over.
func closeParked() {
	parked.mu.Lock()
	defer parked.mu.Unlock()
	parked.keep = false
	for _, c := range parked.idle {
		c.Close()
	}
	parked.idle = nil
}

// parkConn takes over a connection whose work went well.
func parkConn(c *ssh.Client) {
	parked.mu.Lock()
	defer parked.mu.Unlock()
	if !parked.keep {
		c.Close()
		return
	}
	parked.idle = append(parked.idle, c)
}

// dialOrParked gives a connection to the comma: one that waits, if it still answers, or a new one.
func dialOrParked(host string, port int, timeout time.Duration) (*ssh.Client, error) {
	addr := hostAddr(host, port)
	for {
		c := takeParked(addr)
		if c == nil {
			return dial(host, port, timeout)
		}
		if answers(c, 3*time.Second) {
			return c, nil
		}
		c.Close()
	}
}

func takeParked(addr string) *ssh.Client {
	parked.mu.Lock()
	defer parked.mu.Unlock()
	for i := len(parked.idle) - 1; i >= 0; i-- {
		c := parked.idle[i]
		if v, ok := connInfos.Load(c); ok && v.(connInfo).addr == addr {
			parked.idle = append(parked.idle[:i], parked.idle[i+1:]...)
			return c
		}
	}
	return nil
}
