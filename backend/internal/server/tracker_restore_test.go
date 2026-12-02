package server

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTrackerBackupRestore(t *testing.T) {
	for _, version := range []int{3, 4, 5, 6, 7} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			c, fake, cfg := trackerSetup(t)
			fake.add("1", "Original")
			fake.add("2", "Prerequisite")
			fake.add("3", "Conflict baseline")
			importTracker(t, c)
			a := localByExternal(t, c.s, "1")
			b := localByExternal(t, c.s, "2")
			disputed := localByExternal(t, c.s, "3")
			editTrackerTitle(c, disputed.ID, "Local conflict")
			disputed = localByExternal(t, c.s, "3")
			fake.mu.Lock()
			fake.issues["3"]["summary"] = "Remote conflict"
			remote := maps.Clone(fake.issues["3"])
			fake.mu.Unlock()
			record, err := c.s.trackerRecord(disputed.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.s.reconcileIssue(context.Background(), cfg, disputed, record, remote, true); err != nil {
				t.Fatal(err)
			}
			record, err = c.s.trackerRecord(disputed.ID)
			if err != nil || record.conflictToken() == "" {
				t.Fatalf("missing conflict fixture: %+v, %v", record, err)
			}
			conflictToken := record.conflictToken()
			editTrackerTitle(c, a.ID, "First edit")
			editTrackerTitle(c, a.ID, "Restored edit")
			edge(c, a, b, "requires", 201)
			graph, _ := c.s.graph()
			publication := milestone(c, graph.Projects[0], "Publish once across restore", "2027-03-01")
			c.expect("POST", "/api/tracker/milestones/"+publication.ID+"/publish", `{"selection_id":"core-selection"}`, 202)

			db := c.s.db
			mapping, err := c.s.resolveTrackerConfig(a.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			var publicationID string
			if err := db.QueryRow("SELECT id FROM tracker_outbox WHERE local_id=? AND kind='publish'", publication.ID).Scan(&publicationID); err != nil {
				t.Fatal(err)
			}
			fake.mu.Lock()
			fake.loseCreate = true
			fake.mu.Unlock()
			publishErr := c.s.publishPending(context.Background(), cfg, publicationID)
			fake.mu.Lock()
			creates := fake.creates
			fake.mu.Unlock()
			if publishErr == nil || creates != 1 {
				t.Fatalf("expected a lost response after remote creation: %v, creates=%d", publishErr, creates)
			}
			due := time.Now().Add(time.Hour).Unix()
			if _, err := db.Exec("UPDATE tracker_outbox SET next_attempt=? WHERE kind='publish'", due); err != nil {
				t.Fatal(err)
			}
			snapshot := func() string {
				t.Helper()
				var value string
				q := `SELECT json_group_array(json_array(id,local_id,kind,payload,project_id,selection_id,context_hash,attempts,next_attempt,error))
				      FROM (SELECT * FROM tracker_outbox ORDER BY id)`
				if err := c.s.db.QueryRow(q).Scan(&value); err != nil {
					t.Fatal(err)
				}
				return value
			}
			var journalMode string
			if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil || journalMode != "wal" {
				t.Fatalf("expected WAL: %q, %v", journalMode, err)
			}
			migrations := []string{}
			if version < 7 {
				migrations = append(migrations, "ALTER TABLE tracker_records DROP COLUMN binding_revision",
					"ALTER TABLE tracker_records DROP COLUMN excluded", "DELETE FROM schema_migrations WHERE version=7")
			}
			if version < 6 {
				for _, table := range []string{"projects", "milestones", "dependencies"} {
					for _, action := range []string{"insert", "update", "delete"} {
						migrations = append(migrations, "DROP TRIGGER audit_"+table+"_"+action)
					}
				}
				migrations = append(migrations, "DROP TABLE roadmap_audit", "DELETE FROM schema_migrations WHERE version=6")
			}
			if version < 5 {
				migrations = append(migrations, "UPDATE tracker_outbox SET payload='{}' WHERE kind='links'",
					"ALTER TABLE tracker_outbox DROP COLUMN generation", "DELETE FROM schema_migrations WHERE version=5")
			}
			if version < 4 {
				migrations = append(migrations, "DROP TRIGGER projects_revision", "DROP TRIGGER milestones_revision",
					"DROP TABLE tracker_publications", "ALTER TABLE tracker_outbox DROP COLUMN organization",
					"ALTER TABLE milestones DROP COLUMN revision", "ALTER TABLE projects DROP COLUMN revision",
					"DELETE FROM schema_migrations WHERE version=4")
			}
			for _, q := range migrations {
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			want := snapshot()
			// Optionally export the v4 fixture for the separate Compose upgrade and restore.
			if path := os.Getenv("ROADMAP_TEST_V4_BACKUP_PATH"); path != "" && version == 4 {
				if _, err := db.Exec("VACUUM INTO ?", path); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(t.TempDir(), "backup.db")
			if _, err := db.Exec("VACUUM INTO ?", path); err != nil {
				t.Fatal(err)
			}
			restored, err := OpenDB(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { restored.Close() })
			c.s.db = restored
			if got := snapshot(); got != want {
				t.Fatalf("outbox changed across backup: got %s, want %s", got, want)
			}
			var check string
			if err := restored.QueryRow("PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
				t.Fatalf("invalid restored database: %q, %v", check, err)
			}
			var state string
			if err := restored.QueryRow("SELECT state FROM tracker_publications WHERE id=?", publicationID).Scan(&state); err != nil || state != "outcome_unknown" {
				t.Fatalf("publication journal lost its identity: %q, %v", state, err)
			}
			var generation int
			wantGeneration := 1
			if version >= 5 {
				wantGeneration = 2
			}
			if err := restored.QueryRow("SELECT generation FROM tracker_outbox WHERE kind='update'").Scan(&generation); err != nil || generation != wantGeneration {
				t.Fatalf("unexpected generation: %d, %v", generation, err)
			}
			if current, err := c.s.resolveTrackerConfig(a.ProjectID); err != nil || jsonText(current) != jsonText(mapping) {
				t.Fatalf("project mapping changed: %+v, %v", current, err)
			}

			c.s.processTrackerOutbox(context.Background())
			if record, err := c.s.trackerRecord(disputed.ID); err != nil || record.conflictToken() != conflictToken {
				t.Fatalf("conflict changed across restore: %+v, %v", record, err)
			}
			c.expect("POST", "/api/tracker/milestones/"+disputed.ID+"/resolve", `{"choices":{"title":"remote"}}`, 200)
			if _, err := c.s.trackerRecord(publication.ID); err == nil {
				t.Fatal("publication retried before its persisted deadline")
			}
			retryTestTracker(c)
			syncOK(t, c.s, cfg)
			syncOK(t, c.s, cfg)
			fake.mu.Lock()
			creates, links, title := fake.creates, fake.linkCreates, fake.issues["1"]["summary"]
			fake.mu.Unlock()
			if creates != 1 || links != 1 || title != "Restored edit" {
				t.Fatalf("unexpected replay: creates=%d links=%d title=%v", creates, links, title)
			}
			if err := restored.QueryRow("SELECT state FROM tracker_publications WHERE id=?", publicationID).Scan(&state); err != nil || state != "bound" {
				t.Fatalf("publication did not bind after retry: %q, %v", state, err)
			}
		})
	}
}
