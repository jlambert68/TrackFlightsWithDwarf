package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/config"
)

// Simulate the camera only, exercising the embedded browser controls, JPEG
// delivery, server command channel and landmark solution on a loopback server.
const initialRotation, initialPitch = 157.3125, 83.9775

type browserStick struct {
	simulatedStick
	mu sync.Mutex
}

func (d *browserStick) Step(ctx context.Context, x, y float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.moves == 0 && math.Abs(d.e-initialPitch) > .002 {
		return fmt.Errorf("direction check before level")
	}
	return d.simulatedStick.Step(ctx, x, y)
}

func (d *browserStick) RaisePitch(ctx context.Context, start, target float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.rotations) != 3 || d.a != initialRotation {
		return fmt.Errorf("lift before base clearance")
	}
	return d.simulatedStick.RaisePitch(ctx, start, target)
}

func (d *browserStick) RotateBase(ctx context.Context, start, target float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.referenceChecks != 1 || d.unreferenced || len(d.lifts) != 0 {
		return fmt.Errorf("rotation check out of sequence")
	}
	return d.simulatedStick.RotateBase(ctx, start, target)
}

func (d *browserStick) FineMove(ctx context.Context, axis, dir int, start float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.simulatedStick.FineMove(ctx, axis, dir, start)
}

func (d *browserStick) scene(wide bool) ([]byte, error) {
	d.mu.Lock()
	a, e := d.a, d.e
	d.mu.Unlock()
	// Project a building at the waterline. Initial aim centers its base.
	scale := 960 / 2.95
	if wide {
		scale = 22
	}
	x, y := 480-int(math.Round((a-initialRotation)*scale)), 270+int(math.Round((e-initialPitch)*scale))
	if wide {
		x += 10
		y += 11
	}
	img := image.NewGray(image.Rect(0, 0, 960, 540))
	// Stationary background texture follows the same movement as the
	// building, but remains below the browser's white building threshold.
	for row := range 540 {
		for col := range 960 {
			img.Pix[row*960+col] = sceneTexture(col-x, row-y)
		}
	}
	width, height := int(scale*.12), int(scale*.2)
	draw.Draw(img, image.Rect(x-width, y-height, x+width, y), image.White, image.Point{}, draw.Src)
	var frame bytes.Buffer
	err := jpeg.Encode(&frame, img, nil)
	return frame.Bytes(), err
}

func (d *browserStick) JoystickPreview(ctx context.Context, wide bool, publish func([]byte)) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			frame, err := d.scene(wide)
			if err != nil {
				return err
			}
			publish(frame)
		}
	}
}

func TestTrackingSoundsBrowser(t *testing.T) {
	if os.Getenv("TRACKFLIGHTS_TEST_JOYSTICK_BROWSER") != "1" {
		t.Skip("requires Chrome and Node")
	}
	s := newTestServer(t)
	server := httptest.NewServer(s.Handler())
	defer server.Close()
	if err := exerciseJoystickPage(t, s, server.URL, "sounds"); err != nil {
		t.Fatal(err)
	}
}

func TestJoystickBrowserSimulation(t *testing.T) {
	if os.Getenv("TRACKFLIGHTS_TEST_JOYSTICK_BROWSER") != "1" {
		t.Skip("requires Chrome and Node")
	}
	s := newTestServer(t)
	s.config.Dwarf.Host = "simulated"
	s.config.Dwarf.Landmark = &config.LandmarkConfig{Latitude: 58.234567890123, Longitude: 17.234567890123, Height: 6}
	s.config.Dwarf.Horizontal = &config.HorizontalReference{Host: "simulated", Pitch: initialPitch}
	device := &browserStick{simulatedStick: simulatedStick{a: initialRotation, e: initialPitch - 72, unreferenced: true}}
	mux := http.NewServeMux()
	mux.Handle("/", s.Handler())
	mux.HandleFunc("POST /api/v1/dwarf/autotrack/start", func(w http.ResponseWriter, r *http.Request) {
		var settings planeSettings
		if json.NewDecoder(r.Body).Decode(&settings) != nil || settings.Landmark == nil || !settings.AutoHome || !settings.AutoDirections || settings.LevelPitch != initialPitch || !settings.valid() {
			http.Error(w, "invalid landmark inputs", 400)
			return
		}
		view, err := settings.Site.LandmarkView(*settings.Landmark)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		p := &s.planes
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.state.Running {
			http.Error(w, "already running", 409)
			return
		}
		p.stick = &joystickSession{commands: make(chan joystickCommand)}
		p.state = planeState{Running: true, Joystick: &joystickState{View: view, Point: *settings.Landmark, Wide: true, Ask: "checking", Referencing: true}}
		run := landmarkRun{control: device, planeRun: &planeRun{s: s, stick: p.stick, settings: settings, host: "simulated", state: p.state}}
		job := s.jobs.Start("simulation", func(ctx context.Context, _ func(float64, string)) error {
			err := run.alignLandmark(ctx)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.state.Running = false
			if err != nil {
				p.state.Error = err.Error()
			} else if err = s.acceptAlignment(run.state.Alignment); err != nil {
				p.state.Error = err.Error()
			}
			return err
		})
		p.state.Job = job.ID
		writeJSON(w, 202, p.state)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	if err := exerciseJoystickPage(t, s, server.URL, "simulation"); err != nil {
		t.Fatal(err)
	}
	fit := positionStatus(t, s).Alignment
	if device.referenceChecks != 1 || len(device.lifts) != 24 || device.moves <= 12 || !device.restored || fit == nil || math.Abs(fit.AzOffset+initialRotation) > .001 || math.Abs(fit.ElOffset+initialPitch+.108) > .001 {
		t.Fatal("simulation incomplete")
	}
	restored := positionStatus(t, restartCameraApp(t, s))
	if restored.Alignment != nil || !restored.CanReuse || restored.SavedPosition.Camera.Height != 10 ||
		restored.SavedPosition.Target.Height != 0 || !restored.SavedPosition.Fit.At.Equal(fit.At) {
		t.Fatal("landmark alignment did not survive restart", restored)
	}
}
