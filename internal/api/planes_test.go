package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
	"github.com/jlambert/trackflights/internal/sdr"
)

func planeRequest(s *Server, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/v1/dwarf/autotrack/"+path, strings.NewReader(body))
	r.Header.Set("X-TrackFlights-Action", "autotrack")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// Opt-in. Creates one short video on the camera. All downloads and
// processing outputs are temporary and no publishing is performed.
func TestStationaryHardware(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_STATIONARY")
	if host == "" {
		t.Skip("set TRACKFLIGHTS_TEST_STATIONARY to a supervised DWARF 3 host")
	}
	s := newTestServer(t)
	s.config.Dwarf.Host = host
	w := planeRequest(s, "start", `{"test":true}`)
	if w.Code != 202 {
		t.Fatal(w.Body.String())
	}
	defer planeRequest(s, "stop", "")
	last := ""
	for range 240 {
		time.Sleep(time.Second)
		s.planes.mu.Lock()
		v := s.planes.state
		s.planes.mu.Unlock()
		if v.Error != "" {
			t.Fatal(v.Error)
		}
		s.media.mu.Lock()
		var c capture
		for _, item := range s.media.items {
			c = item
		}
		s.media.mu.Unlock()
		if v.State+c.Status != last {
			t.Log(v.State, c.Status)
			last = v.State + c.Status
		}
		if c.Status == "failed" {
			t.Fatal(c.Error)
		}
		if c.Status == "complete" {
			if len(c.Files) != 1 || c.Files[0].Result == nil {
				t.Fatal("missing analysis")
			}
			t.Log(c.Files[0].Media, *c.Files[0].Result)
			return
		}
	}
	t.Fatal("stationary test timed out")
}

func TestAutotrackIsolation(t *testing.T) {
	s := newTestServer(t)
	if w := planeRequest(s, "start", "{}"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	s.planes.feed = flight.NewService()
	frames := []sdr.Frame{{Frame: "8D40621D58C382D690C8AC2863A7", Received: time.Now().Add(-time.Second)}, {Frame: "8D40621D58C386435CC412692AD6", Received: time.Now().Add(-time.Millisecond)}}
	for _, f := range frames {
		if _, err := s.flights.ConsumeLine(f.Frame); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.planes.feed.Snapshot()) != 0 {
		t.Fatal("injected frames reached live feed")
	}
	body, _ := json.Marshal(frames)
	req := httptest.NewRequest("POST", "/api/v1/sdr/frames", bytes.NewReader(body))
	req.Header.Set("X-SDR-Signal", "receiving")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	r := planeRun{s: s, feed: s.planes.feed, settings: planeSettings{Site: flight.Site{Latitude: 52, Longitude: 4, MaxAge: 3, MaxElevation: 89}}}
	if p, _ := r.nearest(); p.ICAO != "40621D" {
		t.Fatal(p, w.Body.String())
	}
	s.sdrSignal = "no_signal"
	if p, _ := r.nearest(); p.ICAO != "" {
		t.Fatal("signal loss ignored")
	}
}

func TestRecoveredPlaneClip(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip(err)
	}
	s := newTestServer(t)
	if err := os.MkdirAll(s.trackingRoot(), 0750); err != nil {
		t.Fatal(err)
	}
	name := "plane-123-000.mp4"
	file := filepath.Join(s.trackingRoot(), name)
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip(err)
	}
	if err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=size=64x64:duration=1", "-c:v", "mpeg4", file).Run(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = dwarf.VerifyFile(t.Context(), file, info.Size()+1); err == nil {
		t.Fatal("accepted partial file")
	}
	c := capture{ID: "123", Status: "processing", Host: "camera", Files: []clip{{Media: dwarf.Media{Path: "remote", Size: info.Size()}, Name: name, Job: "job-000001"}}}
	dir := filepath.Join(s.trackingEventsRoot(), "session-123")
	if err = os.MkdirAll(dir, 0750); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "event.json"), []byte(`{"source":"plane-123-000.mp4","type":"tracking_session","no_tracks":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.processCapture(context.Background(), &c, func(float64, string) {}); err != nil {
		t.Fatal(err)
	}
	if c.Files[0].Result == nil || !c.Files[0].Result.NoTracks || len(s.jobs.List()) != 0 {
		t.Fatal("repeated finished job")
	}
	if err = s.saveCapture(c); err != nil {
		t.Fatal(err)
	}
	c.ID = "124"
	c.Files[0].Result = nil
	if err = s.processCapture(t.Context(), &c, func(float64, string) {}); err == nil || !strings.Contains(err.Error(), "already assigned") {
		t.Fatal("duplicate media", err)
	}
}

func TestMotorCalibrationRequiresClearanceAndExclusiveSession(t *testing.T) {
	s := newTestServer(t)
	for _, body := range []string{`{"HomeOnly":true}`, `{"HomeOnly":true,"Test":true,"TravelClear":true}`} {
		if w := planeRequest(s, "start", body); w.Code != 400 {
			t.Fatalf("%s returned %d", body, w.Code)
		}
	}
	s.planes.state.Running = true
	if w := planeRequest(s, "start", `{"HomeOnly":true,"TravelClear":true}`); w.Code != 409 {
		t.Fatal(w.Code)
	}
}

func TestMotorCalibrationHardwareAPI(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_HOME_API")
	if host == "" {
		t.Skip("set TRACKFLIGHTS_TEST_HOME_API only with full travel clear")
	}
	s := newTestServer(t)
	s.config.Dwarf.Host = host
	w := planeRequest(s, "start", `{"HomeOnly":true,"TravelClear":true}`)
	if w.Code != 202 {
		t.Fatal(w.Body.String())
	}
	defer planeRequest(s, "stop", "")
	for range 100 {
		time.Sleep(time.Second)
		status := httptest.NewRecorder()
		s.planeStatus(status, httptest.NewRequest("GET", "/api/v1/dwarf/autotrack", nil))
		var v planeState
		if err := json.Unmarshal(status.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		if v.Running {
			continue
		}
		if v.State != "Motor references verified" || v.VerifiedMotors == nil || v.Error != "" || v.Recording || v.ShutterMS != 0 {
			t.Fatal(status.Body.String())
		}
		t.Log(v.State, *v.VerifiedMotors.Rotation, *v.VerifiedMotors.Pitch)
		return
	}
	t.Fatal("calibration timeout")
}
