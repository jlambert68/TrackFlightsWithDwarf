package flight

import (
	"math"
	"testing"
	"time"
)

func TestLandmarkRouteClear(t *testing.T) {
	site := Site{}
	at := time.Date(2026, 3, 20, 6, 0, 0, 0, time.UTC)
	sun := site.sun(at)
	// Both ends are clear, but the turn between rotation and pitch is not.
	goal := Angles{sun.Azimuth, sun.Elevation - 40}
	start := Angles{sun.Azimuth - 26, sun.Elevation - 30}
	if !site.LandmarkClear(goal, at) || !site.LandmarkClear(start, at) ||
		site.LandmarkRouteClear(goal, Angles{26, -10}, at) ||
		!site.LandmarkRouteClear(goal, Angles{26, 10}, at) {
		t.Fatal("unexpected Sun clearance along wide move", sun)
	}
}

func TestWideOffsetLimits(t *testing.T) {
	v := LandmarkView{}
	for _, xy := range [][2]float64{{10, 0}, {0, -10}, {math.NaN(), 0}} {
		if d, ok := v.WideOffset(xy[0], xy[1], 2.95, 1.66); ok {
			t.Fatal("accepted excessive wide correction", d)
		}
	}
}

func TestCenterOffset(t *testing.T) {
	for _, az := range []float64{0, 180, 359.9} {
		for _, el := range []float64{-.1, 0, 20} {
			v := LandmarkView{Angles: Angles{az, el}}
			for _, xy := range [][2]float64{{0, 0}, {.5, .5}, {1, 1}, {.2, .9}} {
				x, y := xy[0], xy[1]
				d, ok := v.CenterOffset(x, y, 2.95, 1.66)
				if !ok {
					t.Fatal(az, el, xy)
				}
				// Forward project the landmark in the inferred starting camera pose.
				sa, ca := math.Sincos(d.Azimuth * rad)
				se, ce := math.Sincos(el * rad)
				sp, cp := math.Sincos((el - d.Elevation) * rad)
				z := ce*ca*cp + se*sp
				px := .5 + .5*ce*sa/z/math.Tan(2.95*rad/2)
				py := .5 - .5*(se*cp-ce*ca*sp)/z/math.Tan(1.66*rad/2)
				if math.Abs(px-x) > 1e-10 || math.Abs(py-y) > 1e-10 {
					t.Fatal(xy, d, px, py)
				}
			}
		}
	}
	v := LandmarkView{Angles: Angles{0, 89}}
	if _, ok := v.CenterOffset(1, .5, 2.95, 1.66); ok {
		t.Fatal("near-zenith slew accepted")
	}
}
