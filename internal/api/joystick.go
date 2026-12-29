package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

type joystickState struct {
	FineDegrees                       float64
	TeleRect                          *dwarf.TeleRect
	FovX, FovY                        float64
	Point                             flight.Landmark
	View                              flight.LandmarkView
	Revision                          int
	Wide, CanLift                     bool
	Referencing, LiftPaused           bool
	CheckingRotation, RotationChecked bool
	RotationShift                     float64
	Rotation, Pitch, AzSign, ElSign   float64
	ShiftX, ShiftY                    int
	AzFromWide, ElFromWide            bool
	RaisingTo                         float64
	Ask                               string
}
type joystickCommand struct {
	Job, Action string
	Revision    int
	Fine, Wide  bool
	X, Y        *float64
	Frame       int64
}
type joystickSession struct {
	commands chan joystickCommand
	// Guarded by planeSession.mu, independent of status polling.
	jpeg       []byte
	frameTime  time.Time
	readyAfter time.Time
	polled     time.Time // active viewer, including requests while video is reconnecting
	viewed     time.Time
	frames     [5]time.Time
	index      int
}

func (s *Server) landmarkView(w http.ResponseWriter, r *http.Request) {
	if !planeAction(w, r) {
		return
	}
	var input planeSettings
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input) != nil || input.Landmark == nil {
		http.Error(w, "enter a landmark", 400)
		return
	}
	view, err := input.Site.LandmarkView(*input.Landmark)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if host := s.currentConfig().Dwarf.Host; host != "" {
		p := &s.planes
		p.mu.Lock()
		// Never replace a completed alignment while previewing another bearing.
		if !p.state.Running && (p.saved == nil || p.saved.Fit == nil) {
			err = s.storePositioning(positionInputs(host, input))
		}
		p.mu.Unlock()
		if err != nil {
			http.Error(w, "Could not save camera and target locations.", 500)
			return
		}
	}
	writeJSON(w, 200, view)
}

func (p *planeSession) currentPreview(job string, rev int) bool {
	return p.stick != nil && p.state.Running && p.state.State != "Stopping" && p.state.Job == job &&
		p.state.Joystick != nil && rev > 0 && rev == p.state.Joystick.Revision
}

func (p *planeSession) previewReady(job string, rev int) bool {
	return p.currentPreview(job, rev) &&
		p.stick.frameTime.After(p.stick.readyAfter) && time.Since(p.stick.frameTime) < time.Second
}

func (s *Server) joystickPreview(w http.ResponseWriter, r *http.Request) {
	if !planeAction(w, r) {
		return
	}
	p := &s.planes
	rev, _ := strconv.Atoi(r.URL.Query().Get("revision"))
	p.mu.Lock()
	var img []byte
	var frame time.Time
	job := r.URL.Query().Get("job")
	if p.currentPreview(job, rev) {
		p.stick.polled = time.Now()
	}
	if p.previewReady(job, rev) {
		img, frame = p.stick.jpeg, p.stick.frameTime
		w.Header().Set("X-Preview-Frame", strconv.FormatInt(frame.UnixMilli(), 10))
	}
	p.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	if len(img) == 0 {
		w.WriteHeader(204)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	if n, err := w.Write(img); err == nil && n == len(img) && r.Context().Err() == nil {
		p.mu.Lock()
		if p.currentPreview(job, rev) && frame.After(p.stick.viewed) && p.stick.hasFrame(frame.UnixMilli()) {
			// Count only successfully served, distinct frames as supervision.
			p.stick.viewed = frame
		}
		p.mu.Unlock()
	}
}

func (j joystickState) clickOffset(c joystickCommand) (flight.Angles, bool) {
	if c.X == nil || c.Y == nil || c.Frame <= 0 || c.Wide != j.Wide || j.Ask != "" || math.Abs(j.AzSign) != 1 || math.Abs(j.ElSign) != 1 {
		return flight.Angles{}, false
	}
	x, y := *c.X, *c.Y
	if !j.Wide {
		return j.View.CenterOffset(x, y, j.FovX, j.FovY)
	}
	rect := j.TeleRect
	if rect == nil || !(x >= 0 && x <= 1 && y >= 0 && y <= 1 && rect.Width > 0 && rect.Height > 0) {
		return flight.Angles{}, false
	}
	return j.View.WideOffset((x-rect.X)/rect.Width, (y-rect.Y)/rect.Height, j.FovX, j.FovY)
}

func (j joystickState) accepts(c joystickCommand) bool {
	if j.Ask == "recheck" {
		return c.Action == "check"
	}
	if j.Ask == "checking" {
		return false
	}
	switch c.Action {
	case "center":
		_, ok := j.clickOffset(c)
		return ok
	case "wide":
		return !j.Wide && j.Ask == ""
	case "tele":
		return j.Wide && j.Ask == ""
	case "left", "right", "up", "down":
		return j.Ask == ""
	case "shift-left", "shift-right":
		return j.Ask == "horizontal"
	case "shift-up", "shift-down":
		return j.Ask == "vertical"
	case "reset":
		return true
	case "check":
		return j.Wide && (j.Ask == "" || j.Ask == "horizontal" || j.Ask == "vertical") ||
			!j.Wide && j.Ask == "" && (j.AzFromWide || j.ElFromWide)
	case "save", "lift":
		return !j.Wide && j.Ask == "" && math.Abs(j.AzSign) == 1 && math.Abs(j.ElSign) == 1 && (c.Action == "save" || j.CanLift)
	}
	return false
}

func (s *joystickSession) hasFrame(id int64) bool {
	for _, at := range s.frames {
		if at.UnixMilli() == id && at.After(s.readyAfter) && time.Since(at) < time.Second {
			return true
		}
	}
	return false
}

func (s *Server) joystickAction(w http.ResponseWriter, r *http.Request) {
	if !planeAction(w, r) {
		return
	}
	var c joystickCommand
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&c) != nil {
		http.Error(w, "invalid joystick command", 400)
		return
	}
	p := &s.planes
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.previewReady(c.Job, c.Revision) && p.state.Joystick.accepts(c) && (c.Action != "center" || p.stick.hasFrame(c.Frame)) {
		// Never buffer movement requests. Only the goroutine owning the DWARF
		// socket can accept a command, while stationary and awaiting input.
		select {
		case p.stick.commands <- c:
			p.stick.readyAfter = time.Now()
			w.WriteHeader(202)
			return
		default:
		}
	}
	http.Error(w, "Joystick busy or preview expired. Wait for a fresh view.", 409)
}

type joystickControl interface {
	HomeMotors(context.Context, func(string)) (dwarf.MotorPositions, error)
	JoystickOptics(context.Context) (float64, float64, *dwarf.TeleRect, error)
	Motors(context.Context) (float64, float64, error)
	Step(context.Context, float64, float64) error
	FineMove(context.Context, int, int, float64) error
	RaisePitch(context.Context, float64, float64) error
	RotateBase(context.Context, float64, float64) error
	Ready(context.Context) error
	AlignmentMode(context.Context) (func() error, error)
	JoystickPreview(context.Context, bool, func([]byte)) error
}

type landmarkRun struct {
	*planeRun
	control  joystickControl
	j        joystickState
	position dayPose
	delta    float64
}

func (r *landmarkRun) motorPosition(ctx context.Context) (dayPose, error) {
	a, e, err := r.control.Motors(ctx)
	return dayPose{a, e}, err
}

func (r *landmarkRun) publishStick(j joystickState, status string, settle time.Duration) {
	p := &r.s.planes
	p.mu.Lock()
	// Progress updates within a check must not blank the live feed.
	if j.Ask != "centering" && (j.Ask != "checking" || settle > 0) {
		r.stick.readyAfter = time.Now().Add(settle)
	}
	p.mu.Unlock()
	j.FineDegrees = dwarf.FineStepDegrees
	r.state.Joystick = &j
	r.state.State = status
	r.s.planes.update(r.state)
}

func (j joystickState) direction(c joystickCommand) (float64, float64) {
	x, y := j.AzSign, j.ElSign
	if x == 0 {
		x = 1
	}
	if y == 0 {
		y = 1
	}
	switch c.Action {
	case "left":
		return -x, 0
	case "right":
		return x, 0
	case "up":
		return 0, y
	case "down":
		return 0, -y
	}
	return 0, 0
}

// Stationary objects move left when azimuth increases and down when the
// camera tilts up. One point alone cannot determine either motor sign.
func (j *joystickState) confirmShift(action string, delta float64) {
	sign := math.Copysign(1, delta)
	switch action {
	case "shift-left":
		j.AzSign = sign
	case "shift-right":
		j.AzSign = -sign
	case "shift-down":
		j.ElSign = sign
	case "shift-up":
		j.ElSign = -sign
	}
	j.Ask = ""
}

func (r *landmarkRun) nudge(ctx context.Context, p dayPose, dx, dy float64, fine bool) (dayPose, error) {
	if ctx.Err() != nil {
		return p, ctx.Err()
	}
	ioctx := context.WithoutCancel(ctx)
	if fine {
		axis, dir, start := 1, dx, p.rotation
		if dy != 0 {
			axis, dir, start = 2, dy, p.pitch
		}
		if err := r.control.FineMove(ctx, axis, int(dir), start); err != nil {
			return p, err
		}
	} else {
		if err := r.control.Step(ioctx, 5*dx, 5*dy); err != nil {
			return p, err
		}
		if err := waitPlane(ctx, 450*time.Millisecond); err != nil {
			return p, err
		}
	}
	q, err := r.motorPosition(ioctx)
	if err != nil {
		return p, err
	}
	along, cross, cmd := q.rotation-p.rotation, q.pitch-p.pitch, dx
	if dy != 0 {
		along, cross, cmd = cross, along, dy
	}
	if fine {
		if !(math.Abs(along-cmd*dwarf.FineStepDegrees) < .002 && math.Abs(cross) < .002) {
			return p, errors.New("fine step did not settle on the requested position. Check mount")
		}
	} else if !(math.Abs(along) > .005 && math.Abs(along) < .6 && math.Abs(cross) < .025 && along*cmd > 0) {
		return p, errors.New("unexpected joystick movement. Check motor references and clearance")
	}
	return q, nil
}

func landmarkFit(host string, site flight.Site, j joystickState, p dayPose, now time.Time) (*skyAlignment, error) {
	view, err := site.LandmarkView(j.Point)
	if err != nil {
		return nil, err
	}
	if !j.accepts(joystickCommand{Action: "save"}) || !site.LandmarkClear(view.Angles, now) {
		return nil, errors.New("confirm both axes and center a landmark clear of the Sun in telephoto")
	}
	return &skyAlignment{Host: host, At: now.UTC(), Latitude: site.Latitude, Longitude: site.Longitude, Height: site.Height, Landmark: &j.Point,
		AzScale: j.AzSign, ElScale: j.ElSign, AzOffset: math.Remainder(view.Azimuth-j.AzSign*p.rotation, 360), ElOffset: view.Elevation - j.ElSign*p.pitch}, nil
}

func (r *landmarkRun) liftFromLandmark(ctx context.Context, fit *skyAlignment, p dayPose) error {
	for i := 0; i < 100; i++ {
		a := flight.Angles{Azimuth: math.Mod(fit.AzOffset+p.rotation*fit.AzScale+360, 360), Elevation: fit.ElOffset + p.pitch*fit.ElScale}
		if a.Elevation >= r.settings.MinElevation && a.Elevation <= r.settings.MaxElevation {
			return nil
		}
		if !r.settings.LiftClear(a, time.Now()) {
			return errors.New("no clear vertical path into tracking range")
		}
		r.state.State = fmt.Sprintf("Raising to tracking range · %.2f°", a.Elevation)
		r.s.planes.update(r.state)
		r.s.planes.mu.Lock()
		fresh := time.Since(r.stick.frameTime) < time.Second
		r.s.planes.mu.Unlock()
		if !fresh {
			return errors.New("preview lost during lift")
		}
		next, err := r.nudge(ctx, p, 0, fit.ElScale, false)
		if err != nil {
			return err
		}
		if (next.pitch-p.pitch)*fit.ElScale < .15 {
			return errors.New("insufficient pitch movement during lift")
		}
		p = next
	}
	return errors.New("lift step limit reached")
}

func (r *landmarkRun) alignLandmark(parent context.Context) (err error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()
	ioctx := context.WithoutCancel(ctx)
	// A cold camera cannot report its pose until it has homed. In that
	// case defer the reference check until the operator sees the wide feed.
	if !r.settings.AutoHome {
		r.position, err = r.motorPosition(ioctx)
		if err != nil {
			return err
		}
	}
	restore, err := r.control.AlignmentMode(ioctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, restore()) }()
	r.j = *r.state.Joystick
	// Unsupported optics disable click-to-center while leaving manual steering available.
	w, h, rect, e := r.control.JoystickOptics(ioctx)
	if e == nil {
		r.j.FovX, r.j.FovY, r.j.TeleRect = w, h, rect
	}
	for {
		switchLens, err := r.observeLens(ctx)
		if err != nil || !switchLens {
			return err
		}
	}
}

func (r *landmarkRun) observeLens(ctx context.Context) (bool, error) {
	preview, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	var previewErr error
	go func(wide bool) {
		defer close(done)
		publish := func(frame []byte) {
			s := &r.s.planes
			s.mu.Lock()
			r.stick.jpeg, r.stick.frameTime = frame, time.Now()
			r.stick.frames[r.stick.index] = r.stick.frameTime
			r.stick.index = (r.stick.index + 1) % len(r.stick.frames)
			s.mu.Unlock()
		}
		for attempt := 0; ; attempt++ {
			previewErr = r.control.JoystickPreview(preview, wide, publish)
			if preview.Err() != nil || !wide || attempt >= 2 {
				return
			}
			// Invalidate the old stream immediately, including click IDs. The
			// motor supervisor stops on stale video even while RTSP reconnects.
			r.s.planes.mu.Lock()
			r.stick.jpeg, r.stick.frameTime = nil, time.Time{}
			r.stick.frames = [5]time.Time{}
			r.s.planes.mu.Unlock()
			if waitPlane(preview, 300*time.Millisecond) != nil {
				return
			}
		}
	}(r.j.Wide)
	defer func() { stop(); <-done }()
	health := time.NewTicker(4 * time.Second)
	defer health.Stop()
	settle := 500 * time.Millisecond
	for {
		j := &r.j
		j.Rotation, j.Pitch = r.position.rotation, r.position.pitch
		j.CanLift = r.settings.LiftClear(j.View.Angles, time.Now())
		j.Revision++
		if j.Ask == "checking" {
			if err := r.checkDirections(ctx, done); err != nil {
				return false, err
			}
			j.Ask = ""
			settle = 400 * time.Millisecond
			continue
		}
		r.publishStick(*j, "Joystick · center the landmark", settle)
		var c joystickCommand
		for c.Action == "" {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-done:
				return false, previewErr
			case <-health.C:
				if e := r.control.Ready(context.WithoutCancel(ctx)); e != nil {
					return false, e
				}
			case c = <-r.stick.commands:
			}
			if !r.settings.LandmarkClear(j.View.Angles, time.Now()) {
				return false, errors.New("landmark too close to the Sun")
			}
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		current, err := r.motorPosition(context.WithoutCancel(ctx))
		if err != nil {
			return false, err
		}
		if err = r.position.check(current); err != nil {
			return false, errors.New("mount moved outside joystick control. Recheck the landmark")
		}
		settle = 0
		switch c.Action {
		case "center":
			if err := r.centerClick(ctx, current, c); err != nil {
				return false, err
			}
			if j.Wide {
				j.Wide = false
				return true, nil
			}
			settle = 500 * time.Millisecond
		case "wide", "tele":
			j.Wide = c.Action == "wide"
			return true, nil
		case "shift-left", "shift-right", "shift-up", "shift-down":
			j.confirmShift(c.Action, r.delta)
		case "reset", "check":
			j.AzSign, j.ElSign, j.Ask = 0, 0, ""
			j.ShiftX, j.ShiftY = 0, 0
			j.AzFromWide, j.ElFromWide = false, false
			if c.Action == "check" {
				j.Ask = "checking"
				if !j.Wide {
					j.Wide = true
					return true, nil
				}
			}
		case "save", "lift":
			return false, r.saveLandmark(ctx, current, c.Action == "lift")
		case "up", "down", "left", "right":
			dx, dy := j.direction(c)
			r.s.planes.mu.Lock()
			before := r.stick.jpeg
			r.s.planes.mu.Unlock()
			next, err := r.nudge(ctx, current, dx, dy, c.Fine)
			if err != nil {
				return false, err
			}
			r.position = next
			r.delta = next.rotation - current.rotation
			if dy != 0 {
				r.delta = next.pitch - current.pitch
			}
			r.publishStick(*j, "Comparing camera frames", 0)
			shift := r.measureShift(ctx, before, dx != 0, r.delta)
			j.recordShift(dx != 0, r.delta, shift)
			if shift == 0 {
				settle = 400 * time.Millisecond
			}
		}
	}
}

func (r *landmarkRun) saveLandmark(ctx context.Context, current dayPose, lift bool) error {
	if err := r.control.Ready(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	fit, err := landmarkFit(r.host, r.settings.Site, r.j, current, time.Now())
	if err != nil {
		return err
	}
	if lift {
		r.j.Ask = "lifting"
		r.publishStick(r.j, "Starting lift", 0)
		if err = r.liftFromLandmark(ctx, fit, current); err != nil {
			return err
		}
	}
	r.state.Alignment = fit
	return ctx.Err()
}

// Wide clicks use bounded normal steps for distance and fine increments
// for the remainder. Telephoto corrections always use fine increments.
func (r *landmarkRun) centerClick(ctx context.Context, current dayPose, c joystickCommand) error {
	j := &r.j
	delta, valid := j.clickOffset(c)
	if !valid || c.Action != "center" {
		return errors.New("invalid centering request")
	}

	steps := [2]int{int(math.Round(delta.Azimuth * j.AzSign / dwarf.FineStepDegrees)), int(math.Round(delta.Elevation * j.ElSign / dwarf.FineStepDegrees))}
	if math.Abs(current.rotation-r.position.rotation) > .002 || math.Abs(current.pitch-r.position.pitch) > .002 {
		return errors.New("mount moved after preview")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	j.Ask = "centering"
	defer func() { j.Ask = "" }()
	r.position = current
	for i, n := range steps {
		for n != 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			r.s.planes.mu.Lock()
			live := time.Since(r.stick.frameTime) < time.Second && time.Since(r.stick.viewed) < 2*time.Second
			r.s.planes.mu.Unlock()
			remaining := flight.Angles{Azimuth: delta.Azimuth - (r.position.rotation-current.rotation)*j.AzSign, Elevation: delta.Elevation - (r.position.pitch-current.pitch)*j.ElSign}
			if !live || !r.settings.LandmarkRouteClear(j.View.Angles, remaining, time.Now()) {
				return errors.New("centering stopped. Check live preview and Sun clearance")
			}
			j.Rotation, j.Pitch = r.position.rotation, r.position.pitch
			status := "Centering selected point"
			if j.Wide {
				status = fmt.Sprintf("Moving to telephoto view · %.2f° remaining", math.Hypot(remaining.Azimuth, remaining.Elevation))
			}
			r.publishStick(*j, status, 0)
			count := min(dwarf.MaxFineSteps, max(-dwarf.MaxFineSteps, n))
			fine := !j.Wide || math.Abs(float64(n))*dwarf.FineStepDegrees < .30
			dx, dy := float64(count), 0.
			if !fine {
				dx = math.Copysign(1, dx)
			}
			if i == 1 {
				dx, dy = 0, dx
			}
			next, err := r.nudge(ctx, r.position, dx, dy, fine)
			if err != nil {
				return err
			}
			if !fine {
				moved := next.rotation - r.position.rotation
				if i == 1 {
					moved = next.pitch - r.position.pitch
				}
				if math.Abs(math.Abs(moved)-.30) > .025 {
					return errors.New("unexpected wide-view movement. Check the mount")
				}
				count = int(math.Round(moved / dwarf.FineStepDegrees))
			}
			r.position = next
			n -= count
		}
	}
	return nil
}
