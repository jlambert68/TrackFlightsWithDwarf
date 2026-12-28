package flight

import (
	"math"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/flight/adsb"
)

func TestPlaneSelection(t *testing.T) {
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	s := Site{MaxAge: 3, MaxElevation: 89}
	msg := func(id string, lat, lon float64, h int) adsb.Message {
		return adsb.Message{ICAO: id, Latitude: &lat, Longitude: &lon, AltitudeFeet: &h, PositionTime: now, AltitudeTime: now, LastSeen: now}
	}
	a, b := msg("A", 0.018, 0, 26247), msg("B", 0, 0.036, 3281)
	best, amb := s.Nearest([]adsb.Message{a, b}, now, "A")
	if best.ICAO != "B" || amb || math.Abs(best.Distance-4130) > 6 || best.Azimuth != 90 {
		t.Fatal(best)
	}
	b.AltitudeTime = now.Add(-4 * time.Second)
	best, _ = s.Nearest([]adsb.Message{a, b}, now, "B")
	if best.ICAO != "A" || best.Azimuth != 0 {
		t.Fatal(best)
	}
	a.PositionTime = now.Add(-4 * time.Second)
	if v, _ := s.Nearest([]adsb.Message{a, b}, now, ""); v.ICAO != "" {
		t.Fatal("callsign refreshed position")
	}
	a = msg("A", 0, 0.036, 3281)
	b = msg("B", 0, 0.036, 3281)
	if v, amb := s.Nearest([]adsb.Message{a, b}, now, "B"); v.ICAO != "B" || !amb {
		t.Fatal("tie or ambiguity", v)
	}
	b = msg("B", -0.01, 0, 3281)
	if v, _ := s.Nearest([]adsb.Message{a, b}, now, "A"); v.ICAO != "B" || v.Azimuth != 180 {
		t.Fatal("handoff", v)
	}
	v, h := 200., 270.
	b.HeadingDeg = &h
	b.SpeedKnots = &v
	b.VelocityTime = now
	s.LeadSeconds = 1
	if p, _ := s.Nearest([]adsb.Message{b}, now, ""); p.Azimuth <= 180 {
		t.Fatal("missing west lead", p)
	}
}
func TestPlaneClearPath(t *testing.T) {
	now := time.Date(2026, 3, 21, 9, 0, 0, 0, time.UTC)
	s := Site{MaxElevation: 89, MinElevation: 5}
	sun := s.sun(now)
	if sun.Elevation < 40 || sun.Elevation > 50 || s.ClearPath(Angles{40, 45}, Angles{140, 45}, now) {
		t.Fatal(sun)
	}
	if !s.ClearPath(Angles{359, 35}, Angles{1, 35}, now) || s.ClearPath(Angles{359, 35}, Angles{1, 1}, now) {
		t.Fatal("wrap or travel limits")
	}
}
