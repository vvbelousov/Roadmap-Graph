package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) syncMilestoneTracker(w http.ResponseWriter, r *http.Request) {
	run := trackerRunFrom(r.Context())
	run.skipEpoch = true
	m, err := s.trackerMilestone(r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "Milestone not found")
		return
	}
	if err != nil {
		dbfail(w, err)
		return
	}
	x, err := s.trackerRecord(m.ID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && x.ProjectID != m.ProjectID {
		fail(w, 409, "Milestone has no active Tracker binding")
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
	if err := validateTracker(c); err != nil {
		fail(w, 422, err.Error())
		return
	}
	if err := s.verifyOutboxContext(c); err != nil {
		fail(w, 409, err.Error())
		return
	}
	if s.trackerTargetActive || !s.claimTrackerIssues(x.ExternalID) {
		fail(w, 409, "A milestone synchronization is already in progress; try again shortly")
		return
	}
	run.skipEpoch = false
	s.trackerTargetActive = true
	defer func() {
		s.trackerTargetActive = false
		s.releaseTrackerIssues(x.ExternalID)
	}()
	if s.trackerScanRefresh != nil {
		s.trackerScanRefresh[x.ExternalID] = true
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	ctx = s.issueContext(ctx, c, m, x)
	issue, err := s.trackerIssue(ctx, c, x.ExternalID)
	var queryUnverified bool
	if err != nil {
		if ctx.Err() == nil && httpCode(err) != 429 {
			err = s.recordFailure(ctx, x, err)
		}
	} else {
		in, reason := targetedTrackerSelection(c, issue)
		queryUnverified = !in && reason != ""
		err = s.reconcileIssue(ctx, c, m, x, issue, in)
		if err == nil && queryUnverified {
			_, err = s.db.Exec("UPDATE tracker_records SET error=? WHERE external_id=? AND state='out_of_scope'", reason, x.ExternalID)
		}
	}
	switch {
	case errors.Is(err, errTrackerStale):
		fail(w, 409, "Local data changed during milestone synchronization; try again")
		return
	case httpCode(err) == 429:
		now := time.Now().Unix()
		delay := max(1, retryTime(err, now+60)-now)
		w.Header().Set("Retry-After", strconv.FormatInt(delay, 10))
		fail(w, 429, "Tracker requested delayed retry")
		return
	case err != nil:
		fail(w, 502, "Cannot synchronize this milestone; check Tracker connection and status")
		return
	}
	current, err := s.trackerRecord(m.ID)
	if err != nil {
		dbfail(w, err)
		return
	}
	respond(w, 200, map[string]string{"state": current.State})
}
