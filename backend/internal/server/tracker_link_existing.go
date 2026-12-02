package server

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

func trackerIssueReference(ref string) string {
	ref = strings.TrimSpace(ref)
	if strings.Contains(ref, "/") {
		u, err := url.Parse(ref)
		if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "tracker.yandex.ru") || u.User != nil {
			return ""
		}
		ref = strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	}
	ref = strings.ToUpper(ref)
	if len(ref) > 128 || !trackerIssueKeyRE.MatchString(ref) {
		return ""
	}
	return ref
}

var errTrackerLinkTarget = errors.New("Milestone already has a Tracker binding or publication in progress")
var errTrackerLinkIssue = errors.New("Tracker issue belongs to another milestone or project")
var errTrackerLinkJournal = errors.New("Tracker issue has publication history that requires recovery")

func (s *Server) linkExistingTracker(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Issue string `json:"issue"`
	}
	if !decode(w, r, &body) {
		return
	}
	key := trackerIssueReference(body.Issue)
	if key == "" {
		fail(w, 422, "Enter a Tracker issue key or a tracker.yandex.ru URL")
		return
	}
	m, err := s.trackerMilestone(r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "Milestone not found")
		return
	}
	if err != nil {
		dbfail(w, err)
		return
	}
	c, err := s.resolveTrackerConfig(m.ProjectID)
	if err != nil || !c.Enabled {
		fail(w, 409, "Project synchronization disabled or unconfigured")
		return
	}
	if err = validateTracker(c); err != nil {
		fail(w, 422, err.Error())
		return
	}
	issue, err := s.trackerIssue(r.Context(), c, key)
	if err != nil {
		switch {
		case errors.Is(err, errTrackerStale):
			fail(w, 409, "Local data changed while looking up the Tracker issue; try again")
		case httpCode(err) == 403 || httpCode(err) == 404:
			fail(w, 404, "Tracker issue was not found or is inaccessible")
		default:
			fail(w, 502, "Cannot look up the Tracker issue; check the connection and try again")
		}
		return
	}
	externalID, remoteKey, version, err := issueIdentity(issue)
	if err != nil {
		fail(w, 502, "Tracker returned an incomplete issue identity")
		return
	}
	record := TrackerRecord{
		ExternalID: externalID, Key: remoteKey, LocalID: m.ID, ProjectID: m.ProjectID,
		URL: trackerURL(remoteKey), Version: version, Baseline: localFields(m),
		State: "pending_reconcile", Conflicts: map[string]TrackerConflict{},
	}
	if err = s.attachTrackerIssue(record, c.OrgHeader+":"+c.OrgID); err != nil {
		switch {
		case errors.Is(err, errTrackerLinkTarget), errors.Is(err, errTrackerLinkIssue), errors.Is(err, errTrackerLinkJournal):
			fail(w, 409, err.Error())
		default:
			dbfail(w, err)
		}
		return
	}
	respond(w, 200, map[string]string{"issue_key": record.Key, "state": record.State, "url": record.URL})
}

func (s *Server) attachTrackerIssue(x TrackerRecord, organization string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var occupied bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM tracker_records WHERE local_id=?)
		OR EXISTS(SELECT 1 FROM tracker_outbox WHERE local_id=?)
		OR EXISTS(SELECT 1 FROM tracker_publications WHERE local_id=?)`,
		x.LocalID, x.LocalID, x.LocalID).Scan(&occupied)
	if err != nil {
		return err
	}
	if occupied {
		return errTrackerLinkTarget
	}

	// Only detached identities whose original milestone was deleted can move.
	var previousLocal, previousProject, state string
	err = tx.QueryRow(`SELECT COALESCE(local_id,''),COALESCE(project_id,''),state FROM tracker_records WHERE external_id=?`,
		x.ExternalID).Scan(&previousLocal, &previousProject, &state)
	orphan := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if orphan && (previousLocal != "" || state != "unlinked" || previousProject != "" && previousProject != x.ProjectID) {
		return errTrackerLinkIssue
	}

	// Move a confirmed publication's journal with its orphaned identity.
	// An uncertain outcome must still use the publication recovery workflow.
	var journals, transferable int
	err = tx.QueryRow(`SELECT count(*), count(CASE
		WHEN p.organization=? AND p.project_id=? AND p.state='detached'
		  AND NOT EXISTS(SELECT 1 FROM milestones WHERE id=p.local_id)
		  AND NOT EXISTS(SELECT 1 FROM tracker_outbox WHERE id=p.id)
		THEN 1 END) FROM tracker_publications p WHERE p.external_id=?`,
		organization, x.ProjectID, x.ExternalID).Scan(&journals, &transferable)
	if err != nil {
		return err
	}
	if journals != 0 && (!orphan || journals != 1 || transferable != 1) {
		return errTrackerLinkJournal
	}
	if orphan {
		_, err = tx.Exec(`UPDATE tracker_records
			SET local_id=?,project_id=?,issue_key=?,url=?,version=?,baseline=?,
			    state=?,error='',conflicts='{}',excluded=0,binding_revision=binding_revision+1
			WHERE external_id=?`, x.LocalID, x.ProjectID, x.Key, x.URL, x.Version, jsonText(x.Baseline), x.State, x.ExternalID)
	} else {
		err = saveRecord(tx, x)
	}
	if err != nil {
		return err
	}
	if journals == 1 {
		_, err = tx.Exec(`UPDATE tracker_publications SET local_id=?,issue_key=?,url=?,state='bound',error='' WHERE external_id=?`,
			x.LocalID, x.Key, x.URL, x.ExternalID)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE milestones SET external_url=?,updated_at=?,revision=revision+1 WHERE id=? AND external_url<>?`,
		x.URL, now(), x.LocalID, x.URL)
	if err != nil {
		return err
	}
	return tx.Commit()
}
