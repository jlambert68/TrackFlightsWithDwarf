package dwarf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protowire"
)

// One goroutine owns a Control. Firmware 1.8 sends type 3 replies and
// interleaves asynchronous record and sentry notifications with them.
type Control struct {
	client                                *Client
	conn                                  *websocket.Conn
	armed, moving, manual                 bool
	Tracked                               bool
	Recorded, Finished, Locked, Recording bool
	Mode                                  int
}

// A transport failure can leave a command's result unknown. Distinguish it
// from an explicit firmware rejection when reconciling camera mode.
type controlIOError struct{ error }

func (e controlIOError) Unwrap() error { return e.error }

func (c *Client) Connect(ctx context.Context) (*Control, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, c.socketURL, &websocket.DialOptions{HTTPClient: c.http})
	if err != nil {
		return nil, fmt.Errorf("connect DWARF: %w", err)
	}
	conn.SetReadLimit(128 << 10)
	d := &Control{client: c, conn: conn}
	state, err := d.state(ctx)
	if err == nil {
		err = idle(state)
	}
	if err != nil {
		conn.CloseNow()
		return nil, err
	}
	return d, nil
}

func idle(s message) error {
	for _, key := range []protowire.Number{2, 3, 5} {
		if len(s.message(key).message(1)) != 0 {
			return errors.New("camera or mount is already in use")
		}
	}
	return nil
}
func (d *Control) send(ctx context.Context, module, id uint64, b []byte) error {
	q := query{module: module, command: id, payload: b}
	write, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := d.conn.Write(write, websocket.MessageBinary, q.packet()); err != nil {
		return controlIOError{err}
	}
	return nil
}
func (d *Control) call(ctx context.Context, module, id uint64, payload []byte) (message, error) {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	if err := d.send(ctx, module, id, payload); err != nil {
		return nil, err
	}
	return d.reply(ctx, id)
}
func (d *Control) reply(ctx context.Context, id uint64) (message, error) {
	for {
		typ, data, err := d.conn.Read(ctx)
		if err != nil {
			return nil, fmt.Errorf("DWARF command %d: %w", id, controlIOError{err})
		}
		if typ != websocket.MessageBinary {
			continue
		}
		p := decodeMessage(data)
		body := p.message(7)
		if body == nil {
			body = message{}
		}
		if p.int(6) == 2 {
			switch p.int(5) {
			case 15231:
				if body.int(2) == 6 {
					d.sentry(body.int(1))
				}
			case 15275:
				if body.int(2) == 0 {
					d.record(body.int(1) != 0)
				}
			case 15286:
				if body.int(2) == 0 && body.int(1) > 0 {
					d.record(true)
				}
			}
			continue
		}
		if p.int(5) != int(id) || (p.int(6) != 1 && p.int(6) != 3) {
			continue
		}
		code := body.int(1)
		if id == motorPositionCommand || id == motorHomeCommand || id == motorRunToCommand || id == motorStopCommand {
			// Motor replies have an axis ID before the return code.
			return body, nil
		}
		if id == deviceStateCommand {
			code = body.int(7)
		}
		// Exposure returns the selected mode here. Always check the catalog too.
		if code != 0 && !(id == 16700 && code == 1) {
			return nil, fmt.Errorf("DWARF command %d returned %d", id, code)
		}
		return body, nil
	}
}
func (d *Control) sentry(state int) {
	if state == 2 && d.Locked {
		d.Finished = true
	}
	d.Locked = state == 3
	d.Tracked = d.Tracked || d.Locked
	if state == 4 || state == 0 && d.armed {
		d.Finished = true
	}
}
func (d *Control) record(on bool) {
	if !on && d.Recording {
		d.Finished = true
	}
	d.Recording = on
	d.Recorded = d.Recorded || on
}
func (d *Control) state(ctx context.Context) (message, error) { return d.check(ctx, false) }
func (d *Control) check(ctx context.Context, stopping bool) (message, error) {
	s, err := d.call(ctx, 14, deviceStateCommand, nil)
	if err != nil {
		return nil, err
	}
	d.Mode = s.int(1)
	if d.Mode == 0 || s.message(2) == nil || s.message(8).message(1) == nil {
		return nil, errors.New("incomplete DWARF device state")
	}
	if s.message(8).message(1).int(1) != 0 || s.message(8).message(1).int(2) != 0 {
		return nil, errors.New("DWARF controlled by another client")
	}
	dev := s.message(6)
	disk := dev.message(4)
	if !stopping && (disk.int(4) != 1 || disk.int(1) < 2 || dev.message(9).int(1) < 10) {
		return nil, errors.New("check DWARF storage and battery")
	}
	active := s.message(2).message(1)
	if active.message(4).int(1) != 0 {
		d.record(true)
	}
	if v := active.message(8); v != nil {
		if v.int(2) != 6 {
			return nil, errors.New("unexpected detection class")
		}
		d.sentry(v.int(1))
	}
	return s, nil
}
func (d *Control) Poll(ctx context.Context) error {
	_, err := d.state(ctx)
	if err == nil && d.Mode != 6 {
		return errors.New("DWARF left Auto Capture")
	}
	return err
}
func (d *Control) catalog(ctx context.Context) (cameraCatalog, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return d.client.modeSettings(ctx, 0, 6)
}
func (d *Control) Verify(ctx context.Context) error {
	cat, err := d.catalog(ctx)
	if err != nil {
		return err
	}
	var s Snapshot
	cat.apply(&s)
	if s.ExposureMode != "Manual" || s.ExposureMS == nil || math.Abs(*s.ExposureMS-5) > 0.001 {
		return errors.New("DWARF did not confirm manual 1/200 s in Auto Capture")
	}
	return nil
}
func (d *Control) Prepare(ctx context.Context) error {
	if _, err := d.call(ctx, 14, 16404, nil); err != nil {
		return err
	}
	if _, err := d.call(ctx, 14, 16402, appendInt(nil, 1, 6)); err != nil {
		return err
	}
	if err := d.Poll(ctx); err != nil {
		return err
	}
	cat, err := d.catalog(ctx)
	if err != nil {
		return err
	}
	exp := cat.Special["exp"]
	for _, raw := range exp.Values {
		var v struct {
			Name  string
			Value *uint64
		}
		if json.Unmarshal(raw, &v) != nil || v.Value == nil || exp.ID == 0 {
			continue
		}
		if seconds, ok := exposureSeconds(v.Name); ok && seconds == 0.005 {
			b := appendInt(appendInt(appendInt(nil, 1, exp.ID), 2, 1), 3, *v.Value)
			if _, err = d.call(ctx, 15, 16700, b); err != nil {
				return err
			}
			return d.Verify(ctx)
		}
	}
	return errors.New("Auto Capture has no 1/200 s shutter option")
}
func (d *Control) Arm(ctx context.Context) error {
	if d.moving || d.armed || d.manual {
		return errors.New("DWARF is busy")
	}
	d.Tracked = false
	d.Recorded, d.Finished, d.Locked, d.Recording = false, false, false, false
	if err := d.Ready(ctx); err != nil {
		return err
	}
	d.armed = true
	// Start may never send a synchronous response. Confirm the sentry state.
	if err := d.send(ctx, 7, 14802, appendInt(nil, 1, 6)); err != nil {
		return err
	}
	for range 12 {
		s, err := d.state(ctx)
		if err != nil {
			return err
		}
		v := s.message(2).message(1).message(8)
		if d.Mode == 6 && v.int(2) == 6 && (v.int(1) == 2 || v.int(1) == 3) {
			return d.Verify(ctx)
		}
		if err = pause(ctx, 150*time.Millisecond); err != nil {
			return err
		}
	}
	return errors.New("Airplane detection was not confirmed")
}
func pause(ctx context.Context, t time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(t):
		return nil
	}
}

// TestRecord is only used for an explicit stationary test after disarming.
func (d *Control) TestRecord(ctx context.Context) error {
	if d.armed || d.moving || d.manual {
		return errors.New("DWARF is busy")
	}
	d.manual = true
	if _, err := d.call(ctx, 1, 10005, nil); err != nil {
		return err
	}
	if err := d.Poll(ctx); err != nil {
		return err
	}
	if !d.Recording {
		return errors.New("test recording did not start")
	}
	return d.Verify(ctx)
}
func (d *Control) Pointing(ctx context.Context) (float64, float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	m, err := d.call(ctx, 3, gyroAttitudeCommand, appendInt(nil, 1, 250))
	a, e := m.number(5), m.number(6)
	if err != nil || a == nil || e == nil || !inRange(*a, 0, 360) || !inRange(*e, -90, 90) {
		return 0, 0, errors.New("no absolute gyro azimuth/elevation from DWARF. Check mount alignment and firmware. Live aiming disabled")
	}
	return *a, *e, nil
}

// Use bounded fixed-angle steps. Never leave a continuous joystick command running.
func (d *Control) Step(ctx context.Context, az, el float64) error {
	if d.armed || d.manual || d.moving {
		return errors.New("cannot slew during capture")
	}
	if err := d.Ready(ctx); err != nil {
		return err
	}
	// DWARF 3 fixed-angle joystick uses 0° for rotation and 90° for pitch.
	angle := math.Mod(math.Atan2(el, az)*180/math.Pi+360, 360)
	length := min(1, math.Hypot(az, el)/5)
	b := protowire.AppendFixed64([]byte{9}, math.Float64bits(angle))
	b = protowire.AppendFixed64(append(b, 17), math.Float64bits(length))
	d.moving = true
	if _, err := d.call(ctx, 6, 14007, b); err != nil {
		return err
	}
	return d.stopMotor(ctx)
}
func (d *Control) stopMotor(ctx context.Context) error {
	_, err := d.call(ctx, 6, 14008, nil)
	if err == nil {
		d.moving = false
	}
	return err
}
func (d *Control) End(ctx context.Context) error {
	if d.moving {
		if err := d.stopMotor(ctx); err != nil {
			return err
		}
	}
	owned := d.armed || d.manual
	if !owned {
		return nil
	}
	if d.armed {
		if _, err := d.call(ctx, 7, 14803, nil); err != nil {
			return err
		}
		d.armed = false
	}
	for i := 0; i < 15; i++ {
		s, err := d.check(ctx, true)
		if err != nil {
			return err
		}
		if s.message(2).message(1).message(4).int(1) != 0 && i == 0 && (d.manual || d.Recorded) {
			if _, err = d.call(ctx, 1, 10006, nil); err != nil {
				return err
			}
		}
		if idle(s) == nil {
			d.manual = false
			d.Locked = false
			d.Recording = false
			return nil
		}
		if err = pause(ctx, 150*time.Millisecond); err != nil {
			return err
		}
	}
	return errors.New("DWARF did not confirm idle")
}
func (d *Control) Close() error {
	defer d.conn.CloseNow()
	if !d.manual && !d.armed && !d.moving {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := d.End(ctx); err != nil {
		return fmt.Errorf("check camera now, stop unconfirmed: %w", err)
	}
	return nil
}

func (d *Control) Ready(ctx context.Context) error {
	s, err := d.state(ctx)
	if err != nil {
		return err
	}
	if d.Mode != 6 {
		return errors.New("DWARF left Auto Capture")
	}
	return idle(s)
}

// Motor coordinates are only usable with a valid device reference and an
// explicit signed calibration for each axis. Never treat missing values as zero.
func (d *Control) Motors(ctx context.Context) (float64, float64, error) {
	a, err := d.axisPosition(ctx, 1)
	if err != nil {
		return 0, 0, err
	}
	e, err := d.axisPosition(ctx, 2)
	return a, e, err
}
