package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestScenarioPreviewStaleAndAtomicApply(t *testing.T) {
	c, _ := setup(t)
	p := project(c)
	a := milestone(c, p, "A", "2027-03-10")
	b := milestone(c, p, "B", "2027-03-05")
	d := milestone(c, p, "C", "2027-03-08")
	edge(c, a, b, "requires", 201)
	edge(c, b, d, "requires", 201)
	draft := scenarioInput{Name: "March release", Changes: []scenarioChange{{a.ID, "2027-03-01"}, {b.ID, "2027-03-12"}}}
	preview := func() scenarioReview {
		t.Helper()
		var result scenarioReview
		if err := json.Unmarshal(c.expect("POST", "/api/scenarios/preview", jsonText(draft), 200), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Added) != 1 || result.Added[0].DependentID != d.ID || len(result.Cleared) != 1 || result.Cleared[0].DependentID != b.ID {
			t.Fatalf("wrong conflict comparison: %+v", result)
		}
		return result
	}
	assertUnchanged := func() {
		t.Helper()
		graph, err := c.s.graph()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range graph.Milestones {
			if (m.ID == a.ID && m.PlannedDate != a.PlannedDate) || (m.ID == b.ID && m.PlannedDate != b.PlannedDate) {
				t.Fatalf("partial scenario write: %+v", m)
			}
		}
	}
	draft.Token = preview().Token
	assertUnchanged()
	c.expect("PATCH", "/api/milestones/"+d.ID, `{"title":"Updated C"}`, 200)
	c.expect("POST", "/api/scenarios/apply", jsonText(draft), 409)
	assertUnchanged()
	draft.Token = preview().Token
	if _, err := c.s.db.Exec(`CREATE TRIGGER reject_test_date BEFORE UPDATE OF planned_date ON milestones
		WHEN NEW.planned_date='2027-03-12' BEGIN SELECT RAISE(ABORT,'test rejected date'); END;`); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.call("POST", "/api/scenarios/apply", jsonText(draft)); status < 400 {
		t.Fatal("partial transaction accepted")
	}
	assertUnchanged()
	if _, err := c.s.db.Exec("DROP TRIGGER reject_test_date"); err != nil {
		t.Fatal(err)
	}
	c.expect("POST", "/api/scenarios/apply", jsonText(draft), 200)
	c.expect("POST", "/api/scenarios/apply", jsonText(draft), 409)
	for _, change := range draft.Changes {
		m, err := c.s.trackerMilestone(change.ID)
		if err != nil || m.PlannedDate != change.Date {
			t.Fatalf("scenario failed to apply: %+v %v", m, err)
		}
	}
}

func TestScenarioQueuesTrackerWritesOnlyOnApply(t *testing.T) {
	c, fake, _ := trackerSetup(t)
	fake.add("1", "First")
	fake.add("2", "Second")
	importTracker(t, c)
	a := localByExternal(t, c.s, "1")
	b := localByExternal(t, c.s, "2")
	draft := scenarioInput{Name: "Tracked schedule", Changes: []scenarioChange{{a.ID, "2027-03-01"}, {b.ID, "2027-03-02"}}}
	count := func(want int) {
		t.Helper()
		var got int
		if err := c.s.db.QueryRow("SELECT count(*) FROM tracker_outbox").Scan(&got); err != nil || got != want {
			t.Fatalf("queued operations: %d, want %d, err=%v", got, want, err)
		}
	}
	var review scenarioReview
	json.Unmarshal(c.expect("POST", "/api/scenarios/preview", jsonText(draft), 200), &review)
	count(0)
	draft.Token = review.Token
	c.expect("POST", "/api/scenarios/apply", jsonText(draft), 200)
	count(2)
}

func TestNamedAccountsAuditAndPortableRoundTrip(t *testing.T) {
	c, _ := setup(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("named-password-strong"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "accounts.json")
	if err = os.WriteFile(path, []byte(jsonText(map[string]string{"alice": string(hash), "boris": string(hash)})), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(c.s.db, Config{UsersFile: path})
	if err != nil {
		t.Fatal(err)
	}
	login := func(name string, want int) *client {
		t.Helper()
		request := httptest.NewRequest("POST", "/api/auth/login", bytes.NewBufferString(jsonText(map[string]string{"username": name, "password": "named-password-strong"})))
		response := httptest.NewRecorder()
		s.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("login %q: %d, want %d", name, response.Code, want)
		}
		if want != 200 {
			return nil
		}
		var raw struct {
			CSRF     string `json:"csrf_token"`
			Username string `json:"username"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil || raw.Username != name {
			t.Fatalf("bad session response: %+v %v", raw, err)
		}
		cookie := response.Result().Cookies()[0]
		return &client{s: s, t: t, cookie: cookie.Name + "=" + cookie.Value, csrf: raw.CSRF}
	}
	login("", 401)
	login("missing", 401)
	alice, boris := login("alice", 200), login("boris", 200)
	p := project(alice)
	a := milestone(alice, p, "A", "2027-03-10")
	b := milestone(boris, p, "B", "2027-03-12")
	edge(boris, a, b, "requires", 201)
	history := boris.expect("GET", "/api/audit", "", 200)
	if !bytes.Contains(history, []byte(`"actor":"alice"`)) || !bytes.Contains(history, []byte(`"actor":"boris"`)) {
		t.Fatalf("missing attribution: %s", history)
	}
	file := alice.expect("GET", "/api/graph/export", "", 200)
	target, _ := setup(t)
	var invalid portableGraph
	json.Unmarshal(file, &invalid)
	invalid.Graph.Dependencies = append(invalid.Graph.Dependencies, Dependency{ID: "cycle", PrerequisiteID: b.ID, DependentID: a.ID, Type: "requires"})
	target.expect("POST", "/api/graph/import", jsonText(invalid), 422)
	target.expect("POST", "/api/graph/import", string(file), 201)
	if result := target.expect("GET", "/api/graph/export", "", 200); !bytes.Equal(file, result) {
		t.Fatalf("graph changed across portable round trip")
	}
	target.expect("POST", "/api/graph/import", string(file), 409)
}
