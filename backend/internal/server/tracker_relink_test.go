package server

import (
	"encoding/json"
	"testing"
)

func TestTrackerUnlinkWithoutExclusionRelinksOnConfirmedImport(t *testing.T) {
	c, f, _ := trackerSetup(t)
	f.add("1", "Imported milestone")
	importTracker(t, c)
	m := localByExternal(t, c.s, "1")
	path := "/api/tracker/milestones/" + m.ID

	c.expect("POST", path+"/unlink", `{"exclude_from_import":false}`, 200)
	assertTrackerBinding(t, c.s, m.ID, "unlinked", false)

	p := importTracker(t, c)
	if len(p.Items) != 1 || !p.Items[0].Relink || p.Items[0].Milestone.ID != m.ID {
		t.Fatalf("expected the original milestone in the relink preview, got %+v", p.Items)
	}
	assertTrackerBinding(t, c.s, m.ID, "pending_reconcile", false)
	g, err := c.s.graph()
	if err != nil || len(g.Milestones) != 1 || g.Milestones[0].ID != m.ID {
		t.Fatalf("expected a single retained milestone, got %+v, %v", g.Milestones, err)
	}
}

func TestTrackerRelinkExplicitlyClearsExclusion(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "explicit exclusion"
		if legacy {
			name = "legacy exclusion"
		}
		t.Run(name, func(t *testing.T) {
			c, f, cfg := trackerSetup(t)
			f.add("1", "Imported milestone")
			importTracker(t, c)
			m := localByExternal(t, c.s, "1")
			path := "/api/tracker/milestones/" + m.ID

			if legacy {
				c.expect("POST", path+"/unlink", "{}", 200)
				for _, sql := range []string{
					"ALTER TABLE tracker_records DROP COLUMN binding_revision",
					"ALTER TABLE tracker_records DROP COLUMN excluded",
					"DELETE FROM schema_migrations WHERE version=7",
				} {
					if _, err := c.s.db.Exec(sql); err != nil {
						t.Fatal(err)
					}
				}
				restartIntegrity(t, c)
			} else {
				c.expect("POST", path+"/unlink", `{"exclude_from_import":true}`, 200)
			}
			assertTrackerBinding(t, c.s, m.ID, "unlinked", true)
			var p TrackerPreview
			if err := json.Unmarshal(c.expect("POST", projectTrackerPath(c, "preview"), "{}", 200), &p); err != nil {
				t.Fatal(err)
			}
			if len(p.Items) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Reason != "Issue is excluded from imports" {
				t.Fatalf("expected excluded issue in preview, got %+v", p)
			}

			c.expect("POST", path+"/relink", "{}", 200)
			assertTrackerBinding(t, c.s, m.ID, "pending_reconcile", false)
			c.expect("POST", path+"/relink", "{}", 409)
			syncOK(t, c.s, cfg)
			assertTrackerBinding(t, c.s, m.ID, "synchronized", false)
		})
	}
}

func assertTrackerBinding(t *testing.T, s *Server, id, state string, excluded bool) {
	t.Helper()
	records, err := s.trackerRecords()
	if err != nil || len(records) != 1 {
		t.Fatalf("expected one Tracker record, got %+v, %v", records, err)
	}
	r := records[0]
	if r.ExternalID != "1" || r.LocalID != id || r.State != state || r.Excluded != excluded {
		t.Fatalf("expected binding to %s in state %s (excluded=%t), got %+v", id, state, excluded, r)
	}
}
