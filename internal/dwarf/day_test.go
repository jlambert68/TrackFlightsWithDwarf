package dwarf

import (
	"bytes"
	"context"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/flight"
	"github.com/jlambert/trackflights/internal/flight/adsb"
)

func TestDayStreamHardware(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_DAY_STREAM")
	if host == "" {
		t.Skip("requires an idle DWARF")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	d, err := NewClient(host).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	restore, err := d.AlignmentMode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := restore(); err != nil {
			t.Error(err)
		}
	}()
	count, maxRays := 0, 0
	err = d.ObserveDay(ctx, 250*time.Millisecond, func(rays []flight.Sighting) (bool, error) {
		count++
		maxRays = max(maxRays, len(rays))
		return count == 36, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d wide frames, longest motion sequence %d", count, maxRays)
}

// Generate a crossing pass from geographic fixes, rasterize a dark aircraft
// on a bright sky, and recover the pointing direction across true north.
func TestDayVideoMatch(t *testing.T) {
	camera := realNumber(realNumber(nil, 3, 2.95), 4, 1.66)
	rect := []byte{8, 156, 7, 16, 135, 4, 24, 125, 32, 69}
	state := decodeMessage(embedded(embedded(nil, 2, camera), 6, embedded(nil, 11, rect)))
	want := TeleRect{X: 986.5 / 1920, Y: 553.5 / 1080, Width: 125. / 1920, Height: 69. / 1080}
	if box := previewRegistration(state); box == nil || *box != want || previewRegistration(nil) != nil {
		t.Fatal("wrong telephoto footprint in wide preview", box)
	}
	lens, err := dayLens(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dayLens(nil); err == nil {
		t.Fatal("missing registration accepted")
	}
	site := flight.Site{Latitude: 59, Longitude: 18, Height: 30, MaxElevation: 89, MaxAge: 3}
	matcher := flight.DayMatcher{Site: site}
	base := time.Now()
	const rad = math.Pi / 180
	const az, el = 359.85, 34.
	var rays []flight.Sighting
	var fixes []adsb.Message
	sky := bytes.Repeat([]byte{205}, wideWidth*wideHeight)
	frame := bytes.Clone(sky)
	if _, ok := lens.movingRay(sky, frame, sky, base); ok {
		t.Fatal("clear sky matched")
	}
	for i := range 49 {
		at := base.Add(time.Duration(i) * time.Second / 6)
		lat, lon := 59.14, 18.+float64(i-24)*.00069
		feet, delta := 34000, 250
		m := adsb.Message{ICAO: "AABBCD", HasCPR: true, LastSeen: at, PositionTime: at, Latitude: &lat, Longitude: &lon, AltitudeFeet: &feet, AltitudeTime: at, HeightDeltaFeet: &delta, HeightDeltaTime: at}
		if i%3 == 0 {
			matcher.Observe(m, at.Add(900*time.Millisecond))
			fixes = append(fixes, m)
		}
		target, _ := site.Nearest([]adsb.Message{m}, at, "")
		if target.PressureAltitude || math.Abs(target.Height-34250*.3048) > .01 {
			t.Fatal(target)
		}
		sa, ca := math.Sincos((target.Azimuth - az) * rad)
		se, ce := math.Sincos(target.Elevation * rad)
		sp, cp := math.Sincos(el * rad)
		depth := ce*ca*cp + se*sp
		x := int(math.Round(lens.x + lens.fx*sa*ce/depth))
		y := int(math.Round(lens.y - lens.fy*(se*cp-ce*ca*sp)/depth))
		copy(frame, sky)
		for j := -2; j <= 2; j++ {
			frame[y*wideWidth+x+j] = 70
		}
		ray, ok := lens.movingRay(sky, frame, sky, at)
		if !ok {
			t.Fatal("missed moving object")
		}
		rays = append(rays, ray)
	}
	now := rays[len(rays)-1].At.Add(time.Second)
	match, ok, _ := matcher.Match(rays, now)
	if !ok || match.ICAO != "AABBCD" || math.Abs(match.Azimuth-az) > .04 || math.Abs(match.Elevation-el) > .04 {
		t.Fatal(match, ok)
	}
	if _, ok, _ := matcher.Match(rays[:12], now); ok {
		t.Fatal("short path accepted")
	}
	if _, ok, _ := matcher.Match(rays, now.Add(4*time.Second)); ok {
		t.Fatal("stale fixes accepted")
	}
	var pressure = flight.DayMatcher{Site: site}
	for _, m := range fixes {
		m.ICAO = "CCDDEE"
		matcher.Observe(m, m.LastSeen)
		m.HeightDeltaFeet = nil
		pressure.Observe(m, m.LastSeen)
	}
	if _, ok, _ := matcher.Match(rays, now); ok {
		t.Fatal("ambiguous path accepted")
	}
	if _, ok, _ := pressure.Match(rays, now); ok {
		t.Fatal("uncorrected pressure height accepted")
	}
}

func TestDayStreamSimulation(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil || testing.Short() {
		t.Skip("requires FFmpeg and real-time frame pacing")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	lens := wideLens{480, 270, 1200, 1200}
	// The input is paced like a live 30 fps feed. A 6x4 px silhouette travels
	// right at 30 px/s in the wide preview.
	source := "color=white:size=1920x1080:rate=30[bg];color=black:size=12x8:rate=30[plane];[bg][plane]overlay=x='800+60*t':y=540"
	err := lens.observeStream(ctx, 0, func(rays []flight.Sighting) (bool, error) {
		if len(rays) < 10 {
			return false, nil
		}
		a, b := rays[0], rays[len(rays)-1]
		speed := (b.Right - a.Right) * lens.fx / b.At.Sub(a.At).Seconds()
		if math.Abs(speed-30) > 6 || math.Abs(b.Up) > .004 {
			t.Fatal(speed, b)
		}
		return true, nil
	}, "-re", "-f", "lavfi", "-i", source)
	if err != nil {
		t.Fatal(err)
	}
}
