package dwarf

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

const (
	motorHomeCommand = 14003
	motorStopCommand = 14002
)

var errUnreferenced = errors.New("motor reference missing (-14520). Confirm full travel is clear and select Calibrate motors")

func motorResult(m message, axis int) error {
	if m.int(1) != axis {
		return fmt.Errorf("expected motor %d, received %d", axis, m.int(1))
	}
	switch code := m.int(2); code {
	case 0:
		return nil
	case -14520:
		return errUnreferenced
	default:
		return fmt.Errorf("motor %d returned %d", axis, code)
	}
}
func (d *Control) axisPosition(ctx context.Context, axis int) (float64, error) {
	m, err := d.call(ctx, 6, motorPositionCommand, appendInt(nil, 1, uint64(axis)))
	if err != nil {
		return 0, err
	}
	if err = motorResult(m, axis); err != nil {
		return 0, fmt.Errorf("axis %d: %w", axis, err)
	}
	x := m.number(3)
	if x == nil {
		return 0, fmt.Errorf("missing position for motor %d", axis)
	}
	return *x, nil
}

// The DWARF 3 responds to reset only after travelling to its reference.
// A position query sent before that response can report a moving axis.
func (d *Control) homeAxis(ctx context.Context, axis int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := appendInt(nil, 1, uint64(axis))
	// ReqMotorReset.direction=true was verified on both DWARF 3 axes.
	if err := d.send(ctx, 6, motorHomeCommand, appendInt(id, 2, 1)); err != nil {
		return err
	}
	// Keep the socket readable on cancellation so we can issue a motor stop.
	read, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		m, err := d.reply(read, motorHomeCommand)
		if err == nil {
			err = motorResult(m, axis)
		}
		done <- err
	}()
	deadline, cancelHome := context.WithTimeout(ctx, 35*time.Second)
	defer cancelHome()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("homing axis %d failed, check mount: %w", axis, err)
		}
		return ctx.Err()
	case <-deadline.Done():
		if err := d.send(read, 6, motorStopCommand, id); err != nil {
			cancel()
			<-done
			return fmt.Errorf("motor stop unconfirmed, check mount: %w", err)
		}
		select {
		case err := <-done:
			if err != nil {
				return fmt.Errorf("homing interrupted, check mount: %w", err)
			}
			return deadline.Err()
		case <-time.After(4 * time.Second):
			cancel()
			<-done
			return errors.New("motor stop unconfirmed, check mount")
		}
	}
}

// HomeMotors establishes device references only. The caller must confirm
// clearance for full travel and own the camera for the entire operation.
func (d *Control) HomeMotors(ctx context.Context, progress func(string)) (MotorPositions, error) {
	var zero MotorPositions
	if d.armed || d.manual || d.moving {
		return zero, errors.New("DWARF is busy")
	}
	progress("Checking motor references")
	var needs [3]bool
	for _, axis := range []int{2, 1} {
		_, err := d.axisPosition(ctx, axis)
		if errors.Is(err, errUnreferenced) {
			needs[axis] = true
		} else if err != nil {
			return zero, err
		}
	}
	if needs[1] || needs[2] {
		if _, err := d.call(ctx, 14, 16404, nil); err != nil {
			return zero, err
		}
	}
	for _, axis := range []int{2, 1} {
		if !needs[axis] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		state, err := d.state(ctx)
		if err != nil {
			return zero, err
		}
		if err = idle(state); err != nil {
			return zero, err
		}
		if axis == 2 {
			progress("Homing pitch")
		} else {
			progress("Homing rotation")
		}
		if err = d.homeAxis(ctx, axis); err != nil {
			return zero, err
		}
		if _, err = d.axisPosition(ctx, axis); err != nil {
			return zero, err
		}
	}
	progress("Verifying motor positions")
	a, b, err := d.Motors(ctx)
	if err != nil {
		return zero, err
	}
	if err = pause(ctx, 350*time.Millisecond); err != nil {
		return zero, err
	}
	x, y, err := d.Motors(ctx)
	if err != nil {
		return zero, err
	}
	if math.Abs(a-x) > 0.01 || math.Abs(b-y) > 0.01 {
		return zero, errors.New("motor positions are still changing")
	}
	return MotorPositions{Rotation: &x, Pitch: &y}, nil
}
