package flight

import (
	"errors"
	"math"
	"time"
)

// Landmark.Height is the altitude of the exact feature in the crosshair,
// using the same vertical datum as the camera. A waterline may be at 0 m.
type Landmark struct{ Latitude, Longitude, Height float64 }
type LandmarkView struct {
	Angles
	Distance float64
}

func (s Site) LandmarkView(p Landmark) (LandmarkView, error) {
	if !(math.Abs(s.Latitude) <= 90 && math.Abs(s.Longitude) <= 180 && s.Height >= -500 && s.Height <= 9000 &&
		math.Abs(p.Latitude) <= 90 && math.Abs(p.Longitude) <= 180 && p.Height >= -500 && p.Height <= 9000) {
		return LandmarkView{}, errors.New("check camera and landmark coordinates and heights")
	}
	// ECEF -> local east/north/up includes the drop below the tangent
	// plane, even for equal heights. Do not apply aircraft elevation limits.
	e, n, u := s.relative(p.Latitude, p.Longitude, p.Height)
	horizontal := math.Hypot(e, n)
	if horizontal < 1 {
		return LandmarkView{}, errors.New("landmark has no reliable horizontal bearing from this site")
	}
	return LandmarkView{Angles: angles(e, n, u), Distance: math.Hypot(horizontal, u)}, nil
}

func (s Site) LandmarkClear(a Angles, now time.Time) bool {
	return Separation(a, s.sun(now)) > 35
}

// LiftClear allows a supervised vertical departure from a low reference.
// The regular aircraft slew guard stays unchanged.
func (s Site) LiftClear(a Angles, now time.Time) bool {
	return s.EntryDirection(a, now) == 1
}

// EntryDirection permits a vertical approach from either side of the tracking
// band. Only this approach may extend the configured limits. Keep the same
// distance, band width and Sun checks as a supervised landmark lift.
func (s Site) EntryDirection(a Angles, now time.Time) float64 {
	if a.Elevation < -5 || a.Elevation > 90 || s.MaxElevation-s.MinElevation < 1 {
		return 0
	}
	edge := min(max(a.Elevation, s.MinElevation), s.MaxElevation)
	if edge == a.Elevation || math.Abs(edge-a.Elevation) > 20 {
		return 0
	}
	direction := math.Copysign(1, edge-a.Elevation)
	s.MinElevation = min(a.Elevation, s.MinElevation)
	s.MaxElevation = max(a.Elevation, s.MaxElevation)
	if !s.ClearPath(a, Angles{a.Azimuth, edge + direction}, now) {
		return 0
	}
	return direction
}

// CenterOffset computes the change from the current optical axis to the
// selected ray. Coordinates are fractions of the uncropped preview.
func (v LandmarkView) CenterOffset(x, y, widthDeg, heightDeg float64) (Angles, bool) {
	if !(x >= 0 && x <= 1 && y >= 0 && y <= 1 && widthDeg > 0 && heightDeg > 0) {
		return Angles{}, false
	}
	ray := Sighting{Right: (2*x - 1) * math.Tan(widthDeg*rad/2), Up: (1 - 2*y) * math.Tan(heightDeg*rad/2)}
	return v.rayOffset(ray, 2, 1.1)
}

// WideOffset uses offsets in telephoto frame widths and heights from the
// registered optical center, with positive y down in the preview.
func (v LandmarkView) WideOffset(x, y, widthDeg, heightDeg float64) (Angles, bool) {
	if !(widthDeg > 0 && heightDeg > 0) {
		return Angles{}, false
	}
	ray := Sighting{Right: 2 * x * math.Tan(widthDeg*rad/2), Up: -2 * y * math.Tan(heightDeg*rad/2)}
	return v.rayOffset(ray, 26, 15)
}

func (v LandmarkView) rayOffset(ray Sighting, maxAz, maxEl float64) (Angles, bool) {
	center := ray.center(v.Angles)
	d := Angles{math.Remainder(v.Azimuth-center.Azimuth, 360), v.Elevation - center.Elevation}
	return d, math.Abs(d.Azimuth) <= maxAz && math.Abs(d.Elevation) <= maxEl
}

// LandmarkRouteClear checks the two actual legs (rotation then pitch).
// A ground reference may lie below the plane tracking elevation limits.
func (s Site) LandmarkRouteClear(target, delta Angles, now time.Time) bool {
	start := Angles{target.Azimuth - delta.Azimuth, target.Elevation - delta.Elevation}
	if math.Abs(start.Elevation) > 90 {
		return false
	}
	for i := 0; i <= int(math.Abs(delta.Azimuth)); i++ {
		if !s.LandmarkClear(Angles{start.Azimuth + math.Copysign(float64(i), delta.Azimuth), start.Elevation}, now) {
			return false
		}
	}
	for i := 0; i <= int(math.Abs(delta.Elevation)); i++ {
		if !s.LandmarkClear(Angles{target.Azimuth, start.Elevation + math.Copysign(float64(i), delta.Elevation)}, now) {
			return false
		}
	}
	return s.LandmarkClear(target, now)
}
