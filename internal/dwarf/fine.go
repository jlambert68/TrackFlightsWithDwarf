package dwarf

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

const motorRunToCommand = 14001

// FineStepDegrees is one measured DWARF 3 motor increment.
const FineStepDegrees = .0075

// MaxFineSteps limits a single command to 0.06° before the next feedback check.
const MaxFineSteps = 8

// ErrRotationLimit is reserved for an explicit axis-1 position warning or
// hit from RunTo. A timeout, missing feedback or stall is not a limit.
var ErrRotationLimit = errors.New("DWARF base rotation limit")

// RotateBase bounds each supervised clearance move, including a retreat.
func (d *Control) RotateBase(ctx context.Context, start, target float64) error {
	distance := target - start
	if !(math.Abs(start) <= 360 && math.Abs(target) <= 360 && math.Abs(distance) >= FineStepDegrees/2 && math.Abs(distance) <= 3.000001) {
		return errors.New("invalid base clearance move")
	}
	settle := time.Duration(math.Abs(distance)/2*float64(time.Second)) + 300*time.Millisecond
	return d.moveTo(ctx, 1, start, distance, 2, max(400*time.Millisecond, settle), 5500*time.Millisecond)
}

// FineMove accepts a bounded count of increments and a matching pre-move reference.
// The firmware's fixed-angle joystick ignores length for the travel distance.
func (d *Control) FineMove(ctx context.Context, axis, steps int, start float64) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if (axis != 1 && axis != 2) || (steps == 0 || steps < -MaxFineSteps || steps > MaxFineSteps) || !(math.Abs(start) <= 360) {
		return errors.New("invalid fine joystick input")
	}
	settle := time.Duration(math.Abs(float64(steps)))*75*time.Millisecond + 100*time.Millisecond
	return d.moveTo(ctx, axis, start, float64(steps)*FineStepDegrees, .1, max(400*time.Millisecond, settle), 2*time.Second)
}

// RaisePitch moves only upward, in a single bounded segment. The caller
// checks the other axis, live preview and clearance between segments.
func (d *Control) RaisePitch(ctx context.Context, start, target float64) error {
	if !(start >= 0 && target > start && target <= 90 && target-start <= 3.000001) {
		return errors.New("invalid pitch lift")
	}
	settle := time.Duration((target-start)/2*float64(time.Second)) + 300*time.Millisecond
	return d.moveTo(ctx, 2, start, target-start, 2, max(400*time.Millisecond, settle), 5500*time.Millisecond)
}

func (d *Control) moveTo(ctx context.Context, axis int, start, distance, speed float64, settle, timeout time.Duration) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if d.armed || d.manual || d.moving {
		return errors.New("cannot slew during capture")
	}
	ioctx := context.WithoutCancel(ctx)
	if err := d.Ready(ioctx); err != nil {
		return err
	}
	current, err := d.axisPosition(ioctx, axis)
	if err != nil {
		return err
	}
	if !(math.Abs(current-start) < FineStepDegrees/2) {
		return errors.New("motor reference changed before fine step")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	target := current + distance
	id := appendInt(nil, 1, uint64(axis))
	// ReqMotorRunTo: end position, speed (degrees/s), ramp and subdivision.
	b := protowire.AppendFixed64(append(id, 17), math.Float64bits(target))
	b = protowire.AppendFixed64(append(b, 25), math.Float64bits(speed))
	b = appendInt(appendInt(b, 4, 0), 5, 5)
	if err = d.send(ioctx, 6, motorRunToCommand, b); err != nil {
		return err
	}
	// Keep the connection readable while stopping the individual axis if
	// cancelled or if the firmware fails to acknowledge this bounded move.
	limit, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stopped := make(chan error, 1)
	disarm := context.AfterFunc(limit, func() { stopped <- d.send(ioctx, 6, motorStopCommand, id) })
	defer func() {
		var stopErr error
		if !disarm() {
			stopErr = <-stopped
			if err == nil {
				err = limit.Err()
			}
		} else if err != nil {
			stopErr = d.send(ioctx, 6, motorStopCommand, id)
		}
		if stopErr != nil {
			err = errors.Join(err, fmt.Errorf("check mount, axis stop unconfirmed: %w", stopErr))
		}
	}()
	read, closeRead := context.WithTimeout(ioctx, timeout+2*time.Second)
	defer closeRead()
	m, err := d.reply(read, motorRunToCommand)
	if err == nil {
		if axis == 1 && m.int(1) == 1 && (m.int(2) == -14518 || m.int(2) == -14519) && limit.Err() == nil {
			return ErrRotationLimit
		}
		err = motorResult(m, axis)
	}
	if err != nil {
		return fmt.Errorf("movement failed on axis %d: %w", axis, err)
	}
	// Some firmware acknowledges the request before the motor settles.
	if err = pause(limit, settle); err != nil {
		return err
	}
	actual, err := d.axisPosition(ioctx, axis)
	if err != nil {
		return err
	}
	if !(math.Abs(actual-target) < .002) {
		return fmt.Errorf("axis %d move reached %.5f°, expected %.5f° from %.5f°", axis, actual, target, current)
	}
	return limit.Err()
}
