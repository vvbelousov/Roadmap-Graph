package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"
)

var errTrackerStale = errors.New("local Tracker context changed during request; reconciliation will retry")
var errTrackerNeedsReconciliation = errors.New("upload deferred to periodic or manual Tracker reconciliation")

type trackerActiveOperation struct {
	LocalID   string `json:"local_id"`
	ProjectID string `json:"project_id"`
	Kind      string `json:"kind"`
}

type trackerRunKey struct{}
type trackerRun struct {
	actor        string
	epoch        uint64
	skipEpoch    bool
	validate     func() error
	afterRequest func() error
	requests     *atomic.Int64
	scope        *trackerIssueScope
	operation    *trackerActiveOperation
}
type trackerIssueScope struct {
	localID, externalID string
	saved               Milestone
	generation          int64
}

// The caller holds writeMu for local work only. Network boundaries release it,
// then validate the captured context before allowing any local result to commit.
func (s *Server) trackerContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, trackerRunKey{}, &trackerRun{epoch: s.trackerEpoch, requests: new(atomic.Int64)})
}
func trackerRunFrom(ctx context.Context) *trackerRun {
	v, _ := ctx.Value(trackerRunKey{}).(*trackerRun)
	return v
}

// Claim fields or link mutations for the affected external IDs. Callers hold writeMu.
func (s *Server) claimTrackerIssues(ids ...string) bool {
	for _, id := range ids {
		if s.trackerIssueGates[id] {
			return false
		}
	}
	if s.trackerIssueGates == nil {
		s.trackerIssueGates = map[string]bool{}
	}
	for _, id := range ids {
		s.trackerIssueGates[id] = true
	}
	return true
}
func (s *Server) releaseTrackerIssues(ids ...string) {
	for _, id := range ids {
		delete(s.trackerIssueGates, id)
	}
}

func (s *Server) trackerNetwork(ctx context.Context, call func() error) error {
	run := trackerRunFrom(ctx)
	if run == nil {
		return call()
	} // read-only helpers and isolated tests
	if e := s.validateTrackerRun(run); e != nil {
		return e
	}
	var retryAt int64
	if err := s.db.QueryRow("SELECT next_attempt FROM tracker_retry WHERE id='tracker'").Scan(&retryAt); err != nil && err != sql.ErrNoRows {
		return err
	}
	if retryAt > time.Now().Unix() {
		return trackerHTTPError{Code: 429, RetryAt: retryAt}
	}
	if run.actor != "" {
		if err := s.setAuditActor("system"); err != nil {
			return err
		}
	}
	if run.operation != nil {
		s.trackerActive.Store(run.operation)
	}
	s.writeMu.Unlock()
	e := call()
	s.writeMu.Lock()
	if run.operation != nil {
		s.trackerActive.Store(nil)
	}
	if run.actor != "" {
		if err := s.setAuditActor(run.actor); err != nil {
			return err
		}
	}
	// Retain connection-wide cooldown even when a local edit invalidated results.
	if httpCode(e) == 401 || httpCode(e) == 429 {
		s.db.Exec("INSERT INTO tracker_retry VALUES('tracker',?) ON CONFLICT(id) DO UPDATE SET next_attempt=max(next_attempt,excluded.next_attempt)", retryTime(e, time.Now().Add(time.Minute).Unix()))
	}
	if stale := s.validateTrackerRun(run); stale != nil {
		return stale
	}
	if e == nil && run.afterRequest != nil {
		if e = run.afterRequest(); e != nil {
			return e
		}
		return s.validateTrackerRun(run)
	}
	return e
}
func (s *Server) validateTrackerRun(run *trackerRun) error {
	if run.validate != nil {
		return run.validate()
	}
	if run.epoch != s.trackerEpoch {
		return errTrackerStale
	}
	return nil
}
func (s *Server) wakeTracker() {
	select {
	case s.trackerWake <- struct{}{}:
	default:
	}
}
func (s *Server) trackerMilestone(id string) (m Milestone, e error) {
	e = s.db.QueryRow("SELECT * FROM milestones WHERE id=?", id).Scan(&m.ID, &m.ProjectID, &m.Title, &m.Description, &m.Type, &m.Version, &m.PlannedDate, &m.CompletedDate, &m.Status, &m.Owner, &m.ExternalURL, &m.CreatedAt, &m.UpdatedAt, &m.Revision)
	return
}
func (s *Server) trackerRecord(id string) (x TrackerRecord, e error) {
	var baseline, conflicts string
	e = s.db.QueryRow("SELECT external_id,issue_key,local_id,url,version,baseline,state,error,conflicts,project_id,binding_revision FROM tracker_records WHERE local_id=? AND state!='unlinked'", id).Scan(&x.ExternalID, &x.Key, &x.LocalID, &x.URL, &x.Version, &baseline, &x.State, &x.Error, &conflicts, &x.ProjectID, &x.BindingRevision)
	if e == nil {
		e = json.Unmarshal([]byte(baseline), &x.Baseline)
	}
	if e == nil {
		e = json.Unmarshal([]byte(conflicts), &x.Conflicts)
	}
	return
}

// A field edit may proceed while this issue is in flight. Binding, configuration,
// conflict decisions and outbox identity must still match the captured context.
func (s *Server) issueContext(ctx context.Context, c TrackerConfig, m Milestone, x TrackerRecord) context.Context {
	parent := trackerRunFrom(ctx)
	if parent == nil {
		return ctx
	}
	run := *parent
	scope := &trackerIssueScope{localID: m.ID, externalID: x.ExternalID, saved: m}
	s.db.QueryRow("SELECT generation FROM tracker_outbox WHERE local_id=? AND kind='update'", m.ID).Scan(&scope.generation)
	run.scope = scope
	connection, _ := s.connectionConfig()
	binding := jsonText([]any{x.ExternalID, x.ProjectID, x.BindingRevision, x.Baseline, x.Conflicts})
	run.validate = func() error {
		current, e := s.resolveTrackerConfig(c.ProjectID)
		conn, ce := s.connectionConfig()
		record, re := s.trackerRecord(m.ID)
		if e != nil || ce != nil || re != nil || !current.Enabled || jsonText(current) != jsonText(c) || jsonText(conn) != jsonText(connection) || binding != jsonText([]any{record.ExternalID, record.ProjectID, record.BindingRevision, record.Baseline, record.Conflicts}) {
			return errTrackerStale
		}
		return nil
	}
	return context.WithValue(ctx, trackerRunKey{}, &run)
}

// Refresh after our own baseline/conflict write, retaining the original operation
// generation until confirmation. New user edits always get a larger generation.
func (s *Server) refreshIssueContext(ctx context.Context, c TrackerConfig, m Milestone, x TrackerRecord) {
	run := trackerRunFrom(ctx)
	if run == nil || run.scope == nil {
		return
	}
	next := s.issueContext(ctx, c, m, x)
	run.validate = trackerRunFrom(next).validate
	run.scope.saved = m
}

// A selection search only depends on the connection and the project's mapping.
// Local records are loaded after the search returns.
func (s *Server) trackerSelectionContext(ctx context.Context, c TrackerConfig, attempted map[string]bool) context.Context {
	parent := trackerRunFrom(ctx)
	if parent == nil {
		return ctx
	}
	run := *parent
	run.validate = func() error {
		current, err := s.resolveTrackerConfig(c.ProjectID)
		if err != nil || jsonText(current) != jsonText(c) {
			return errTrackerStale
		}
		return nil
	}
	// Run one targeted field update at a time between pages. Other operation
	// types can change selection membership or the dependency snapshot.
	run.afterRequest = func() error {
		return s.processTrackerOutboxLocked(ctx, 1, attempted)
	}
	return context.WithValue(ctx, trackerRunKey{}, &run)
}

func (s *Server) processTrackerOutbox(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if !s.trackerRunMu.TryLock() {
		return
	}
	defer s.trackerRunMu.Unlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.processTrackerOutboxLocked(ctx, 32, nil)
}

// The caller owns both writeMu and trackerRunMu. A non-nil attempted map limits
// the slice to field updates and records issues whose search data may be stale.
func (s *Server) processTrackerOutboxLocked(ctx context.Context, limit int, attempted map[string]bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	connection, err := s.connectionConfig()
	if err != nil || !connection.Enabled {
		return nil
	}
	var cooldown int64
	s.db.QueryRow("SELECT next_attempt FROM tracker_retry WHERE id='tracker'").Scan(&cooldown)
	if cooldown > time.Now().Unix() {
		return nil
	}
	type operation struct {
		id, local, kind, project, payload string
		generation                        int64
		attempts                          int
	}
	rows, e := s.db.Query(`SELECT o.id,o.local_id,o.kind,o.project_id,o.payload,o.generation,o.attempts
FROM tracker_outbox o JOIN tracker_project_config p ON p.project_id=o.project_id
WHERE o.attempts<8 AND o.next_attempt<=? AND o.error!=? AND json_extract(p.config,'$.enabled')=1
AND (? OR o.kind='update')
ORDER BY o.next_attempt,o.rowid LIMIT ?`, time.Now().Unix(), errTrackerNeedsReconciliation.Error(), attempted == nil, limit)
	if e != nil {
		return nil
	}
	ops := []operation{}
	for rows.Next() {
		var o operation
		if e = rows.Scan(&o.id, &o.local, &o.kind, &o.project, &o.payload, &o.generation, &o.attempts); e != nil {
			break
		}
		ops = append(ops, o)
	}
	rows.Close()
	for _, op := range ops {
		if ctx.Err() != nil {
			return nil
		}
		// A previous operation or local write can invalidate this batch snapshot.
		var current int
		if e := s.db.QueryRow("SELECT count(*) FROM tracker_outbox WHERE id=? AND generation=? AND attempts=? AND next_attempt<=?", op.id, op.generation, op.attempts, time.Now().Unix()).Scan(&current); e != nil || current != 1 {
			continue
		}
		// Previous operations can have changed baselines or produced new intents.
		opctx := s.trackerContext(ctx)
		trackerRunFrom(opctx).operation = &trackerActiveOperation{LocalID: op.local, ProjectID: op.project, Kind: op.kind}
		c, err := s.resolveTrackerConfig(op.project)
		if err != nil || !c.Enabled {
			continue
		}
		if err = validateTracker(c); err == nil {
			err = s.verifyOutboxContext(c)
		}
		started := time.Now()
		if err == nil {
			switch op.kind {
			case "update":
				m, me := s.trackerMilestone(op.local)
				x, xe := s.trackerRecord(op.local)
				if me != nil || xe != nil {
					continue
				}
				if m.ProjectID != c.ProjectID || x.ProjectID != c.ProjectID || x.LocalID != m.ID {
					err = fmt.Errorf("Targeted upload paused: binding and operation project disagree; review the destination")
					break
				}
				if !s.claimTrackerIssues(x.ExternalID) {
					continue
				}
				opctx = s.issueContext(opctx, c, m, x)
				if attempted != nil {
					attempted[x.ExternalID] = true
				}
				var issue map[string]any
				issue, err = s.trackerIssue(opctx, c, x.ExternalID)
				if err == nil {
					in, reason := targetedTrackerSelection(c, issue)
					if !in && reason != "" {
						x.State = "out_of_scope"
						x.Error = reason
						err = s.saveTrackerState(opctx, m, x, true)
					} else {
						err = s.reconcileIssue(opctx, c, m, x, issue, in)
					}
				} else if !errors.Is(err, errTrackerStale) {
					err = s.recordFailure(opctx, x, err)
				}
				s.releaseTrackerIssues(x.ExternalID)
			case "publish":
				err = s.publishPending(opctx, c, op.id)
			case "links":
				err = s.outgoingTrackerLinks(opctx, c, op.id, op.payload, op.generation)
			}
		}
		record, _ := s.trackerRecord(op.local)
		if errors.Is(err, errTrackerNeedsReconciliation) || (err == nil && op.kind == "update" && record.State == "out_of_scope") {
			// Charging a targeted retry would also block full reconciliation.
			if _, e := s.db.Exec("UPDATE tracker_outbox SET error=? WHERE id=? AND generation=?", errTrackerNeedsReconciliation.Error(), op.id, op.generation); e != nil {
				slog.ErrorContext(ctx, "Cannot defer Tracker upload", "error", e)
			}
			continue
		}
		run := trackerRunFrom(opctx)
		if err == nil && record.State == "error" {
			s.db.Exec("UPDATE tracker_outbox SET next_attempt=? WHERE id=? AND generation=? AND attempts=0", time.Now().Add(time.Duration(max(30, c.Interval))*time.Second).Unix(), op.id, op.generation)
		}
		slog.InfoContext(ctx, "Tracker outgoing operation", "kind", op.kind, "project_id", op.project, "local_id", op.local, "external_id", record.ExternalID, "conflicts", len(record.Conflicts), "attempt", op.attempts+1, "duration_ms", time.Since(started).Milliseconds(), "remote_requests", run.requests.Load(), "retry", err != nil, "stale", errors.Is(err, errTrackerStale))
		if err != nil && !errors.Is(err, errTrackerStale) {
			s.db.Exec("UPDATE tracker_outbox SET error=?,attempts=attempts+1,next_attempt=? WHERE id=? AND generation=? AND attempts=?", err.Error(), retryTime(err, time.Now().Add(30*time.Second).Unix()), op.id, op.generation, op.attempts)
		}
		if httpCode(err) == 401 || httpCode(err) == 429 {
			return err
		}
	}
	return nil
}

// Queue identity is explicit in an issue response. Arbitrary query membership
// cannot be inferred from GET; never broaden a targeted upload into a search.
func targetedTrackerSelection(c TrackerConfig, issue map[string]any) (bool, string) {
	queue, _ := issue["queue"].(string)
	if object, ok := issue["queue"].(map[string]any); ok {
		queue, _ = object["key"].(string)
	}
	query := false
	for _, sel := range c.Selections {
		if sel.Query != "" {
			query = true
			continue
		}
		if queue != "" && sel.Queue == queue {
			return true, ""
		}
	}
	if query {
		return false, "Targeted upload paused: arbitrary query membership cannot be verified safely; run manual synchronization or configure an explicit queue selection"
	}
	return false, ""
}
