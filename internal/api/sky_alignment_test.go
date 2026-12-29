package api

import (
	"math"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

func TestFitSky(t *testing.T) {
	// Cross true north while the pitch motor has the opposite sign to elevation.
	points := [3]skySample{
		{157.3, 11.8, dwarf.SkyFix{Azimuth: 359.8, Elevation: 40, Matches: 11}},
		{157.9, 11.8, dwarf.SkyFix{Azimuth: 0.4, Elevation: 40.01, Matches: 13}},
		{157.9, 12.4, dwarf.SkyFix{Azimuth: 0.39, Elevation: 39.4, Matches: 14}},
	}
	fit, err := fitSky(points)
	if err != nil {
		t.Fatal(err)
	}
	if fit.AzScale != 1 || fit.ElScale != -1 || math.Abs(fit.AzOffset+157.5) > .01 || math.Abs(fit.ElOffset-51.8) > .01 || fit.Stars != 38 || fit.MaxError > .01 {
		t.Fatal(fit)
	}
	for _, change := range []func(*[3]skySample){
		func(s *[3]skySample) { s[1].fix.Azimuth = 3 },
		func(s *[3]skySample) { s[2].pitch = s[0].pitch },
		func(s *[3]skySample) { s[1].fix.Matches = 4 },
		func(s *[3]skySample) { s[2].fix.ResidualArcsec = 120 },
	} {
		modified := points
		change(&modified)
		if _, err := fitSky(modified); err == nil {
			t.Fatal("unreliable alignment accepted", modified)
		}
	}
}
func TestSkyAlignmentBinding(t *testing.T) {
	now := time.Now()
	site := flight.Site{Latitude: 59, Longitude: 18, Height: 25}
	a := &skyAlignment{Host: "camera", Latitude: 59, Longitude: 18, Height: 25, At: now}
	if !a.usable("camera", site, now) || a.usable("different", site, now) || a.usable("camera", site, now.Add(24*time.Hour)) {
		t.Fatal("invalid binding")
	}
	site.Latitude += .01
	if a.usable("camera", site, now) {
		t.Fatal("changed site retained alignment")
	}
}
func TestAlignmentGuards(t *testing.T) {
	s := newTestServer(t)
	for _, body := range []string{`{"AlignOnly":true}`, `{"AlignOnly":true,"Test":true,"TravelClear":true}`, `{"AlignOnly":true,"HomeOnly":true,"TravelClear":true}`} {
		if w := planeRequest(s, "start", body); w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
	if w := planeRequest(s, "start", `{"UseSky":true,"Confirmed":true,"MaxAge":3,"MaxElevation":80}`); w.Code != 409 {
		t.Fatal(w.Code)
	}
}
func TestAlignmentDarkness(t *testing.T) {
	day := time.Date(2026, 3, 21, 12, 0, 0, 0, time.UTC)
	s := flight.Site{}
	if s.DarkSky(day) || !s.DarkSky(day.Add(12*time.Hour)) {
		t.Fatal("incorrect darkness gate")
	}
}
