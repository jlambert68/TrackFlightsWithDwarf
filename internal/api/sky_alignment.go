package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

type skyAlignment struct {
	At                                   time.Time
	Host                                 string
	Latitude, Longitude, Height          float64
	AzScale, ElScale, AzOffset, ElOffset float64
	Stars                                int
	Aircraft                             []string `json:",omitempty"`
	MaxError                             float64
	Landmark                             *flight.Landmark `json:",omitempty"`
}
type skySample struct {
	rotation, pitch float64
	fix             dwarf.SkyFix
}

func (a *skyAlignment) usable(host string, s flight.Site, now time.Time) bool {
	return a != nil && a.Host == host && a.Latitude == s.Latitude && a.Longitude == s.Longitude && a.Height == s.Height &&
		!now.Before(a.At) && now.Sub(a.At) < 24*time.Hour
}

// Motor readings are in degrees. Determine the sign from observed motion,
// never extrapolate a noisy fitted gain from a short slew to a full revolution.
func fitSky(samples [3]skySample) (*skyAlignment, error) {
	first, last := samples[0], samples[2]
	dr, dp := last.rotation-first.rotation, last.pitch-first.pitch
	da := math.Remainder(last.fix.Azimuth-first.fix.Azimuth, 360)
	de := last.fix.Elevation - first.fix.Elevation
	if math.Abs(dr) < 0.45 || math.Abs(dp) < 0.45 {
		return nil, errors.New("not enough measured movement on both axes to verify alignment")
	}
	a := &skyAlignment{AzScale: math.Copysign(1, da/dr), ElScale: math.Copysign(1, de/dp)}
	var x, y float64
	for _, s := range samples {
		if s.fix.Matches < 8 || s.fix.ResidualArcsec >= 90 {
			return nil, errors.New("star match quality too low")
		}
		offset := (s.fix.Azimuth - a.AzScale*s.rotation) * math.Pi / 180
		x += math.Cos(offset)
		y += math.Sin(offset)
		a.ElOffset += (s.fix.Elevation - a.ElScale*s.pitch) / 3
		a.Stars += s.fix.Matches
	}
	a.AzOffset = math.Atan2(y, x) * 180 / math.Pi
	for _, s := range samples {
		errAz := math.Abs(math.Remainder(s.rotation*a.AzScale+a.AzOffset-s.fix.Azimuth, 360))
		errEl := math.Abs(s.pitch*a.ElScale + a.ElOffset - s.fix.Elevation)
		a.MaxError = max(a.MaxError, errAz, errEl)
	}
	if !(a.MaxError <= 0.1) {
		return nil, errors.New("star positions disagree with mount motion. Check level, stability and sky visibility")
	}
	return a, nil
}

func (r *planeRun) alignSky(ctx context.Context) (err error) {
	site := r.settings.Site
	if !site.DarkSky(time.Now()) {
		return errors.New("star alignment requires darkness. Wait until the Sun is more than 6° below the horizon")
	}
	if _, err = r.device.HomeMotors(ctx, r.show); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	ioctx := context.WithoutCancel(ctx)
	restore, err := r.device.AlignmentMode(ioctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, restore()) }()
	var samples [3]skySample
	for i := range samples {
		if i > 0 {
			// Use two small fixed steps per axis. The first solved field must have
			// room on both sides because the physical axis signs are unknown.
			r.show([]string{"", "Checking rotation against stars", "Checking pitch against stars"}[i])
			for range 2 {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if !site.DarkSky(time.Now()) {
					return errors.New("sky is too bright for alignment")
				}
				dx, dy := 5., 0.
				if i == 2 {
					dx, dy = 0, 5
				}
				if err = r.device.Step(ioctx, dx, dy); err != nil {
					return err
				}
				if err = waitPlane(ctx, 500*time.Millisecond); err != nil {
					return err
				}
			}
		}
		r.show(fmt.Sprintf("Matching stars · field %d of 3", i+1))
		beforeA, beforeE, e := r.device.Motors(ioctx)
		if e != nil {
			return e
		}
		fix, e := r.device.SkyPosition(ctx, site.Latitude, site.Longitude, site.Height)
		if e != nil {
			return e
		}
		a, b, e := r.device.Motors(ioctx)
		if e != nil {
			return e
		}
		if math.Abs(beforeA-a) > 0.01 || math.Abs(beforeE-b) > 0.01 {
			return errors.New("mount moved during star matching")
		}
		if fix.Elevation < max(15, site.MinElevation+3) || fix.Elevation > min(75, site.MaxElevation-3) {
			return errors.New("aim at stars 15–75° above the horizon and at least 3° inside the configured elevation limits")
		}
		samples[i] = skySample{a, b, fix}
	}
	fit, err := fitSky(samples)
	if err != nil {
		return err
	}
	fit.Host = r.host
	fit.Latitude = site.Latitude
	fit.Longitude = site.Longitude
	fit.Height = site.Height
	fit.At = time.Now().UTC()
	r.state.Alignment = fit
	return nil
}
