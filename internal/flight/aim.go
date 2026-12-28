package flight

import (
	"math"
	"time"

	"github.com/jlambert/trackflights/internal/flight/adsb"
)

const rad = math.Pi / 180

type Site struct {
	Latitude, Longitude, Height, MinElevation, MaxElevation, LeadSeconds, MaxAge float64
}
type Angles struct{ Azimuth, Elevation float64 }
type Target struct {
	Angles
	ICAO, Callsign                             string
	Distance, Age, Latitude, Longitude, Height float64
	PressureAltitude                           bool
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
func (s Site) Nearest(messages []adsb.Message, now time.Time, current string) (Target, bool) {
	var best Target
	var candidates []Target
	fresh := func(t time.Time) bool { return !t.After(now) && now.Sub(t).Seconds() <= s.MaxAge }
	for _, m := range messages {
		if m.ICAO == "" || m.Latitude == nil || m.Longitude == nil || !fresh(m.PositionTime) || math.Abs(*m.Latitude) > 90 || math.Abs(*m.Longitude) > 180 || m.TypeCode >= 5 && m.TypeCode <= 8 {
			continue
		}
		t := Target{ICAO: m.ICAO, Callsign: m.Callsign, Age: now.Sub(m.PositionTime).Seconds(), Latitude: *m.Latitude, Longitude: *m.Longitude}
		switch {
		case m.GeometricMeters != nil && fresh(m.GeometricTime):
			t.Height = float64(*m.GeometricMeters)
		case m.AltitudeFeet != nil && fresh(m.AltitudeTime):
			t.Height = float64(*m.AltitudeFeet) * 0.3048
			t.PressureAltitude = true
		default:
			continue
		}
		if t.Height <= s.Height || t.Height > 20000 {
			continue
		}
		e, n, u := s.relative(t.Latitude, t.Longitude, t.Height)
		var ve, vn, vu float64
		if m.SpeedKnots != nil && m.HeadingDeg != nil && fresh(m.VelocityTime) && *m.SpeedKnots <= 1500 {
			v := *m.SpeedKnots * 0.514444
			ve = v * math.Sin(*m.HeadingDeg*rad)
			vn = v * math.Cos(*m.HeadingDeg*rad)
		}
		if m.VerticalFPM != nil && fresh(m.VerticalTime) && math.Abs(float64(*m.VerticalFPM)) < 15000 {
			vu = float64(*m.VerticalFPM) * 0.00508
		}
		e += ve * t.Age
		n += vn * t.Age
		u += vu * t.Age
		t.Distance = math.Sqrt(e*e + n*n + u*u)
		t.Angles = angles(e+ve*s.LeadSeconds, n+vn*s.LeadSeconds, u+vu*s.LeadSeconds)
		if !(t.Elevation >= s.MinElevation && t.Elevation <= s.MaxElevation) {
			continue
		}
		candidates = append(candidates, t)
		if best.ICAO == "" || t.Distance < best.Distance || t.Distance == best.Distance && (t.ICAO == current || best.ICAO != current && t.ICAO < best.ICAO) {
			best = t
		}
	}
	for _, t := range candidates {
		if t.ICAO != best.ICAO && Separation(t.Angles, best.Angles) < 3 {
			return best, true
		}
	}
	return best, false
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
