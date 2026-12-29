package dwarf

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/url"
	"os/exec"
	"time"
)

// TeleRect is the telephoto footprint in normalized wide preview coordinates.
// X and Y describe the optical center, which need not be the frame center.
type TeleRect struct{ X, Y, Width, Height float64 }

func (d *Control) JoystickOptics(ctx context.Context) (float64, float64, *TeleRect, error) {
	state, err := d.state(ctx)
	if err != nil {
		return 0, 0, nil, err
	}
	camera := state.message(2)
	w, h := camera.number(3), camera.number(4)
	if w == nil || h == nil || !inRange(*w, 1, 6) || !inRange(*h, .5, 4) || !inRange(*w / *h, 1.6, 1.95) {
		return 0, 0, nil, errors.New("missing or inconsistent telephoto field of view")
	}
	return *w, *h, previewRegistration(state), nil
}

func previewRegistration(state message) *TeleRect {
	lens, err := dayLens(state)
	if err != nil {
		return nil
	}
	rect := state.message(6).message(11)
	box := TeleRect{X: lens.x / wideWidth, Y: lens.y / wideHeight, Width: float64(rect.int(3)) / (2 * wideWidth), Height: float64(rect.int(4)) / (2 * wideHeight)}
	if !inRange(box.X, box.Width/2, 1-box.Width/2) || !inRange(box.Y, box.Height/2, 1-box.Height/2) {
		return nil
	}
	return &box
}

// JoystickPreview never owns the control socket. Only the current frame
// is published and no recording is created.
func (d *Control) JoystickPreview(ctx context.Context, wide bool, publish func([]byte)) error {
	u, err := url.Parse(d.client.httpURL)
	if err != nil {
		return err
	}
	stream := url.URL{Scheme: "rtsp", Host: u.Hostname(), Path: "/ch0/stream0"}
	if wide {
		stream.Path = "/ch1/stream0"
	}
	return previewFrames(ctx, publish, "-rtsp_transport", "tcp", "-analyzeduration", "100000", "-probesize", "200000", "-threads", "1", "-i", stream.String())
}

func previewFrames(ctx context.Context, publish func([]byte), input ...string) error {
	read, cancel := context.WithCancel(ctx)
	defer cancel()
	args := append([]string{"-nostdin", "-loglevel", "error"}, input...)
	// Select real frames only. A constant-fps filter can fill timestamp gaps
	// with copies of a pre-stall image that look fresh to the lift supervisor.
	args = append(args, "-an", "-filter_threads", "1", "-vf", "select='isnan(prev_selected_t)+gte(t-prev_selected_t,0.245)',scale=960:540,format=yuv420p", "-fps_mode", "passthrough", "-f", "rawvideo", "pipe:1")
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
	frame := image.NewYCbCr(image.Rect(0, 0, 960, 540), image.YCbCrSubsampleRatio420)
	for {
		for _, part := range [][]byte{frame.Y, frame.Cb, frame.Cr} {
			if _, err = io.ReadFull(pipe, part); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errors.New("lost joystick preview. Check FFmpeg and DWARF RTSP connectivity")
			}
		}
		timeout.Reset(3 * time.Second)
		var buf bytes.Buffer
		if err = jpeg.Encode(&buf, frame, &jpeg.Options{Quality: 88}); err != nil {
			return err
		}
		publish(buf.Bytes())
	}
}
