package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"time"
)

// mergeTracker performs a three-way merge without advancing disputed baselines.
func mergeTracker(local, remote, base map[string]string) (map[string]string, map[string]string, map[string]TrackerConflict) {
	merged := map[string]string{}
	next := map[string]string{}
	conflicts := map[string]TrackerConflict{}
	for k, r := range remote {
		l, b := local[k], base[k]
		switch {
		case l == r:
			merged[k] = l
			next[k] = r
		case l == b:
			merged[k] = r
			next[k] = r
		case r == b:
			merged[k] = l
			next[k] = b
		default:
			merged[k] = l
			next[k] = b
			conflicts[k] = TrackerConflict{b, l, r}
		}
	}
	return merged, next, conflicts
}
func (s *Server) saveTrackerState(ctx context.Context, m Milestone, x TrackerRecord, pending bool) error {
	original := m
	preserved := false
	run := trackerRunFrom(ctx)
	var generation int64
	s.db.QueryRow("SELECT generation FROM tracker_outbox WHERE local_id=? AND kind='update'", m.ID).Scan(&generation)
	if run != nil && run.scope != nil {
		if e := s.validateTrackerRun(run); e != nil {
			return e
		}
		current, e := s.trackerMilestone(m.ID)
		if e != nil {
			return errTrackerStale
		}
		desired, previous, latest := localFields(m), localFields(run.scope.saved), localFields(current)
		for k, v := range latest {
			if v != previous[k] {
				desired[k] = v
				if conflict, ok := x.Conflicts[k]; ok {
					conflict.Local = v
					x.Conflicts[k] = conflict
				}
				preserved = true
			}
		}
		setFields(&current, desired)
		current.ExternalURL = m.ExternalURL
		m = current
		s.db.QueryRow("SELECT generation FROM tracker_outbox WHERE local_id=? AND kind='update'", m.ID).Scan(&generation)
		if generation > run.scope.generation || preserved {
			pending = true
			if len(x.Conflicts) == 0 {
				x.State = "pending_upload"
			}
		}
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = updateMilestone(tx, m); e != nil {
		return e
	}
	if e = saveRecord(tx, x); e != nil {
		return e
	}
	if pending {
		// Internal reconciliation must not increment the user's operation generation.
		var n int
		e = tx.QueryRow("SELECT count(*) FROM tracker_outbox WHERE local_id=? AND kind='update'", m.ID).Scan(&n)
		if e == nil && n == 0 {
			e = enqueue(tx, m.ID, "update", "{}")
		}
	} else {
		_, e = tx.Exec("DELETE FROM tracker_outbox WHERE local_id=? AND kind='update' AND generation=?", m.ID, generation)
	}
	if e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	if run != nil && run.scope != nil {
		c, e := s.resolveTrackerConfig(m.ProjectID)
		if e != nil {
			return e
		}
		s.refreshIssueContext(ctx, c, original, x)
		if run.scope.generation == 0 && generation == 0 {
			s.db.QueryRow("SELECT generation FROM tracker_outbox WHERE local_id=? AND kind='update'", m.ID).Scan(&run.scope.generation)
		}
	}
	return nil
}
func (s *Server) recordFailure(ctx context.Context, x TrackerRecord, e error) error {
	if errors.Is(e, errTrackerStale) {
		return e
	}
	if run := trackerRunFrom(ctx); run != nil && run.scope != nil {
		var generation int64
		s.db.QueryRow("SELECT generation FROM tracker_outbox WHERE local_id=? AND kind='update'", x.LocalID).Scan(&generation)
		if generation != run.scope.generation {
			return e
		}
	}
	x.State = "error"
	x.Error = e.Error()
	switch httpCode(e) {
	case 403:
		x.State = "lost_access"
	case 404:
		x.State = "missing_or_inaccessible"
	case 410:
		x.State = "deleted"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = saveRecord(tx, x); err != nil {
		return err
	}
	var attempts int
	tx.QueryRow("SELECT attempts FROM tracker_outbox WHERE local_id=? AND kind='update'", x.LocalID).Scan(&attempts)
	delay := time.Duration(1<<min(attempts, 10))*time.Second + time.Duration(rand.IntN(1000))*time.Millisecond
	_, err = tx.Exec("UPDATE tracker_outbox SET attempts=attempts+1,next_attempt=?,error=? WHERE local_id=? AND kind='update'", retryTime(e, time.Now().Add(delay).Unix()), e.Error(), x.LocalID)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if httpCode(e) == 429 || httpCode(e) == 401 {
		return e
	}
	return nil
}
func (s *Server) reconcileIssue(ctx context.Context, c TrackerConfig, m Milestone, x TrackerRecord, issue map[string]any, inSelection bool) error {
	if run := trackerRunFrom(ctx); run != nil && run.scope != nil {
		if e := s.validateTrackerRun(run); e != nil {
			return e
		}
		current, e := s.trackerMilestone(m.ID)
		if e != nil {
			return errTrackerStale
		}
		m = current
		run.scope.saved = m
		s.db.QueryRow("SELECT generation FROM tracker_outbox WHERE local_id=? AND kind='update'", m.ID).Scan(&run.scope.generation)
	}

	remote, e := remoteFields(issue, c)
	if e != nil {
		return s.recordFailure(ctx, x, e)
	}
	id, key, ver, e := issueIdentity(issue)
	if e != nil {
		return s.recordFailure(ctx, x, e)
	}
	if id != x.ExternalID {
		return s.recordFailure(ctx, x, fmt.Errorf("stable issue ID changed"))
	}
	merged, base, conflicts := mergeTracker(localFields(m), remote, x.Baseline)
	setFields(&m, merged)
	if e = validateMilestone(m); e != nil {
		return s.recordFailure(ctx, x, e)
	}
	x.Key = key
	x.URL = trackerURL(key)
	m.ExternalURL = x.URL
	x.Version = ver
	x.Baseline = base
	x.Conflicts = conflicts
	x.Error = ""
	x.State = "synchronized"
	pending := false
	patch := map[string]any{}
	status := ""
	for k, v := range merged {
		if _, bad := conflicts[k]; bad || v == remote[k] {
			continue
		}
		f := c.Fields[k]
		pending = true
		if !f.Writable {
			x.Error = "local change to read-only field: " + k
			continue
		}
		if k == "status" {
			status = c.WriteStatuses[v]
			if status == "" {
				x.Error = "no write status mapping: " + v
			}
		} else {
			patch[f.Field] = remoteValue(v, f)
		}
	}
	if len(conflicts) > 0 {
		x.State = "conflict"
	} else if pending {
		x.State = "pending_upload"
	}
	if !inSelection {
		x.State = "out_of_scope"
		x.Error = "issue no longer matches selections; uploads paused"
	}
	if x.Error != "" && inSelection {
		x.State = "error"
	}
	// Persist incoming merges and conflicts before any network mutation.
	if e = s.saveTrackerState(ctx, m, x, pending); e != nil {
		return e
	}
	if len(conflicts) > 0 || !inSelection || x.Error != "" {
		return nil
	}
	var attempts int
	var due int64
	s.db.QueryRow("SELECT attempts,next_attempt FROM tracker_outbox WHERE local_id=? AND kind='update'", m.ID).Scan(&attempts, &due)
	if pending && (attempts >= 8 || due > time.Now().Unix()) {
		x.State = "error"
		x.Error = "outgoing operation waiting for retry"
		if attempts >= 8 {
			x.Error = "outgoing retry limit reached; reset failed operations"
		}
		return s.saveTrackerState(ctx, m, x, true)
	}
	if len(patch) > 0 {
		_, e = s.trackerRequest(ctx, c, "PATCH", fmt.Sprintf("%s?version=%d", issuePath(id), ver), patch, nil)
		if e != nil {
			return s.recordFailure(ctx, x, e)
		}
	}
	if status != "" {
		fresh, e := s.trackerIssue(ctx, c, id)
		if e != nil {
			return s.recordFailure(ctx, x, e)
		}
		f, e := remoteFields(fresh, c)
		if e != nil {
			return s.recordFailure(ctx, x, e)
		}
		if f["status"] != remote["status"] && f["status"] != merged["status"] {
			return s.recordFailure(ctx, x, fmt.Errorf("status changed before transition; reconcile again"))
		}
		if f["status"] != merged["status"] {
			var transitions []struct {
				ID string `json:"id"`
				To struct {
					Key string `json:"key"`
				} `json:"to"`
			}
			_, e = s.trackerRequest(ctx, c, "GET", issuePath(id)+"/transitions", nil, &transitions)
			if e != nil {
				return s.recordFailure(ctx, x, e)
			}
			transition := ""
			for _, t := range transitions {
				if t.To.Key == status {
					if transition != "" {
						return s.recordFailure(ctx, x, fmt.Errorf("ambiguous status transition"))
					}
					transition = t.ID
				}
			}
			if transition == "" {
				return s.recordFailure(ctx, x, fmt.Errorf("status transition unavailable or requires workflow configuration"))
			}
			_, e = s.trackerRequest(ctx, c, "POST", issuePath(id)+"/transitions/"+url.PathEscape(transition)+"/_execute", map[string]any{}, nil)
			if e != nil {
				return s.recordFailure(ctx, x, e)
			}
		}
	}
	if !pending {
		return nil
	}
	// Read back; baseline only acknowledges values actually observed remotely.
	fresh, e := s.trackerIssue(ctx, c, id)
	if e != nil {
		return s.recordFailure(ctx, x, e)
	}
	after, e := remoteFields(fresh, c)
	if e != nil {
		return s.recordFailure(ctx, x, e)
	}
	_, x.Key, x.Version, e = issueIdentity(fresh)
	if e != nil {
		return s.recordFailure(ctx, x, e)
	}
	stillPending := false
	for k, v := range after {
		if v == merged[k] {
			x.Baseline[k] = v
		} else {
			stillPending = true
		}
	}
	x.State = "synchronized"
	if stillPending {
		x.State = "pending_upload"
	}
	return s.saveTrackerState(ctx, m, x, stillPending)
}

// The SQLite connection lease and rate-limit cooldown are shared across all projects.
func (s *Server) syncTracker(ctx context.Context, requested TrackerConfig) error {
	if !s.trackerRunMu.TryLock() {
		return fmt.Errorf("synchronization already running")
	}
	defer s.trackerRunMu.Unlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	ctx = s.trackerContext(ctx)
	started := time.Now()
	e := s.syncTrackerLocked(ctx, requested)
	slog.InfoContext(ctx, "Tracker incoming reconciliation", "project_id", requested.ProjectID, "duration_ms", time.Since(started).Milliseconds(), "remote_requests", trackerRunFrom(ctx).requests.Load(), "retry", e != nil, "stale", errors.Is(e, errTrackerStale))
	return e
}
func (s *Server) syncTrackerLocked(ctx context.Context, requested TrackerConfig) (err error) {
	g, e := s.connectionConfig()
	if e != nil {
		return e
	}
	if !g.Enabled {
		return fmt.Errorf("Tracker integration disabled")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var retryAfter int64
	if e = s.db.QueryRow("SELECT next_attempt FROM tracker_retry WHERE id='tracker'").Scan(&retryAfter); e != nil && e != sql.ErrNoRows {
		return e
	}
	if retryAfter > time.Now().Unix() {
		return fmt.Errorf("Tracker requested delayed retry")
	}
	owner := token()
	res, e := s.db.Exec("UPDATE tracker_connection SET lease=?,lease_until=? WHERE id='tracker' AND lease_until<?", owner, time.Now().Add(12*time.Minute).Unix(), time.Now().Unix())
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("synchronization already running")
	}
	defer func() {
		if next := retryTime(err, 0); next > 0 {
			s.db.Exec("INSERT INTO tracker_retry VALUES('tracker',?) ON CONFLICT(id) DO UPDATE SET next_attempt=max(next_attempt,excluded.next_attempt)", next)
		}
		msg := ""
		success := ""
		if err != nil {
			msg = err.Error()
		} else {
			success = now()
		}
		_, e = s.db.Exec("UPDATE tracker_connection SET last_success=CASE WHEN ?='' THEN last_success ELSE ? END,last_error=?,lease='',lease_until=0 WHERE lease=?", success, success, msg, owner)
		if err == nil {
			err = e
		}
	}()
	ids := []string{}
	if requested.ProjectID != "" {
		ids = append(ids, requested.ProjectID)
	} else {
		rows, e := s.db.Query("SELECT project_id FROM tracker_project_config ORDER BY project_id")
		if e != nil {
			return e
		}
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return e
			}
			ids = append(ids, id)
		}
		rows.Close()
	}
	failures := []error{}
	for _, id := range ids {
		trackerRunFrom(ctx).epoch = s.trackerEpoch
		c, e := s.resolveTrackerConfig(id)
		if e != nil {
			failures = append(failures, fmt.Errorf("%s: %w", id, e))
			continue
		}
		if !c.Enabled {
			if requested.ProjectID != "" {
				return fmt.Errorf("Project synchronization disabled")
			}
			continue
		}
		e = validateTracker(c)
		if e == nil {
			e = s.verifyOutboxContext(c)
		}
		if e == nil {
			e = s.syncProjectTracker(ctx, c)
		}
		if e != nil {
			s.db.Exec("UPDATE tracker_project_config SET last_error=? WHERE project_id=?", e.Error(), id)
			if httpCode(e) == 401 || httpCode(e) == 429 {
				return e
			}
			if requested.ProjectID != "" {
				return e
			}
			failures = append(failures, fmt.Errorf("%s: %w", id, e))
		} else {
			s.db.Exec("UPDATE tracker_project_config SET last_success=?,last_error='' WHERE project_id=?", now(), id)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("Project synchronization needs attention: %w", errors.Join(failures...))
	}
	return nil
}
func (s *Server) verifyOutboxContext(c TrackerConfig) error {
	g, e := s.connectionConfig()
	if e != nil {
		return e
	}
	if g.OrgHeader != c.OrgHeader || g.OrgID != c.OrgID {
		return fmt.Errorf("Organization identity changed; pending operations require review")
	}
	var mismatched int
	if e = s.db.QueryRow("SELECT count(*) FROM tracker_outbox o WHERE o.project_id=? AND (o.organization!=? OR EXISTS (SELECT 1 FROM tracker_publications p WHERE p.id=o.id AND p.organization!=?))", c.ProjectID, c.OrgHeader+":"+c.OrgID, c.OrgHeader+":"+c.OrgID).Scan(&mismatched); e != nil {
		return e
	}
	if mismatched > 0 {
		return fmt.Errorf("Pending operations belong to another or unknown organization; review required")
	}
	expected := mappingHash(projectPart(c))
	var n int
	if e := s.db.QueryRow("SELECT count(*) FROM tracker_outbox WHERE project_id=? AND context_hash!=?", c.ProjectID, expected).Scan(&n); e != nil {
		return e
	}
	if n > 0 {
		return fmt.Errorf("Pending operations require review: mapping context changed")
	}
	return nil
}

// Each phase reports attempts, including retries, on the full sync's own context.
func trackerPhase(ctx context.Context, project, name string) func() {
	run := trackerRunFrom(ctx)
	if run == nil {
		return func() {}
	}
	started := time.Now()
	before := run.requests.Load()
	return func() {
		slog.InfoContext(ctx, "Tracker sync phase", "project_id", project, "phase", name,
			"duration_ms", time.Since(started).Milliseconds(), "remote_requests", run.requests.Load()-before)
	}
}

func (s *Server) syncProjectTracker(ctx context.Context, c TrackerConfig) error {
	var e error
	for _, sel := range c.Selections {
		if e = validateTrackerSelection(sel); e != nil {
			return e
		}
	}
	finish := trackerPhase(ctx, c.ProjectID, "publication")
	publicationErr := s.publishPending(ctx, c, "")
	finish()
	if errors.Is(publicationErr, errTrackerStale) || httpCode(publicationErr) == 401 || httpCode(publicationErr) == 429 {
		return publicationErr
	}
	finish = trackerPhase(ctx, c.ProjectID, "selection")
	defer func() { finish() }()
	selected := map[string]map[string]any{}
	attempted := map[string]bool{}
	s.trackerScanRefresh = attempted
	defer func() { s.trackerScanRefresh = nil }()
	searchCtx := s.trackerSelectionContext(ctx, c, attempted)
	for _, sel := range c.Selections {
		body := map[string]any{"filter": map[string]string{"queue": sel.Queue}}
		if sel.Query != "" {
			body = map[string]any{"query": sel.Query}
		}
		batch, e := s.trackerSearch(searchCtx, c, body)
		if e != nil {
			return e
		}
		for _, v := range batch {
			id, _, _, e := issueIdentity(v)
			if e != nil {
				return e
			}
			selected[id] = v
		}
	}
	finish()
	finish = trackerPhase(ctx, c.ProjectID, "fields")
	if run := trackerRunFrom(ctx); run != nil {
		run.epoch = s.trackerEpoch
	}
	records, e := s.trackerRecords()
	if e != nil {
		return e
	}
	g, e := s.graph()
	if e != nil {
		return e
	}
	ms := map[string]Milestone{}
	for _, m := range g.Milestones {
		ms[m.ID] = m
	}
	locals := map[string]string{}
	anyError := false
	fieldsBusy := false
	for _, x := range records {
		if x.ProjectID != c.ProjectID {
			continue
		}
		if x.State == "unlinked" || x.LocalID == "" {
			continue
		}
		if !s.claimTrackerIssues(x.ExternalID) {
			fieldsBusy = true
			continue
		}
		v, in := selected[x.ExternalID]
		m := ms[x.LocalID]
		refresh := attempted[x.ExternalID]
		if refresh {
			m, e = s.trackerMilestone(x.LocalID)
			current, err := s.trackerRecord(x.LocalID)
			if e != nil || err != nil || m.ProjectID != c.ProjectID || current.ExternalID != x.ExternalID {
				s.releaseTrackerIssues(x.ExternalID)
				continue
			}
			x = current
		}
		in, failed, err := s.syncSelectedTrackerIssue(ctx, c, m, x, v, in, refresh)
		s.releaseTrackerIssues(x.ExternalID)
		if err != nil {
			return err
		}
		if failed {
			anyError = true
			continue
		}
		var state string
		s.db.QueryRow("SELECT state FROM tracker_records WHERE external_id=?", x.ExternalID).Scan(&state)
		if state == "error" || state == "conflict" || state == "lost_access" {
			anyError = true
		}
		if in && state == "synchronized" {
			locals[x.ExternalID] = x.LocalID
		}
	}
	// An incomplete field pass cannot acknowledge dependency intents.
	if fieldsBusy {
		return errTrackerStale
	}
	locals, e = s.eligibleTrackerLocals(c, locals)
	if e != nil {
		return e
	}
	finish()
	finish = func() {} // Dependency read and application report separately.
	if e = s.reconcileEdges(ctx, c, locals); e != nil {
		if errors.Is(e, errTrackerStale) {
			return e
		}
		if _, paused := e.(trackerDependencyPause); paused {
			return e
		}
		if e == errTrackerRetryWaiting {
			return e
		}
		_, dbErr := s.db.Exec("UPDATE tracker_outbox SET attempts=attempts+1,next_attempt=?,error=? WHERE kind='links' AND project_id=?", retryTime(e, time.Now().Add(30*time.Second+time.Duration(rand.IntN(1000))*time.Millisecond).Unix()), e.Error(), c.ProjectID)
		if dbErr != nil {
			return dbErr
		}
		return e
	}
	// Link operations are convergent; acknowledge only after a successful reconciliation.
	for _, id := range locals {
		if _, e = s.db.Exec("DELETE FROM tracker_outbox WHERE kind='links' AND local_id=? AND project_id=?", id, c.ProjectID); e != nil {
			return e
		}
	}
	var queued int
	if e = s.db.QueryRow("SELECT count(*) FROM tracker_outbox WHERE project_id=?", c.ProjectID).Scan(&queued); e != nil {
		return e
	}
	if queued > 0 {
		anyError = true
	}
	if publicationErr != nil {
		return publicationErr
	}
	if anyError {
		return fmt.Errorf("some issues need attention; inspect synchronization records")
	}
	return nil
}

// A search page can predate an independent synchronization of this issue.
func (s *Server) syncSelectedTrackerIssue(ctx context.Context, c TrackerConfig, m Milestone, x TrackerRecord, issue map[string]any, in, refresh bool) (bool, bool, error) {
	ctx = s.issueContext(ctx, c, m, x)
	if !in || refresh {
		var err error
		issue, err = s.trackerIssue(ctx, c, x.ExternalID)
		if err != nil {
			return false, true, s.recordFailure(ctx, x, err)
		}
		if in {
			matchesQueue, queryUnknown := targetedTrackerSelection(c, issue)
			in = matchesQueue || queryUnknown != ""
		}
	}
	return in, false, s.reconcileIssue(ctx, c, m, x, issue, in)
}

func (s *Server) publishPending(ctx context.Context, c TrackerConfig, operationID string) error {
	if e := s.verifyOutboxContext(c); e != nil {
		return e
	}
	type operation struct {
		ID, LocalID, Payload, SelectionID string
		Attempts                          int
		Due                               int64
	}
	ops := []operation{}
	rows, e := s.db.Query("SELECT id,local_id,payload,attempts,next_attempt,selection_id FROM tracker_outbox WHERE kind='publish' AND project_id=? AND (?='' OR id=?) ORDER BY rowid", c.ProjectID, operationID, operationID)
	if e != nil {
		return e
	}
	for rows.Next() {
		var o operation
		if e = rows.Scan(&o.ID, &o.LocalID, &o.Payload, &o.Attempts, &o.Due, &o.SelectionID); e != nil {
			rows.Close()
			return e
		}
		ops = append(ops, o)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, op := range ops {
		valid := false
		for _, sel := range c.Selections {
			if sel.ID == op.SelectionID && sel.Queue == op.Payload {
				valid = true
			}
		}
		if !valid {
			return fmt.Errorf("Pending publication destination requires review")
		}
		if op.Attempts >= 8 || op.Due > time.Now().Unix() {
			continue
		}
		m, e := s.trackerMilestone(op.LocalID)
		if e != nil {
			return fmt.Errorf("Publication milestone unavailable: %w", e)
		}
		// A confirmed identity takes precedence over search indexing and field decoding.
		var externalID string
		if e = s.db.QueryRow("SELECT external_id FROM tracker_publications WHERE id=?", op.ID).Scan(&externalID); e != nil {
			return e
		}
		var issue map[string]any
		if externalID != "" {
			issue, e = s.trackerIssue(ctx, c, externalID)
		} else {
			found, err := s.trackerSearch(ctx, c, map[string]any{"filter": map[string]string{"unique": op.ID}})
			e = err
			if e == nil {
				if len(found) > 1 {
					e = fmt.Errorf("duplicate publication identity; review required")
				} else if len(found) == 1 {
					issue = found[0]
				} else {
					body := map[string]any{"queue": op.Payload, "summary": m.Title, "unique": op.ID}
					for k, f := range c.Fields {
						if k != "status" && f.Writable {
							body[f.Field] = remoteValue(localFields(m)[k], f)
						}
					}
					// Commit uncertainty before crossing the remote creation boundary.
					if _, e = s.db.Exec("UPDATE tracker_publications SET state='outcome_unknown' WHERE id=?", op.ID); e != nil {
						return e
					}
					_, e = s.trackerRequest(ctx, c, "POST", "/v3/issues", body, &issue)
				}
			}
		}
		if e != nil {
			if errors.Is(e, errTrackerStale) {
				return e
			}
			delay := time.Duration(1<<min(op.Attempts, 10)) * time.Second
			_, dbErr := s.db.Exec("UPDATE tracker_outbox SET attempts=attempts+1,next_attempt=?,error=? WHERE id=?", retryTime(e, time.Now().Add(delay).Unix()), e.Error(), op.ID)
			if dbErr != nil {
				return dbErr
			}
			return e
		}
		remoteID, _ := issue["id"].(string)
		remoteKey, _ := issue["key"].(string)
		if externalID != "" && remoteID != externalID {
			return fmt.Errorf("Confirmed publication identity changed; review required")
		}
		if remoteID != "" {
			if _, e = s.db.Exec("UPDATE tracker_publications SET external_id=?,issue_key=?,url=?,state='created_needs_mapping' WHERE id=?", remoteID, remoteKey, trackerURL(remoteKey), op.ID); e != nil {
				return e
			}
		}
		id, key, version, e := issueIdentity(issue)
		var f map[string]string
		if e == nil {
			f, e = remoteFields(issue, c)
		}
		if e != nil {
			msg := "Remote issue created; correct project mapping: " + e.Error()
			_, er := s.db.Exec("UPDATE tracker_outbox SET attempts=attempts+1,error=? WHERE id=?", msg, op.ID)
			if er != nil {
				return er
			}
			if _, er = s.db.Exec("UPDATE tracker_publications SET error=? WHERE id=?", msg, op.ID); er != nil {
				return er
			}
			return e
		}
		tx, e := s.db.Begin()
		if e != nil {
			return e
		}
		x := TrackerRecord{ExternalID: id, Key: key, LocalID: m.ID, URL: trackerURL(key), Version: version, Baseline: f, State: "pending_upload", Conflicts: map[string]TrackerConflict{}}
		if e = saveRecord(tx, x); e == nil {
			_, e = tx.Exec("UPDATE milestones SET external_url=? WHERE id=?", x.URL, m.ID)
		}
		if e == nil {
			e = enqueue(tx, m.ID, "update", "{}")
		}
		if e == nil {
			_, e = tx.Exec("DELETE FROM tracker_outbox WHERE id=?", op.ID)
		}
		if e != nil {
			tx.Rollback()
			return e
		}
		if _, e = tx.Exec("UPDATE tracker_publications SET state='bound',error='' WHERE id=?", op.ID); e != nil {
			tx.Rollback()
			return e
		}
		if e = tx.Commit(); e != nil {
			return e
		}
	}
	return nil
}
