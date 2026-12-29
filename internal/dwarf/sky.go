package dwarf

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

//go:embed sky_solver.py
var skySolver string

type SkyFix struct {
	Azimuth, Elevation, ResidualArcsec float64
	Matches                            int
}

var ErrNoStars = errors.New("no reliable star match in the wide camera. Aim at a clear, focused star field away from clouds and lights")

func solverPython() string {
	if python := os.Getenv("TRACKFLIGHTS_SKY_PYTHON"); python != "" {
		return python
	}
	return filepath.Join(".cache", "sky-venv", "bin", "python")
}

// SkyPosition never moves the mount. Images are kept in memory on the backend.
func (d *Control) SkyPosition(ctx context.Context, lat, lon, height float64) (SkyFix, error) {
	state, err := d.state(context.WithoutCancel(ctx))
	if err != nil {
		return SkyFix{}, err
	}
	if err = idle(state); err != nil {
		return SkyFix{}, err
	}
	x, y, err := teleCenter(state.message(6).message(11))
	if err != nil {
		return SkyFix{}, err
	}
	c := d.client
	u, err := url.Parse(c.httpURL)
	if err != nil {
		return SkyFix{}, err
	}
	stream := url.URL{Scheme: "rtsp", Host: u.Hostname(), Path: "/ch1/stream0"}
	capture, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	cmd := exec.CommandContext(capture, "ffmpeg", "-nostdin", "-loglevel", "error", "-rtsp_transport", "tcp", "-i", stream.String(), "-an", "-vf", "scale=1920:1080,crop=960:960,format=gray", "-frames:v", "16", "-f", "rawvideo", "pipe:1")
	start := time.Now()
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return SkyFix{}, ctx.Err()
	}
	if err != nil || len(raw) != 16*960*960 {
		return SkyFix{}, errors.New("cannot read wide camera frames. Check FFmpeg and the DWARF RTSP connection")
	}
	return solveSky(ctx, raw, start.Add(time.Since(start)/2), lat, lon, height, x, y)
}

// PictureMatching describes the telephoto rectangle in the 1920×1080 wide
// preview. Map its center into our centered 960×960 solver crop.
func teleCenter(rect message) (float64, float64, error) {
	w, h := rect.int(3), rect.int(4)
	x, y := float64(rect.int(1)-480)+float64(w)/2, float64(rect.int(2)-60)+float64(h)/2
	if w <= 0 || h <= 0 || w > 960 || h > 960 || !inRange(x, 0, 959) || !inRange(y, 0, 959) {
		return 0, 0, errors.New("DWARF did not provide a valid telephoto rectangle in the wide preview")
	}
	return x, y, nil
}
func solveSky(ctx context.Context, raw []byte, at time.Time, lat, lon, height, x, y float64) (SkyFix, error) {
	solve, stop := context.WithTimeout(ctx, 25*time.Second)
	defer stop()
	args := []string{"-I", "-c", skySolver}
	for _, v := range []float64{float64(at.UnixMilli()) / 1000, lat, lon, height, x, y} {
		args = append(args, strconv.FormatFloat(v, 'f', -1, 64))
	}
	cmd := exec.CommandContext(solve, solverPython(), args...)
	cmd.Stdin = bytes.NewReader(raw)
	b, err := cmd.Output()
	if solve.Err() != nil {
		return SkyFix{}, solve.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && !bytes.Contains(exit.Stderr, []byte("ModuleNotFoundError")) {
			return SkyFix{}, fmt.Errorf("local star solver failed (%v). Check solver dependencies and clock", err)
		}
		return SkyFix{}, errors.New("star solver unavailable. Run make install-sky or set TRACKFLIGHTS_SKY_PYTHON")
	}
	var fix SkyFix
	if json.Unmarshal(b, &fix) != nil || fix.Matches < 8 || fix.ResidualArcsec >= 90 || !inRange(fix.Azimuth, 0, 360) || !inRange(fix.Elevation, -90, 90) {
		return SkyFix{}, ErrNoStars
	}
	return fix, nil
}

// AlignmentMode uses the same camera mode as tracking without arming detection,
// changing shutter settings, or starting a recording.
func (d *Control) AlignmentMode(ctx context.Context) (func() error, error) {
	previous := d.Mode
	restore := func() error {
		if previous == 6 {
			return nil
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := d.restoreAlignmentMode(cleanup, previous); err != nil {
			return fmt.Errorf("could not restore camera mode: %w", err)
		}
		return nil
	}
	if _, err := d.call(ctx, 14, 16404, nil); err != nil {
		return nil, err
	}
	if previous != 6 {
		if _, err := d.call(ctx, 14, 16402, appendInt(nil, 1, 6)); err != nil {
			return nil, errors.Join(err, restore())
		}
	}
	if err := d.Ready(ctx); err != nil {
		return nil, errors.Join(err, restore())
	}
	return restore, nil
}

func (d *Control) restoreAlignmentMode(ctx context.Context, previous int) error {
	mode := appendInt(nil, 1, uint64(previous))
	_, err := d.call(ctx, 14, 16402, mode)
	var transport controlIOError
	if !errors.As(err, &transport) {
		return err
	}
	// The reply may have been lost after the change took effect. Connect
	// checks ownership, battery, storage and idle state before we act.
	d.conn.CloseNow()
	fresh, err := d.client.Connect(ctx)
	if err != nil {
		return fmt.Errorf("reconnect to verify mode: %w", err)
	}
	defer fresh.Close()
	if fresh.Mode == previous {
		return nil
	}
	if fresh.Mode != 6 {
		return fmt.Errorf("camera changed to mode %d during disconnect", fresh.Mode)
	}
	_, err = fresh.call(ctx, 14, 16402, mode)
	return err
}
