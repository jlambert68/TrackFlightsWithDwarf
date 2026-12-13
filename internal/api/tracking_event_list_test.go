package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTrackingEventsSummarizeVideoContents(t *testing.T) {
	s := newTestServer(t)
	root := s.trackingEventsRoot()
	write := func(event, file, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, event), 0750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, event, file), []byte(content), 0640); err != nil {
			t.Fatal(err)
		}
	}
	write("session-legacy", "event.json", `{"type":"tracking_session","frames":4,"untracked_detection_frames":3}`)
	write("session-legacy", "tracking.json", `{"fps":20,"frames":[
		{"tracks":[{"id":7,"missed_frames":1},{"id":9}]},
		{"tracks":[{"id":7},{"id":9}]},
		{"tracks":[{"id":12,"missed_frames":1}]},
		{"tracks":[]}
	]}`)
	write("session-legacy", savedDetectionsFile, `{"1":2,"2":{"source_frame":4,"name":"Flash"}}`)
	write("session-empty", "event.json", `{"type":"tracking_session","frames":31,"no_tracks":true}`)
	write("session-missing", "event.json", `{"type":"tracking_session","frames":20,"untracked_detection_frames":3}`)
	write("event-clip", "event.json", `{"duration_seconds":3.2,"unique_objects":4}`)

	list := func() map[string]trackingEventListItem {
		t.Helper()
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events", nil))
		var payload struct{ Items []trackingEventListItem }
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &payload) != nil {
			t.Fatalf("list events: %d %s", res.Code, res.Body.String())
		}
		items := make(map[string]trackingEventListItem)
		for _, item := range payload.Items {
			items[item.ID] = item
		}
		return items
	}
	items := list()
	legacy := items["session-legacy"]
	if legacy.TrackedObjects == nil || *legacy.TrackedObjects != 2 || legacy.SavedObjects == nil || *legacy.SavedObjects != 2 ||
		legacy.DurationSeconds == nil || *legacy.DurationSeconds != .2 {
		t.Fatalf("legacy result: %+v", legacy)
	}
	empty := items["session-empty"]
	if empty.TrackedObjects == nil || *empty.TrackedObjects != 0 || empty.DurationSeconds != nil {
		t.Fatalf("no-track result: %+v", empty)
	}
	missing := items["session-missing"]
	if missing.TrackedObjects != nil || missing.DurationSeconds != nil || missing.SavedObjects == nil || *missing.SavedObjects != 0 {
		t.Fatalf("missing metadata result: %+v", missing)
	}
	clip := items["event-clip"]
	if clip.TrackedObjects == nil || *clip.TrackedObjects != 4 || clip.DurationSeconds == nil || *clip.DurationSeconds != 3.2 {
		t.Fatalf("clip result: %+v", clip)
	}

	write("session-legacy", "updated.json", `{"fps":10,"frames":[{"tracks":[{"id":20}]},{},{},{}]}`)
	if err := os.Rename(filepath.Join(root, "session-legacy", "updated.json"), filepath.Join(root, "session-legacy", "tracking.json")); err != nil {
		t.Fatal(err)
	}
	write("session-legacy", savedDetectionsFile, `{"2":{"source_frame":4}}`)
	updated := list()["session-legacy"]
	if updated.TrackedObjects == nil || *updated.TrackedObjects != 1 || updated.SavedObjects == nil || *updated.SavedObjects != 1 ||
		updated.DurationSeconds == nil || *updated.DurationSeconds != .4 {
		t.Fatalf("updated result: %+v", updated)
	}
}
