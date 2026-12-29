package dwarf

import (
	"context"
	"errors"
	"io"
	"math"
	"net/url"
	"os/exec"
	"time"

	"github.com/jlambert/trackflights/internal/flight"
)

const wideWidth, wideHeight = 960, 540

type wideLens struct{ x, y, fx, fy float64 }

func dayLens(state message) (wideLens, error) {
	rect := state.message(6).message(11)
	x, y, err := teleCenter(rect)
	if err != nil {
		return wideLens{}, err
	}
	w, h := state.message(2).number(3), state.message(2).number(4)
	if w == nil || h == nil || !inRange(*w, 1, 6) || !inRange(*h, 0.5, 4) {
		return wideLens{}, errors.New("missing or unsupported telephoto field of view")
	}
	// The preview is downsampled by two. Compute focal lengths from the
	// registered telephoto rectangle and the angles it subtends.
	lens := wideLens{(x + 480) / 2, (y + 60) / 2, float64(rect.int(3)) / (4 * math.Tan(*w*math.Pi/360)), float64(rect.int(4)) / (4 * math.Tan(*h*math.Pi/360))}
	if !inRange(lens.fx, 700, 2000) || !inRange(lens.fx/lens.fy, .9, 1.1) {
		return wideLens{}, errors.New("inconsistent wide camera registration")
	}
	return lens, nil
}

// Find one compact, moving light or dark object against a quiet sky. Require
// the same contrast against both neighboring frames to suppress ghost images
// at the object's earlier/later positions. Discard clutter and camera motion.
func (l wideLens) movingRay(before, frame, after []byte, at time.Time) (flight.Sighting, bool) {
	var n, x, y, x0, y0 int
	changed := func(i int) bool {
		a, b := int(frame[i])-int(before[i]), int(frame[i])-int(after[i])
		return a >= 12 && b >= 12 || a <= -12 && b <= -12
	}
	for i := wideWidth; i < len(frame)-wideWidth; i++ {
		// Ignore isolated sensor noise and compression speckles.
		if !changed(i) || !(changed(i-1) || changed(i+1) || changed(i-wideWidth) || changed(i+wideWidth)) {
			continue
		}
		px, py := i%wideWidth, i/wideWidth
		if n == 0 {
			x0, y0 = px, py
		}
		if n >= 400 || px < x0-36 || px > x0+36 || py > y0+36 {
			return flight.Sighting{}, false
		}
		x += px
		y += py
		n++
	}
	if n < 3 {
		return flight.Sighting{}, false
	}
	u, v := (float64(x)/float64(n)-l.x)/l.fx, (l.y-float64(y)/float64(n))/l.fy
	return flight.Sighting{At: at, Right: u, Up: v}, math.Abs(u) < .32 && math.Abs(v) < .19
}

// ObserveDay reads only the wide stream. It never commands movement or
// recording. The callback runs synchronously and returns true to end a pass.
func (d *Control) ObserveDay(ctx context.Context, lag time.Duration, visit func([]flight.Sighting) (bool, error)) error {
	state, err := d.state(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	if err = idle(state); err != nil {
		return err
	}
	lens, err := dayLens(state)
	if err != nil {
		return err
	}
	u, err := url.Parse(d.client.httpURL)
	if err != nil {
		return err
	}
	stream := url.URL{Scheme: "rtsp", Host: u.Hostname(), Path: "/ch1/stream0"}
	return lens.observeStream(ctx, lag, visit, "-rtsp_transport", "tcp", "-analyzeduration", "100000", "-probesize", "200000", "-threads", "1", "-i", stream.String())
}

func (lens wideLens) observeStream(ctx context.Context, lag time.Duration, visit func([]flight.Sighting) (bool, error), input ...string) error {
	read, cancel := context.WithCancel(ctx)
	defer cancel()
	args := append([]string{"-nostdin", "-loglevel", "error"}, input...)
	args = append(args, "-an", "-filter_threads", "1", "-vf", "fps=6,scale=960:540,format=gray", "-f", "rawvideo", "pipe:1")
	cmd := exec.CommandContext(read, "ffmpeg", args...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	timeout := time.AfterFunc(15*time.Second, cancel)
	defer timeout.Stop()
	var frames [5][]byte
	for i := range frames {
		frames[i] = make([]byte, wideWidth*wideHeight)
	}
	var times [5]time.Time
	var rays []flight.Sighting
	for i := 0; ; i++ {
		if _, err = io.ReadFull(pipe, frames[i%5]); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("wide video stream stopped. Check FFmpeg and DWARF RTSP connectivity")
		}
		timeout.Reset(10 * time.Second)
		now := time.Now()
		times[i%5] = now
		if i < 4 {
			continue
		}
		// Ignore buffered startup bursts, stalls and gaps across lost frames.
		interval := now.Sub(times[(i-4)%5])
		if interval < 450*time.Millisecond || interval > 900*time.Millisecond {
			rays = nil
			if done, err := visit(nil); done || err != nil {
				return err
			}
			continue
		}
		at := times[(i-2)%5].Add(-lag)
		if ray, ok := lens.movingRay(frames[(i-4)%5], frames[(i-2)%5], frames[i%5], at); ok {
			if len(rays) > 0 {
				prev := rays[len(rays)-1]
				dt := at.Sub(prev.At).Seconds()
				if dt > .5 || math.Hypot(ray.Right-prev.Right, ray.Up-prev.Up) > .004+.09*dt {
					rays = nil
				}
			}
			rays = append(rays, ray)
		}
		for len(rays) > 0 && at.Sub(rays[0].At) > 10*time.Second {
			rays = rays[1:]
		}
		if done, err := visit(rays); done || err != nil {
			return err
		}
	}
}
