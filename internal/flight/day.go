package flight

import (
	"math"
	"sync"
	"time"

	"github.com/jlambert/trackflights/internal/flight/adsb"
)

// Sighting is a ray in the stationary, level camera frame, normalized to
// unit forward distance. Right and Up are in focal lengths.
type Sighting struct {
	At        time.Time
	Right, Up float64
}

type AircraftMatch struct {
	Angles
	ICAO  string
	Error float64
}

type aircraftFix struct {
	at time.Time
	Angles
}

// DayMatcher keeps the original RF reception times, including multiple
// position reports delivered in a single SDR callback.
type DayMatcher struct {
	Site   Site
	mu     sync.Mutex
	tracks map[string][]aircraftFix
}

func (d *DayMatcher) Observe(m adsb.Message, now time.Time) {
	at := m.PositionTime
	if !at.Equal(m.LastSeen) || m.ICAO == "" || !m.HasCPR || m.Latitude == nil || m.Longitude == nil || at.After(now) || now.Sub(at).Seconds() > d.Site.MaxAge {
		return
	}
	h, pressure := aircraftHeight(m, func(t time.Time) bool { return !t.After(at) && at.Sub(t).Seconds() <= d.Site.MaxAge })
	// Uncorrected pressure altitude can systematically bias the level reference.
	if pressure || !(h > d.Site.Height && h <= 20000) {
		return
	}
	a := angles(d.Site.relative(*m.Latitude, *m.Longitude, h))
	if !(a.Elevation > 0 && a.Elevation < 85) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tracks == nil {
		d.tracks = make(map[string][]aircraftFix)
	}
	track := d.tracks[m.ICAO]
	if len(track) > 0 && !at.After(track[len(track)-1].at) {
		return
	}
	if len(track) >= 64 {
		track = track[1:]
	}
	d.tracks[m.ICAO] = append(track, aircraftFix{at, a})
}

// Invert the pinhole projection. Pitch rotates the forward and up axes,
// leaving the right axis horizontal even for rays well off center.
func (s Sighting) center(a Angles) Angles {
	u, v := s.Right, s.Up
	el := math.Asin(math.Sin(a.Elevation*rad)*math.Sqrt((1+u*u+v*v)/(1+v*v))) - math.Atan(v)
	az := a.Azimuth - math.Atan2(u, math.Cos(el)-v*math.Sin(el))/rad
	return Angles{math.Mod(az+360, 360), el / rad}
}

// Sample the optical trajectory at RF timestamps. Never extrapolate, use a
// tracking lead, or count repeated frames as independent position reports.
func fitPass(track []aircraftFix, rays []Sighting) (Angles, float64, bool) {
	var centers []Angles
	var first, last aircraftFix
	var sumAz, sumEl float64
	i := 1
	for _, p := range track {
		if p.at.Before(rays[0].At) {
			continue
		}
		for i < len(rays) && rays[i].At.Before(p.at) {
			i++
		}
		if i == len(rays) {
			break
		}
		a, b := rays[i-1], rays[i]
		gap := b.At.Sub(a.At)
		if gap <= 0 || gap > 500*time.Millisecond {
			continue
		}
		f := float64(p.at.Sub(a.At)) / float64(gap)
		ray := Sighting{Right: a.Right + f*(b.Right-a.Right), Up: a.Up + f*(b.Up-a.Up)}
		c := ray.center(p.Angles)
		if !(c.Elevation > 0 && c.Elevation < 80) {
			return Angles{}, 0, false
		}
		if len(centers) == 0 {
			first = p
		} else if p.at.Sub(last.at) > 2*time.Second {
			return Angles{}, 0, false
		}
		last = p
		centers = append(centers, c)
		sumAz += math.Remainder(c.Azimuth-centers[0].Azimuth, 360)
		sumEl += c.Elevation
	}
	n := float64(len(centers))
	if n < 5 || last.at.Sub(first.at) < 4*time.Second || Separation(first.Angles, last.Angles) < 2 {
		return Angles{}, 0, false
	}
	mean := Angles{math.Mod(centers[0].Azimuth+sumAz/n+360, 360), sumEl / n}
	var worst float64
	for _, c := range centers {
		worst = max(worst, math.Abs(math.Remainder(c.Azimuth-mean.Azimuth, 360)), math.Abs(c.Elevation-mean.Elevation))
	}
	return mean, worst, true
}

func (d *DayMatcher) Match(rays []Sighting, now time.Time) (AircraftMatch, bool, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var best AircraftMatch
	plausible, fresh := 0, 0
	for id, track := range d.tracks {
		if now.Sub(track[len(track)-1].at) > 15*time.Second {
			delete(d.tracks, id)
			continue
		}
		if now.Sub(track[len(track)-1].at).Seconds() > d.Site.MaxAge {
			continue
		}
		fresh++
		if len(rays) < 15 || now.Sub(rays[len(rays)-1].At) > 3*time.Second {
			continue
		}
		center, err, ok := fitPass(track, rays)
		if !ok || !(err <= 0.32) {
			continue
		}
		plausible++
		if err <= 0.16 {
			best = AircraftMatch{center, id, err}
		}
	}
	return best, plausible == 1 && best.ICAO != "", fresh
}

// Reserve clearance for small steps in either direction and solar motion
// during the next observation. Motor signs are unknown until verification.
func (s Site) DayClear(a Angles, now time.Time) bool {
	sun := s.sun(now)
	return sun.Elevation > 0 && a.Elevation >= max(15, s.MinElevation+4) && a.Elevation <= min(70, s.MaxElevation-4) && Separation(a, sun) > 35
}
func (s Site) Daylight(now time.Time) bool { return s.sun(now).Elevation > 0 }
