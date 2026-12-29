package api

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/flight"
	"github.com/jlambert/trackflights/internal/sdr"
)

func TestFitDay(t *testing.T) {
	start, end := dayPose{50, 20}, dayPose{50.9, 20.9}
	passes := [3]flight.AircraftMatch{
		{ICAO: "A", Angles: flight.Angles{Azimuth: 359.9, Elevation: 43}},
		{ICAO: "B", Angles: flight.Angles{Azimuth: .1, Elevation: 43.1}},
		{ICAO: "C", Angles: flight.Angles{Azimuth: .92, Elevation: 42.1}},
	}
	fit, err := fitDay(start, end, passes)
	if err != nil || fit.AzScale != 1 || fit.ElScale != -1 || math.Abs(fit.AzOffset+50) > .001 || math.Abs(fit.ElOffset-63.05) > .001 || len(fit.Aircraft) != 3 {
		t.Fatal(fit, err)
	}
	if _, err := fitDay(start, start, passes); err == nil {
		t.Fatal("no movement accepted")
	}
	for _, edit := range []func(*[3]flight.AircraftMatch){
		func(p *[3]flight.AircraftMatch) { p[1].ICAO = "A" },
		func(p *[3]flight.AircraftMatch) { p[2].ICAO = "B" },
		func(p *[3]flight.AircraftMatch) { p[1].Azimuth = 1 },
		func(p *[3]flight.AircraftMatch) { p[2].Elevation = 43 },
		func(p *[3]flight.AircraftMatch) { p[2].Azimuth = 0 },
	} {
		bad := passes
		edit(&bad)
		if _, err := fitDay(start, end, bad); err == nil {
			t.Fatal("inconsistent alignment accepted", bad)
		}
	}
}
func TestDayGuards(t *testing.T) {
	s := planeSettings{DayAlign: true, Confirmed: true, TravelClear: true, Site: flight.Site{Latitude: 50, MaxElevation: 80, MaxAge: 3}}
	day := time.Date(2026, 3, 21, 12, 0, 0, 0, time.UTC)
	north := flight.Angles{Elevation: 40}
	if !s.valid() || !s.DayClear(north, day) || s.DayClear(north, day.Add(12*time.Hour)) || s.DayClear(flight.Angles{Azimuth: 180, Elevation: 40}, day) {
		t.Fatal("day or Sun guard")
	}
	for _, change := range []func(*planeSettings){
		func(s *planeSettings) { s.Confirmed = false },
		func(s *planeSettings) { s.TravelClear = false },
		func(s *planeSettings) { s.AlignOnly = true },
		func(s *planeSettings) { s.HomeOnly = true },
		func(s *planeSettings) { s.Test = true },
		func(s *planeSettings) { s.UseSky = true },
		func(s *planeSettings) { s.VideoLag = 3 },
	} {
		bad := s
		change(&bad)
		if bad.valid() {
			t.Fatal("bad settings accepted", bad)
		}
	}
}

func TestDayLocalSDR(t *testing.T) {
	s := newTestServer(t)
	site := flight.Site{Latitude: 52.14, Longitude: 3.92, MaxAge: 3, MaxElevation: 89}
	s.planes.feed = flight.NewService(flight.Receiver{Latitude: site.Latitude, Longitude: site.Longitude})
	s.planes.day = &flight.DayMatcher{Site: site}
	now := time.Now().UTC()
	// One local batch carries a TC19 height correction and an airborne position.
	data, err := json.Marshal([]sdr.Frame{
		{Frame: "8D40621D994409940838174550B1", Received: now.Add(-time.Second)},
		{Frame: "8D40621D58C382D690C8AC2863A7", Received: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/sdr/frames", bytes.NewReader(data))
	req.Header.Set("X-SDR-Signal", "receiving")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, ok, n := s.planes.day.Match(nil, now)
	if n != 1 || ok {
		t.Fatal("expected one SDR candidate and no optical solution", n, ok)
	}
	target, _ := site.Nearest(s.planes.feed.Snapshot(), now, "")
	if target.ICAO != "40621D" || target.PressureAltitude || math.Abs(target.Height-38550*.3048) > .01 {
		t.Fatal(target)
	}
}
