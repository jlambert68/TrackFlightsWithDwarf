package dwarf

import (
	"errors"
	"os"
	"testing"
)

func TestWideCameraNoStarsHardware(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_STARLESS_DWARF")
	if host == "" {
		t.Skip("requires a real DWARF with no visible stars")
	}
	c := NewClient(host)
	d, e := c.Connect(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	restore, e := d.AlignmentMode(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := restore(); err != nil {
			t.Error(err)
		}
	}()
	fix, e := d.SkyPosition(t.Context(), 0, 0, 0)
	if !errors.Is(e, ErrNoStars) {
		t.Fatal(fix, e)
	}
	t.Log(e)
}

func TestTeleCenter(t *testing.T) {
	m := decodeMessage([]byte{8, 156, 7, 16, 135, 4, 24, 125, 32, 69})
	x, y, e := teleCenter(m)
	if e != nil || x != 506.5 || y != 493.5 {
		t.Fatal(x, y, e)
	}
	if _, _, e = teleCenter(nil); e == nil {
		t.Fatal("missing rectangle accepted")
	}
}
