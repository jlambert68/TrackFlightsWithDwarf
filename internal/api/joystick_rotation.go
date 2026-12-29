package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
)

const (
	baseProbe   = .30 // Same travel on either side as a normal joystick step.
	baseRetreat = 3.0
)

// Motor feedback is a relative reference, not an absolute midpoint. Do not
// sweep to the end stops or infer an edge from the numerical angle alone.
func (r *landmarkRun) checkBaseClearance(ctx context.Context, done <-chan struct{}) error {
	j := &r.j
	if !j.Wide || j.Revision != 1 || j.Ask != "checking" || !r.settings.Confirmed || !r.settings.TravelClear || !r.settings.AutoDirections {
		return errors.New("base clearance requires a supervised wide preview")
	}
	j.CheckingRotation = true
	defer func() { j.CheckingRotation = false }()
	start := r.position.rotation
	center := start
	for pass := 0; pass < 2; pass++ {
		// Cross the start once, then return to it. Only a position-limit
		// response on an outward probe can authorize the single retreat.
		inward := 0.
		for _, sign := range []float64{1, -1, 0} {
			err := r.baseMove(ctx, done, center+sign*baseProbe, "Checking base rotation clearance")
			if err == dwarf.ErrRotationLimit && pass == 0 && sign != 0 {
				inward = -sign
				break
			}
			if err != nil {
				return fmt.Errorf("base clearance check stopped: %w", err)
			}
		}
		if inward == 0 {
			j.Rotation = r.position.rotation
			r.publishStick(*j, "Verifying wide view after base rotation", 0)
			// Direction matching must start with an image from the new pose.
			if err := r.waitForWideVideo(ctx, done, true); err != nil {
				return err
			}
			j.RotationChecked = true
			j.RotationShift = center - start
			return nil
		}
		// Prove the escape direction with a short step before continuing.
		// End exactly three degrees inward relative to the original pose,
		// even if the limited probe travelled partway.
		center = start + inward*baseRetreat
		for _, target := range []float64{start + inward*baseProbe, center} {
			if math.Abs(target-r.position.rotation) < .002 {
				continue
			}
			if err := r.baseMove(ctx, done, target, "Rotation limit detected · moving base inward"); err != nil {
				return fmt.Errorf("base retreat stopped: %w", err)
			}
		}
	}
	return errors.New("unable to verify base rotation clearance")
}

func (r *landmarkRun) baseMove(ctx context.Context, done <-chan struct{}, target float64, status string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ioctx := context.WithoutCancel(ctx)
	p, err := r.motorPosition(ioctx)
	if err != nil {
		return err
	}
	if !(math.Abs(p.rotation-r.position.rotation) < .002 && math.Abs(p.pitch-r.position.pitch) < .002) {
		return errors.New("mount moved outside the rotation check")
	}
	if r.liveWideFrame() == nil || !r.settings.LandmarkClear(r.j.View.Angles, time.Now()) {
		return errors.New("check live preview and Sun clearance before rotating")
	}
	r.j.Rotation = p.rotation
	r.publishStick(r.j, status, 0)
	moveErr := r.superviseMotion(ctx, done, func(move context.Context) error {
		return r.control.RotateBase(move, p.rotation, target)
	})
	// Exact match only. A joined error can include an unconfirmed stop,
	// cancellation or lost viewer and must never trigger further motion.
	if moveErr != nil && moveErr != dwarf.ErrRotationLimit {
		return moveErr
	}
	q, err := r.motorPosition(ioctx)
	if err != nil {
		return err
	}
	if moveErr == dwarf.ErrRotationLimit {
		if err := waitPlane(ctx, 350*time.Millisecond); err != nil {
			return err
		}
		still, err := r.motorPosition(ioctx)
		if err != nil {
			return err
		}
		if !(math.Abs(still.rotation-q.rotation) < .002 && math.Abs(still.pitch-p.pitch) < .002 &&
			q.rotation >= min(p.rotation, target)-.002 && q.rotation <= max(p.rotation, target)+.002) {
			return errors.New("base did not stop inside the requested rotation segment")
		}
	} else if !(math.Abs(q.rotation-target) < .002) {
		return errors.New("unexpected rotation during base clearance check")
	}
	if !(math.Abs(q.pitch-p.pitch) < .002) {
		return errors.New("pitch changed during base clearance check")
	}
	r.position = q
	return moveErr
}
