package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

func TestLandmarkGeometry(t *testing.T) {
	s := newTestServer(t)
	w := planeRequest(s, "landmark", `{"Latitude":0,"Longitude":0,"Height":0,"Landmark":{"Latitude":0,"Longitude":0.07186522,"Height":0}}`)
	var v flight.LandmarkView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || math.Abs(v.Azimuth-90) > .001 || math.Abs(v.Distance-8000) > .1 || math.Abs(v.Elevation+.03593261) > .00001 {
		t.Fatal(w.Code, w.Body.String())
	}
	site := flight.Site{Height: 20, MinElevation: 10, MaxElevation: 80}
	a, err := site.LandmarkView(flight.Landmark{Longitude: .07186522})
	if err != nil || math.Abs(a.Elevation+.17917) > .001 {
		t.Fatal(a, err)
	}
	for _, body := range []string{`{}`, `{"Landmark":{"Latitude":91}}`, `{"Landmark":{"Longitude":181}}`, `{"Landmark":{"Height":10}}`} {
		if w := planeRequest(s, "landmark", body); w.Code != 400 {
			t.Fatal(body, w.Code)
		}
	}
	// Keep the normal slew limits intact even during a supervised lift.
	noon := time.Date(2026, 3, 21, 12, 0, 0, 0, time.UTC)
	if site.ClearPath(a.Angles, flight.Angles{Azimuth: 90, Elevation: 20}, noon) || !site.LiftClear(a.Angles, noon) {
		t.Fatal("elevation guard")
	}
	if site.LiftClear(flight.Angles{Azimuth: 90, Elevation: -6}, noon) {
		t.Fatal("excessive lift")
	}
}

func TestJoystickGuards(t *testing.T) {
	req := planeSettings{Site: flight.Site{MaxElevation: 80, MaxAge: 3}, Landmark: &flight.Landmark{Longitude: .07}, TravelClear: true, Confirmed: true}
	if !req.valid() {
		t.Fatal("valid landmark rejected")
	}
	for _, edit := range []func(*planeSettings){
		func(s *planeSettings) { s.Confirmed = false },
		func(s *planeSettings) { s.TravelClear = false },
		func(s *planeSettings) { s.Test = true },
		func(s *planeSettings) { s.DayAlign = true },
		func(s *planeSettings) { s.UseSky = true },
		func(s *planeSettings) { s.HomeOnly = true },
		func(s *planeSettings) { s.AlignOnly = true },
	} {
		bad := req
		edit(&bad)
		if bad.valid() {
			t.Fatal(bad)
		}
	}
	j := joystickState{Revision: 2}
	save := joystickCommand{Action: "save"}
	if j.accepts(save) {
		t.Fatal("unchecked axes")
	}
	j.Ask = "horizontal"
	if j.accepts(joystickCommand{Action: "up"}) || j.accepts(joystickCommand{Action: "shift-up"}) {
		t.Fatal("pending direction check")
	}
	j.confirmShift("shift-right", -.3)
	j.confirmShift("shift-up", .3)
	if !j.accepts(save) || j.AzSign != 1 || j.ElSign != -1 {
		t.Fatal(j)
	}
	if dx, dy := j.direction(joystickCommand{Action: "up", Fine: true}); dx != 0 || dy != -1 {
		t.Fatal(dx, dy)
	}
	j.Wide = true
	if j.accepts(save) {
		t.Fatal("wide save")
	}
	p := planeSession{stick: &joystickSession{frameTime: time.Now()}, state: planeState{Job: "a", Running: true, Joystick: &j}}
	if p.previewReady("b", 2) || p.previewReady("a", 1) || !p.previewReady("a", 2) {
		t.Fatal("wrong session accepted")
	}
	p.stick.frameTime = time.Now().Add(-2 * time.Second)
	if p.previewReady("a", 2) {
		t.Fatal("stale frame")
	}
}

type simulatedStick struct {
	a, e            float64
	restored        bool
	moves           int
	lifts           []float64
	rotations       []float64
	referenceChecks int
	unreferenced    bool
}

func (d *simulatedStick) HomeMotors(ctx context.Context, progress func(string)) (dwarf.MotorPositions, error) {
	d.referenceChecks++
	progress("Checking motor references")
	if d.unreferenced {
		progress("Homing pitch")
		progress("Homing rotation")
		d.unreferenced = false
	}
	progress("Verifying motor positions")
	a, e := d.a, d.e
	return dwarf.MotorPositions{Rotation: &a, Pitch: &e}, ctx.Err()
}

func (d *simulatedStick) RotateBase(ctx context.Context, start, target float64) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if start != d.a || target == start || math.Abs(target-start) > 3.000001 {
		return fmt.Errorf("invalid simulated rotation %f to %f", start, target)
	}
	d.rotations = append(d.rotations, target)
	d.a = target
	return nil
}

func (d *simulatedStick) RaisePitch(ctx context.Context, start, target float64) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if start != d.e || target <= start || target-start > 3.000001 {
		return fmt.Errorf("invalid simulated lift %f to %f", start, target)
	}
	d.lifts = append(d.lifts, target)
	d.e = target
	return nil
}

func (d *simulatedStick) JoystickOptics(context.Context) (float64, float64, *dwarf.TeleRect, error) {
	return 2.95, 1.66, &dwarf.TeleRect{X: .51, Y: .52, Width: 2.95 * 22 / 960, Height: 1.66 * 22 / 540}, nil
}
func (d *simulatedStick) Motors(context.Context) (float64, float64, error) {
	if d.unreferenced {
		return 0, 0, fmt.Errorf("missing reference (-14520)")
	}
	return d.a, d.e, nil
}
func (d *simulatedStick) AlignmentMode(context.Context) (func() error, error) {
	return func() error { d.restored = true; return nil }, nil
}
func (d *simulatedStick) Ready(context.Context) error { return nil }
func (d *simulatedStick) Step(_ context.Context, x, y float64) error {
	d.a += .06 * x
	d.e += .06 * y
	d.moves++
	return nil
}
func (d *simulatedStick) FineMove(_ context.Context, axis, dir int, start float64) error {
	target := start + float64(dir)*dwarf.FineStepDegrees
	if axis == 1 {
		d.a = target
	} else {
		d.e = target
	}
	d.moves++
	return nil
}
func (d *simulatedStick) JoystickPreview(ctx context.Context, wide bool, publish func([]byte)) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			publish([]byte(fmt.Sprint(wide)))
		}
	}
}

func TestLandmarkJoystickSession(t *testing.T) {
	s := newTestServer(t)
	site := flight.Site{Latitude: 59, Longitude: float64(12-time.Now().UTC().Hour()) * 15, Height: 10, MinElevation: .35, MaxElevation: 80}
	point := flight.Landmark{Latitude: 59.072, Longitude: site.Longitude}
	view, err := site.LandmarkView(point)
	if err != nil {
		t.Fatal(err)
	}
	stick := &joystickSession{commands: make(chan joystickCommand)}
	initial := planeState{Job: "demo", Running: true, Joystick: &joystickState{Point: point, View: view}}
	s.planes.state, s.planes.stick = initial, stick
	device := &simulatedStick{a: 35, e: 18}
	run := landmarkRun{control: device, planeRun: &planeRun{s: s, stick: stick, settings: planeSettings{Site: site, Landmark: &point}, host: "demo", state: initial}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run.alignLandmark(ctx) }()
	for index, action := range []string{"wide", "tele", "right", "shift-right", "up", "shift-down", "lift"} {
		rev := index + 1
		for {
			select {
			case err := <-done:
				t.Fatal("unexpected end", err)
			case <-ctx.Done():
				t.Fatal("timed out", action)
			case <-time.After(25 * time.Millisecond):
			}
			request := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/dwarf/autotrack/joystick?job=demo&revision=%d", rev), nil)
			request.Header.Set("X-TrackFlights-Action", "autotrack")
			response := httptest.NewRecorder()
			s.joystickPreview(response, request)
			if response.Code != 200 {
				continue
			}
			if response.Body.String() != fmt.Sprint(rev == 2) {
				t.Fatal("frame from incorrect lens")
			}
			break
		}
		body := fmt.Sprintf(`{"Job":"demo","Action":"%s","Revision":%d}`, action, rev)
		if w := planeRequest(s, "joystick", body); w.Code != 202 {
			t.Fatal(action, w.Code, w.Body.String())
		}
		if w := planeRequest(s, "joystick", body); w.Code != 409 {
			t.Fatal("replayed action", action)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	fit := run.state.Alignment
	if !device.restored || device.moves != 4 || fit == nil || fit.Landmark == nil || fit.AzScale != -1 || fit.ElScale != 1 || math.Abs(fit.AzOffset-35.3) > .001 || math.Abs(fit.ElOffset+18.3-view.Elevation) > .001 || device.e+fit.ElOffset < site.MinElevation {
		t.Fatal(device, fit)
	}
}
