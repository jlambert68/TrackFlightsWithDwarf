package api

import (
	"context"
	"errors"
	"math"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/config"
	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
)

// Supervised only. The real mount steps out and back on each axis after
// any requested lift. The landmark is simulated. Direction prompts fail the test.
// The temporary application has no connection to the user's alignment.
func TestJoystickBrowserHardware(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_JOYSTICK_MOVE")
	if host == "" {
		t.Skip("requires a supervised DWARF with referenced motors and clear travel")
	}
	levelSetting := os.Getenv("TRACKFLIGHTS_TEST_LEVEL_PITCH")
	missing := false
	read := func(before bool) (float64, float64, int) {
		d, err := dwarf.NewClient(host).Connect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		a, e, err := d.Motors(t.Context())
		if before && levelSetting != "" && errors.Is(err, dwarf.ErrUnreferenced) {
			missing = true
			t.Log("Missing motor reference. Testing automatic calibration in the wide preview.")
			return 0, 0, d.Mode
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("rotation %.5f, pitch %.5f, mode %d", a, e, d.Mode)
		return a, e, d.Mode
	}
	a, e, mode := read(true)
	s := newTestServer(t)
	s.config.Dwarf.Host = host
	server := httptest.NewServer(s.Handler())
	defer server.Close()
	testMode := "hardware"
	if os.Getenv("TRACKFLIGHTS_TEST_FINE_AXIS") == "rotation" {
		testMode = "compare"
	}
	if os.Getenv("TRACKFLIGHTS_TEST_CENTER") == "1" {
		testMode = "center"
	}
	if os.Getenv("TRACKFLIGHTS_TEST_WIDE_CLICK") == "1" {
		testMode = "wide"
	}
	switch os.Getenv("TRACKFLIGHTS_TEST_DIRECTIONS") {
	case "1":
		testMode = "directions"
	case "tele":
		testMode = "directions-tele"
	case "fine":
		testMode = "fine-tele"
	}
	if levelSetting != "" {
		level, err := strconv.ParseFloat(levelSetting, 64)
		if err != nil || !(level > 0 && level <= 90 && (missing || (level >= e-.002 && level-e <= 75))) {
			t.Fatal("requires a verified level pitch within 75 degrees above the starting pose", e)
		}
		s.config.Dwarf.Horizontal = &config.HorizontalReference{Host: host, Pitch: level}
		if testMode != "fine-tele" {
			testMode = "level"
		}
		e = level
	}
	err := exerciseJoystickPage(t, s, server.URL, testMode)
	b, f, afterMode := read(false)
	s.planes.mu.Lock()
	state := s.planes.state
	s.planes.mu.Unlock()
	if state.Joystick == nil || !state.Joystick.RotationChecked {
		t.Fatal("base clearance not verified", state.Error, err)
	}
	shift := state.Joystick.RotationShift
	if (shift != 0 && math.Abs(math.Abs(shift)-3) > .002) || (!missing && math.Abs(a+shift-b) > .025) || math.Abs(e-f) > .025 || mode != afterMode {
		t.Errorf("camera did not finish at expected pose and mode")
	}
	if err != nil {
		t.Fatal(err)
	}
	if state.VerifiedMotors == nil || state.VerifiedMotors.Rotation == nil || math.Abs(*state.VerifiedMotors.Rotation+shift-b) > .025 {
		t.Fatal("automatic reference verification missing or incorrect")
	}
	fit := state.Alignment
	if testMode == "fine-tele" && (state.Joystick.Wide || !state.Joystick.AzFromWide || !state.Joystick.ElFromWide ||
		state.Joystick.Ask != "" || math.Abs(*state.VerifiedMotors.Rotation+shift-b) > .002 || math.Abs(e-f) > .002) {
		t.Fatal("fine telephoto lost the wide directions or did not return to the original pose")
	}
	if testMode == "directions" || testMode == "directions-tele" || testMode == "fine-tele" || testMode == "level" {
		if state.Running || state.Recording || state.Error != "" || fit != nil {
			t.Fatal("direction test did not stop cleanly")
		}
		return
	}
	if state.Running || state.Error != "" || state.Recording || fit == nil || fit.Landmark == nil {
		t.Fatalf("missing landmark alignment: %+v", state)
	}
	site := flight.Site{Latitude: fit.Latitude, Longitude: fit.Longitude, Height: fit.Height}
	view, err := site.LandmarkView(*fit.Landmark)
	if err != nil || math.Abs(view.Distance-8000) > 30 || math.Abs(math.Remainder(fit.AzScale*b+fit.AzOffset-view.Azimuth, 360)) > .025 || math.Abs(fit.ElScale*f+fit.ElOffset-view.Elevation) > .025 {
		t.Fatal("incorrect simulated landmark", view, fit, err)
	}
	t.Logf("simulated distance %.2f m, bearing %.5f°, elevation %.5f°", view.Distance, view.Azimuth, view.Elevation)
}

func exerciseJoystickPage(t *testing.T, s *Server, url, mode string) error {
	t.Helper()
	timeout := 110 * time.Second
	if mode == "level" || mode == "fine-tele" {
		timeout = 300 * time.Second
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", filepath.Join("..", "..", "scripts", "joystick-hardware-test.mjs"), url, t.TempDir(), mode)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	cleanup, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	if shutdownErr := s.jobs.Shutdown(cleanup); shutdownErr != nil {
		t.Fatal(shutdownErr)
	}
	return err
}
