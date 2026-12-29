package api

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

type limitedBase struct {
	*simulatedStick
	low, high float64
	fault     string
}

func (d *limitedBase) RotateBase(ctx context.Context, start, target float64) error {
	if err := d.simulatedStick.RotateBase(ctx, start, target); err != nil {
		return err
	}
	switch d.fault {
	case "stall":
		d.a = start
	case "pitch drift":
		d.e += .02
	case "stop failed":
		return errors.Join(dwarf.ErrRotationLimit, errors.New("stop unconfirmed"))
	case "timeout":
		return context.DeadlineExceeded
	case "unexpected travel":
		d.a = start - 1
		return dwarf.ErrRotationLimit
	}
	if target < d.low || target > d.high {
		d.a = min(d.high, max(d.low, target))
		return dwarf.ErrRotationLimit
	}
	return nil
}

func TestBaseClearance(t *testing.T) {
	for _, tc := range []struct {
		name             string
		low, high, shift float64
		moves            int
		ok               bool
	}{
		{"clear", 0, 100, 0, 3, true},
		{"lower end", 42, 100, 3, 7, true},
		{"upper end", 0, 42, -3, 6, true},
		{"partial travel", 0, 42.15, -3, 6, true},
		{"both blocked", 42, 42, 0, 2, false},
		{"limited again", 39, 42, 0, 5, false},
		{"timeout", 0, 100, 0, 1, false},
		{"stop failed", 0, 100, 0, 1, false},
		{"pitch drift", 0, 100, 0, 1, false},
		{"stall", 0, 100, 0, 1, false},
		{"unexpected travel", 0, 100, 0, 1, false},
		{"no viewer", 0, 100, 0, 0, false},
		{"retry", 0, 100, 0, 0, false},
		{"unclear travel", 0, 100, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			dev := &limitedBase{&simulatedStick{a: 42, e: 12}, tc.low, tc.high, tc.name}
			site := flight.Site{Latitude: 59, Longitude: float64(12-time.Now().UTC().Hour()) * 15}
			settings := planeSettings{Site: site, AutoDirections: true, Confirmed: true, TravelClear: tc.name != "unclear travel"}
			stick := &joystickSession{jpeg: []byte("wide"), viewed: time.Now(), frameTime: time.Now()}
			run := landmarkRun{control: dev, position: dayPose{42, 12}, j: joystickState{Ask: "checking", Wide: true, Revision: 1}, planeRun: &planeRun{s: &Server{}, settings: settings, stick: stick}}
			if tc.name == "retry" {
				run.j.Revision++
			}
			if tc.name == "no viewer" {
				stick.viewed = time.Time{}
			} else {
				go func() {
					for waitPlane(ctx, 25*time.Millisecond) == nil {
						run.s.planes.mu.Lock()
						stick.viewed, stick.frameTime = time.Now(), time.Now()
						run.s.planes.mu.Unlock()
					}
				}()
			}
			err := run.checkBaseClearance(ctx, nil)
			if (err == nil) != tc.ok || run.j.RotationChecked != tc.ok || run.j.CheckingRotation || len(dev.rotations) != tc.moves {
				t.Fatal("wrong outcome", err, dev.rotations, run.j)
			}
			if tc.ok && (dev.e != 12 || math.Abs(dev.a-42-tc.shift) > .002 || run.j.RotationShift != tc.shift || dev.a != run.position.rotation || dev.a != run.j.Rotation) {
				t.Fatal("unexpected final position", dev.a, dev.e, run.j)
			}
		})
	}
}
