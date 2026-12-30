package main

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/michaelwinser/lumix-gh3-remote/lumix"
	"github.com/michaelwinser/lumix-gh3-remote/lumix/fakecam"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (s *server) snapshot() (connected, gaveUp bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connected, s.gaveUp
}

// An absent camera is tried a few times and then left alone until asked.
func TestGivesUpOnAbsentCameraUntilRetry(t *testing.T) {
	// A port with nothing listening.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	host := ln.Addr().String()
	ln.Close()

	cam := lumix.New(host)
	var requests atomic.Int32
	cam.Log = func(string, ...any) {}
	cam.HTTP.Transport = countingTransport{&requests}
	s := newServer(cam, 0)
	s.retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.connectLoop(ctx)

	waitFor(t, "giving up", func() bool { _, g := s.snapshot(); return g })
	n := requests.Load()
	if n != 3 {
		t.Errorf("made %d connection attempts before giving up; want 3", n)
	}
	time.Sleep(50 * time.Millisecond)
	if got := requests.Load(); got != n {
		t.Errorf("kept trying after giving up: %d more requests", got-n)
	}

	s.retry()
	waitFor(t, "a new round of attempts", func() bool { return requests.Load() >= n+3 })
}

// A camera that goes away is noticed without any browser polling, and one
// that comes back is picked up on retry.
func TestNoticesLossAndReconnects(t *testing.T) {
	fake := fakecam.Start()
	cam := lumix.New(fake.Host)
	s := newServer(cam, 0)
	s.retryDelays = []time.Duration{time.Millisecond}
	s.healthEvery = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.connectLoop(ctx)

	waitFor(t, "connection", func() bool { c, _ := s.snapshot(); return c })
	fake.Close()
	waitFor(t, "loss to be noticed and retries to end", func() bool { c, g := s.snapshot(); return !c && g })

	// Bring a camera back on the same address.
	back := fakecam.StartAt(fake.Host)
	defer back.Close()
	s.retry()
	waitFor(t, "reconnection", func() bool { c, _ := s.snapshot(); return c })
}

type countingTransport struct{ n *atomic.Int32 }

func (c countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return http.DefaultTransport.RoundTrip(r)
}
