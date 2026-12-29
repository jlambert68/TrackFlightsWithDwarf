package api

import (
	"image"
	"testing"
)

func sceneTexture(x, y int) uint8 {
	u, v := (x+4096)/7, (y+4096)/11
	return uint8(10 + ((u*131 ^ v*73 ^ u*v*19) % 80))
}

func TestJoystickSceneShift(t *testing.T) {
	makeImage := func(dx, dy int, exposure bool) *image.Gray {
		img := image.NewGray(image.Rect(0, 0, 960, 540))
		for y := range 540 {
			for x := range 960 {
				v := sceneTexture(x-dx, y-dy)
				if exposure {
					v = 2*v + 12
				}
				img.Pix[y*960+x] = v
			}
		}
		return img
	}
	start := makeImage(0, 0, false)
	for _, test := range []struct {
		dx, dy     int
		horizontal bool
		expected   float64
		want       int
	}{
		{-98, 0, true, 97.6, -98}, {98, 1, true, 97.6, 98}, {0, 2, false, 2.44, 2},
		{0, -7, false, 6.4, -7}, {6, 0, true, 6.4, 6}, {0, 0, true, 6.4, 0},
		{0, 6, true, 6.4, 0}, {18, 0, true, 6.4, 0}, {1, 0, true, .2, 0},
	} {
		got := sceneShift(start, makeImage(test.dx, test.dy, true), test.horizontal, test.expected)
		if got != test.want {
			t.Errorf("%+v: got %d", test, got)
		}
	}
	if sceneShift(start, image.NewGray(start.Rect), true, 98) != 0 || previewLuma([]byte("bad")) != nil {
		t.Fatal("bad or blank frame accepted")
	}
	// One moving foreground object must not set the direction.
	moving := makeImage(0, 0, false)
	shifted := makeImage(6, 0, false)
	for row := 190; row < 310; row++ {
		i := row*960 + 410
		copy(moving.Pix[i:i+130], shifted.Pix[i:i+130])
	}
	if sceneShift(start, moving, true, 6.4) != 0 {
		t.Fatal("matched one moving object")
	}
	for i := range start.Pix {
		start.Pix[i] /= 32
		shifted.Pix[i] /= 32
	}
	if sceneShift(start, shifted, true, 6.4) != 0 {
		t.Fatal("matched near-black frames")
	}
}

func TestJoystickDirectionEvidence(t *testing.T) {
	var j joystickState
	j.recordShift(true, -.3, -7)
	j.recordShift(false, .3, -6)
	if j.AzSign != -1 || j.ElSign != -1 || j.Ask != "" {
		t.Fatal(j)
	}
	j.recordShift(true, .3, 0)
	if j.AzSign != -1 || j.Ask != "" {
		t.Fatal("weak evidence replaced sign", j)
	}
	j.recordShift(false, .3, 6)
	if j.ElSign != 0 || j.Ask != "vertical" || j.ShiftY != 0 {
		t.Fatal("contradiction should need review", j)
	}
}

func TestTelephotoKeepsWideDirections(t *testing.T) {
	for _, az := range []float64{-1, 1} {
		for _, el := range []float64{-1, 1} {
			j := joystickState{AzSign: az, ElSign: el, AzFromWide: true, ElFromWide: true, ShiftX: 7, ShiftY: -6}
			for _, step := range []struct {
				action string
				x, y   float64
			}{{"right", az, 0}, {"left", -az, 0}, {"up", 0, el}, {"down", 0, -el}} {
				c := joystickCommand{Action: step.action, Fine: true}
				x, y := j.direction(c)
				if !j.accepts(c) || x != step.x || y != step.y {
					t.Fatal(step, j, x, y)
				}
				// Dark or low-detail telephoto images give no reliable shift.
				j.recordShift(x != 0, (x+y)*.0075, 0)
				if j.Ask != "" || j.AzSign != az || j.ElSign != el || !j.AzFromWide || !j.ElFromWide {
					t.Fatal("lost verified direction on inconclusive frame", step, j)
				}
			}
			if j.ShiftX != 0 || j.ShiftY != 0 || !j.accepts(joystickCommand{Action: "save"}) {
				t.Fatal("incorrect telephoto evidence", j)
			}
			j.recordShift(true, az*.0075, -2)
			j.recordShift(false, el*.0075, 2)
			if !j.AzFromWide || !j.ElFromWide || j.Ask != "" {
				t.Fatal("matching evidence lost wide directions", j)
			}
			j.recordShift(false, el*.0075, -2)
			if j.Ask != "recheck" || j.ElSign != 0 || j.ElFromWide || !j.AzFromWide || !j.accepts(joystickCommand{Action: "check"}) {
				t.Fatal("contradiction should require wide recheck", j)
			}
			for _, action := range []string{"save", "up", "right", "shift-down", "reset", "center", "lift"} {
				if j.accepts(joystickCommand{Action: action}) {
					t.Fatal("unsafe after contradiction", action)
				}
			}
		}
	}
	var unknown joystickState
	unknown.recordShift(true, .3, 0)
	if unknown.Ask != "horizontal" {
		t.Fatal("unverified axis should still require evidence", unknown)
	}
}
