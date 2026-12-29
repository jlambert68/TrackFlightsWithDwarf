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

func TestCameraRayStatus(t *testing.T) {
	s := newTestServer(t)
	site := flight.Site{Latitude: 59.01, Longitude: 18.1, Height: 37}
	r := planeRun{s: s, device: &dwarf.Control{}, settings: planeSettings{Site: site}}
	r.state.Running = true
	r.state.Target = flight.Target{ICAO: "ABC123", AimDistance: 7500, ValidUntil: time.Now().Add(time.Minute)}
	check := func(show, recording bool) {
		t.Helper()
		w := httptest.NewRecorder()
		s.planeStatus(w, httptest.NewRequest("GET", "/api/v1/dwarf/autotrack", nil))
		var got planeState
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if (got.CameraSite != nil) != show || got.Recording != recording ||
			show && (*got.CameraSite != site || got.Target.AimDistance != 7500 || got.Target.ICAO != "ABC123") {
			t.Fatal(w.Body.String())
		}
	}
	r.show("Ambiguous aircraft, waiting")
	check(false, false)
	r.show("Aiming")
	check(true, false)
	r.device.Locked = true
	r.show("Detecting airplane")
	check(true, false)
	r.device.Recording = true
	r.show("Recording")
	check(true, true)
	r.state.Target.ValidUntil = time.Now().Add(-time.Second)
	r.show("Recording")
	check(false, true)
	r.state.Target.ValidUntil = time.Now().Add(time.Minute)
	r.device.Recording = false
	r.show("Ending capture")
	check(false, false)
	r.show("Aiming")
	planeRequest(s, "stop", "")
	check(false, false)
}

func TestLandmarkStartLimits(t *testing.T) {
	site := flight.Site{MinElevation: 10, MaxElevation: 80, MaxAge: 3}
	request := planeSettings{Site: site, Confirmed: true, IgnoreStartLimits: true}
	if request.valid() {
		t.Fatal("override allowed without a saved alignment")
	}
	request.UseSky = true
	s := newTestServer(t)
	s.config.Dwarf.Host = "camera"
	s.planes.state.Alignment = &skyAlignment{Host: "camera", At: time.Now(), Stars: 12}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if w := planeRequest(s, "start", string(body)); w.Code != 400 || !strings.Contains(w.Body.String(), "landmark") {
		t.Fatal("override accepted for star alignment", w.Code, w.Body.String())
	}
	for _, el := range []float64{-.1, 10, 50, 80, 83} {
		outside := el < 10 || el > 80
		for _, ignore := range []bool{false, true} {
			r := planeRun{settings: request}
			r.settings.IgnoreStartLimits = ignore
			r.state.Alignment = &skyAlignment{Landmark: &flight.Landmark{}}
			r.state.Camera.Elevation = el
			var want error
			if outside && !ignore {
				want = errOutsideTracking
			}
			if got := r.checkStartLimits(); got != want || r.enteringRange != (outside && ignore) {
				t.Fatal(el, ignore, got, r.enteringRange)
			}
		}
	}
}

func TestLandmarkRangeEntry(t *testing.T) {
	night := time.Date(2026, 3, 21, 0, 0, 0, 0, time.UTC)
	s := flight.Site{MinElevation: 10, MaxElevation: 80}
	for _, start := range []float64{-.108, 84} {
		a := flight.Angles{Azimuth: 30, Elevation: start}
		target := flight.Angles{Azimuth: 60, Elevation: 45}
		if s.ClearPath(a, target, night) {
			t.Fatal("normal aiming outside limits")
		}
		for range 70 {
			dir := s.EntryDirection(a, night)
			if dir == 0 {
				break
			}
			b := a
			b.Elevation += dir * .3
			if verifyEntryStep(a, b, dir) != nil || verifyEntryStep(b, a, dir) == nil || verifyEntryStep(a, a, dir) == nil {
				t.Fatal("unexpected step verification", a, b)
			}
			b.Azimuth += .1
			if verifyEntryStep(a, b, dir) == nil {
				t.Fatal("rotation during vertical motion")
			}
			a.Elevation = b.Elevation
		}
		if s.EntryDirection(a, night) != 0 || !s.ClearPath(a, target, night) || s.ClearPath(a, flight.Angles{Elevation: 9}, night) {
			t.Fatal("tracking range changed", a, s)
		}
	}
	for _, el := range []float64{-6, 10, 80, 91} {
		if s.EntryDirection(flight.Angles{Elevation: el}, night) != 0 {
			t.Fatal("unexpected movement", el)
		}
	}
	sunrise := night.Add(6 * time.Hour)
	if s.EntryDirection(flight.Angles{Azimuth: 90}, sunrise) != 0 {
		t.Fatal("allowed lift near Sun")
	}
	s.MinElevation, s.MaxElevation = 30, 60
	if s.EntryDirection(flight.Angles{}, night) != 0 || s.EntryDirection(flight.Angles{Elevation: 85}, night) != 0 {
		t.Fatal("excessive entry movement")
	}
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

func TestPredictionLocalSDRSearch(t *testing.T) {
	s := newTestServer(t)
	site := flight.Site{Latitude: 59.3, Longitude: 18, MaxElevation: 89, MaxAge: 3, PredictionSeconds: 10, LeadSeconds: .5}
	s.planes.feed = flight.NewService(flight.Receiver{Latitude: site.Latitude, Longitude: site.Longitude})
	r := planeRun{s: s, feed: s.planes.feed, settings: planeSettings{Site: site, Confirmed: true}}
	now := time.Now()
	ingest := func(frames ...sdr.Frame) {
		t.Helper()
		body, _ := json.Marshal(frames)
		req := httptest.NewRequest("POST", "/api/v1/sdr/frames", bytes.NewReader(body))
		req.Header.Set("X-SDR-Signal", "receiving")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code != 204 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	ingest(
		sdr.Frame{Frame: "8D4CADB7583BE6BABCE45FF168F2", Received: now.Add(-6833 * time.Millisecond)},
		sdr.Frame{Frame: "8D4CADB7583BD6BB18E44B1391EF", Received: now.Add(-5 * time.Second)},
	)
	target, ambiguous := r.nearest()
	rows := s.targetOrder(r.feed, site, r.state)
	if ambiguous || !target.SearchOnly || target.CanCapture(now) || len(rows) != 1 || rows[0].ICAO != target.ICAO ||
		!rows[0].SearchOnly || rows[0].Prediction == nil || rows[0].Prediction.Source != "Position history" {
		t.Fatal(target, rows)
	}
	ingest(sdr.Frame{Frame: "8D4CADB79994721FB8608E149548", Received: now.Add(-time.Second)})
	target, _ = r.nearest()
	if !target.SearchOnly || target.Prediction == nil || target.Prediction.Source != "ADS-B" || target.Age < 5 {
		t.Fatal("new velocity must not refresh position", target)
	}
	s.sdrSignal = "no_signal"
	if target, _ = r.nearest(); target.ICAO != "" {
		t.Fatal("lost SDR signal must stop predicted search")
	}
	ingest(sdr.Frame{Frame: "8D4CADB7583B9363C6FDAF5B4F34", Received: now})
	if target, _ = r.nearest(); !target.CanCapture(time.Now()) {
		t.Fatal("new position should restore recording eligibility", target)
	}
	r.settings.PredictionSeconds = 11
	if r.settings.valid() {
		t.Fatal("accepted excessively long search")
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
