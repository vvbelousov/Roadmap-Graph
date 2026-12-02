package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
)

const trackerLinkReadWorkers = 4

type trackerLinkRead struct {
	edges    map[string]trackerEdge
	warnings []TrackerNotice
}

type trackerLinkRequest func(context.Context, TrackerConfig, string, string, any, any) (http.Header, error)

func (s *Server) remoteEdges(ctx context.Context, c TrackerConfig, locals map[string]string, workers int) (map[string]trackerEdge, []TrackerNotice, error) {
	configs := make(map[string]TrackerConfig, len(locals))
	ids := make([]string, 0, len(locals))
	for ext, local := range locals {
		cfg, err := s.localTrackerContext(c, local)
		if err != nil {
			return nil, nil, err
		}
		configs[ext] = cfg
		if cfg.Enabled && len(cfg.Links) > 0 {
			ids = append(ids, ext)
		}
	}
	sort.Strings(ids)
	results := make([]trackerLinkRead, len(ids))
	read := func(ctx context.Context, request trackerLinkRequest, i int) error {
		var err error
		results[i], err = readTrackerLinks(ctx, c, ids[i], locals, configs, request)
		return err
	}

	if min(workers, len(ids)) > 1 {
		if err := s.readTrackerLinksConcurrently(ctx, len(ids), workers, read); err != nil {
			return nil, nil, err
		}
	} else {
		for i := range ids {
			if err := read(ctx, s.trackerRequest, i); err != nil {
				return nil, nil, err
			}
		}
	}
	out := make(map[string]trackerEdge)
	warnings := []TrackerNotice{}
	// Tracker may list the same edge from both endpoints. Merge by source ID
	// as before so completion order cannot change edge ownership or diagnostics.
	for _, result := range results {
		for key, edge := range result.edges {
			out[key] = edge
		}
		warnings = append(warnings, result.warnings...)
	}
	return out, warnings, nil
}

func (s *Server) readTrackerLinksConcurrently(ctx context.Context, count, workers int, read func(context.Context, trackerLinkRequest, int) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	request := func(ctx context.Context, c TrackerConfig, method, path string, body, out any) (http.Header, error) {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return s.trackerRequest(ctx, c, method, path, body, out)
	}
	var next atomic.Int64
	var group sync.WaitGroup

	// Each network call borrows writeMu for validation and cooldown bookkeeping.
	// trackerRequest releases it during HTTP and revalidates the run afterward.
	s.writeMu.Unlock()
	for range min(workers, count) {
		group.Add(1)
		go func() {
			defer group.Done()
			for ctx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= count {
					return
				}
				if err := read(ctx, request, i); err != nil {
					cancel(err)
					return
				}
			}
		}()
	}
	group.Wait()
	s.writeMu.Lock()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if run := trackerRunFrom(ctx); run != nil {
		return s.validateTrackerRun(run)
	}
	return nil
}

func readTrackerLinks(ctx context.Context, c TrackerConfig, id string, locals map[string]string, configs map[string]TrackerConfig, request trackerLinkRequest) (trackerLinkRead, error) {
	result := trackerLinkRead{edges: map[string]trackerEdge{}}
	source := configs[id]
	types := make([]string, 0, len(source.Links))
	for _, mapping := range source.Links {
		types = append(types, mapping.Type)
	}
	body := map[string]any{"fields": []string{}, "linkTypes": types}
	for page := 1; page <= 10000; page++ {
		var response struct {
			Links []trackerRemoteLink `json:"links"`
		}
		path := fmt.Sprintf("%s/links/_list?perPage=100&page=%d", issuePath(id), page)
		if _, err := request(ctx, c, "POST", path, body, &response); err != nil {
			return result, err
		}
		for _, link := range response.Links {
			for _, mapping := range source.Links {
				if mapping.Type != link.Type.ID {
					continue
				}
				other, found := locals[link.Object.ID]
				if !found {
					if source.ProjectID == c.ProjectID {
						result.warnings = append(result.warnings, TrackerNotice{Key: id, Reason: "linked issue outside selection: " + link.Object.Key})
					}
					continue
				}
				if link.Direction != "inward" && link.Direction != "outward" {
					return result, fmt.Errorf("unknown link direction")
				}
				a, b := locals[id], other
				if link.Direction != mapping.Direction {
					a, b = b, a
				}
				d := Dependency{PrerequisiteID: a, DependentID: b, Type: mapping.LocalType}
				key := edgeKey(d)
				destination := configs[link.Object.ID]
				if source.ProjectID != c.ProjectID && destination.ProjectID != c.ProjectID {
					continue
				}
				if err := compatibleLink(source, destination, mapping); err != nil {
					result.warnings = append(result.warnings, TrackerNotice{Key: id, Reason: err.Error(), EdgeKey: key})
					continue
				}
				if d.Type == "related_to" {
					d = parseEdge(key)
				}
				result.edges[key] = trackerEdge{d, id, fmt.Sprint(link.ID), mapping}
			}
		}
		if len(response.Links) < 100 {
			return result, nil
		}
	}
	return result, fmt.Errorf("link pagination limit")
}
