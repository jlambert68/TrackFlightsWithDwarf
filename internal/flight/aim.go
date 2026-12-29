package flight

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/jlambert/trackflights/internal/flight/adsb"
)

const rad = math.Pi / 180

type Site struct {
	Latitude, Longitude, Height, MinElevation, MaxElevation, LeadSeconds, MaxAge float64
	PredictionSeconds                                                            float64
}
type Angles struct{ Azimuth, Elevation float64 }
type Target struct {
	Angles
	ICAO, Callsign                             string
	Distance, Age, Latitude, Longitude, Height float64
	PressureAltitude                           bool
	SearchOnly                                 bool
	Prediction                                 *Prediction `json:",omitempty"`
	AimDistance                                float64
	ValidUntil                                 time.Time `json:"-"`
}

// CanCapture must be rechecked after camera I/O, even if aiming had settled.
func (t Target) CanCapture(now time.Time) bool {
	return t.ICAO != "" && !t.SearchOnly && now.Before(t.ValidUntil)
}

func ecef(lat, lon, h float64) (float64, float64, float64) {
	s, c := math.Sincos(lat * rad)
	n := 6378137 / math.Sqrt(1-0.00669437999014*s*s)
	return (n + h) * c * math.Cos(lon*rad), (n + h) * c * math.Sin(lon*rad), (n*(1-0.00669437999014) + h) * s
}
func (s Site) relative(lat, lon, h float64) (float64, float64, float64) {
	x, y, z := ecef(lat, lon, h)
	a, b, c := ecef(s.Latitude, s.Longitude, s.Height)
	x -= a
	y -= b
	z -= c
	sl, cl := math.Sincos(s.Longitude * rad)
	sp, cp := math.Sincos(s.Latitude * rad)
	r := cl*x + sl*y
	return cl*y - sl*x, cp*z - sp*r, cp*r + sp*z
}
func angles(e, n, u float64) Angles {
	return Angles{math.Mod(math.Atan2(e, n)/rad+360, 360), math.Atan2(u, math.Hypot(e, n)) / rad}
}
func aircraftHeight(m adsb.Message, fresh func(time.Time) bool) (meters float64, pressureOnly bool) {
	if m.GeometricMeters != nil && fresh(m.GeometricTime) {
		return float64(*m.GeometricMeters), false
	}
	if m.AltitudeFeet == nil || !fresh(m.AltitudeTime) {
		return math.NaN(), false
	}
	if m.HeightDeltaFeet != nil && fresh(m.HeightDeltaTime) {
		return float64(*m.AltitudeFeet+*m.HeightDeltaFeet) * 0.3048, false
	}
	return float64(*m.AltitudeFeet) * 0.3048, true
}

type Candidate struct {
	Target
	Rank   int
	Reason string
}

func (s Site) Nearest(messages []adsb.Message, now time.Time, current string) (Target, bool) {
	best, ambiguous, _ := s.RankTargets(messages, now, current)
	return best, ambiguous
}

// RankTargets evaluates standalone messages without a position history.
func (s Site) RankTargets(messages []adsb.Message, now time.Time, current string) (Target, bool, []Candidate) {
	rows := make([]Candidate, 0, len(messages))
	for _, m := range messages {
		target, reason := s.evaluate(m, nil, now)
		rows = append(rows, Candidate{Target: target, Reason: reason})
	}
	return rankCandidates(rows, current)
}

// CameraTargets reads each track with its own position history under the
// same lock. Only the dedicated local SDR service is used by the camera.
func (feed *Service) CameraTargets(s Site, now time.Time, current string) (Target, bool, []Candidate) {
	feed.mu.Lock()
	feed.expireLocked(now)
	rows := make([]Candidate, 0, len(feed.flights))
	for id, m := range feed.flights {
		target, reason := s.evaluate(m, feed.trails[id], now)
		rows = append(rows, Candidate{Target: target, Reason: reason})
	}
	feed.mu.Unlock()
	return rankCandidates(rows, current)
}

func rankCandidates(rows []Candidate, current string) (Target, bool, []Candidate) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if (a.Reason == "") != (b.Reason == "") {
			return a.Reason == ""
		}
		if a.SearchOnly != b.SearchOnly {
			return !a.SearchOnly
		}
		if (a.Distance > 0) != (b.Distance > 0) {
			return a.Distance > 0
		}
		if a.Distance != b.Distance {
			return a.Distance < b.Distance
		}
		if (a.ICAO == current) != (b.ICAO == current) {
			return a.ICAO == current
		}
		return a.ICAO < b.ICAO
	})
	if len(rows) == 0 || rows[0].Reason != "" {
		return Target{}, false, rows
	}
	best := rows[0].Target
	rows[0].Rank = 1
	ambiguous := false
	for i := 1; i < len(rows) && rows[i].Reason == ""; i++ {
		row := &rows[i]
		row.Rank = i + 1
		if row.SearchOnly && !best.SearchOnly {
			row.Reason = "Fresh fix takes priority"
		} else if row.ICAO != best.ICAO && Separation(row.Angles, best.Angles) < 3 {
			if !ambiguous {
				rows[0].Reason = "Waiting · within 3° of " + row.ICAO
			}
			ambiguous = true
			row.Reason = "Within 3° of " + best.ICAO
		} else if row.Distance == best.Distance {
			row.Reason = "Same distance · priority to " + best.ICAO
		} else {
			row.Reason = "Farther away than " + best.ICAO
		}
	}
	return best, ambiguous, rows
}

func (s Site) evaluate(m adsb.Message, trail []TrackPoint, now time.Time) (Target, string) {
	t := Target{ICAO: m.ICAO, Callsign: m.Callsign}
	window := max(s.MaxAge, min(s.PredictionSeconds, 10))
	recent := func(at time.Time) bool { return !at.IsZero() && !at.After(now) && now.Sub(at).Seconds() <= window }
	fresh := func(at time.Time) bool { return recent(at) && now.Sub(at).Seconds() <= s.MaxAge }
	switch {
	case m.ICAO == "":
		return t, "Missing aircraft identifier"
	case m.OnGround || m.TypeCode >= 5 && m.TypeCode <= 8:
		return t, "On the ground"
	case m.Latitude == nil || m.Longitude == nil || m.PositionTime.IsZero():
		return t, "Waiting for a position fix"
	case !(math.Abs(*m.Latitude) <= 90 && math.Abs(*m.Longitude) <= 180):
		return t, "Invalid position"
	case m.PositionTime.After(now):
		return t, "Position timestamp is in the future"
	case !recent(m.PositionTime):
		return t, fmt.Sprintf("Position %.1f s old · limit %g s", now.Sub(m.PositionTime).Seconds(), window)
	}
	t.Age, t.Latitude, t.Longitude = now.Sub(m.PositionTime).Seconds(), *m.Latitude, *m.Longitude
	if m.GeometricMeters == nil && m.AltitudeFeet == nil {
		return t, "Waiting for altitude"
	}
	// Prefer a fresh altitude over an older geometric report. Measure climb
	// from its own timestamp, independent of the horizontal fix.
	height, pressure := aircraftHeight(m, fresh)
	validHeight := fresh
	if math.IsNaN(height) {
		height, pressure = aircraftHeight(m, recent)
		validHeight = recent
	}
	if math.IsNaN(height) || math.IsInf(height, 0) {
		return t, "No fresh altitude"
	}
	heightTime := m.AltitudeTime
	if m.GeometricMeters != nil && validHeight(m.GeometricTime) {
		heightTime = m.GeometricTime
	}
	t.Height, t.PressureAltitude = height, pressure
	if height <= s.Height {
		return t, "At or below camera height"
	}
	if height > 20000 {
		return t, "Altitude above 20,000 m"
	}

	motion := estimateMotion(m, trail, now, s.MaxAge, window)
	speed := math.Hypot(motion.east, motion.north)
	expiry := s.MaxAge
	first := m.PositionTime
	if heightTime.Before(first) {
		first = heightTime
	}
	if !fresh(first) {
		if speed < 5 {
			return t, "Stale fix · no reliable motion estimate"
		}
		t.SearchOnly = true
		expiry = window
	}
	t.ValidUntil = first.Add(time.Duration(expiry * float64(time.Second)))
	climb := 0.
	if m.VerticalFPM != nil && recent(m.VerticalTime) && math.Abs(float64(*m.VerticalFPM)) < 15000 {
		climb = float64(*m.VerticalFPM) * .00508
	}
	currentHeight := height + climb*now.Sub(heightTime).Seconds()
	aimHeight := currentHeight + climb*s.LeadSeconds
	if !(currentHeight > s.Height && currentHeight <= 20000 && aimHeight > s.Height && aimHeight <= 20000) {
		return t, "Projected altitude outside limits"
	}
	// Rank by predicted current slant range; point the motor and map ray at
	// the same lead-adjusted coordinates.
	lat, lon := motion.advance(t.Latitude, t.Longitude, height, t.Age)
	aimLat, aimLon := motion.advance(t.Latitude, t.Longitude, height, t.Age+s.LeadSeconds)
	if !(math.Abs(lat) <= 90 && math.Abs(aimLat) <= 90 && math.Abs(lon) <= 180 && math.Abs(aimLon) <= 180) {
		return t, "Invalid projected position"
	}
	e, n, u := s.relative(lat, lon, currentHeight)
	t.Distance = math.Sqrt(e*e + n*n + u*u)
	e, n, u = s.relative(aimLat, aimLon, aimHeight)
	t.Angles = angles(e, n, u)
	t.AimDistance = math.Sqrt(e*e + n*n + u*u)
	if speed > 0 {
		t.Prediction = &Prediction{Latitude: aimLat, Longitude: aimLon, Height: aimHeight, Seconds: t.Age + s.LeadSeconds,
			TrackDeg: math.Mod(math.Atan2(motion.east, motion.north)/rad+360, 360), SpeedKnots: speed / knotsToMPS, Source: motion.source}
	}
	if math.IsNaN(t.Elevation) || math.IsNaN(t.Azimuth) || math.IsInf(t.AimDistance, 0) {
		return Target{ICAO: m.ICAO, Callsign: m.Callsign}, "Invalid projected position"
	}

	if t.Elevation < s.MinElevation {
		return t, fmt.Sprintf("Below minimum elevation of %g°", s.MinElevation)
	}
	if t.Elevation > s.MaxElevation {
		return t, fmt.Sprintf("Above maximum elevation of %g°", s.MaxElevation)
	}
	return t, ""
}

func Separation(a, b Angles) float64 {
	x, y := math.Sincos(a.Elevation * rad)
	u, v := math.Sincos(b.Elevation * rad)
	return math.Acos(max(-1, min(1, x*u+y*v*math.Cos((a.Azimuth-b.Azimuth)*rad)))) / rad
}

// Approximate solar coordinates (USNO https://aa.usno.navy.mil/faq/sun_approx).
func (s Site) sun(now time.Time) Angles {
	d := float64(now.Unix())/86400 - 10957.5
	g := (357.529 + 0.98560028*d) * rad
	l := (280.459 + 0.98564736*d + 1.915*math.Sin(g) + 0.020*math.Sin(2*g)) * rad
	ob := (23.439 - 0.00000036*d) * rad
	h := (280.46061837+360.98564736629*d+s.Longitude)*rad - math.Atan2(math.Cos(ob)*math.Sin(l), math.Cos(l))
	sd := math.Sin(ob) * math.Sin(l)
	cd := math.Sqrt(1 - sd*sd)
	sp, cp := math.Sincos(s.Latitude * rad)
	return angles(-cd*math.Sin(h), cp*sd-sp*cd*math.Cos(h), sp*sd+cp*cd*math.Cos(h))
}
func (s Site) ClearPath(a, b Angles, now time.Time) bool {
	sun := s.sun(now)
	da, de := math.Remainder(b.Azimuth-a.Azimuth, 360), b.Elevation-a.Elevation
	steps := max(1, int(math.Ceil(math.Hypot(da, de))))
	for i := 0; i <= steps; i++ {
		f := float64(i) / float64(steps)
		p := Angles{a.Azimuth + da*f, a.Elevation + de*f}
		if !(p.Elevation >= s.MinElevation && p.Elevation <= s.MaxElevation && Separation(p, sun) > 25) {
			return false
		}
	}
	return true
}

// DarkSky gates automatic exploratory movements before the mount has a
// calibrated pointing direction.
func (s Site) DarkSky(now time.Time) bool { return s.sun(now).Elevation < -6 }
