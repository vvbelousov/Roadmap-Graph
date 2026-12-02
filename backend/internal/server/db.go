package server

import (
	"database/sql"
	_ "embed"
	"fmt"
	_ "github.com/mattn/go-sqlite3"
	"os"
	"path/filepath"
)

//go:embed migrations/001_init.sql
var migration string

//go:embed migrations/002_tracker.sql
var trackerMigration string

//go:embed migrations/003_project_tracker.sql
var projectTrackerMigration string

//go:embed migrations/004_integrity.sql
var integrityMigration string

//go:embed migrations/005_tracker_generation.sql
var trackerGenerationMigration string

const schemaVersion = 5

func checkDatabaseVersion(path string) error {
	db, err := sql.Open("sqlite3", path+"?mode=ro&_busy_timeout=5000")
	if err != nil {
		return err
	}
	defer db.Close()
	var version int
	err = db.QueryRow("SELECT COALESCE(max(version),0) FROM schema_migrations").Scan(&version)
	if err != nil {
		var exists int
		if lookupErr := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='schema_migrations'").Scan(&exists); lookupErr == nil && exists == 0 {
			return nil
		}
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", version, schemaVersion)
	}
	return nil
}

func OpenDB(path string) (*sql.DB, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if e != nil {
			return nil, e
		}
		f.Close()
		if e = checkDatabaseVersion(path); e != nil {
			return nil, e
		}
		if e = os.Chmod(path, 0600); e != nil {
			return nil, e
		}
	}
	db, e := sql.Open("sqlite3", path+"?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000")
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	_, e = db.Exec(migration + trackerMigration)
	if e != nil {
		db.Close()
		return nil, e
	}
	if e = migrateProjectTracker(db); e != nil {
		db.Close()
		return nil, e
	}
	tx, e := db.Begin()
	if e != nil {
		db.Close()
		return nil, e
	}
	defer tx.Rollback()
	var applied int
	e = tx.QueryRow("SELECT count(*) FROM schema_migrations WHERE version=4").Scan(&applied)
	if e == nil && applied == 0 {
		_, e = tx.Exec(integrityMigration)
	}
	if e == nil {
		var applied int
		e = tx.QueryRow("SELECT count(*) FROM schema_migrations WHERE version=5").Scan(&applied)
		if e == nil && applied == 0 {
			_, e = tx.Exec(trackerGenerationMigration)
		}
	}
	if e == nil {
		e = tx.Commit()
	}
	if e != nil {
		tx.Rollback()
		db.Close()
		return nil, e
	}
	return db, nil
}
func (s *Server) graph() (Graph, error) {
	g := Graph{[]Project{}, []Milestone{}, []Dependency{}}
	tx, e := s.db.Begin()
	if e != nil {
		return g, e
	}
	defer tx.Rollback()
	r, e := tx.Query("SELECT * FROM projects ORDER BY sort_order,name")
	if e != nil {
		return g, e
	}
	for r.Next() {
		var p Project
		e = r.Scan(&p.ID, &p.Name, &p.Slug, &p.Description, &p.Color, &p.Icon, &p.SortOrder, &p.CreatedAt, &p.UpdatedAt, &p.Revision)
		if e != nil {
			r.Close()
			return g, e
		}
		g.Projects = append(g.Projects, p)
	}
	r.Close()
	r, e = tx.Query("SELECT * FROM milestones ORDER BY planned_date,id")
	if e != nil {
		return g, e
	}
	for r.Next() {
		var m Milestone
		e = r.Scan(&m.ID, &m.ProjectID, &m.Title, &m.Description, &m.Type, &m.Version, &m.PlannedDate, &m.CompletedDate, &m.Status, &m.Owner, &m.ExternalURL, &m.CreatedAt, &m.UpdatedAt, &m.Revision)
		if e != nil {
			r.Close()
			return g, e
		}
		g.Milestones = append(g.Milestones, m)
	}
	r.Close()
	r, e = tx.Query("SELECT * FROM dependencies ORDER BY id")
	if e != nil {
		return g, e
	}
	for r.Next() {
		var d Dependency
		e = r.Scan(&d.ID, &d.PrerequisiteID, &d.DependentID, &d.Type, &d.CreatedAt)
		if e != nil {
			r.Close()
			return g, e
		}
		g.Dependencies = append(g.Dependencies, d)
	}
	r.Close()
	if e = tx.Commit(); e != nil {
		return g, e
	}
	return g, nil
}
