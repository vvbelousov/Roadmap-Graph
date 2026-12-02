package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTrackerFullLinkReadsBoundConcurrency(t *testing.T) {
	c, f, cfg := trackerSetup(t)
	const count = 8
	for i := 1; i <= count; i++ {
		f.add(fmt.Sprint(i), "Fixture")
	}
	importTracker(t, c)
	entered := make(chan struct{}, count)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var active, peak atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/links/_list") {
			n := active.Add(1)
			defer active.Add(-1)
			for current := peak.Load(); n > current && !peak.CompareAndSwap(current, n); current = peak.Load() {
			}
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		f.serve(w, r)
	}))
	t.Cleanup(remote.Close)
	c.s.tracker.origin = remote.URL
	done := make(chan struct{})
	var syncErr error
	go func() {
		defer close(done)
		syncErr = c.s.syncTracker(context.Background(), cfg)
	}()
	for range trackerLinkReadWorkers {
		awaitTracker(t, entered)
	}
	unblock()
	awaitTracker(t, done)
	if syncErr != nil || peak.Load() != trackerLinkReadWorkers || len(entered) != count-trackerLinkReadWorkers {
		t.Fatalf("unexpected full link read: error=%v peak=%d remaining requests=%d", syncErr, peak.Load(), len(entered))
	}
}

func TestTrackerFullLinkReadsStopForConnectionCooldown(t *testing.T) {
	c, f, cfg := trackerSetup(t)
	for i := 1; i <= 8; i++ {
		f.add(fmt.Sprint(i), "Fixture")
	}
	importTracker(t, c)
	var requests atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/links/_list") {
			f.serve(w, r)
			return
		}
		if requests.Add(1) == 1 {
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(429)
			return
		}
		// Consume the request body so HTTP/1 observes a client disconnect.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(remote.Close)
	c.s.tracker.origin = remote.URL
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.s.syncTracker(ctx, cfg); httpCode(err) != 429 {
		t.Fatalf("expected the first issue's 429, got %v", err)
	}
	first := requests.Load()
	if first < 1 || first > trackerLinkReadWorkers {
		t.Fatalf("unexpected number of requests after throttling: %d", first)
	}
	var next int64
	if err := c.s.db.QueryRow("SELECT next_attempt FROM tracker_retry WHERE id='tracker'").Scan(&next); err != nil || next <= time.Now().Unix() {
		t.Fatalf("connection cooldown was not persisted: %d, %v", next, err)
	}
	if err := c.s.syncTracker(context.Background(), cfg); err == nil || requests.Load() != first {
		t.Fatalf("another sync hit a throttled connection: %v", err)
	}
}
