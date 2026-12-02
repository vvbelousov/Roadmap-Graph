package server

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTrackerMilestoneSyncWhileFullSyncReadsLinks(t *testing.T) {
	c, f, cfg := trackerSetup(t)
	f.add("1", "First")
	f.add("2", "Second")
	importTracker(t, c)
	m := localByExternal(t, c.s, "2")
	path := "/api/tracker/milestones/" + m.ID + "/sync"
	entered, release := f.barrier(t, "POST", "/v3/issues/1/links/_list")
	fullDone := make(chan struct{})
	go func() {
		defer close(fullDone)
		_ = c.s.syncTracker(context.Background(), cfg)
	}()
	awaitTracker(t, entered)

	f.mu.Lock()
	f.issues["2"]["summary"] = "Changed in Tracker"
	f.requests = nil
	f.mu.Unlock()
	manualDone := make(chan struct{})
	var status int
	var body []byte
	go func() {
		defer close(manualDone)
		status, body = c.call("POST", path, "{}")
	}()
	awaitTracker(t, manualDone)
	if status != 200 || !strings.Contains(string(body), "synchronized") {
		t.Fatalf("milestone sync returned %d: %s", status, body)
	}
	if got := localByExternal(t, c.s, "2").Title; got != "Changed in Tracker" {
		t.Fatalf("milestone did not refresh before the full pass released: %q", got)
	}
	f.mu.Lock()
	var requests []string
	for _, request := range f.requests {
		if !strings.HasSuffix(request, "/links/_list") {
			requests = append(requests, request)
		}
	}
	f.mu.Unlock()
	if len(requests) != 1 || requests[0] != "GET /v3/issues/2" {
		t.Fatalf("expected a single targeted request, got %v", requests)
	}
	close(release)
	awaitTracker(t, fullDone)
}

func TestTrackerMilestoneSyncSharesIssueLockAndCooldown(t *testing.T) {
	c, f, _ := trackerSetup(t)
	f.add("1", "First")
	importTracker(t, c)
	m := localByExternal(t, c.s, "1")
	path := "/api/tracker/milestones/" + m.ID + "/sync"

	editTrackerTitle(c, m.ID, "Local")
	entered, release := f.barrier(t, "PATCH", "/v3/issues/1")
	done := outgoing(t, c.s)
	awaitTracker(t, entered)
	f.resetRequests()
	c.expect("POST", path, "{}", 409)
	f.mu.Lock()
	n := len(f.requests)
	f.mu.Unlock()
	if n != 0 {
		t.Fatal("sent a request for an issue already being written")
	}
	close(release)
	awaitTracker(t, done)

	f.resetRequests()
	if _, err := c.s.db.Exec("INSERT INTO tracker_retry VALUES('tracker',?)", time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", path, strings.NewReader("{}"))
	req.Header.Set("Cookie", c.cookie)
	req.Header.Set("X-CSRF-Token", c.csrf)
	w := httptest.NewRecorder()
	c.s.ServeHTTP(w, req)
	delay, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != 429 || err != nil || delay < 1 || delay > 60 {
		t.Fatalf("expected 429 with the shared remaining cooldown, got %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	if len(f.requests) != 0 {
		t.Fatalf("sent requests during shared cooldown: %v", f.requests)
	}
}

func TestTrackerMilestoneSyncQuerySelectionPullsWithoutUpload(t *testing.T) {
	c, f, cfg := trackerSetup(t)
	f.add("1", "First")
	importTracker(t, c)
	m := localByExternal(t, c.s, "1")
	cfg.Selections[0].Queue = ""
	cfg.Selections[0].Query = "Queue: CORE"
	saveTestTracker(c, cfg, 200)
	editTrackerTitle(c, m.ID, "Local")
	f.issues["1"]["description"] = "Remote change"
	f.resetRequests()

	c.expect("POST", "/api/tracker/milestones/"+m.ID+"/sync", "{}", 200)
	got := localByExternal(t, c.s, "1")
	if got.Title != "Local" || got.Description != "Remote change" || f.issues["1"]["summary"] != "First" {
		t.Fatalf("unexpected reconciliation on a query selection: %+v", got)
	}
	if len(f.requests) != 1 || f.requests[0] != "GET /v3/issues/1" {
		t.Fatalf("expected a single read for query-only membership, got %v", f.requests)
	}
}
