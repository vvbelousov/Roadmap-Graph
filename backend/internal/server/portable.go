package server

import (
	"encoding/json"
	"fmt"
	"net/http"
)

type portableGraph struct {
	Version int   `json:"version"`
	Graph   Graph `json:"graph"`
}

const portableLimit = 32 << 20

func (s *Server) exportGraph(w http.ResponseWriter, r *http.Request) {
	graph, err := s.graph()
	if err != nil {
		dbfail(w, err)
		return
	}
	data, err := json.Marshal(portableGraph{1, graph})
	if err != nil {
		fail(w, 500, "Could not encode graph")
		return
	}
	if len(data) > portableLimit {
		fail(w, 413, "Graph exceeds the portable file limit")
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="roadmap-graph.json"`)
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func validatePortable(g Graph) error {
	projects, milestones, dependencies, edges := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	slugs := map[string]bool{}
	indegree := map[string]int{}
	outgoing := map[string][]string{}
	validID := func(id string) bool { return len(id) <= 128 && slugRE.MatchString(id) }
	for _, p := range g.Projects {
		if !validID(p.ID) || projects[p.ID] || slugs[p.Slug] || p.Revision < 0 {
			return fmt.Errorf("Invalid or duplicate project ID or revision")
		}
		if err := validateProject(p); err != nil {
			return err
		}
		projects[p.ID], slugs[p.Slug] = true, true
	}
	for _, m := range g.Milestones {
		if !validID(m.ID) || milestones[m.ID] || !projects[m.ProjectID] || m.Revision < 0 {
			return fmt.Errorf("Invalid milestone ID, project or revision")
		}
		if err := validateMilestone(m); err != nil {
			return err
		}
		milestones[m.ID] = true
	}
	for _, d := range g.Dependencies {
		key := edgeKey(d)
		if !validID(d.ID) || dependencies[d.ID] || edges[key] || !milestones[d.PrerequisiteID] ||
			!milestones[d.DependentID] || d.PrerequisiteID == d.DependentID || !has([]string{"requires", "related_to"}, d.Type) {
			return fmt.Errorf("Invalid or duplicate dependency")
		}
		dependencies[d.ID], edges[key] = true, true
		if d.Type == "requires" {
			indegree[d.DependentID]++
			outgoing[d.PrerequisiteID] = append(outgoing[d.PrerequisiteID], d.DependentID)
		}
	}
	ready := []string{}
	for id := range milestones {
		if indegree[id] == 0 {
			ready = append(ready, id)
		}
	}
	for i := 0; i < len(ready); i++ {
		for _, next := range outgoing[ready[i]] {
			indegree[next]--
			if indegree[next] == 0 {
				ready = append(ready, next)
			}
		}
	}
	if len(ready) != len(milestones) {
		return fmt.Errorf("Hard dependency cycle")
	}
	return nil
}

func (s *Server) importGraph(w http.ResponseWriter, r *http.Request) {
	var file struct {
		Version int    `json:"version"`
		Graph   *Graph `json:"graph"`
	}
	if !decodeLimited(w, r, &file, portableLimit) {
		return
	}
	if file.Version != 1 {
		fail(w, 422, "Unsupported portable graph version")
		return
	}
	if file.Graph == nil || file.Graph.Projects == nil || file.Graph.Milestones == nil || file.Graph.Dependencies == nil {
		fail(w, 422, "A portable graph requires projects, milestones and dependencies arrays")
		return
	}
	if err := validatePortable(*file.Graph); err != nil {
		fail(w, 422, err.Error())
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		dbfail(w, err)
		return
	}
	defer tx.Rollback()
	var occupied int
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects) OR EXISTS(SELECT 1 FROM tracker_records)
		OR EXISTS(SELECT 1 FROM tracker_publications)`).Scan(&occupied)
	if err != nil {
		dbfail(w, err)
		return
	}
	if occupied != 0 {
		fail(w, 409, "Portable graph import requires an empty graph without Tracker bindings or publication history")
		return
	}
	for _, p := range file.Graph.Projects {
		_, err = tx.Exec(`INSERT INTO projects(id,name,slug,description,color,icon,sort_order,created_at,updated_at,revision)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, p.ID, p.Name, p.Slug, p.Description, p.Color, p.Icon, p.SortOrder, p.CreatedAt, p.UpdatedAt, max(1, p.Revision))
		if err != nil {
			dbfail(w, err)
			return
		}
	}
	for _, m := range file.Graph.Milestones {
		_, err = tx.Exec(`INSERT INTO milestones(id,project_id,title,description,milestone_type,version,planned_date,completed_date,status,owner,external_url,created_at,updated_at,revision)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, m.ID, m.ProjectID, m.Title, m.Description, m.Type, m.Version, m.PlannedDate, m.CompletedDate, m.Status, m.Owner, m.ExternalURL, m.CreatedAt, m.UpdatedAt, max(1, m.Revision))
		if err != nil {
			dbfail(w, err)
			return
		}
	}
	for _, d := range file.Graph.Dependencies {
		if _, err = tx.Exec("INSERT INTO dependencies VALUES(?,?,?,?,?)", d.ID, d.PrerequisiteID, d.DependentID, d.Type, d.CreatedAt); err != nil {
			dbfail(w, err)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		dbfail(w, err)
		return
	}
	respond(w, 201, map[string]int{"projects": len(file.Graph.Projects), "milestones": len(file.Graph.Milestones), "dependencies": len(file.Graph.Dependencies)})
}
