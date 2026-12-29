package flight

import (
	"math"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/flight/adsb"
)

func TestPredictionReceiverReplay(t *testing.T) {
	// Local 4CADB7 frames from 2026-10-11. Withhold velocity and the next
	// position to check the history-only forecast against an independent fix.
	feed := NewService(Receiver{Latitude: 59.3, Longitude: 18})
	start := time.Date(2026, 10, 11, 14, 36, 55, 0, time.UTC)
	last := start.Add(1833 * time.Millisecond)
	next := last.Add(3146 * time.Millisecond)
	if _, err := feed.ConsumeLineAt("8D4CADB7583BE6BABCE45FF168F2", start); err != nil {
		t.Fatal(err)
	}
	fix, err := feed.ConsumeLineAt("8D4CADB7583BD6BB18E44B1391EF", last)
	if err != nil || fix.Latitude == nil {
		t.Fatal(fix, err)
	}
	site := Site{Latitude: 59.3, Longitude: 18, MaxElevation: 89, MaxAge: 3, PredictionSeconds: 10, LeadSeconds: .5}
	aim, ambiguous, _ := feed.CameraTargets(site, next.Add(-500*time.Millisecond), "")
	p := aim.Prediction
	if ambiguous || p == nil || p.Source != "Position history" || !aim.CanCapture(last.Add(2*time.Second)) ||
		aim.CanCapture(next) || aim.Latitude != *fix.Latitude || aim.Longitude != *fix.Longitude || len(feed.trails[fix.ICAO]) != 2 {
		t.Fatal(aim, p)
	}
	search, _, _ := feed.CameraTargets(site, next, "")
	if !search.SearchOnly || search.CanCapture(next) || !search.ValidUntil.Equal(last.Add(10*time.Second)) {
		t.Fatal(search)
	}
	actual, err := feed.ConsumeLineAt("8D4CADB7583B9363C6FDAF5B4F34", next)
	if err != nil || !actual.PositionTime.Equal(next) {
		t.Fatal(actual, err)
	}
	miss := distanceMeters(p.Latitude, p.Longitude, *actual.Latitude, *actual.Longitude)
	oldMiss := distanceMeters(*fix.Latitude, *fix.Longitude, *actual.Latitude, *actual.Longitude)
	t.Logf("3.146 s forecast %.1f° %.1f kt, horizontal miss %.1f m, last fix miss %.1f m", p.TrackDeg, p.SpeedKnots, miss, oldMiss)
	if miss > 50 || oldMiss < 350 {
		t.Fatal("inaccurate history forecast")
	}
	refreshed, _, _ := feed.CameraTargets(site, next, "")
	if !refreshed.CanCapture(next) || refreshed.Age != 0 {
		t.Fatal(refreshed)
	}
}

func TestPredictionMotionAndExpiry(t *testing.T) {
	fix := time.Now().UTC()
	now := fix.Add(2 * time.Second)
	lat, lon, alt := 0.02, 179.999, 1000
	speed, heading, climb := 200., 90., 1000
	m := adsb.Message{ICAO: "A", Latitude: &lat, Longitude: &lon, PositionTime: fix, GeometricMeters: &alt, GeometricTime: fix.Add(time.Second),
		SpeedKnots: &speed, HeadingDeg: &heading, VelocityTime: fix, VerticalFPM: &climb, VerticalTime: fix}
	site := Site{Longitude: lon, MaxAge: 3, MaxElevation: 89, LeadSeconds: .5, PredictionSeconds: 10}
	trail := []TrackPoint{{Latitude: lat - .002, Longitude: lon, Timestamp: fix.Add(-2 * time.Second)}}
	aim, reason := site.evaluate(m, trail, now)
	p := aim.Prediction
	if reason != "" || p == nil || p.Source != "ADS-B" || p.TrackDeg != 90 || p.Longitude >= -179.99 || p.Seconds != 2.5 ||
		math.Abs(p.Height-1007.62) > .001 || aim.AimDistance <= aim.Distance || !aim.CanCapture(now) {
		t.Fatal(reason, aim, p)
	}
	e, n, u := site.relative(p.Latitude, p.Longitude, p.Height)
	if aim.Angles != angles(e, n, u) || aim.AimDistance != math.Sqrt(e*e+n*n+u*u) {
		t.Fatal("camera and prediction disagree")
	}
	gap := fix.Add(5 * time.Second)
	old, reason := site.evaluate(m, nil, gap)
	if reason != "" || !old.SearchOnly || old.CanCapture(gap) || old.Prediction.Source != "ADS-B" {
		t.Fatal(old, reason)
	}
	other := m
	far := .04
	other.ICAO, other.Latitude, other.PositionTime, other.GeometricTime = "B", &far, gap, gap
	best, amb, rows := site.RankTargets([]adsb.Message{m, other}, gap, "A")
	if best.ICAO != "B" || amb || rows[1].Distance >= best.Distance || !rows[1].SearchOnly || rows[1].Reason == "" {
		t.Fatal(best, rows)
	}
	for _, limit := range []float64{0, 4} {
		site.PredictionSeconds = limit
		if t1, _ := site.Nearest([]adsb.Message{m}, gap, ""); t1.ICAO != "" {
			t.Fatal("search outlived configured age", t1)
		}
	}
	site.PredictionSeconds = 10
	m.VelocityTime = fix.Add(11 * time.Second)
	if tgt, _ := site.Nearest([]adsb.Message{m}, m.VelocityTime, ""); tgt.ICAO != "" {
		t.Fatal("velocity renewed a stale fix", tgt)
	}
	m.VelocityTime = fix
	m.GeometricTime = fix.Add(-2 * time.Second)
	if tgt, _ := site.Nearest([]adsb.Message{m}, now, ""); !tgt.SearchOnly || tgt.CanCapture(now) {
		t.Fatal("older altitude allowed recording", tgt)
	}
	m.SpeedKnots = nil
	for _, history := range [][]TrackPoint{nil, {{Timestamp: fix.Add(time.Second)}}, {{Timestamp: fix.Add(-11 * time.Second)}},
		{{Latitude: lat + 1, Longitude: lon, Timestamp: fix.Add(-time.Second)}}} {
		if _, reason := site.evaluate(m, history, gap); reason == "" {
			t.Fatal("accepted unreliable prediction", history)
		}
	}
}
