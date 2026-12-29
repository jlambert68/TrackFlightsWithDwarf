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

var errOutsideTracking = errors.New("camera is outside the tracking limits. Select “Ignore starting elevation limits” under Nearest plane and start again, move the mount into range, or realign and select Save and raise")
var errEntryBlocked = errors.New("no clear vertical path into tracking range. Check starting elevation, tracking limits and Sun clearance")

type planeSettings struct {
	flight.Site
	Landmark                    *flight.Landmark
	AutoHome                    bool
	AutoDirections              bool
	LevelPitch                  float64
	Confirmed, Test             bool
	AzOffset, ElOffset          float64
	MotorFeedback               bool
	HomeOnly, TravelClear       bool
	AlignOnly, DayAlign, UseSky bool
	IgnoreStartLimits           bool
	VideoLag                    float64
	AzScale, ElScale            float64
}
type planeState struct {
	Running, Test, Locked, Recording bool
	HomeOnly                         bool
	VerifiedMotors                   *dwarf.MotorPositions
	AlignOnly, DayAlign              bool
	Alignment                        *skyAlignment
	SavedPosition                    *savedPosition `json:",omitempty"`
	CanReuse                         bool
	Joystick                         *joystickState
	State, Error, Job                string
	Target                           flight.Target
	Candidates                       []flight.Candidate `json:",omitempty"`
	CameraSite                       *flight.Site       `json:",omitempty"`
	Camera                           flight.Angles
	ShutterMS                        int
	Started                          time.Time
}
type planeSession struct {
	mu    sync.Mutex
	feed  *flight.Service
	site  flight.Site
	day   *flight.DayMatcher
	state planeState
	saved *savedPosition
	stick *joystickSession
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
	saved := s.planes.saved
	feed, site := s.planes.feed, s.planes.site
	s.planes.mu.Unlock()
	if v.Running && !v.DayAlign && feed != nil && v.State != "Stopping" {
		v.Candidates = s.targetOrder(feed, site, v)
	}
	host := s.currentConfig().Dwarf.Host
	if saved != nil && saved.Host == host {
		v.SavedPosition = saved
		v.CanReuse = saved.reusable(host, time.Now())
	}
	if !v.Running || v.State == "Stopping" || !time.Now().Before(v.Target.ValidUntil) {
		v.CameraSite = nil
	}
	if v.Alignment != nil && (time.Since(v.Alignment.At) >= 24*time.Hour || v.Alignment.Host != host) {
		v.Alignment = nil
		if !v.Running {
			v.State = "Alignment expired. Align again."
		}
	}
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
	if req.IgnoreStartLimits && !req.UseSky {
		return false
	}
	if req.AutoHome && (req.Landmark == nil || !req.AutoDirections) {
		return false
	}
	if req.LevelPitch != 0 && (req.Landmark == nil || !req.AutoDirections || !(req.LevelPitch > 0 && req.LevelPitch <= 90)) {
		return false
	}
	if req.Landmark != nil {
		if !req.TravelClear || req.AlignOnly || req.DayAlign || req.Test || req.HomeOnly || req.UseSky || req.MotorFeedback {
			return false
		}
		if _, err := req.Site.LandmarkView(*req.Landmark); err != nil {
			return false
		}
	}
	if req.DayAlign && (req.AlignOnly || req.VideoLag < 0 || req.VideoLag > 2) {
		return false
	}
	if (req.AlignOnly || req.DayAlign) && (!req.TravelClear || req.HomeOnly || req.Test || req.UseSky) {
		return false
	}
	if req.UseSky && (req.HomeOnly || req.Test) {
		return false
	}
	if req.HomeOnly {
		return req.TravelClear && !req.Test
	}
	if req.Test {
		return true
	}
	return req.Confirmed && math.Abs(req.Latitude) <= 90 && math.Abs(req.Longitude) <= 180 &&
		req.Height >= -500 && req.Height <= 9000 && req.MaxAge >= 1 && req.MaxAge <= 10 &&
		req.PredictionSeconds >= 0 && req.PredictionSeconds <= 10 &&
		req.LeadSeconds >= 0 && req.LeadSeconds <= 3 && req.MinElevation >= 0 && req.MaxElevation <= 89 &&
		req.MaxElevation > req.MinElevation && math.Abs(req.AzOffset) <= 360 && math.Abs(req.ElOffset) <= 360 &&
		(req.AlignOnly || req.DayAlign || req.UseSky || !req.MotorFeedback || req.AzScale != 0 && req.ElScale != 0)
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
	if req.Landmark != nil {
		view, _ := req.Site.LandmarkView(*req.Landmark)
		if !req.LandmarkClear(view.Angles, time.Now()) {
			http.Error(w, "Landmark is too close to the Sun. Choose a different direction.", 400)
			return
		}
	}
	camera := s.currentConfig().Dwarf
	host := camera.Host
	if req.LevelPitch != 0 && (camera.Horizontal == nil || camera.Horizontal.Host != host || camera.Horizontal.Pitch != req.LevelPitch) {
		http.Error(w, "Horizontal reference changed. Reload the camera page before moving.", 409)
		return
	}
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
	var alignment *skyAlignment
	if req.UseSky {
		alignment = p.state.Alignment
		if !alignment.usable(host, req.Site, time.Now()) {
			http.Error(w, "No current alignment for this camera and site. Align again.", 409)
			return
		}
		if req.IgnoreStartLimits && alignment.Landmark == nil {
			http.Error(w, "Starting outside the tracking limits requires a landmark alignment.", 400)
			return
		}
		req.MotorFeedback = true
		// A lost motor reference invalidates the solve. Never re-home under it.
		req.TravelClear = false
		req.AzScale, req.ElScale = alignment.AzScale, alignment.ElScale
		req.AzOffset, req.ElOffset = alignment.AzOffset, alignment.ElOffset
	}
	// Repositioning and homing can change the motor references. Keep both
	// heights but do not offer an older fit after such a session.
	var saveErr error
	if req.Landmark != nil {
		saveErr = s.storePositioning(positionInputs(host, req))
	} else if req.HomeOnly || req.AlignOnly || req.DayAlign || (req.MotorFeedback && req.TravelClear && !req.Test) {
		saveErr = s.forgetMotorFit()
	}
	if saveErr != nil {
		http.Error(w, "Could not update saved DWARF positioning.", 500)
		return
	}
	feed := flight.NewService(flight.Receiver{Latitude: req.Latitude, Longitude: req.Longitude})
	feed.SetAircraftExpiry(15 * time.Second)
	if !req.Test && !req.HomeOnly && !req.AlignOnly && req.Landmark == nil {
		p.feed = feed
		p.site = req.Site
	}
	var matcher *flight.DayMatcher
	if req.DayAlign {
		matcher = &flight.DayMatcher{Site: req.Site}
		p.day = matcher
	}
	initial := planeState{DayAlign: req.DayAlign, AlignOnly: req.AlignOnly, Alignment: alignment, Running: true, Test: req.Test, HomeOnly: req.HomeOnly, State: "Connecting"}
	kind := "plane-tracking"
	var stick *joystickSession
	if req.Landmark != nil {
		kind = "landmark-alignment"
		stick = &joystickSession{commands: make(chan joystickCommand)}
		p.stick = stick
		view, _ := req.Site.LandmarkView(*req.Landmark)
		initial.Joystick = &joystickState{View: view, Point: *req.Landmark, Wide: true, Referencing: req.AutoHome}
		if req.AutoDirections {
			initial.Joystick.Ask = "checking"
		}
	}
	p.state = initial
	if req.AlignOnly {
		kind = "sky-alignment"
	}
	if req.DayAlign {
		kind = "aircraft-alignment"
	}
	if req.HomeOnly {
		kind = "motor-calibration"
	}
	j := s.jobs.Start(kind, func(ctx context.Context, _ func(float64, string)) error {
		run := planeRun{stick: stick, day: matcher, s: s, settings: req, feed: feed, state: initial, client: dwarf.NewClient(host), host: host}
		err := run.loop(ctx)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.feed, p.day, p.stick = nil, nil, nil
		p.state.Running = false
		p.state.State = "Stopped"
		if (req.AlignOnly || req.DayAlign || req.Landmark != nil) && err == nil && ctx.Err() == nil && run.state.Alignment != nil {
			if e := s.acceptAlignment(run.state.Alignment); e != nil {
				err = fmt.Errorf("aligned for this session, failed to save positioning: %w", e)
			}
		}
		if req.UseSky && err != nil && !errors.Is(err, errOutsideTracking) && !errors.Is(err, errEntryBlocked) && !errors.Is(err, context.Canceled) {
			p.state.Alignment = nil
			if errors.Is(err, dwarf.ErrUnreferenced) {
				err = errors.Join(err, s.forgetMotorFit())
			}
		}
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
		p.feed, p.day, p.stick = nil, nil, nil
		p.state = planeState{}
		http.Error(w, "server stopping", 503)
		return
	}
	p.state.Job = j.ID
	writeJSON(w, 202, p.state)
}

type planeRun struct {
	enteringRange bool
	stick         *joystickSession
	day           *flight.DayMatcher
	s             *Server
	settings      planeSettings
	feed          *flight.Service
	state         planeState
	client        *dwarf.Client
	host          string
	device        *dwarf.Control
}

func (r *planeRun) show(state string) {
	r.state.State = state
	r.state.Locked = r.device.Locked
	r.state.Recording = r.device.Recording
	r.state.CameraSite = nil
	if r.state.Target.ICAO != "" && state != "Ambiguous aircraft, waiting" && state != "Ending capture" {
		r.state.CameraSite = &r.settings.Site
	}
	r.s.planes.update(r.state)
}
func (s *Server) receivingSDR() bool {
	s.sdrMu.Lock()
	defer s.sdrMu.Unlock()
	return s.sdrSignal == "receiving" && time.Since(s.sdrLastContact) < 15*time.Second
}

func (r *planeRun) nearest() (flight.Target, bool) {
	if !r.s.receivingSDR() {
		return flight.Target{}, false
	}
	target, ambiguous, _ := r.feed.CameraTargets(r.settings.Site, time.Now(), r.state.Target.ICAO)
	return target, ambiguous
}

// Only the dedicated local decoder participates in target selection. Append
// map aircraft afterwards so their absence from the SDR is visible too.
func (s *Server) targetOrder(feed *flight.Service, site flight.Site, v planeState) []flight.Candidate {
	receiving := s.receivingSDR()
	_, _, rows := feed.CameraTargets(site, time.Now(), v.Target.ICAO)
	seen := make(map[string]bool, len(rows))
	for i := range rows {
		row := &rows[i]
		seen[row.ICAO] = true
		switch {
		case !receiving:
			row.Rank, row.Reason = 0, "Local SDR signal unavailable"
		case row.Reason != "":
			continue
		case row.SearchOnly && row.ICAO != v.Target.ICAO:
			row.Reason = "Nearest predicted aircraft · awaiting selection"
		case row.ICAO != v.Target.ICAO:
			row.Reason = "Nearest eligible aircraft · awaiting selection"
		case v.State == "Waiting for clear slew path":
			if v.Camera.Elevation < site.MinElevation || v.Camera.Elevation > site.MaxElevation {
				row.Reason = "Camera outside tracking limits"
			} else {
				row.Reason = "Path too close to the Sun"
			}
		default:
			row.Reason = v.State
		}
	}
	for _, m := range s.flights.Snapshot() {
		if !seen[m.ICAO] {
			rows = append(rows, flight.Candidate{Target: flight.Target{ICAO: m.ICAO, Callsign: m.Callsign},
				Reason: "Map only · no recent local SDR frames"})
		}
	}
	return rows
}
func (r *planeRun) readPointing(ctx context.Context) error {
	if r.settings.UseSky && !r.state.Alignment.usable(r.host, r.settings.Site, time.Now()) {
		return errors.New("alignment expired. Align again")
	}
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
	if r.inTrackingRange() {
		r.enteringRange = false
	}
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
	if r.settings.Landmark != nil {
		return (&landmarkRun{planeRun: r, control: d}).alignLandmark(ctx)
	}
	if r.settings.DayAlign {
		return r.alignDay(ctx)
	}
	if r.settings.AlignOnly {
		return r.alignSky(ctx)
	}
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
	if err = r.checkStartLimits(); err != nil {
		return err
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
func (r *planeRun) inTrackingRange() bool {
	el := r.state.Camera.Elevation
	return el >= r.settings.MinElevation && el <= r.settings.MaxElevation
}

func (r *planeRun) checkStartLimits() error {
	if !r.settings.UseSky || r.state.Alignment.Landmark == nil || r.inTrackingRange() {
		return nil
	}
	if !r.settings.IgnoreStartLimits {
		return errOutsideTracking
	}
	r.enteringRange = true
	return nil
}

// Enter vertically before normal aiming. Return to the outer loop after each
// step so a stale, ambiguous or missing target cannot sustain motion.
func (r *planeRun) stepIntoRange(ctx, ioctx context.Context, now time.Time) error {
	a := r.state.Camera
	direction := r.settings.EntryDirection(a, now)
	if direction == 0 {
		return errEntryBlocked
	}
	r.show("Moving vertically into tracking range")
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.device.Step(ioctx, 0, 5*direction*r.settings.ElScale); err != nil {
		return err
	}
	if err := waitPlane(ctx, 450*time.Millisecond); err != nil {
		return err
	}
	if err := r.readPointing(ioctx); err != nil {
		return err
	}
	return verifyEntryStep(a, r.state.Camera, direction)
}

func verifyEntryStep(a, b flight.Angles, direction float64) error {
	if math.Abs((b.Elevation-a.Elevation)*direction-.30) > .025 || math.Abs(math.Remainder(b.Azimuth-a.Azimuth, 360)) > .025 {
		return errors.New("unexpected motor motion entering tracking range. Check landmark alignment")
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
		if r.enteringRange {
			return false, r.stepIntoRange(ctx, ioctx, time.Now())
		}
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
		if t.SearchOnly {
			r.show("Searching predicted position · waiting for a fresh fix")
		} else {
			r.show("Aiming")
		}
		if flight.Separation(a, t.Angles) < 0.6 {
			if t.SearchOnly {
				return false, nil
			}
			settled++
			if settled == 2 {
				return true, nil
			}
		} else {
			settled = 0
			if ctx.Err() != nil {
				return false, nil
			}
			dx, dy := math.Remainder(t.Azimuth-a.Azimuth, 360), t.Elevation-a.Elevation
			if r.settings.MotorFeedback {
				dx *= math.Copysign(1, r.settings.AzScale)
				dy *= math.Copysign(1, r.settings.ElScale)
			}
			if err := r.device.Step(ioctx, dx, dy); err != nil {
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
		if ambiguous || !t.CanCapture(time.Now()) || t.ICAO != r.state.Target.ICAO || flight.Separation(r.state.Camera, t.Angles) > 1 || !r.settings.ClearPath(r.state.Camera, t.Angles, time.Now()) {
			return nil
		}
		r.state.Target = t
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
	if ctx.Err() != nil || (!c.Test && !r.state.Target.CanCapture(time.Now())) {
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
			if ambiguous || !t.CanCapture(time.Now()) || t.ICAO != r.state.Target.ICAO {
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
