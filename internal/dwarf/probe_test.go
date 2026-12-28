package dwarf

import (
	"context"
	"os"
	"testing"
	"time"
)

// Explicit hardware smoke test. Does not issue joystick or manual recording commands.
func TestAirplaneHardware(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_DWARF")
	if host == "" {
		t.Skip("set TRACKFLIGHTS_TEST_DWARF to a supervised DWARF 3 host")
	}
	ctx := context.Background()
	client := NewClient(host)
	album, err := client.Album(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("telephoto movies", len(album.Files))
	d, err := client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err = d.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if err = d.Arm(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if err = d.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if err = d.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	if err = d.End(ctx); err != nil {
		t.Fatal(err)
	}
}
