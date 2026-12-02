package server

import (
	"database/sql"
	"errors"
	"net/http"
)

var errTrackerRelink = errors.New("No restorable Tracker binding in this project, or publication recovery is required")

// Restore the retained identity and reconciliation baseline. The next sync
// reconciles edits made while detached instead of treating them as acknowledged.
func restoreTrackerBinding(tx *sql.Tx, localID, externalID string, allowExcluded bool) error {
	var retained string
	err := tx.QueryRow(`SELECT r.external_id FROM tracker_records r
		JOIN milestones m ON m.id=r.local_id AND m.project_id=r.project_id
		WHERE r.local_id=? AND r.connection_id='tracker' AND r.state='unlinked'
		  AND (?='' OR r.external_id=?) AND (? OR r.excluded=0)
		  AND NOT EXISTS (SELECT 1 FROM tracker_outbox o WHERE o.local_id=r.local_id)
		  AND NOT EXISTS (
		    SELECT 1 FROM tracker_publications p WHERE p.local_id=r.local_id
		      AND (p.external_id<>r.external_id OR p.project_id<>m.project_id
		        OR p.state NOT IN ('detached','recovered_requires_decision','bound')
		        OR p.organization<>COALESCE((SELECT json_extract(config,'$.org_header') || ':' ||
		          json_extract(config,'$.org_id') FROM tracker_connection WHERE id='tracker'),''))
		  )`, localID, externalID, externalID, allowExcluded).Scan(&retained)
	if errors.Is(err, sql.ErrNoRows) {
		return errTrackerRelink
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE tracker_records SET state='pending_reconcile',excluded=0,binding_revision=binding_revision+1,error='',conflicts='{}' WHERE external_id=?", retained); err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE tracker_publications SET state='bound',error='' WHERE local_id=? AND external_id=?", localID, retained)
	return err
}

func (s *Server) relinkTracker(w http.ResponseWriter, r *http.Request) {
	tx, err := s.db.Begin()
	if err != nil {
		dbfail(w, err)
		return
	}
	defer tx.Rollback()
	if err := restoreTrackerBinding(tx, r.PathValue("id"), "", true); err != nil {
		if errors.Is(err, errTrackerRelink) {
			fail(w, 409, err.Error())
		} else {
			dbfail(w, err)
		}
		return
	}
	if err := tx.Commit(); err != nil {
		dbfail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"linked": true})
}
