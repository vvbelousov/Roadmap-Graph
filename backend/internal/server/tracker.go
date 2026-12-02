package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

type TrackerField struct {
	Field    string `json:"field"`
	Writable bool   `json:"writable"`
	Codec    string `json:"codec"`
}
type TrackerSelection struct {
	ID        string   `json:"id,omitempty"`
	Queue     string   `json:"queue"`
	Query     string   `json:"query"`
	ProjectID string   `json:"project_id"`
	Project   *Project `json:"new_project,omitempty"`
}
type TrackerLinkMapping struct {
	Type         string `json:"type"`
	Direction    string `json:"direction"`
	LocalType    string `json:"local_type"`
	Relationship string `json:"relationship"`
}

// TrackerConfig is an internal, resolved execution context (and legacy migration format).
// Public APIs accept the separate connection/project types in tracker_project.go.
type TrackerConfig struct {
	ProjectID     string                  `json:"-"`
	Revision      int                     `json:"revision,omitempty"`
	Enabled       bool                    `json:"enabled"`
	OrgID         string                  `json:"org_id"`
	OrgHeader     string                  `json:"org_header"`
	Auth          string                  `json:"auth"`
	Interval      int                     `json:"poll_interval_seconds"`
	Selections    []TrackerSelection      `json:"selections"`
	Fields        map[string]TrackerField `json:"fields"`
	DateTimeZone  string                  `json:"date_time_zone,omitempty"`
	Statuses      map[string]string       `json:"statuses"`
	WriteStatuses map[string]string       `json:"write_statuses"`
	Links         []TrackerLinkMapping    `json:"links"`
}
type TrackerRecord struct {
	BindingRevision int64                      `json:"-"`
	Excluded        bool                       `json:"excluded"`
	ConflictToken   string                     `json:"conflict_token,omitempty"`
	LocalRevision   int64                      `json:"local_revision"`
	ProjectID       string                     `json:"project_id"`
	ExternalID      string                     `json:"external_id"`
	ConnectionID    string                     `json:"connection_id"`
	Key             string                     `json:"issue_key"`
	LocalID         string                     `json:"local_id"`
	URL             string                     `json:"url"`
	Version         int                        `json:"version"`
	Baseline        map[string]string          `json:"baseline"`
	State           string                     `json:"state"`
	Error           string                     `json:"error"`
	Conflicts       map[string]TrackerConflict `json:"conflicts"`
}
type TrackerConflict struct {
	Baseline string `json:"baseline"`
	Local    string `json:"local"`
	Remote   string `json:"remote"`
}
type TrackerPreviewItem struct {
	Relink     bool              `json:"relink,omitempty"`
	ExternalID string            `json:"external_id"`
	Key        string            `json:"issue_key"`
	Version    int               `json:"version"`
	Milestone  Milestone         `json:"milestone"`
	Fields     map[string]string `json:"fields"`
}
type TrackerNotice struct {
	Key     string   `json:"issue_key"`
	Reason  string   `json:"reason"`
	Reasons []string `json:"reasons,omitempty"`
	EdgeKey string   `json:"edge_key,omitempty"`
}
type TrackerUnmappedStatus struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}
type TrackerPreview struct {
	ProjectID        string                  `json:"project_id"`
	UnmappedStatuses []TrackerUnmappedStatus `json:"unmapped_statuses"`
	ID               string                  `json:"id"`
	Projects         []Project               `json:"projects"`
	Items            []TrackerPreviewItem    `json:"milestones"`
	Links            []Dependency            `json:"links"`
	Skipped          []TrackerNotice         `json:"skipped"`
	Warnings         []TrackerNotice         `json:"warnings"`
}

func jsonText(v any) string { b, _ := json.Marshal(v); return string(b) }
func defaultTrackerConfig() TrackerConfig {
	return TrackerConfig{OrgHeader: "X-Org-ID", Auth: "OAuth", Interval: 300, Selections: []TrackerSelection{}, Fields: map[string]TrackerField{"title": {"summary", true, "string"}, "description": {"description", true, "string"}, "planned_date": {"dueDate", true, "date"}, "status": {"status", false, "status"}}, Statuses: map[string]string{}, WriteStatuses: map[string]string{}, Links: []TrackerLinkMapping{}}
}

// Shared settings contain no project mappings, including when no project exists.
func (s *Server) trackerConfig() (TrackerConfig, error) {
	g, e := s.connectionConfig()
	return TrackerConfig{Enabled: g.Enabled, OrgID: g.OrgID, OrgHeader: g.OrgHeader, Auth: g.Auth, Interval: g.Interval, Revision: g.Revision}, e
}

var trackerIssueKeyRE = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*)-[0-9]+$`)

func validateTrackerSelection(sel TrackerSelection) error {
	if (sel.Queue == "") == (sel.Query == "") {
		return fmt.Errorf("choose queue or query for each selection")
	}
	if parts := trackerIssueKeyRE.FindStringSubmatch(sel.Queue); parts != nil {
		return fmt.Errorf("Queue selection contains issue key %s; use queue %s or search query Key: %s", sel.Queue, parts[1], sel.Queue)
	}
	return nil
}

var mappedFields = []string{"title", "description", "planned_date", "completed_date", "status", "owner", "version"}

func validateTracker(c TrackerConfig) error {
	if !has([]string{"X-Org-ID", "X-Cloud-Org-ID"}, c.OrgHeader) || !has([]string{"OAuth", "Bearer"}, c.Auth) || c.Auth == "Bearer" && c.OrgHeader != "X-Cloud-Org-ID" {
		return fmt.Errorf("invalid organization header or authentication")
	}
	if strings.TrimSpace(c.OrgID) == "" || strings.ContainsAny(c.OrgID, "\r\n") || c.Interval < 30 || c.Interval > 86400 {
		return fmt.Errorf("organization and polling interval (30–86400 seconds) required")
	}
	if len(c.Selections) == 0 || len(c.Selections) > 50 {
		return fmt.Errorf("configure 1–50 selections")
	}
	if c.Fields["title"].Field != "summary" || c.Fields["title"].Codec != "string" || c.Fields["planned_date"].Field == "" {
		return fmt.Errorf("summary title and planned date mappings required")
	}
	used := map[string]bool{}
	for k, f := range c.Fields {
		if !has(mappedFields, k) || f.Field == "" || used[f.Field] || !has([]string{"string", "date", "datetime", "id", "single_id", "status"}, f.Codec) {
			return fmt.Errorf("invalid or duplicate field mapping: %s", k)
		}
		used[f.Field] = true
		if k == "status" && (f.Field != "status" || f.Codec != "status") {
			return fmt.Errorf("status requires status codec")
		}
		isDate := k == "planned_date" || k == "completed_date"
		if isDate && f.Codec != "date" && f.Codec != "datetime" {
			return fmt.Errorf("dates require date or datetime codec")
		}
		if f.Codec == "datetime" && (!isDate || f.Writable) {
			return fmt.Errorf("datetime is only supported for read-only milestone dates")
		}
		if has([]string{"id", "key", "unique", "queue", "version", "status"}, f.Field) && k != "status" {
			return fmt.Errorf("reserved Tracker field")
		}
	}
	if _, err := trackerDateTimeLocation(c.DateTimeZone); err != nil {
		return err
	}
	for _, v := range c.Statuses {
		if !has([]string{"planned", "in_progress", "completed", "delayed", "cancelled"}, v) {
			return fmt.Errorf("invalid local status")
		}
	}
	for local, remote := range c.WriteStatuses {
		if c.Statuses[remote] != local {
			return fmt.Errorf("write status must map back to local status")
		}
	}
	for _, sel := range c.Selections {
		if e := validateTrackerSelection(sel); e != nil {
			return e
		}
		if sel.ProjectID == "" && sel.Project == nil {
			return fmt.Errorf("selection requires a project")
		}
		if sel.Project != nil {
			if sel.ProjectID != "" {
				return fmt.Errorf("choose existing or new project")
			}
			if e := validateProject(*sel.Project); e != nil {
				return e
			}
		}
	}
	keys := map[string]bool{}
	localTypes := map[string]bool{}
	for _, l := range c.Links {
		key := l.Type
		if keys[key] || localTypes[l.LocalType] || l.Type == "" || !has([]string{"inward", "outward"}, l.Direction) || !has([]string{"requires", "related_to"}, l.LocalType) || !has([]string{"is dependent by", "depends on", "relates", "is subtask for", "is parent task for"}, l.Relationship) {
			return fmt.Errorf("invalid or duplicate link mapping")
		}
		keys[key] = true
		localTypes[l.LocalType] = true
	}
	return nil
}
func (s *Server) trackerRecords() ([]TrackerRecord, error) {
	out := []TrackerRecord{}
	rows, e := s.db.Query("SELECT r.external_id,r.connection_id,r.issue_key,COALESCE(r.local_id,''),r.url,r.version,r.baseline,r.state,r.error,r.conflicts,COALESCE(r.project_id,''),COALESCE(m.revision,0),r.excluded,r.binding_revision FROM tracker_records r LEFT JOIN milestones m ON m.id=r.local_id ORDER BY r.issue_key")
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var x TrackerRecord
		var b, c string
		if e = rows.Scan(&x.ExternalID, &x.ConnectionID, &x.Key, &x.LocalID, &x.URL, &x.Version, &b, &x.State, &x.Error, &c, &x.ProjectID, &x.LocalRevision, &x.Excluded, &x.BindingRevision); e != nil {
			return out, e
		}
		json.Unmarshal([]byte(b), &x.Baseline)
		json.Unmarshal([]byte(c), &x.Conflicts)
		out = append(out, x)
	}
	return out, rows.Err()
}
func (x TrackerRecord) conflictToken() string {
	if x.State != "conflict" || len(x.Conflicts) == 0 {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(jsonText([]any{x.ExternalID, x.LocalID, x.ProjectID, x.Conflicts}))))
}

func localFields(m Milestone) map[string]string {
	return map[string]string{"title": m.Title, "description": m.Description, "planned_date": m.PlannedDate, "completed_date": m.CompletedDate, "status": m.Status, "owner": m.Owner, "version": m.Version}
}
func setFields(m *Milestone, f map[string]string) {
	for k, v := range f {
		switch k {
		case "title":
			m.Title = v
		case "description":
			m.Description = v
		case "planned_date":
			m.PlannedDate = v
		case "completed_date":
			m.CompletedDate = v
		case "status":
			m.Status = v
		case "owner":
			m.Owner = v
		case "version":
			m.Version = v
		}
	}
}
func remoteFields(issue map[string]any, c TrackerConfig) (map[string]string, error) {
	out := map[string]string{}
	for k, f := range c.Fields {
		v := issue[f.Field]
		s := ""
		if v != nil {
			switch f.Codec {
			case "string", "date", "datetime":
				var ok bool
				s, ok = v.(string)
				if !ok {
					return nil, fmt.Errorf("field %s is not a scalar string", f.Field)
				}
			case "id", "status":
				if o, ok := v.(map[string]any); ok {
					if f.Codec == "status" {
						s, _ = o["key"].(string)
					} else {
						s = fmt.Sprint(o["id"])
					}
				} else {
					s, _ = v.(string)
				}
			case "single_id":
				a, ok := v.([]any)
				if !ok || len(a) > 1 {
					return nil, fmt.Errorf("field %s requires zero or one version", f.Field)
				}
				if len(a) == 1 {
					o, ok := a[0].(map[string]any)
					if !ok {
						return nil, fmt.Errorf("invalid version field")
					}
					s = fmt.Sprint(o["id"])
				}
			}
		}
		if f.Codec == "date" && s != "" && !date(s) {
			return nil, fmt.Errorf("field %s requires ISO date-only data", f.Field)
		}
		if f.Codec == "datetime" && s != "" {
			var err error
			s, err = trackerCalendarDate(s, c.DateTimeZone)
			if err != nil {
				return nil, fmt.Errorf("field %s requires ISO date-time data with a time zone", f.Field)
			}
		}
		if f.Codec == "status" {
			var ok bool
			s, ok = c.Statuses[s]
			if !ok {
				return nil, fmt.Errorf("unmapped Tracker status: %s", trackerStatusKey(issue[f.Field]))
			}
		}
		out[k] = s
	}
	return out, nil
}
func trackerStatusKey(v any) string {
	if status, ok := v.(map[string]any); ok {
		key, _ := status["key"].(string)
		return key
	}
	key, _ := v.(string)
	return key
}

func remoteValue(v string, f TrackerField) any {
	if f.Codec == "single_id" && v == "" {
		return []any{}
	}
	if v == "" {
		return nil
	}
	if f.Codec == "single_id" {
		return []any{map[string]string{"id": v}}
	}
	if f.Codec == "id" {
		return map[string]string{"id": v}
	}
	return v
}
func issueIdentity(v map[string]any) (string, string, int, error) {
	id, _ := v["id"].(string)
	key, _ := v["key"].(string)
	ver, _ := v["version"].(float64)
	if id == "" || key == "" || ver < 1 {
		return "", "", 0, fmt.Errorf("issue identity/version missing")
	}
	return id, key, int(ver), nil
}
func trackerURL(key string) string { return "https://tracker.yandex.ru/" + url.PathEscape(key) }
func insertMilestone(tx *sql.Tx, m Milestone) error {
	_, e := tx.Exec("INSERT INTO milestones(id,project_id,title,description,milestone_type,version,planned_date,completed_date,status,owner,external_url,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", m.ID, m.ProjectID, m.Title, m.Description, m.Type, m.Version, m.PlannedDate, m.CompletedDate, m.Status, m.Owner, m.ExternalURL, m.CreatedAt, m.UpdatedAt)
	return e
}
func updateMilestone(tx *sql.Tx, m Milestone) error {
	_, e := tx.Exec("UPDATE milestones SET project_id=?,title=?,description=?,milestone_type=?,version=?,planned_date=?,completed_date=?,status=?,owner=?,external_url=?,updated_at=? WHERE id=?", m.ProjectID, m.Title, m.Description, m.Type, m.Version, m.PlannedDate, m.CompletedDate, m.Status, m.Owner, m.ExternalURL, now(), m.ID)
	return e
}
func saveRecord(tx *sql.Tx, x TrackerRecord) error {
	if x.LocalID != "" {
		if e := tx.QueryRow("SELECT project_id FROM milestones WHERE id=?", x.LocalID).Scan(&x.ProjectID); e != nil {
			return e
		}
	}
	var local any = x.LocalID
	if x.LocalID == "" {
		local = nil
	}
	res, e := tx.Exec(`INSERT INTO tracker_records(external_id,connection_id,issue_key,local_id,url,version,baseline,state,error,conflicts,project_id) VALUES(?,'tracker',?,?,?,?,?,?,?,?,?) ON CONFLICT(external_id) DO UPDATE SET issue_key=excluded.issue_key,local_id=excluded.local_id,url=excluded.url,version=excluded.version,baseline=excluded.baseline,state=excluded.state,error=excluded.error,conflicts=excluded.conflicts,project_id=excluded.project_id,excluded=0 WHERE tracker_records.local_id IS excluded.local_id AND tracker_records.project_id IS excluded.project_id`, x.ExternalID, x.Key, local, x.URL, x.Version, jsonText(x.Baseline), x.State, x.Error, jsonText(x.Conflicts), nullableProject(x.ProjectID))
	if e == nil {
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("External issue is already linked to another milestone or excluded")
		}
	}
	return e
}
func nullableProject(id string) any {
	if id == "" {
		return nil
	}
	return id
}
func enqueue(tx *sql.Tx, id, kind, payload string) error {
	var project, raw string
	if e := tx.QueryRow("SELECT project_id FROM milestones WHERE id=?", id).Scan(&project); e != nil {
		return e
	}
	context := ""
	e := tx.QueryRow("SELECT config FROM tracker_project_config WHERE project_id=?", project).Scan(&raw)
	if e != nil && e != sql.ErrNoRows {
		return e
	}
	if e == nil {
		var p ProjectTrackerConfig
		if e = json.Unmarshal([]byte(raw), &p); e != nil {
			return e
		}
		context = mappingHash(p)
	}
	var organization string
	if e = tx.QueryRow("SELECT json_extract(config,'$.org_header') || ':' || json_extract(config,'$.org_id') FROM tracker_connection WHERE id='tracker'").Scan(&organization); e != nil && e != sql.ErrNoRows {
		return e
	}
	_, e = tx.Exec("INSERT INTO tracker_outbox(id,local_id,kind,payload,project_id,context_hash,organization) VALUES(?,?,?,?,?,?,?) ON CONFLICT(local_id,kind) DO UPDATE SET generation=tracker_outbox.generation+1,payload=CASE WHEN excluded.kind='links' AND tracker_outbox.payload!='{}' THEN json_patch(tracker_outbox.payload,excluded.payload) ELSE tracker_outbox.payload END,error=CASE WHEN tracker_outbox.error=? THEN '' ELSE tracker_outbox.error END", token(), id, kind, payload, project, context, organization, errTrackerNeedsReconciliation.Error())
	return e
}
func (s *Server) fingerprint(projectID string) (string, error) {
	g, e := s.graph()
	if e != nil {
		return "", e
	}
	// Sync bookkeeping timestamps alone do not invalidate a reviewable preview.
	for i := range g.Milestones {
		g.Milestones[i].UpdatedAt = ""
	}
	for i := range g.Projects {
		g.Projects[i].UpdatedAt = ""
	}
	c, e := s.resolveTrackerConfig(projectID)
	if e != nil {
		return "", e
	}
	records, e := s.trackerRecords()
	if e != nil {
		return "", e
	}
	configs := []any{}
	rows, e := s.db.Query("SELECT project_id,config,revision FROM tracker_project_config ORDER BY project_id")
	if e != nil {
		return "", e
	}
	for rows.Next() {
		var id, raw string
		var revision int
		if e = rows.Scan(&id, &raw, &revision); e != nil {
			rows.Close()
			return "", e
		}
		configs = append(configs, []any{id, raw, revision})
	}
	rows.Close()
	return fmt.Sprintf("%x", sha256.Sum256([]byte(jsonText([]any{g, c, records, configs})))), nil
}
func checkEdges(g Graph, ds []Dependency) error {
	for _, d := range ds {
		if d.PrerequisiteID == d.DependentID {
			return fmt.Errorf("self dependency: %s", d.PrerequisiteID)
		}
		if d.Type == "requires" && has(Reach(g.Dependencies, d.DependentID, false), d.PrerequisiteID) {
			return fmt.Errorf("hard dependency cycle: %s → %s", d.PrerequisiteID, d.DependentID)
		}
		exists := false
		for _, old := range g.Dependencies {
			if edgeKey(old) == edgeKey(d) {
				exists = true
			}
		}
		if !exists {
			g.Dependencies = append(g.Dependencies, d)
		}
	}
	return nil
}
func edgeKey(d Dependency) string {
	a, b := d.PrerequisiteID, d.DependentID
	if d.Type == "related_to" && a > b {
		a, b = b, a
	}
	return a + "|" + b + "|" + d.Type
}
func parseEdge(k string) Dependency {
	p := strings.Split(k, "|")
	return Dependency{PrerequisiteID: p[0], DependentID: p[1], Type: p[2]}
}
func (s *Server) makePreview(ctx context.Context, c TrackerConfig) (TrackerPreview, error) {
	for _, sel := range c.Selections {
		if e := validateTrackerSelection(sel); e != nil {
			return TrackerPreview{}, e
		}
	}
	p := TrackerPreview{ProjectID: c.ProjectID, ID: token(), Projects: []Project{}, Items: []TrackerPreviewItem{}, Links: []Dependency{}, Skipped: []TrackerNotice{}, Warnings: []TrackerNotice{}, UnmappedStatuses: []TrackerUnmappedStatus{}}
	g, e := s.graph()
	if e != nil {
		return p, e
	}
	records, e := s.trackerRecords()
	if e != nil {
		return p, e
	}
	known := map[string]TrackerRecord{}
	for _, x := range records {
		known[x.ExternalID] = x
	}
	milestones := make(map[string]Milestone, len(g.Milestones))
	for _, m := range g.Milestones {
		milestones[m.ID] = m
	}
	issues := map[string]map[string]any{}
	locals := map[string]string{}
	seen := map[string]string{}
	unmapped := map[string]*TrackerUnmappedStatus{}
	for _, sel := range c.Selections {
		pid := sel.ProjectID
		if sel.Project != nil {
			pr := *sel.Project
			pr.ID = fmt.Sprintf("tracker-project-%x", sha256.Sum256([]byte(pr.Slug)))
			pr.CreatedAt = now()
			pr.UpdatedAt = pr.CreatedAt
			for _, existing := range g.Projects {
				if existing.Slug == pr.Slug {
					pr = existing
				}
			}
			pid = pr.ID
			if strings.HasPrefix(pid, "tracker-project-") {
				p.Projects = append(p.Projects, pr)
			}
		} else {
			exists := false
			for _, pr := range g.Projects {
				if pr.ID == pid {
					exists = true
				}
			}
			if !exists {
				return p, fmt.Errorf("selection project not found")
			}
		}
		body := map[string]any{"filter": map[string]string{"queue": sel.Queue}}
		if sel.Query != "" {
			body = map[string]any{"query": sel.Query}
		}
		batch, e := s.trackerSearch(ctx, c, body)
		if e != nil {
			return p, e
		}
		for _, v := range batch {
			id, key, ver, e := issueIdentity(v)
			if e != nil {
				return p, e
			}
			if old, ok := seen[id]; ok {
				if old != pid {
					return p, fmt.Errorf("issue %s matches selections with different projects", key)
				}
				continue
			}
			seen[id] = pid
			if x, ok := known[id]; ok {
				switch {
				case x.Excluded:
					p.Skipped = append(p.Skipped, TrackerNotice{Key: key, Reason: "Issue is excluded from imports"})
				case x.ProjectID != "" && x.ProjectID != pid:
					p.Skipped = append(p.Skipped, TrackerNotice{Key: key, Reason: "Issue is already linked to another Roadmap project"})
				case x.State != "unlinked" && x.LocalID != "":
					locals[id] = x.LocalID
					issues[id] = v
				case x.State == "unlinked" && x.LocalID != "" && milestones[x.LocalID].ProjectID == pid:
					p.Items = append(p.Items, TrackerPreviewItem{Relink: true, ExternalID: id, Key: key, Milestone: milestones[x.LocalID]})
				}
				continue
			}
			if mapping, ok := c.Fields["status"]; ok {
				statusKey := trackerStatusKey(v[mapping.Field])
				if _, mapped := c.Statuses[statusKey]; !mapped && statusKey != "" {
					item := unmapped[statusKey]
					if item == nil {
						name := statusKey
						if raw, ok := v[mapping.Field].(map[string]any); ok {
							if display, ok := raw["display"].(string); ok && display != "" {
								name = display
							}
						}
						item = &TrackerUnmappedStatus{Key: statusKey, Name: name}
						unmapped[statusKey] = item
					}
					item.Count++
				}
			}
			f, e := remoteFields(v, c)
			reasons := []string{}
			if e != nil {
				reasons = append(reasons, e.Error())
			}
			planned := c.Fields["planned_date"].Field
			if v[planned] == nil || v[planned] == "" {
				reasons = append(reasons, fmt.Sprintf("Missing planned date: Tracker field %s is empty", planned))
			}
			if len(reasons) > 0 {
				p.Skipped = append(p.Skipped, TrackerNotice{Key: key, Reason: strings.Join(reasons, "; "), Reasons: reasons})
				continue
			}
			m := Milestone{ID: token(), ProjectID: pid, Type: "release", Status: "planned", ExternalURL: trackerURL(key), CreatedAt: now(), UpdatedAt: now()}
			setFields(&m, f)
			if e = validateMilestone(m); e != nil {
				p.Skipped = append(p.Skipped, TrackerNotice{Key: key, Reason: e.Error()})
				continue
			}
			locals[id] = m.ID
			issues[id] = v
			p.Items = append(p.Items, TrackerPreviewItem{ExternalID: id, Key: key, Version: ver, Milestone: m, Fields: f})
		}
	}
	for _, status := range unmapped {
		p.UnmappedStatuses = append(p.UnmappedStatuses, *status)
	}
	sort.Slice(p.UnmappedStatuses, func(i, j int) bool { return p.UnmappedStatuses[i].Key < p.UnmappedStatuses[j].Key })
	locals, e = s.eligibleTrackerLocals(c, locals)
	if e != nil {
		return p, e
	}
	edges, warnings, e := s.fetchEdges(ctx, c, locals)
	if e != nil {
		return p, e
	}
	p.Warnings = append(p.Warnings, warnings...)
	newIDs := map[string]bool{}
	for _, it := range p.Items {
		if !it.Relink {
			newIDs[it.Milestone.ID] = true
		}
	}
	for _, d := range edges {
		if newIDs[d.PrerequisiteID] || newIDs[d.DependentID] {
			p.Links = append(p.Links, d)
		}
	}
	if e = checkEdges(g, p.Links); e != nil {
		return p, e
	}
	return p, nil
}
func (s *Server) applyPreview(p TrackerPreview) error {
	g, e := s.graph()
	if e != nil {
		return e
	}
	if e = checkEdges(g, p.Links); e != nil {
		return e
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, pr := range p.Projects {
		if _, e = tx.Exec("INSERT OR IGNORE INTO projects VALUES(?,?,?,?,?,?,?,?,?)", pr.ID, pr.Name, pr.Slug, pr.Description, pr.Color, pr.Icon, pr.SortOrder, pr.CreatedAt, pr.UpdatedAt); e != nil {
			return e
		}
	}
	for _, it := range p.Items {
		if it.Relink {
			if e = restoreTrackerBinding(tx, it.Milestone.ID, it.ExternalID, false); e != nil {
				return e
			}
			continue
		}
		if e = insertMilestone(tx, it.Milestone); e != nil {
			return e
		}
		if e = saveRecord(tx, TrackerRecord{ExternalID: it.ExternalID, Key: it.Key, LocalID: it.Milestone.ID, URL: it.Milestone.ExternalURL, Version: it.Version, Baseline: it.Fields, State: "synchronized", Conflicts: map[string]TrackerConflict{}}); e != nil {
			return e
		}
	}
	for _, d := range p.Links {
		if _, e = tx.Exec("INSERT OR IGNORE INTO dependencies VALUES(?,?,?,?,?)", token(), d.PrerequisiteID, d.DependentID, d.Type, now()); e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO tracker_edges(edge_key,baseline) VALUES(?,1) ON CONFLICT(edge_key) DO UPDATE SET baseline=1", edgeKey(d)); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("DELETE FROM tracker_previews WHERE project_id=?", p.ProjectID); e != nil {
		return e
	}
	return tx.Commit()
}

// StartTracker uses one bounded worker for incoming and outgoing work. The outbox
// is durable; the notification only avoids waiting for the retry ticker.
func (s *Server) StartTracker(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		next := time.Now().Add(time.Second)
		s.wakeTracker() // recover durable pending operations after restart
		for {
			select {
			case <-ctx.Done():
				return
			case id := <-s.trackerManual:
				s.syncTracker(ctx, TrackerConfig{ProjectID: id})
				// A duplicate accepted before lease acquisition is already covered.
				select {
				case queued := <-s.trackerManual:
					if queued != id && id != "" {
						select {
						case s.trackerManual <- queued:
						default:
						}
					}
				default:
				}
			case <-s.trackerWake:
				s.processTrackerOutbox(ctx)
			case <-ticker.C:
				s.processTrackerOutbox(ctx)
				if !time.Now().Before(next) {
					err := s.syncTracker(ctx, TrackerConfig{})
					c, _ := s.connectionConfig()
					delay := time.Duration(max(30, c.Interval)) * time.Second
					if errors.Is(err, errTrackerStale) {
						delay = 2 * time.Second
					}
					next = time.Now().Add(delay)
				}
			}
		}
	}()
	return done
}

// Field identity and format anchor persisted baselines. Status mappings can be
// corrected after import: their new normalized values go through the usual
// three-way merge, so disputed local status edits remain explicit conflicts.
func sameConfigMapping(a, b TrackerConfig) bool {
	if a.OrgID != b.OrgID || a.OrgHeader != b.OrgHeader || !reflect.DeepEqual(a.Links, b.Links) || len(a.Fields) != len(b.Fields) {
		return false
	}
	for k, f := range a.Fields {
		other, ok := b.Fields[k]
		// Both date codecs use the same local date-only baseline. Moving to
		// an incoming-only timestamp on the same field preserves that contract.
		dateTimeUpgrade := f.Codec == "date" && other.Codec == "datetime" && !other.Writable
		if !ok || f.Field != other.Field || (f.Codec != other.Codec && !dateTimeUpgrade) {
			return false
		}
	}
	return true
}
