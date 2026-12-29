package dwarf

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Supervised, referenced mount only. Return each axis before trying the other.
func TestFineStepHardware(t *testing.T) {
	host := os.Getenv("TRACKFLIGHTS_TEST_FINE_MOVE")
	if host == "" {
		t.Skip("requires a supervised DWARF")
	}
	ctx := t.Context()
	d, err := NewClient(host).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	restore, err := d.AlignmentMode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := restore(); err != nil {
			t.Error(err)
		}
	}()
	a, e, err := d.Motors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("start %.5f %.5f", a, e)
	for _, axis := range []int{1, 2} {
		for _, dir := range []int{1, -1} {
			before, err := d.axisPosition(ctx, axis)
			if err != nil {
				t.Fatal(err)
			}
			moveErr := d.FineMove(ctx, axis, dir, before)
			time.Sleep(300 * time.Millisecond)
			x, y, err := d.Motors(ctx)
			t.Logf("axis %d dir %d: %.5f %.5f", axis, dir, x, y)
			if err != nil || moveErr != nil {
				t.Fatal(err, moveErr)
			}
			da, de := 0., 0.
			if dir == 1 {
				if axis == 1 {
					da = FineStepDegrees
				} else {
					de = FineStepDegrees
				}
			}
			if math.Abs(x-a-da) > .002 || math.Abs(y-e-de) > .002 {
				t.Fatal("unexpected movement")
			}
		}
	}
}

func TestFineStepGuard(t *testing.T) {
	for _, tc := range []struct {
		name      string
		axis, dir int
		want      string
	}{
		{"rotation", 1, -1, ""},
		{"pitch", 2, 1, ""},
		{"click positive", 1, 8, ""},
		{"click negative", 2, -8, ""},
		{"too far", 1, 9, "invalid fine"},
		{"too far negative", 2, -9, "invalid fine"},
		{"changed", 2, 1, "motor reference changed"},
		{"overshoot", 1, 1, "move reached"},
		{"cancel", 2, -1, "context canceled"},
		{"rejected", 2, 1, "returned"},
		{"base warning", 1, 1, "rotation limit"},
		{"base hit", 1, -1, "rotation limit"},
		{"pitch hit", 2, 1, "returned -14519"},
		{"base timeout", 1, 1, "returned -14512"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			finished := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var motion string
				defer func() { finished <- motion }()
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				position := 15.
				if tc.name == "changed" {
					position += .0075
				}
				for {
					_, b, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					q := decodeMessage(b)
					id := q.int(5)
					req := q.message(7)
					axis := req.int(1)
					if id != deviceStateCommand && axis != tc.axis {
						t.Errorf("wrong axis %d", axis)
					}
					body := []byte{8, byte(axis)}
					switch id {
					case deviceStateCommand:
						body = embedded([]byte{8, 6}, 2, embedded(nil, 1, nil))
						body = embedded(body, 6, []byte{34, 4, 8, 9, 32, 1, 74, 2, 8, 100})
						body = embedded(body, 8, []byte{10, 0})
					case motorPositionCommand:
						body = realNumber(body, 3, position)
					case motorRunToCommand:
						motion += "move"
						target, speed := req.number(2), req.number(3)
						if target == nil || *target != 15+float64(tc.dir)*.0075 || speed == nil || *speed != .1 || req.int(5) != 5 {
							t.Error("wrong position command")
							return
						}
						position = *target
						switch tc.name {
						case "overshoot":
							position = 15.3
						case "cancel":
							cancel()
							continue
						case "rejected":
							body = appendInt(body, 2, 42)
						case "base warning", "base hit", "pitch hit", "base timeout":
							code := map[string]int{"base warning": -14518, "base hit": -14519, "pitch hit": -14519, "base timeout": -14512}[tc.name]
							body = appendInt(body, 2, uint64(code))
						}
					case motorStopCommand:
						motion += "stop"
						if tc.name != "cancel" {
							continue
						}
						id = motorRunToCommand
					default:
						t.Errorf("unexpected command %d", id)
						return
					}
					packet := embedded(appendInt(appendInt(nil, 5, uint64(id)), 6, 3), 7, body)
					if conn.Write(r.Context(), websocket.MessageBinary, packet) != nil {
						return
					}
				}
			}))
			defer server.Close()
			client := &Client{socketURL: "ws" + strings.TrimPrefix(server.URL, "http"), http: server.Client()}
			d, err := client.Connect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			err = d.FineMove(ctx, tc.axis, tc.dir, 15)
			d.Close()
			if (err == ErrRotationLimit) != (tc.want == "rotation limit") {
				t.Fatal("incorrect limit classification", err)
			}
			motion := <-finished
			if tc.want == "" {
				if err != nil || motion != "move" {
					t.Fatal(motion, err)
				}
			} else {
				wantMotion := "movestop"
				if tc.name == "changed" || strings.HasPrefix(tc.name, "too far") {
					wantMotion = ""
				}
				if err == nil || !strings.Contains(err.Error(), tc.want) || motion != wantMotion {
					t.Fatal(motion, err)
				}
			}
		})
	}
}
