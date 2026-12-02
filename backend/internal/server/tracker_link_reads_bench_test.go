package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func BenchmarkTrackerFullLinkRead(b *testing.B) {
	b.Setenv("ROADMAP_TRACKER_TOKEN", "benchmark-token")
	db, err := OpenDB(filepath.Join(b.TempDir(), "roadmap.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO tracker_connection(id,config) VALUES('tracker',?)",
		jsonText(TrackerConnectionConfig{Enabled: true, OrgID: "benchmark", OrgHeader: "X-Org-ID", Auth: "OAuth"})); err != nil {
		b.Fatal(err)
	}
	var requests atomic.Int64
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		time.Sleep(450 * time.Millisecond)
		fmt.Fprint(w, `{"links":[]}`)
	}))
	defer remote.Close()
	s := &Server{db: db, tracker: newTrackerClient()}
	s.tracker.origin = remote.URL
	cfg := TrackerConfig{Enabled: true, OrgID: "benchmark", OrgHeader: "X-Org-ID", Auth: "OAuth", Links: []TrackerLinkMapping{{Type: "depends"}}}
	locals := map[string]string{}
	for i := 1; i <= 16; i++ {
		locals[fmt.Sprint(i)] = fmt.Sprintf("milestone-%d", i)
	}

	b.ResetTimer()
	for range b.N {
		s.writeMu.Lock()
		err := s.reconcileEdges(s.trackerContext(context.Background()), cfg, locals)
		s.writeMu.Unlock()
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(requests.Load())/float64(b.N), "http_requests/op")
}
