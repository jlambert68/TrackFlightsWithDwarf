package dwarf

import (
	"bytes"
	"context"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestJoystickPreview(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires FFmpeg")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var latest []byte
	err := previewFrames(ctx, func(frame []byte) { latest = frame; cancel() }, "-f", "lavfi", "-i", "testsrc=size=1920x1080:rate=30")
	if err != context.Canceled {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(latest))
	if err != nil || img.Bounds().Dx() != 960 || img.Bounds().Dy() != 540 {
		t.Fatal(err)
	}
}

func TestPreviewDoesNotFillVideoGaps(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires FFmpeg")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	frames := 0
	// Three frames one second apart should never produce twelve JPEGs.
	err := previewFrames(ctx, func([]byte) { frames++ }, "-f", "lavfi", "-i", "testsrc=size=320x180:rate=1:duration=3")
	if frames != 3 || ctx.Err() != nil || err == nil {
		t.Fatal("expected three original frames followed by stream loss", frames, err)
	}
}

// Stationary, opt-in. Check both joystick streams without homing or stepping.
func TestJoystickPreviewHardware(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_JOYSTICK_PREVIEW")
	if host == "" {
		t.Skip("requires an idle DWARF")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	d, err := NewClient(host).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	beforeA, beforeE, motorErr := d.Motors(ctx)
	t.Logf("initial mode %d, rotation %.5f, pitch %.5f, reference error %v", d.Mode, beforeA, beforeE, motorErr)
	restore, err := d.AlignmentMode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := restore(); err != nil {
			t.Error(err)
		}
	}()
	for _, wide := range []bool{false, true} {
		stream, stop := context.WithCancel(ctx)
		start := time.Now()
		var first time.Time
		count := 0
		var mean, sigma float64
		err = d.JoystickPreview(stream, wide, func(frame []byte) {
			if count >= 12 {
				return
			}
			img, e := jpeg.Decode(bytes.NewReader(frame))
			if e != nil || img.Bounds().Dx() != 960 || img.Bounds().Dy() != 540 {
				t.Fatalf("invalid preview, wide=%t, %v", wide, e)
			}
			if count == 0 {
				first = time.Now()
			}
			count++
			if count == 12 {
				stop()
				var sum, sq, n float64
				for y := 0; y < 540; y += 5 {
					for x := 0; x < 960; x += 5 {
						r, g, b, _ := img.At(x, y).RGBA()
						v := float64(r+g+b) / (3 * 257)
						sum += v
						sq += v * v
						n++
					}
				}
				mean = sum / n
				sigma = math.Sqrt(math.Max(0, sq/n-mean*mean))
			}
		})
		stop()
		if err != context.Canceled || count != 12 {
			t.Fatalf("wide=%t, frames=%d, %v", wide, count, err)
		}
		t.Logf("wide=%t, %d 960x540 JPEGs, first in %.2fs, %.2f fps, brightness %.2f, contrast %.2f", wide, count, first.Sub(start).Seconds(), 11/time.Since(first).Seconds(), mean, sigma)
		if err = d.Ready(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if motorErr == nil {
		a, e, err := d.Motors(ctx)
		if err != nil || math.Abs(a-beforeA) > .02 || math.Abs(e-beforeE) > .02 {
			t.Fatal("check motor stability", a, e, err)
		}
	}
}
