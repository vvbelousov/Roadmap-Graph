package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTrackerAttachOrphanToReplacementMilestone(t *testing.T) {
	c, f, cfg := trackerSetup(t)
	f.add("1", "Tracker title")
	importTracker(t, c)
	old := localByExternal(t, c.s, "1")
	g, _ := c.s.graph()
	replacement := milestone(c, g.Projects[0], "Local title", "2027-03-01")
	prerequisite := milestone(c, g.Projects[0], "Local prerequisite", "2027-02-01")
	replacementEdge := edge(c, prerequisite, replacement, "requires", 201)
	path := "/api/tracker/milestones/" + replacement.ID + "/link"

	c.expect("POST", path, `{"issue":"https://other.example/CORE-1"}`, 422)
	c.expect("POST", path, `{"issue":"CORE-999"}`, 404)
	c.expect("POST", path, `{"issue":"core-1"}`, 409)
	c.expect("DELETE", "/api/milestones/"+old.ID, "", 204)
	f.requests = nil

	c.expect("POST", path, `{"issue":"https://tracker.yandex.ru/CORE-1?from=roadmap"}`, 200)
	if len(f.requests) != 1 || f.requests[0] != "GET /v3/issues/CORE-1" {
		t.Fatalf("expected a single read-only lookup, got %v", f.requests)
	}
	assertTrackerBinding(t, c.s, replacement.ID, "pending_reconcile", false)
	m := localByExternal(t, c.s, "1")
	if m.Title != replacement.Title || m.ExternalURL != trackerURL("CORE-1") {
		t.Fatalf("expected original local data with a canonical URL, got %+v", m)
	}
	syncOK(t, c.s, cfg)
	assertTrackerBinding(t, c.s, replacement.ID, "synchronized", false)
	m = localByExternal(t, c.s, "1")
	if m.Title != "Tracker title" || m.PlannedDate != "2027-02-01" {
		t.Fatalf("expected first sync to pull mapped fields, got %+v", m)
	}
	g, _ = c.s.graph()
	if len(g.Milestones) != 2 || len(g.Dependencies) != 1 || g.Dependencies[0].ID != replacementEdge.ID {
		t.Fatalf("expected the replacement milestone and its dependency to remain, got %+v", g)
	}
	for _, req := range f.requests {
		if strings.HasPrefix(req, "PATCH ") || req == "POST /v3/issues" {
			t.Fatalf("unexpected Tracker write: %s", req)
		}
	}
}

func TestTrackerAttachPreviouslyUntrackedIssue(t *testing.T) {
	c, f, _ := trackerSetup(t)
	f.add("1", "Tracker title")
	g, _ := c.s.graph()
	first := milestone(c, g.Projects[0], "First", "2027-02-01")
	second := milestone(c, g.Projects[0], "Second", "2027-02-01")
	c.expect("POST", "/api/tracker/milestones/"+first.ID+"/link", `{"issue":"  core-1  "}`, 200)
	assertTrackerBinding(t, c.s, first.ID, "pending_reconcile", false)
	c.expect("POST", "/api/tracker/milestones/"+second.ID+"/link", `{"issue":"CORE-1"}`, 409)
	var p TrackerPreview
	if err := json.Unmarshal(c.expect("POST", projectTrackerPath(c, "preview"), "{}", 200), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 0 {
		t.Fatalf("linked issue must not be duplicated by import: %+v", p.Items)
	}
}

func TestTrackerAttachPreservesConfirmedPublicationIdentity(t *testing.T) {
	c, f, cfg := trackerSetup(t)
	g, _ := c.s.graph()
	old := milestone(c, g.Projects[0], "Publish once", "2027-02-01")
	c.expect("POST", "/api/tracker/milestones/"+old.ID+"/publish", `{"selection_id":"core-selection"}`, 202)
	syncOK(t, c.s, cfg)
	c.expect("DELETE", "/api/milestones/"+old.ID, "", 204)
	replacement := milestone(c, g.Projects[0], "Replacement", "2027-02-01")
	c.expect("POST", "/api/tracker/milestones/"+replacement.ID+"/link", `{"issue":"CORE-1"}`, 200)
	var local, state string
	if err := c.s.db.QueryRow("SELECT local_id,state FROM tracker_publications WHERE external_id='1'").Scan(&local, &state); err != nil {
		t.Fatal(err)
	}
	if local != replacement.ID || state != "bound" || f.creates != 1 {
		t.Fatalf("expected original publication on replacement, got local=%s state=%s creates=%d", local, state, f.creates)
	}
}
