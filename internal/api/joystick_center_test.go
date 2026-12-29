package api

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

func TestWideCenterClick(t *testing.T) {
	box := dwarf.TeleRect{X: .52, Y: .51, Width: .065, Height: .064}
	j := joystickState{Wide: true, TeleRect: &box, AzSign: -1, ElSign: 1, FovX: 2.95, FovY: 1.66}
	j.View.Azimuth = .1
	x, y := box.X, box.Y
	c := joystickCommand{Action: "center", Wide: true, X: &x, Y: &y, Frame: 1}
	if d, ok := j.clickOffset(c); !ok || math.Hypot(d.Azimuth, d.Elevation) > 1e-8 {
		t.Fatal("registered center should not move", d)
	}
	x += box.Width / 2
	if d, ok := j.clickOffset(c); !ok || math.Abs(d.Azimuth-1.475) > 1e-8 {
		t.Fatal("right edge of telephoto across north", d)
	}
	x, y = .2, .8
	if d, ok := j.clickOffset(c); !ok || d.Azimuth >= -10 || d.Elevation >= -5 {
		t.Fatal("click outside footprint", d)
	}
	if j.accepts(joystickCommand{Action: "save"}) {
		t.Fatal("saved in wide view")
	}
	for _, edit := range []func(*joystickState){
		func(s *joystickState) { s.TeleRect = nil },
		func(s *joystickState) { s.TeleRect = &dwarf.TeleRect{} },
		func(s *joystickState) { s.Wide = false },
		func(s *joystickState) { s.AzSign = 0 },
		func(s *joystickState) { s.Ask = "centering" },
	} {
		s := j
		edit(&s)
		if s.accepts(c) {
			t.Fatal("unsafe wide click accepted", s)
		}
	}
	x = 1.01
	if j.accepts(c) {
		t.Fatal("accepted off-image click")
	}
}

func TestCenterClick(t *testing.T) {
	site := flight.Site{Latitude: 59, Longitude: float64(12-time.Now().UTC().Hour()) * 15}
	j := joystickState{View: flight.LandmarkView{Angles: flight.Angles{Azimuth: 359.99, Elevation: -.1}}, AzSign: -1, ElSign: 1, FovX: 2.95, FovY: 1.66}
	x, y := .525, .5-12./540
	cmd := joystickCommand{Action: "center", X: &x, Y: &y, Frame: 1}
	makeRun := func() (*landmarkRun, *simulatedStick) {
		d := &simulatedStick{a: 35, e: 12}
		return &landmarkRun{control: d, j: j, position: dayPose{35, 12}, planeRun: &planeRun{s: &Server{}, settings: planeSettings{Site: site}, stick: &joystickSession{frameTime: time.Now(), viewed: time.Now()}}}, d
	}
	r, d := makeRun()
	if err := r.centerClick(t.Context(), r.position, cmd); err != nil {
		t.Fatal(err)
	}
	if d.moves != 3 || math.Abs(d.a-34.925) > .0001 || math.Abs(d.e-12.0375) > .0001 || r.j.Ask != "" {
		t.Fatal(d, r.j)
	}
	if r.state.Alignment != nil {
		t.Fatal("centering saved alignment")
	}
	for _, edit := range []func(*landmarkRun){
		func(r *landmarkRun) { r.j.Ask = "horizontal" },
		func(r *landmarkRun) { r.j.Wide = true },
		func(r *landmarkRun) { r.j.ElSign = 0 },
		func(r *landmarkRun) { r.j.FovX = 0 },
		func(r *landmarkRun) { r.stick.frameTime = time.Time{} },
		func(r *landmarkRun) { r.stick.viewed = time.Time{} },
		func(r *landmarkRun) { r.position.pitch += .0075 },
	} {
		r, d = makeRun()
		edit(r)
		if err := r.centerClick(t.Context(), dayPose{35, 12}, cmd); err == nil || d.moves != 0 {
			t.Fatal("invalid click moved the mount", d)
		}
	}
	r, d = makeRun()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r.centerClick(ctx, r.position, cmd) != context.Canceled || d.moves != 0 {
		t.Fatal("moved after cancellation")
	}
	x, y = .5, .5
	if err := r.centerClick(t.Context(), r.position, cmd); err != nil || d.moves != 0 {
		t.Fatal("center should require no movement", err)
	}
	x = -.001
	if j.accepts(cmd) {
		t.Fatal("off-image click accepted")
	}
	cmd.X = nil
	if j.accepts(cmd) {
		t.Fatal("missing coordinate accepted")
	}
}

func TestCenterFrames(t *testing.T) {
	now := time.Now()
	s := joystickSession{readyAfter: now.Add(-500 * time.Millisecond)}
	s.frames[0] = now
	s.frames[1] = now.Add(-650 * time.Millisecond)
	if !s.hasFrame(now.UnixMilli()) || s.hasFrame(now.UnixMilli()-1) || s.hasFrame(s.frames[1].UnixMilli()) {
		t.Fatal("frame not tied to current pose")
	}
	s.readyAfter = time.Time{}
	s.frames[2] = now.Add(-2 * time.Second)
	if s.hasFrame(s.frames[2].UnixMilli()) {
		t.Fatal("expired frame")
	}
}
