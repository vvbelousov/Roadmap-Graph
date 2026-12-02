package server

import (
	"context"
	"strings"
	"testing"
)

func TestTrackerDateTimeCalendarDate(t *testing.T) {
	for _, tt := range []struct {
		value, zone, want string
	}{
		{"2026-12-10T21:00:00.000+0000", "Europe/Moscow", "2026-12-11"},
		{"2026-12-10T21:00:00.000Z", "Europe/Moscow", "2026-12-11"},
		{"2026-12-11T00:00:00+03:00", "", "2026-12-11"},
		{"2026-12-11T00:00:00+0300", "UTC", "2026-12-10"},
		{"2026-02-31T12:00:00Z", "", ""},
		{"2026-12-11T00:00:00", "", ""},
		{"11/12/2026 00:00", "", ""},
	} {
		got, err := trackerCalendarDate(tt.value, tt.zone)
		if got != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("%s in %q: got %q (%v), want %q", tt.value, tt.zone, got, err, tt.want)
		}
	}
}

func TestTrackerRepairsLinkedCompletionDateTimeMapping(t *testing.T) {
	c, f, cfg := trackerSetup(t)
	cfg.Fields["completed_date"] = TrackerField{"changecompletiondate", true, "date"}
	saveTestTracker(c, cfg, 200)
	f.add("1", "Imported milestone")
	importTracker(t, c)
	initial := localByExternal(t, c.s, "1")
	f.issues["1"]["status"] = map[string]any{"key": "done"}
	f.issues["1"]["changecompletiondate"] = "2026-12-10T21:00:00.000+0000"
	if err := c.s.syncTracker(context.Background(), cfg); err == nil {
		t.Fatal("expected synchronization to fail before repairing the mapping")
	}
	records, err := c.s.trackerRecords()
	if err != nil || len(records) != 1 || !strings.Contains(records[0].Error, "requires ISO date-only data") {
		t.Fatalf("expected the original date format error, got %+v (%v)", records, err)
	}

	cfg.Fields["completed_date"] = TrackerField{"changecompletiondate", true, "datetime"}
	saveTestTracker(c, cfg, 422)
	cfg.Fields["completed_date"] = TrackerField{"changecompletiondate", false, "datetime"}
	cfg.DateTimeZone = "Europe/Moscow"
	saveTestTracker(c, cfg, 200)
	cfg, err = c.s.resolveTrackerConfig(initial.ProjectID)
	if err != nil || cfg.DateTimeZone != "Europe/Moscow" {
		t.Fatalf("time zone was not saved: %q (%v)", cfg.DateTimeZone, err)
	}
	syncOK(t, c.s, cfg)
	after := localByExternal(t, c.s, "1")
	if after.ID != initial.ID || after.Status != "completed" || after.CompletedDate != "2026-12-11" {
		t.Fatalf("expected the same milestone completed on Dec 11, got %+v", after)
	}
	assertTrackerBinding(t, c.s, initial.ID, "synchronized", false)
	for _, request := range f.requests {
		if strings.HasPrefix(request, "PATCH ") {
			t.Fatalf("unexpected Tracker write: %s", request)
		}
	}
}
