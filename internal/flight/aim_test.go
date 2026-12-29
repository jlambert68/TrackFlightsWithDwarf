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
	p, _ := s.Nearest([]adsb.Message{b}, now, "")
	// Westward motion is perpendicular to the current southward bearing.
	wantRange := math.Hypot(p.Distance, v*.514444*s.LeadSeconds)
	if p.Azimuth <= 180 || math.Abs(p.AimDistance-wantRange) > .001 || !p.ValidUntil.Equal(now.Add(3*time.Second)) {
		t.Fatal("incorrect westward aim point or expiry", p)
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

func TestTargetOrderAndExclusions(t *testing.T) {
	now := time.Now()
	site := Site{MinElevation: 10, MaxElevation: 80, MaxAge: 3}
	msg := func(id string, lat, lon float64) adsb.Message {
		feet := 3281
		return adsb.Message{ICAO: id, Latitude: &lat, Longitude: &lon, PositionTime: now, AltitudeFeet: &feet, AltitudeTime: now}
	}
	stale, ground, missing := msg("stale", .01, 0), msg("ground", .01, 0), msg("missing", .01, 0)
	stale.PositionTime = now.Add(-4 * time.Second)
	ground.TypeCode = 5
	missing.AltitudeFeet = nil
	items := []adsb.Message{msg("far", .03, 0), stale, ground, msg("near", 0, .01), missing,
		msg("low", .2, 0), msg("high", .0001, 0), {ICAO: "no-fix"}}
	best, ambiguous, rows := site.RankTargets(items, now, "far")
	if ambiguous || best.ICAO != "near" || len(rows) != len(items) || rows[0].Rank != 1 || rows[0].ICAO != "near" || rows[1].Rank != 2 || rows[1].ICAO != "far" {
		t.Fatal(best, rows)
	}
	for i, row := range rows {
		if i >= 2 && row.Rank != 0 || i != 0 && row.Reason == "" {
			t.Fatal(row)
		}
	}
	items = append(items, msg("close", 0, .01))
	best, ambiguous, rows = site.RankTargets(items, now, "near")
	if !ambiguous || best.ICAO != "near" || rows[1].ICAO != "close" || rows[0].Reason == "" || rows[1].Reason == "" || rows[2].Rank != 3 {
		t.Fatal(best, rows)
	}
}
