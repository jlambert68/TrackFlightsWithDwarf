package dwarf

import (
	"os"
	"testing"
)

// Supervised only. Both axes must be free to travel to their limits.
func TestMotorHomingHardware(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_HOME_MOTORS")
	if host == "" {
		t.Skip("set TRACKFLIGHTS_TEST_HOME_MOTORS to the supervised camera host")
	}
	ctx := t.Context()
	d, err := NewClient(host).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i := 0; i < 2; i++ {
		m, err := d.HomeMotors(ctx, func(s string) {
			t.Log(s)
			if i > 0 && (s == "Homing pitch" || s == "Homing rotation") {
				t.Error("unexpected second reset")
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Log("verified rotation", *m.Rotation, "pitch", *m.Pitch)
	}
}
