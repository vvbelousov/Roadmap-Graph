package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

type scenarioChange struct {
	ID   string `json:"milestone_id"`
	Date string `json:"planned_date"`
}

type scenarioInput struct {
	Name    string           `json:"name"`
	Changes []scenarioChange `json:"changes"`
	Token   string           `json:"preview_token,omitempty"`
}

type scenarioReview struct {
	Name    string           `json:"name"`
	Token   string           `json:"preview_token"`
	Dates   []scenarioDate   `json:"dates"`
	Added   []Conflict       `json:"new_conflicts"`
	Cleared []Conflict       `json:"cleared_conflicts"`
	Changed []conflictChange `json:"changed_conflicts"`
}

type scenarioDate struct {
	ID       string `json:"milestone_id"`
	Original string `json:"original_date"`
	Proposed string `json:"proposed_date"`
}

type conflictChange struct {
	Before Conflict `json:"before"`
	After  Conflict `json:"after"`
}

func (s *Server) planningRoutes() {
	s.mux.HandleFunc("POST /api/scenarios/preview", s.scenario)
	s.mux.HandleFunc("POST /api/scenarios/apply", s.scenario)
	s.mux.HandleFunc("GET /api/graph/export", s.exportGraph)
	s.mux.HandleFunc("POST /api/graph/import", s.importGraph)
	s.mux.HandleFunc("GET /api/audit", s.audit)
}

func reviewScenario(g Graph, draft scenarioInput) (scenarioReview, error) {
	review := scenarioReview{Name: strings.TrimSpace(draft.Name), Dates: []scenarioDate{}, Added: []Conflict{}, Cleared: []Conflict{}, Changed: []conflictChange{}}
	if review.Name == "" || len(review.Name) > 160 || len(draft.Changes) == 0 || len(draft.Changes) > 500 {
		return review, fmt.Errorf("a scenario needs a name and 1 to 500 date changes")
	}
	raw, err := json.Marshal([]any{g, review.Name, draft.Changes})
	if err != nil {
		return review, err
	}
	review.Token = fmt.Sprintf("%x", sha256.Sum256(raw))
	indices := map[string]int{}
	for i, m := range g.Milestones {
		indices[m.ID] = i
	}
	before := Conflicts(g)
	g.Milestones = slices.Clone(g.Milestones)
	seen := map[string]bool{}
	for _, change := range draft.Changes {
		i, exists := indices[change.ID]
		if !exists || seen[change.ID] || !date(change.Date) {
			return review, fmt.Errorf("invalid, duplicate or missing milestone in scenario")
		}
		seen[change.ID] = true
		if old := g.Milestones[i].PlannedDate; old != change.Date {
			review.Dates = append(review.Dates, scenarioDate{change.ID, old, change.Date})
			g.Milestones[i].PlannedDate = change.Date
		}
	}
	if len(review.Dates) == 0 {
		return review, fmt.Errorf("the scenario does not change any planned dates")
	}
	key := func(c Conflict) [2]string { return [2]string{c.PrerequisiteID, c.DependentID} }
	previous := map[[2]string]Conflict{}
	for _, c := range before {
		previous[key(c)] = c
	}
	for _, c := range Conflicts(g) {
		old, exists := previous[key(c)]
		if !exists {
			review.Added = append(review.Added, c)
		} else if old.Days != c.Days {
			review.Changed = append(review.Changed, conflictChange{old, c})
		}
		delete(previous, key(c))
	}
	for _, c := range before {
		if _, exists := previous[key(c)]; exists {
			review.Cleared = append(review.Cleared, c)
		}
	}
	return review, nil
}

func (s *Server) scenario(w http.ResponseWriter, r *http.Request) {
	var draft scenarioInput
	if !decode(w, r, &draft) {
		return
	}
	g, err := s.graph()
	if err != nil {
		fail(w, 500, "Database error")
		return
	}
	apply := r.URL.Path == "/api/scenarios/apply"
	review, err := reviewScenario(g, draft)
	if apply && (draft.Token == "" || review.Token != draft.Token) {
		fail(w, 409, "Scenario changed. Preview the current graph before applying.")
		return
	}
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	if !apply {
		respond(w, 200, review)
		return
	}

	milestones := map[string]Milestone{}
	for _, m := range g.Milestones {
		milestones[m.ID] = m
	}
	type update struct {
		m       Milestone
		binding *TrackerRecord
	}
	updates := make([]update, 0, len(review.Dates))
	// The authenticated mutation owns writeMu throughout. Validate every
	// Tracker mapping before opening the single transaction.
	for _, change := range review.Dates {
		old := milestones[change.ID]
		next := old
		next.PlannedDate = change.Proposed
		binding, err := s.prepareTrackedMilestone(next, old)
		if err != nil {
			fail(w, 422, err.Error())
			return
		}
		updates = append(updates, update{next, binding})
	}
	tx, err := s.db.Begin()
	if err != nil {
		dbfail(w, err)
		return
	}
	defer tx.Rollback()
	for _, change := range updates {
		if err = writeTrackedMilestone(tx, change.m, change.m.Revision, change.binding); err != nil {
			dbfail(w, err)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		dbfail(w, err)
		return
	}
	respond(w, 200, review)
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	type event struct {
		ID         int64  `json:"id"`
		Actor      string `json:"actor"`
		Action     string `json:"action"`
		Resource   string `json:"resource"`
		ResourceID string `json:"resource_id"`
		RecordedAt string `json:"recorded_at"`
	}
	var before int64
	if value := r.URL.Query().Get("before"); value != "" {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id < 1 {
			fail(w, 400, "Invalid audit cursor")
			return
		}
		before = id
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT id,actor,action,resource,resource_id,recorded_at FROM roadmap_audit
		WHERE (?=0 OR id < ?) ORDER BY id DESC LIMIT 100`, before, before)
	if err != nil {
		dbfail(w, err)
		return
	}
	defer rows.Close()
	items := []event{}
	for rows.Next() {
		var item event
		if err := rows.Scan(&item.ID, &item.Actor, &item.Action, &item.Resource, &item.ResourceID, &item.RecordedAt); err != nil {
			dbfail(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		dbfail(w, err)
		return
	}
	respond(w, 200, items)
}
