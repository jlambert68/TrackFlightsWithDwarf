package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

type planeSettings struct {
	flight.Site
	Confirmed, Test       bool
	AzOffset, ElOffset    float64
	MotorFeedback         bool
	HomeOnly, TravelClear bool
	AzScale, ElScale      float64
}
type planeState struct {
	Running, Test, Locked, Recording bool
	HomeOnly                         bool
	VerifiedMotors                   *dwarf.MotorPositions
	State, Error, Job                string
	Target                           flight.Target
	Camera                           flight.Angles
	ShutterMS                        int
	Started                          time.Time
}
type planeSession struct {
	mu    sync.Mutex
	feed  *flight.Service
	state planeState
}

func (p *planeSession) update(v planeState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state.State == "Stopping" {
		return
	}
	v.Job = p.state.Job
	p.state = v
}
func planeAction(w http.ResponseWriter, r *http.Request) bool {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if origin := r.Header.Get("Origin"); r.Header.Get("X-TrackFlights-Action") != "autotrack" || origin != "" && !strings.EqualFold(origin, scheme+"://"+r.Host) {
		http.Error(w, "use the TrackFlights camera controls", 403)
		return false
	}
	return true
}
func (s *Server) planeStatus(w http.ResponseWriter, r *http.Request) {
	s.planes.mu.Lock()
	v := s.planes.state
	s.planes.mu.Unlock()
	if v.State == "" {
		v.State = "Idle"
	}
	writeJSON(w, 200, v)
}
func (s *Server) stopPlanes(w http.ResponseWriter, r *http.Request) {
	if !planeAction(w, r) {
		return
	}
	p := &s.planes
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state.Running {
		s.jobs.Cancel(p.state.Job)
		p.state.State = "Stopping"
	}
	w.WriteHeader(202)
}
func (req planeSettings) valid() bool {
	if req.HomeOnly {
		return req.TravelClear && !req.Test
	}
	if req.Test {
		return true
	}
	return req.Confirmed && math.Abs(req.Latitude) <= 90 && math.Abs(req.Longitude) <= 180 &&
		req.Height >= -500 && req.Height <= 9000 && req.MaxAge >= 1 && req.MaxAge <= 10 &&
		req.LeadSeconds >= 0 && req.LeadSeconds <= 3 && req.MinElevation >= 0 && req.MaxElevation <= 89 &&
		req.MaxElevation > req.MinElevation && math.Abs(req.AzOffset) <= 360 && math.Abs(req.ElOffset) <= 360 &&
		(!req.MotorFeedback || req.AzScale != 0 && req.ElScale != 0)
}
func (s *Server) startPlanes(w http.ResponseWriter, r *http.Request) {
	if !planeAction(w, r) {
		return
	}
	var req planeSettings
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req) != nil || !req.valid() {
		http.Error(w, "confirm camera site, clear sky limits and calibration", 400)
		return
	}
	host := s.currentConfig().Dwarf.Host
	if strings.TrimSpace(host) == "" {
		http.Error(w, "set camera host", 400)
		return
	}
	p := &s.planes
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state.Running {
		http.Error(w, "plane tracking already active", 409)
		return
	}
	feed := flight.NewService(flight.Receiver{Latitude: req.Latitude, Longitude: req.Longitude})
	feed.SetAircraftExpiry(15 * time.Second)
	if !req.Test && !req.HomeOnly {
		p.feed = feed
	}
	initial := planeState{Running: true, Test: req.Test, HomeOnly: req.HomeOnly, State: "Connecting"}
	p.state = initial
	kind := "plane-tracking"
	if req.HomeOnly {
		kind = "motor-calibration"
	}
	j := s.jobs.Start(kind, func(ctx context.Context, _ func(float64, string)) error {
		run := planeRun{s: s, settings: req, feed: feed, state: initial, client: dwarf.NewClient(host), host: host}
		err := run.loop(ctx)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.feed = nil
		p.state.Running = false
		p.state.State = "Stopped"
		if req.HomeOnly && err == nil && p.state.VerifiedMotors != nil {
			p.state.State = "Motor references verified"
		}
		p.state.Locked = false
		p.state.Recording = false
		if err != nil && !errors.Is(err, context.Canceled) {
			p.state.State = "Check camera"
			p.state.Error = err.Error()
		}
		return err
	})
	if j.ID == "" {
		p.feed = nil
		p.state = planeState{}
		http.Error(w, "server stopping", 503)
		return
	}
	p.state.Job = j.ID
	writeJSON(w, 202, p.state)
}

type planeRun struct {
	s        *Server
	settings planeSettings
	feed     *flight.Service
	state    planeState
	client   *dwarf.Client
	host     string
	device   *dwarf.Control
}

func (r *planeRun) show(state string) {
	r.state.State = state
	r.state.Locked = r.device.Locked
	r.state.Recording = r.device.Recording
	r.s.planes.update(r.state)
}
func (r *planeRun) nearest() (flight.Target, bool) {
	r.s.sdrMu.Lock()
	ok := r.s.sdrSignal == "receiving" && time.Since(r.s.sdrLastContact) < 15*time.Second
	r.s.sdrMu.Unlock()
	if !ok {
		return flight.Target{}, false
	}
	return r.settings.Nearest(r.feed.Snapshot(), time.Now(), r.state.Target.ICAO)
}
func (r *planeRun) readPointing(ctx context.Context) error {
	var az, el float64
	var err error
	if r.settings.MotorFeedback {
		az, el, err = r.device.Motors(ctx)
		az *= r.settings.AzScale
		el *= r.settings.ElScale
	} else {
		az, el, err = r.device.Pointing(ctx)
	}
	if err != nil {
		return err
	}
	az = math.Mod(az+r.settings.AzOffset, 360)
	el += r.settings.ElOffset
	if !(math.Abs(el) <= 90 && math.Abs(az) <= 360) {
		return errors.New("invalid calibrated pointing")
	}
	r.state.Camera = flight.Angles{Azimuth: math.Mod(az+360, 360), Elevation: el}
	return nil
}
func (r *planeRun) loop(ctx context.Context) (err error) {
	d, err := r.client.Connect(ctx)
	if err != nil {
		return err
	}
	r.device = d
	defer func() {
		if e := d.Close(); e != nil {
			err = e
		}
	}()
	// Do not cancel a WebSocket read in flight. That would also close the
	// connection needed to stop the camera. Each command has its own deadline.
	ioctx := context.WithoutCancel(ctx)
	if r.settings.HomeOnly || (!r.settings.Test && r.settings.MotorFeedback && r.settings.TravelClear) {
		positions, err := d.HomeMotors(ctx, r.show)
		if err != nil {
			return err
		}
		r.state.VerifiedMotors = &positions
		r.show("Motor references verified")
		if r.settings.HomeOnly {
			return nil
		}
	}
	if !r.settings.Test {
		if err = r.readPointing(ioctx); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if err = d.Prepare(ioctx); err != nil {
		return err
	}
	r.state.ShutterMS = 5
	lastHealth := time.Now()
	for ctx.Err() == nil {
		if !r.settings.Test {
			if time.Since(lastHealth) > 3*time.Second {
				if err = d.Ready(ioctx); err != nil {
					return err
				}
				lastHealth = time.Now()
			}
			t, ambiguous := r.nearest()
			r.state.Target = t
			if t.ICAO == "" || ambiguous {
				if ambiguous {
					r.show("Ambiguous aircraft, waiting")
				} else {
					r.show("Waiting for fresh local SDR aircraft")
				}
				if waitPlane(ctx, 250*time.Millisecond) != nil {
					break
				}
				continue
			}
			ready, e := r.aim(ctx, ioctx)
			if e != nil {
				return e
			}
			if !ready {
				if waitPlane(ctx, 250*time.Millisecond) != nil {
					break
				}
				continue
			}
		}
		if err = r.capture(ctx, ioctx); err != nil {
			return err
		}
		if r.settings.Test {
			return nil
		}
		if !d.Recorded && waitPlane(ctx, 250*time.Millisecond) != nil {
			break
		}
	}
	return nil
}
func (r *planeRun) aim(ctx, ioctx context.Context) (bool, error) {
	settled := 0
	var previous flight.Angles
	stalled := 0
	for step := 0; step < 80 && ctx.Err() == nil; step++ {
		if err := r.readPointing(ioctx); err != nil {
			return false, err
		}
		t, ambiguous := r.nearest()
		if ambiguous || t.ICAO != r.state.Target.ICAO {
			return false, nil
		}
		r.state.Target = t
		a := r.state.Camera
		if step > 0 && settled == 0 {
			if flight.Separation(previous, a) < 0.02 || flight.Separation(a, t.Angles) > flight.Separation(previous, t.Angles)+0.2 {
				stalled++
			} else {
				stalled = 0
			}
			if stalled >= 3 {
				return false, errors.New("mount is not converging. Check axis directions and calibration")
			}
		}
		previous = a
		if !r.settings.ClearPath(a, t.Angles, time.Now()) {
			r.show("Waiting for clear slew path")
			return false, nil
		}
		r.show("Aiming")
		if flight.Separation(a, t.Angles) < 0.6 {
			settled++
			if settled == 2 {
				return true, nil
			}
		} else {
			settled = 0
			if ctx.Err() != nil {
				return false, nil
			}
			if err := r.device.Step(ioctx, math.Remainder(t.Azimuth-a.Azimuth, 360), t.Elevation-a.Elevation); err != nil {
				return false, err
			}
		}
		if waitPlane(ctx, 150*time.Millisecond) != nil {
			return false, nil
		}
	}
	if ctx.Err() != nil {
		return false, nil
	}
	return false, errors.New("mount did not settle on target")
}
func (r *planeRun) capture(ctx, ioctx context.Context) (err error) {
	before, err := r.client.Album(ctx)
	if err != nil {
		return err
	}
	if err = r.device.Verify(ioctx); err != nil {
		return err
	}
	if !r.settings.Test {
		t, ambiguous := r.nearest()
		if ambiguous || t.ICAO != r.state.Target.ICAO || flight.Separation(r.state.Camera, t.Angles) > 1 || !r.settings.ClearPath(r.state.Camera, t.Angles, time.Now()) {
			return nil
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	now := time.Now().UTC()
	c := capture{ICAO: r.state.Target.ICAO, ID: fmt.Sprint(now.UnixNano()), Host: r.host, Start: now, Before: before, Status: "recording", Test: r.settings.Test, ShutterMS: 5, Reason: "stopped"}
	d := r.device
	r.state.Started = time.Time{}
	if !c.Test {
		c.Samples = append(c.Samples, observation{now, r.state.Target, r.state.Camera, false})
	}
	r.show("Acquiring airplane")
	if err = r.s.saveCapture(c); err != nil {
		return err
	}
	if ctx.Err() != nil {
		r.s.discardEmpty(c)
		return nil
	}
	defer func() {
		endCtx, cancel := context.WithTimeout(ioctx, 9*time.Second)
		defer cancel()
		r.show("Ending capture")
		stopErr := d.End(endCtx)
		if stopErr != nil {
			err = fmt.Errorf("stop unconfirmed, check DWARF: %w", stopErr)
		}
		c.End = time.Now().UTC()
		if err != nil {
			c.Reason = err.Error()
		}
		if d.Recorded || d.Tracked || stopErr != nil {
			c.Status = "finalizing"
			if e := r.s.saveCapture(c); e != nil {
				err = e
				return
			}
			r.s.enqueue(c)
		} else {
			r.s.discardEmpty(c)
		}
		r.state.Started = time.Time{}
	}()
	if err = d.Arm(ioctx); err != nil {
		return err
	}
	if r.settings.Test {
		// The camera is real. Only substitute a short manual clip after proving
		// detection and confirming disarm, never while native recording is active.
		r.show("Testing Airplane detection")
		if waitPlane(ctx, 1500*time.Millisecond) != nil {
			return nil
		}
		if err = d.End(ioctx); err != nil {
			return err
		}
		if d.Recorded || ctx.Err() != nil {
			return nil
		}
		if err = d.TestRecord(ioctx); err != nil {
			return err
		}
	}
	lastVerify := time.Time{}
	for ctx.Err() == nil {
		if err = d.Poll(ioctx); err != nil {
			return err
		}
		if d.Finished {
			c.Reason = "camera finished"
			return nil
		}
		if !c.Test {
			if d.Recording && !d.Locked {
				c.Reason = "unconfirmed Airplane lock"
				return nil
			}
			if err = r.readPointing(ioctx); err != nil {
				return err
			}
			t, ambiguous := r.nearest()
			if ambiguous || t.ICAO != r.state.Target.ICAO {
				c.Reason = "nearest aircraft changed, stale or ambiguous"
				return nil
			}
			r.state.Target = t
			tolerance := 3.0
			if d.Locked {
				tolerance = 1.5
			}
			if !r.settings.ClearPath(r.state.Camera, t.Angles, time.Now()) || flight.Separation(r.state.Camera, t.Angles) > tolerance {
				c.Reason = "unsafe or mismatched pointing"
				return nil
			}
		}
		if d.Recording && r.state.Started.IsZero() {
			r.state.Started = time.Now().UTC()
			lastVerify = time.Time{}
		}
		if time.Since(lastVerify) > 2*time.Second {
			if err = d.Verify(ioctx); err != nil {
				return err
			}
			lastVerify = time.Now()
		}
		c.Samples = append(c.Samples, observation{time.Now().UTC(), r.state.Target, r.state.Camera, d.Locked})
		if d.Recording {
			r.show("Recording")
			if c.Test && time.Since(r.state.Started) > 3*time.Second {
				c.Reason = "stationary test"
				return nil
			}
		} else {
			r.show("Detecting airplane")
			if time.Since(now) > 12*time.Second {
				c.Reason = "acquisition timeout"
				return nil
			}
		}
		if waitPlane(ctx, 200*time.Millisecond) != nil {
			return nil
		}
	}
	return nil
}
