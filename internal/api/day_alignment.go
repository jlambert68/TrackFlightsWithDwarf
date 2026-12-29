package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jlambert/trackflights/internal/flight"
)

type dayPose struct{ rotation, pitch float64 }

func (r *planeRun) pose(ctx context.Context) (dayPose, error) {
	a, e, err := r.device.Motors(ctx)
	return dayPose{a, e}, err
}
func (p dayPose) check(q dayPose) error {
	if !(math.Abs(p.rotation-q.rotation) < .02 && math.Abs(p.pitch-q.pitch) < .02) {
		return errors.New("mount moved during aircraft observation. Align again with a stable base")
	}
	return nil
}

func initialBearing(a, b flight.AircraftMatch) (flight.Angles, error) {
	da := math.Remainder(b.Azimuth-a.Azimuth, 360)
	de := b.Elevation - a.Elevation
	if a.ICAO == "" || b.ICAO == "" || a.ICAO == b.ICAO || !(math.Abs(da) <= .35 && math.Abs(de) <= .35) {
		return flight.Angles{}, errors.New("aircraft disagree on pointing. Check site, clock, video delay and level")
	}
	return flight.Angles{Azimuth: math.Mod(a.Azimuth+da/2+360, 360), Elevation: a.Elevation + de/2}, nil
}

// Keep the third aircraft out of the offset estimate. Test each signed
// degree-per-unit prediction against that independent view.
func fitDay(before, after dayPose, passes [3]flight.AircraftMatch) (*skyAlignment, error) {
	first, err := initialBearing(passes[0], passes[1])
	if err != nil {
		return nil, err
	}
	last := passes[2]
	dr, dp := after.rotation-before.rotation, after.pitch-before.pitch
	if last.ICAO == "" || last.ICAO == passes[0].ICAO || last.ICAO == passes[1].ICAO || !(math.Abs(dr) >= .65 && math.Abs(dr) <= 1.4 && math.Abs(dp) >= .65 && math.Abs(dp) <= 1.4) {
		return nil, errors.New("need a distinct third aircraft and measured movement on both axes")
	}
	var fit *skyAlignment
	for _, az := range []float64{-1, 1} {
		for _, el := range []float64{-1, 1} {
			mismatch := max(math.Abs(math.Remainder(first.Azimuth+az*dr-last.Azimuth, 360)), math.Abs(first.Elevation+el*dp-last.Elevation))
			if !(mismatch <= .35) {
				continue
			}
			if fit != nil {
				return nil, errors.New("ambiguous motor directions")
			}
			fit = &skyAlignment{AzScale: az, ElScale: el, AzOffset: math.Remainder(first.Azimuth-az*before.rotation, 360), ElOffset: first.Elevation - el*before.pitch, MaxError: mismatch}
			for i, p := range passes {
				fit.Aircraft = append(fit.Aircraft, p.ICAO)
				fit.MaxError = max(fit.MaxError, p.Error)
				if i < 2 {
					fit.MaxError = max(fit.MaxError, math.Abs(math.Remainder(p.Azimuth-first.Azimuth, 360)), math.Abs(p.Elevation-first.Elevation))
				}
			}
		}
	}
	if fit == nil {
		return nil, errors.New("third aircraft did not verify both motor directions. Check clock, video delay and level")
	}
	return fit, nil
}

func (r *planeRun) dayStep(ctx context.Context, start dayPose, center flight.Angles) (dayPose, error) {
	r.show("Two aircraft agree · checking rotation and pitch")
	ioctx := context.WithoutCancel(ctx)
	prev := start
	for i := range 6 {
		if ctx.Err() != nil {
			return prev, ctx.Err()
		}
		if !r.settings.DayClear(center, time.Now()) {
			return prev, errors.New("insufficient clearance for alignment steps")
		}
		dx, dy := 5., 0.
		if i >= 3 {
			dx, dy = 0, 5
		}
		if err := r.device.Step(ioctx, dx, dy); err != nil {
			return prev, err
		}
		if err := waitPlane(ctx, 500*time.Millisecond); err != nil {
			return prev, err
		}
		next, err := r.pose(ioctx)
		if err != nil {
			return prev, err
		}
		active, cross := math.Abs(next.rotation-prev.rotation), math.Abs(next.pitch-prev.pitch)
		if i >= 3 {
			active, cross = cross, active
		}
		if !(active >= .22 && active <= .45 && cross < .02) {
			return prev, errors.New("unexpected movement during alignment. Check mount and motor references")
		}
		prev = next
	}
	return prev, nil
}

func (r *planeRun) alignDay(parent context.Context) (err error) {
	site := r.settings.Site
	if !site.Daylight(time.Now()) {
		return errors.New("aircraft alignment requires daylight at the selected site")
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	ioctx := context.WithoutCancel(ctx)
	// Never home during daytime alignment.
	start, err := r.pose(ioctx)
	if err != nil {
		return err
	}
	restore, err := r.device.AlignmentMode(ioctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, restore()) }()
	var passes [3]flight.AircraftMatch
	pose := start
	lag := time.Duration(r.settings.VideoLag * float64(time.Second))
	for i := range passes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.show(fmt.Sprintf("Waiting for visible SDR aircraft %d of 3", i+1))
		check := time.Now()
		err = r.device.ObserveDay(ctx, lag, func(rays []flight.Sighting) (bool, error) {
			now := time.Now()
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if !site.Daylight(now) || i > 0 && !site.DayClear(passes[0].Angles, now) {
				return false, errors.New("lost daylight or Sun clearance. Check camera now")
			}
			if now.Sub(check) > 5*time.Second {
				if e := r.device.Ready(ioctx); e != nil {
					return false, e
				}
				current, e := r.pose(ioctx)
				if e != nil {
					return false, e
				}
				if e = pose.check(current); e != nil {
					return false, e
				}
				check = now
			}
			r.s.sdrMu.Lock()
			live := r.s.sdrSignal == "receiving" && now.Sub(r.s.sdrLastContact) < 3*time.Second
			r.s.sdrMu.Unlock()
			match, ok, count := r.day.Match(rays, now)
			status := fmt.Sprintf("Aircraft %d of 3 · %d fresh SDR tracks with height", i+1, count)
			if !live {
				status = "Waiting for live local SDR reception"
			} else if len(rays) >= 2 {
				status += fmt.Sprintf(" · motion %.1f s", rays[len(rays)-1].At.Sub(rays[0].At).Seconds())
			}
			if status != r.state.State {
				r.show(status)
			}
			if !live || !ok {
				return false, nil
			}
			for _, p := range passes[:i] {
				if p.ICAO == match.ICAO {
					return false, nil
				}
			}
			if !site.DayClear(match.Angles, now) {
				return false, errors.New("aim 15–70° above the horizon, inside the elevation limits and well away from the Sun")
			}
			passes[i] = match
			return true, nil
		})
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("day alignment timed out. Check SDR height reports and aim at a clear, busy flight path")
		}
		if err != nil {
			return err
		}
		current, e := r.pose(ioctx)
		if e != nil {
			return e
		}
		if e = pose.check(current); e != nil {
			return e
		}
		if i == 1 {
			center, e := initialBearing(passes[0], passes[1])
			if e != nil {
				return e
			}
			pose, err = r.dayStep(ctx, start, center)
			if err != nil {
				return err
			}
		}
	}
	fit, err := fitDay(start, pose, passes)
	if err != nil {
		return err
	}
	fit.Host, fit.At = r.host, time.Now().UTC()
	fit.Latitude, fit.Longitude, fit.Height = site.Latitude, site.Longitude, site.Height
	r.state.Alignment = fit
	return nil
}
