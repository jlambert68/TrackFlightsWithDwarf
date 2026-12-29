package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
)

// checkDirections runs once on explicit wide-preview startup, or on retry.
// Each positive motor step is paired with its inverse before using the
// observed scene motion. The signs remain unknown for inconclusive pairs.
func (r *landmarkRun) checkDirections(ctx context.Context, done <-chan struct{}) error {
	j := &r.j
	if !j.Wide || !r.settings.Confirmed || !r.settings.TravelClear || !r.settings.AutoDirections {
		return errors.New("confirm the site and clear travel before automatic direction checks")
	}
	r.publishStick(*j, "Waiting for live wide preview", 500*time.Millisecond)
	if err := r.waitForWideVideo(ctx, done, false); err != nil {
		return err
	}
	// Only the initial preview may home, check base clearance or lift. A retry or lens change
	// must leave the operator's framing alone.
	if j.Revision == 1 {
		if r.settings.AutoHome {
			if err := r.referenceForPreview(ctx, done); err != nil {
				return err
			}
		}
		if err := r.checkBaseClearance(ctx, done); err != nil {
			return err
		}
		if r.settings.LevelPitch > 0 {
			if err := r.raiseToHorizontal(ctx, done); err != nil {
				return err
			}
		}
	}
	if j.TeleRect == nil || j.FovX <= 0 || j.FovY <= 0 {
		return nil
	}
	origin := r.position
	for _, horizontal := range []bool{true, false} {
		var outward int
		axis := "vertical"
		if horizontal {
			axis = "horizontal"
		}
		for _, direction := range []float64{1, -1} {
			if err := ctx.Err(); err != nil {
				return err
			}
			select {
			case <-done:
				return errors.New("wide preview lost during direction checks")
			default:
			}
			current, err := r.motorPosition(context.WithoutCancel(ctx))
			if err != nil {
				return err
			}
			if math.Abs(current.rotation-r.position.rotation) > .002 || math.Abs(current.pitch-r.position.pitch) > .002 {
				return errors.New("mount moved outside the direction check")
			}
			before := r.liveWideFrame()
			if before == nil || !r.settings.LandmarkClear(j.View.Angles, time.Now()) {
				return errors.New("direction check stopped. Check live preview and Sun clearance")
			}
			j.Rotation, j.Pitch = current.rotation, current.pitch
			status := "Checking " + axis + " direction"
			if direction < 0 {
				status = "Returning from " + axis + " check"
			}
			r.publishStick(*j, status, 0)
			dx, dy := direction, 0.
			if !horizontal {
				dx, dy = 0, direction
			}
			next, err := r.nudge(ctx, current, dx, dy, false)
			if err != nil {
				return err
			}
			r.position = next
			delta, cross := next.rotation-current.rotation, next.pitch-current.pitch
			if !horizontal {
				delta, cross = cross, delta
			}
			if math.Abs(delta-direction*.30) > .025 || math.Abs(cross) > .002 {
				return errors.New("unexpected motor travel during direction checks")
			}
			shift := r.measureShift(ctx, before, horizontal, delta)
			if err := ctx.Err(); err != nil {
				return err
			}
			if direction > 0 {
				outward = shift
				continue
			}
			if math.Abs(next.rotation-origin.rotation) > .002 || math.Abs(next.pitch-origin.pitch) > .002 {
				return errors.New("direction check did not return to the starting position")
			}
			if outward*shift < 0 && math.Abs(float64(outward+shift)) <= 2 {
				j.recordShift(horizontal, delta, shift)
				if horizontal {
					j.AzFromWide = j.AzSign != 0
				} else {
					j.ElFromWide = j.ElSign != 0
				}
			}
		}
	}
	return nil
}

func (r *landmarkRun) liveWideFrame() []byte {
	r.s.planes.mu.Lock()
	defer r.s.planes.mu.Unlock()
	if len(r.stick.jpeg) == 0 || time.Since(r.stick.frameTime) >= time.Second || time.Since(r.stick.viewed) >= 2*time.Second {
		return nil
	}
	return r.stick.jpeg
}

var errPreviewGap = errors.New("automatic movement stopped. Wide preview lost")

// A single frame followed by a stalled stream must never authorize motion.
// Require distinct, successfully served frames over at least half a second.
func (r *landmarkRun) waitForWideVideo(ctx context.Context, done <-chan struct{}, recovering bool) error {
	started := time.Now()
	var first time.Time
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return errPreviewGap
		case <-time.After(50 * time.Millisecond):
		}
		r.s.planes.mu.Lock()
		viewed, polled := r.stick.viewed, r.stick.polled
		r.s.planes.mu.Unlock()
		if recovering {
			if time.Since(polled) >= 2*time.Second && time.Since(viewed) >= 2*time.Second {
				return errors.New("automatic movement stopped. Wide preview viewer disconnected")
			}
			if time.Since(started) >= 10*time.Second {
				return errPreviewGap
			}
		} else if time.Since(started) >= 15*time.Second {
			return errors.New("no steady wide preview. Keep the preview open and check the DWARF Wi-Fi connection")
		}
		if !viewed.After(started) || time.Since(viewed) >= time.Second || r.liveWideFrame() == nil {
			first = time.Time{}
		} else if first.IsZero() {
			first = viewed
		} else if viewed.Sub(first) >= 500*time.Millisecond {
			return nil
		}
	}
}

// Only the bounded upward lift can resume. Homing, direction checks and
// user commands are never replayed. A polling browser alone is insufficient:
// it must receive fresh video again, and the stopped mount must be stable.
func (r *landmarkRun) recoverLift(ctx context.Context, done <-chan struct{}, upper float64) error {
	paused := r.j
	paused.LiftPaused = true
	r.publishStick(paused, "Lift paused · waiting for live wide preview", 0)
	if err := r.waitForWideVideo(ctx, done, true); err != nil {
		return err
	}
	ioctx := context.WithoutCancel(ctx)
	if err := r.control.Ready(ioctx); err != nil {
		return err
	}
	a, err := r.motorPosition(ioctx)
	if err != nil {
		return err
	}
	if err = waitPlane(ctx, 350*time.Millisecond); err != nil {
		return err
	}
	b, err := r.motorPosition(ioctx)
	if err != nil {
		return err
	}
	if !(math.Abs(a.rotation-b.rotation) < .002 && math.Abs(a.pitch-b.pitch) < .002 &&
		math.Abs(b.rotation-r.position.rotation) < .002 && b.pitch >= r.position.pitch-.002 && b.pitch <= upper+.002) {
		return errors.New("unexpected motor travel while the lift was paused")
	}
	if r.liveWideFrame() == nil || !r.settings.LandmarkClear(r.j.View.Angles, time.Now()) {
		return errPreviewGap
	}
	r.position = b
	return ctx.Err()
}

func (r *landmarkRun) referenceForPreview(ctx context.Context, done <-chan struct{}) error {
	if r.liveWideFrame() == nil || !r.settings.LandmarkClear(r.j.View.Angles, time.Now()) {
		return errors.New("check the live preview and Sun clearance before calibration")
	}
	var positions dwarf.MotorPositions
	err := r.superviseMotion(ctx, done, func(move context.Context) error {
		var err error
		positions, err = r.control.HomeMotors(move, func(status string) {
			r.publishStick(r.j, status, 0)
		})
		return err
	})
	if err != nil {
		return err
	}
	if positions.Rotation == nil || positions.Pitch == nil ||
		!(math.Abs(*positions.Rotation) <= 360 && math.Abs(*positions.Pitch) <= 360) {
		return errors.New("missing or invalid motor readings after calibration")
	}
	r.position = dayPose{*positions.Rotation, *positions.Pitch}
	r.state.VerifiedMotors = &positions
	r.j.Referencing = false
	r.j.Rotation, r.j.Pitch = r.position.rotation, r.position.pitch
	r.publishStick(r.j, "Motor references verified", 0)
	return nil
}

func (r *landmarkRun) raiseToHorizontal(ctx context.Context, done <-chan struct{}) error {
	p := r.position
	level := r.settings.LevelPitch
	if !(p.pitch >= 0 && level > 0 && level <= 90 && level-p.pitch <= 75) {
		return errors.New("pitch outside the calibrated lift range. Check motor references and the level base")
	}
	// The zero point can change by a fraction of a motor tick after homing.
	ticks := int(math.Round((level - p.pitch) / dwarf.FineStepDegrees))
	if ticks <= 0 {
		return nil
	}
	target := p.pitch + float64(ticks)*dwarf.FineStepDegrees
	r.j.RaisingTo = level
	defer func() { r.j.RaisingTo = 0 }()
	recoveries := 0
	recoverGap := func(upper float64) error {
		if recoveries >= 3 {
			return errPreviewGap
		}
		recoveries++
		return r.recoverLift(ctx, done, upper)
	}
	for ticks > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-done:
			return errors.New("wide preview lost during automatic lift")
		default:
		}
		if r.liveWideFrame() == nil {
			if err := recoverGap(r.position.pitch); err != nil {
				return err
			}
			continue
		}
		if !r.settings.LandmarkClear(r.j.View.Angles, time.Now()) {
			return errors.New("lift stopped. Check live preview and Sun clearance")
		}
		r.j.Pitch = r.position.pitch
		r.publishStick(r.j, fmt.Sprintf("Raising lenses to horizontal · %.1f° remaining", target-r.position.pitch), 0)
		n := min(400, ticks)
		next := target - float64(ticks-n)*dwarf.FineStepDegrees
		start := r.position.pitch
		err := r.superviseMotion(ctx, done, func(move context.Context) error {
			return r.control.RaisePitch(move, start, next)
		})
		if err == errPreviewGap {
			// A cancelled segment may already have reached its destination.
			// Recompute remaining travel from feedback, never repeat a delta.
			if err := recoverGap(next); err != nil {
				return err
			}
			ticks = int(math.Round((target - r.position.pitch) / dwarf.FineStepDegrees))
			if math.Abs(target-r.position.pitch-float64(ticks)*dwarf.FineStepDegrees) >= .002 {
				return errors.New("pitch reference changed during automatic lift")
			}
			continue
		}
		if err != nil {
			return err
		}
		actual, err := r.motorPosition(context.WithoutCancel(ctx))
		if err != nil {
			return err
		}
		if !(math.Abs(actual.rotation-p.rotation) < .002 && math.Abs(actual.pitch-next) < .002) {
			return errors.New("unexpected movement during automatic pitch lift")
		}
		r.position = actual
		ticks -= n
	}
	r.j.Pitch = r.position.pitch
	// Do not compare against an image captured while the lenses were moving.
	settled := time.Now().Add(500 * time.Millisecond)
	for {
		if err := waitPlane(ctx, 50*time.Millisecond); err != nil {
			return err
		}
		if r.liveWideFrame() == nil {
			return recoverGap(r.position.pitch)
		}
		r.s.planes.mu.Lock()
		fresh := r.stick.frameTime.After(settled)
		r.s.planes.mu.Unlock()
		if fresh {
			return nil
		}
	}
}

// Homing or lifting may take several seconds. Keep monitoring the viewer while
// the control socket waits for the motor, including during cancellation.
func (r *landmarkRun) superviseMotion(ctx context.Context, done <-chan struct{}, action func(context.Context) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return errors.New("wide preview lost before movement")
	default:
	}
	move, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- action(move) }()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-result:
			return err
		case <-ctx.Done():
			cancel()
			return errors.Join(ctx.Err(), <-result)
		case <-done:
		case <-tick.C:
			if r.liveWideFrame() != nil {
				continue
			}
		}
		cancel()
		err := <-result
		if err == nil || err == context.Canceled {
			return errPreviewGap
		}
		return errors.Join(errPreviewGap, err)
	}
}
