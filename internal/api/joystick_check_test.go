package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/config"
	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

func TestJoystickHorizontalReference(t *testing.T) {
	s := newTestServer(t)
	s.config.Dwarf.Host = "camera-a"
	lon := float64(12-time.Now().UTC().Hour()) * 15
	req := planeSettings{Site: flight.Site{Latitude: 59, Longitude: lon, MaxAge: 3, MaxElevation: 80},
		Landmark: &flight.Landmark{Latitude: 59.07, Longitude: lon}, Confirmed: true, TravelClear: true, AutoDirections: true, LevelPitch: 83.9775}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []*config.HorizontalReference{nil, {Host: "camera-b", Pitch: 83.9775}, {Host: "camera-a", Pitch: 84}} {
		s.config.Dwarf.Horizontal = ref
		if w := planeRequest(s, "start", string(body)); w.Code != 409 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	req.AutoDirections = false
	if req.valid() {
		t.Fatal("lift without direction check accepted")
	}
	req.AutoDirections = true
	req.Landmark = nil
	if req.valid() {
		t.Fatal("lift outside landmark mode accepted")
	}
	req.LevelPitch, req.AutoHome = 0, true
	if req.valid() {
		t.Fatal("automatic homing outside landmark mode accepted")
	}
	req.Landmark, req.AutoDirections = &flight.Landmark{Latitude: 59.07, Longitude: lon}, false
	if req.valid() {
		t.Fatal("automatic homing without direction checks accepted")
	}
}

type interruptedHome struct {
	*simulatedStick
	lost chan struct{}
}

func (d *interruptedHome) HomeMotors(ctx context.Context, progress func(string)) (dwarf.MotorPositions, error) {
	d.referenceChecks++
	progress("Homing pitch")
	if d.lost == nil {
		return dwarf.MotorPositions{}, errors.New("calibration failed")
	}
	close(d.lost)
	<-ctx.Done()
	return dwarf.MotorPositions{}, ctx.Err()
}

func TestJoystickStartupChecks(t *testing.T) {
	newRun := func() (*landmarkRun, *simulatedStick) {
		d := &simulatedStick{a: 35, e: 12}
		w, h, box, _ := d.JoystickOptics(t.Context())
		j := joystickState{Ask: "checking", Wide: true, FovX: w, FovY: h, TeleRect: box}
		site := flight.Site{Latitude: 59, Longitude: float64(12-time.Now().UTC().Hour()) * 15}
		return &landmarkRun{control: d, j: j, position: dayPose{35, 12}, planeRun: &planeRun{
			s: &Server{}, settings: planeSettings{Site: site, AutoDirections: true, Confirmed: true, TravelClear: true},
			stick: &joystickSession{}}}, d
	}
	for _, action := range []string{"left", "up", "tele", "reset", "check", "center", "save", "lift"} {
		r, _ := newRun()
		if r.j.accepts(joystickCommand{Action: action}) {
			t.Fatal("command during startup", action)
		}
	}
	for _, edit := range []func(*landmarkRun){
		func(r *landmarkRun) { r.settings.TravelClear = false },
		func(r *landmarkRun) { r.settings.AutoDirections = false },
		func(r *landmarkRun) { r.settings.Confirmed = false },
		func(r *landmarkRun) { r.j.Wide = false },
	} {
		r, d := newRun()
		edit(r)
		if r.checkDirections(t.Context(), nil) == nil || d.moves != 0 {
			t.Fatal("unconfirmed movement", d)
		}
	}
	r, d := newRun()
	r.settings.AutoHome, r.j.Revision = true, 1
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if r.checkDirections(ctx, nil) != context.DeadlineExceeded || d.moves != 0 || d.referenceChecks != 0 {
		t.Fatal("motion without viewer", d)
	}

	for _, lost := range []chan struct{}{nil, make(chan struct{})} {
		r, d := newRun()
		r.settings.AutoHome, r.settings.LevelPitch = true, 83.9775
		r.j.Revision, r.j.Referencing = 1, true
		r.control = &interruptedHome{d, lost}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		go func() {
			for waitPlane(ctx, 20*time.Millisecond) == nil {
				r.s.planes.mu.Lock()
				r.stick.jpeg = []byte("frame")
				r.stick.frameTime, r.stick.viewed = time.Now(), time.Now()
				r.s.planes.mu.Unlock()
			}
		}()
		err := r.checkDirections(ctx, lost)
		cancel()
		if err == nil || errors.Is(err, context.DeadlineExceeded) || d.referenceChecks != 1 ||
			r.state.VerifiedMotors != nil || len(d.lifts) != 0 || d.moves != 0 {
			t.Fatal("failed or interrupted homing must stop startup", err, d)
		}
	}

	// A real viewer, but no usable image detail. Both axes must return,
	// neither direction may be guessed, and manual checks remain possible.
	r, d = newRun()
	feed, cancelFeed := context.WithCancel(t.Context())
	defer cancelFeed()
	go func() {
		for waitPlane(feed, 20*time.Millisecond) == nil {
			r.s.planes.mu.Lock()
			r.stick.jpeg = []byte("invalid")
			r.stick.frameTime = time.Now()
			r.stick.viewed = time.Now()
			r.s.planes.mu.Unlock()
		}
	}()
	if err := r.checkDirections(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	r.j.Ask = ""
	if d.moves != 4 || r.position != (dayPose{35, 12}) || r.j.AzSign != 0 || r.j.ElSign != 0 || !r.j.accepts(joystickCommand{Action: "right"}) || r.j.accepts(joystickCommand{Action: "save"}) {
		t.Fatal("invalid fallback", r.position, d, r.j)
	}
}

type waitingLift struct {
	*simulatedStick
	started chan struct{}
}

func (d *waitingLift) RaisePitch(ctx context.Context, start, target float64) error {
	close(d.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestJoystickHorizontalLift(t *testing.T) {
	newRun := func(pitch float64) (*landmarkRun, *simulatedStick) {
		d := &simulatedStick{a: 35, e: pitch}
		site := flight.Site{Latitude: 59, Longitude: float64(12-time.Now().UTC().Hour()) * 15}
		r := &landmarkRun{control: d, position: dayPose{35, pitch}, j: joystickState{Ask: "checking", Wide: true, Revision: 1}, planeRun: &planeRun{
			s: &Server{}, settings: planeSettings{Site: site, AutoDirections: true, LevelPitch: 83.9775, Confirmed: true, TravelClear: true},
			stick: &joystickSession{jpeg: []byte("frame"), frameTime: time.Now(), viewed: time.Now()}}}
		return r, d
	}
	for _, pitch := range []float64{83.9775, 85, 83.977} {
		r, d := newRun(pitch)
		if err := r.raiseToHorizontal(t.Context(), nil); err != nil || len(d.lifts) != 0 {
			t.Fatal(pitch, d, err)
		}
	}
	for _, pitch := range []float64{-1, 1, 11.9775} {
		r, d := newRun(pitch)
		if pitch > 10 {
			r.stick.viewed = time.Time{}
		}
		if err := r.raiseToHorizontal(t.Context(), nil); err == nil || len(d.lifts) != 0 {
			t.Fatal(pitch, d, err)
		}
	}
	r, d := newRun(12)
	lift := &waitingLift{d, make(chan struct{})}
	r.control = lift
	done := make(chan struct{})
	go func() { <-lift.started; close(done) }()
	if err := r.raiseToHorizontal(t.Context(), done); err == nil || r.j.RaisingTo != 0 || d.moves != 0 {
		t.Fatal("preview loss", err, r.j)
	}

	r, d = newRun(12.0075)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for waitPlane(ctx, 20*time.Millisecond) == nil {
			r.s.planes.mu.Lock()
			r.stick.frameTime = time.Now()
			r.stick.viewed = time.Now()
			r.s.planes.mu.Unlock()
		}
	}()
	if err := r.raiseToHorizontal(ctx, nil); err != nil || len(d.lifts) != 24 || math.Abs(r.position.pitch-83.9775) > .002 || r.position.rotation != 35 {
		t.Fatal("incomplete lift", d, err)
	}
	// Simulate a manual downward nudge before retrying only direction checks.
	r.settings.AutoHome = true
	r.j.Revision = 3
	r.position.pitch = 80
	d.e = 80
	if err := r.checkDirections(ctx, nil); err != nil || d.referenceChecks != 0 || len(d.lifts) != 24 || d.e != 80 {
		t.Fatal("retry changed pitch", err, d)
	}
}

// Drop the first RTSP connection halfway through a segment. The motor must
// receive cancellation before the next connection can publish any frames.
type droppedPreviewStick struct {
	*simulatedStick
	moving, stopped chan struct{}
	streams         int
	drift           bool
}

func (d *droppedPreviewStick) JoystickPreview(ctx context.Context, wide bool, publish func([]byte)) error {
	d.streams++
	if d.streams == 1 {
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-d.moving:
				return errors.New("RTSP disconnected")
			case <-time.After(30 * time.Millisecond):
				publish([]byte("old"))
			}
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-d.stopped:
		return d.simulatedStick.JoystickPreview(ctx, wide, publish)
	}
}

func (d *droppedPreviewStick) RaisePitch(ctx context.Context, start, target float64) error {
	if len(d.lifts) != 0 {
		return d.simulatedStick.RaisePitch(ctx, start, target)
	}
	d.lifts = append(d.lifts, target)
	close(d.moving)
	<-ctx.Done()
	d.e = start + 1.5
	if d.drift {
		d.a += .1
	}
	close(d.stopped)
	return ctx.Err()
}

func TestJoystickLiftReconnect(t *testing.T) {
	for _, scenario := range []string{"resume", "drift", "closed viewer", "user stop"} {
		s := newTestServer(t)
		site := flight.Site{Latitude: 59, Longitude: float64(12-time.Now().UTC().Hour()) * 15}
		stick := &joystickSession{}
		j := &joystickState{Ask: "checking", Wide: true}
		initial := planeState{Running: true, Job: "preview", Joystick: j}
		s.planes.state, s.planes.stick = initial, stick
		device := &droppedPreviewStick{&simulatedStick{a: 35, e: 12}, make(chan struct{}), make(chan struct{}), 0, scenario == "drift"}
		settings := planeSettings{Site: site, AutoDirections: true, Confirmed: true, TravelClear: true, LevelPitch: 18}
		run := landmarkRun{control: device, planeRun: &planeRun{s: s, stick: stick, settings: settings, state: initial}}
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		done := make(chan error, 1)
		go func() { done <- run.alignLandmark(ctx) }()
		paused := false
		var err error
	loop:
		for {
			select {
			case err = <-done:
				break loop
			case <-time.After(40 * time.Millisecond):
				if paused && scenario == "closed viewer" {
					continue
				}
				req := httptest.NewRequest("GET", "/joystick?job=preview&revision=1", nil)
				req.Header.Set("X-TrackFlights-Action", "autotrack")
				w := httptest.NewRecorder()
				s.joystickPreview(w, req)
				s.planes.mu.Lock()
				state := s.planes.state
				s.planes.mu.Unlock()
				if state.Joystick.LiftPaused {
					paused = true
					if scenario == "user stop" {
						cancel()
					}
					if w.Body.String() == "old" {
						t.Error("served a disconnected frame")
					}
				}
				if strings.HasPrefix(state.State, "Checking horizontal") || strings.HasPrefix(state.State, "Joystick") {
					cancel()
				}
			}
		}
		cancel()
		if !paused || (scenario != "user stop" && device.streams != 2) || !device.restored {
			t.Fatal("missing recovery", err, device)
		}
		if scenario != "resume" {
			reason := map[string]string{"drift": "unexpected motor travel", "closed viewer": "viewer disconnected", "user stop": "context canceled"}[scenario]
			if err == nil || !strings.Contains(err.Error(), reason) || len(device.lifts) != 1 {
				t.Fatal(scenario, err, device.lifts)
			}
		} else if !errors.Is(err, context.Canceled) || device.e != 18 || !slices.Equal(device.lifts, []float64{15, 16.5, 18}) {
			t.Fatal("did not resume from measured pitch", err, device.lifts)
		}
	}
}
