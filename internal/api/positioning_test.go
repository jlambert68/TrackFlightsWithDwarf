package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/flight"
	"github.com/jlambert/trackflights/internal/jobs"
)

func savedExample(t *testing.T, s *Server) savedPosition {
	t.Helper()
	s.config.Dwarf.Host = "camera-a"
	camera := flight.Landmark{Latitude: 59.323316, Longitude: 18.480349, Height: 24.5}
	point := flight.Landmark{Latitude: 59.39162305338279, Longitude: 18.429870369441517, Height: 3.25}
	a := &skyAlignment{Host: s.config.Dwarf.Host, At: time.Now().UTC().Add(-time.Minute), Landmark: &point,
		Latitude: camera.Latitude, Longitude: camera.Longitude, Height: camera.Height,
		AzScale: -1, ElScale: 1, AzOffset: 32.125, ElOffset: -83.99}
	saved := savedPosition{Host: a.Host, Camera: camera, Target: point, Fit: a}
	if err := s.storePositioning(saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func restartCameraApp(t *testing.T, s *Server) *Server {
	t.Helper()
	return NewServer(s.logger, s.config, s.store, jobs.NewManager(t.Context()), flight.NewService(), s.dataRoot)
}

func positionStatus(t *testing.T, s *Server) planeState {
	t.Helper()
	w := httptest.NewRecorder()
	s.planeStatus(w, httptest.NewRequest("GET", "/api/v1/dwarf/autotrack", nil))
	var state planeState
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestPositioningRestart(t *testing.T) {
	s := newTestServer(t)
	record := savedExample(t, s)
	s = restartCameraApp(t, s)
	state := positionStatus(t, s)
	if state.Alignment != nil || !state.CanReuse || state.SavedPosition == nil ||
		state.SavedPosition.Camera != record.Camera || state.SavedPosition.Target != record.Target {
		t.Fatal("expected dormant saved positioning", state)
	}
	body := func(choice string) string {
		b, _ := json.Marshal(map[string]any{"At": record.Fit.At, "Choice": choice})
		return string(b)
	}
	s.config.Dwarf.Host = "other"
	if positionStatus(t, s).SavedPosition != nil || planeRequest(s, "positioning", body("reuse")).Code != 409 {
		t.Fatal("different camera accepted")
	}
	s.config.Dwarf.Host = record.Host
	s.planes.state.Running = true
	if planeRequest(s, "positioning", body("reuse")).Code != 409 {
		t.Fatal("busy camera accepted")
	}
	s.planes.state.Running = false
	if w := planeRequest(s, "positioning", body("reuse")); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	a := positionStatus(t, s).Alignment
	if !a.usable(record.Host, record.site(), time.Now()) || !a.At.Equal(record.Fit.At) || a.AzScale != -1 || a.ElOffset != record.Fit.ElOffset {
		t.Fatal("wrong fit", a)
	}
	if w := planeRequest(s, "positioning", body("new")); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	state = positionStatus(t, restartCameraApp(t, s))
	if state.Alignment != nil || state.SavedPosition.Fit != nil || state.SavedPosition.Target != record.Target || state.SavedPosition.Camera != record.Camera {
		t.Fatal("new positioning lost locations or retained fit", state)
	}
	if planeRequest(s, "positioning", body("reuse")).Code != 409 {
		t.Fatal("stale choice accepted")
	}
}

func TestExpiredPositioning(t *testing.T) {
	s := newTestServer(t)
	record := savedExample(t, s)
	record.Fit.At = time.Now().Add(-25 * time.Hour)
	if err := s.storePositioning(record); err != nil {
		t.Fatal(err)
	}
	s = restartCameraApp(t, s)
	state := positionStatus(t, s)
	b, _ := json.Marshal(map[string]any{"At": record.Fit.At, "Choice": "reuse"})
	if state.CanReuse || state.SavedPosition.Camera.Height != record.Camera.Height || planeRequest(s, "positioning", string(b)).Code != 409 {
		t.Fatal("expired fit accepted or heights lost")
	}
	if err := os.WriteFile(s.positioningFile(), []byte("malformed"), 0600); err != nil {
		t.Fatal(err)
	}
	if positionStatus(t, restartCameraApp(t, s)).SavedPosition != nil {
		t.Fatal("invalid positioning loaded")
	}
}

func TestPositioningBrowser(t *testing.T) {
	if os.Getenv("TRACKFLIGHTS_TEST_JOYSTICK_BROWSER") != "1" {
		t.Skip("requires Chrome and Node")
	}
	s := newTestServer(t)
	savedExample(t, s)
	s = restartCameraApp(t, s)
	mux := http.NewServeMux()
	mux.Handle("/", s.Handler())
	mux.HandleFunc("POST /api/v1/dwarf/autotrack/start", func(w http.ResponseWriter, r *http.Request) {
		t.Error("positioning choice must not move camera")
		http.Error(w, "unexpected start", 400)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	if err := exerciseJoystickPage(t, s, server.URL, "positioning"); err != nil {
		t.Fatal(err)
	}
	if positionStatus(t, s).SavedPosition.Fit != nil {
		t.Fatal("expected fresh positioning")
	}
}

func TestTargetOrderMapOnly(t *testing.T) {
	s := newTestServer(t)
	if _, err := s.flights.ConsumeLine("8D40621D58C382D690C8AC2863A7"); err != nil {
		t.Fatal(err)
	}
	s.planes.state.Running = true
	s.planes.feed = flight.NewService()
	rows := positionStatus(t, s).Candidates
	if len(rows) != 1 || rows[0].ICAO != "40621D" || rows[0].Rank != 0 || !strings.Contains(rows[0].Reason, "Map only") {
		t.Fatal(rows)
	}
	if _, err := s.planes.feed.ConsumeLine("8D40621D58C382D690C8AC2863A7"); err != nil {
		t.Fatal(err)
	}
	rows = positionStatus(t, s).Candidates
	if len(rows) != 1 || !strings.Contains(rows[0].Reason, "signal unavailable") {
		t.Fatal(rows)
	}
}
