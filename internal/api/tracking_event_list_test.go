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
		path := filepath.Join(root, event, file)
		if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0640); err != nil {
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
	write("event-clip", trackingNamesFile, `{"2":"Cylinder","7":"Cylinder","8":" ","9":"Legacy name"}`)
	write("event-clip", "tracking.json", `{"width":320,"height":180,"fps":10,"frames":[
		{"source_frame":21,"time_ms":0,"tracks":[{"id":7},{"id":2,"missed_frames":1}]},
		{"source_frame":22,"time_ms":100,"tracks":[{"id":7},{"id":2,"box_x":10,"box_y":20,"box_width":6,"box_height":8}]},
		{"source_frame":23,"time_ms":200,"tracks":[{"id":7,"missed_frames":1},{"id":8}]},
		{"source_frame":24,"time_ms":300,"tracks":[{"id":2}]},
		{"source_frame":25,"time_ms":400,"tracks":[{"id":2,"missed_frames":1}]}
	]}`)
	crop := "track_crops/object_0007/frame_000021_000000000ms.jpg"
	write("event-clip", crop, "saved crop")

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
	if len(clip.NamedObjects) != 3 {
		t.Fatalf("named objects: %+v", clip.NamedObjects)
	}
	saved, generated, legacyName := clip.NamedObjects[0], clip.NamedObjects[1], clip.NamedObjects[2]
	if saved.ID != 7 || saved.Name != "Cylinder" || saved.StartTimeMS == nil || *saved.StartTimeMS != 0 ||
		saved.DurationSeconds == nil || *saved.DurationSeconds != .2 || saved.ThumbnailPath != crop || saved.Preview != nil {
		t.Fatalf("named object with a saved crop: %+v", saved)
	}
	expectedPreview := trackingObjectPreview{
		SourceFrame: 2, FrameWidth: 320, FrameHeight: 180, Box: trackedFrameBox{X: 10, Y: 20, Width: 6, Height: 8},
	}
	if generated.ID != 2 || generated.Name != "Cylinder" || generated.StartTimeMS == nil || *generated.StartTimeMS != 100 ||
		generated.DurationSeconds == nil || *generated.DurationSeconds != .3 || generated.Preview == nil || *generated.Preview != expectedPreview {
		t.Fatalf("named object with a frame preview: %+v", generated)
	}
	if legacyName.ID != 9 || legacyName.Name != "Legacy name" || legacyName.StartTimeMS != nil || legacyName.DurationSeconds != nil {
		t.Fatalf("named object without tracking metadata: %+v", legacyName)
	}

	write("session-legacy", "updated.json", `{"fps":10,"frames":[{"tracks":[{"id":20}]},{},{},{}]}`)
	if err := os.Rename(filepath.Join(root, "session-legacy", "updated.json"), filepath.Join(root, "session-legacy", "tracking.json")); err != nil {
		t.Fatal(err)
	}
	write("session-legacy", savedDetectionsFile, `{"2":{"source_frame":4}}`)
	write("event-clip", trackingNamesFile, `{"2":"Renamed"}`)
	items = list()
	updated := items["session-legacy"]
	if updated.TrackedObjects == nil || *updated.TrackedObjects != 1 || updated.SavedObjects == nil || *updated.SavedObjects != 1 ||
		updated.DurationSeconds == nil || *updated.DurationSeconds != .4 {
		t.Fatalf("updated result: %+v", updated)
	}
	renamed := items["event-clip"].NamedObjects
	if len(renamed) != 1 || renamed[0].Name != "Renamed" || renamed[0].StartTimeMS == nil || *renamed[0].StartTimeMS != 100 {
		t.Fatalf("updated named objects: %+v", renamed)
	}
}
