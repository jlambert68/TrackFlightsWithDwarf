package dwarf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestHomeMotors(t *testing.T) {
	for _, tc := range []struct{ name, order, wantErr string }{
		{"both", "21", ""}, {"pitch only", "2", ""}, {"rotation only", "1", ""}, {"ready", "", ""},
		{"unstable", "", "still changing"}, {"wrong axis", "", "expected motor"},
		{"failed", "2", "-14522"}, {"cancel", "2", "context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			finished := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var order string
				defer func() { finished <- order }()
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				homed := [3]bool{false, !strings.Contains(tc.order, "1"), !strings.Contains(tc.order, "2")}
				count := 0
				for {
					_, b, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					q := decodeMessage(b)
					id := q.int(5)
					axis := q.message(7).int(1)
					body := []byte{8, byte(axis)}
					switch id {
					case 16405:
						body = embedded([]byte{8, 1}, 2, embedded(nil, 1, nil))
						body = embedded(body, 6, []byte{34, 4, 8, 9, 32, 1, 74, 2, 8, 100})
						body = embedded(body, 8, []byte{10, 0})
					case 16404:
						body = []byte{16, 1}
					case motorPositionCommand:
						if !homed[axis] {
							// Observed -14520 reply with axis ID followed by signed int32 code.
							body = append(body, 16, 200, 142, 255, 255, 255, 255, 255, 255, 255, 1)
						} else {
							count++
							pos := []float64{0, 142.17, 11.9475}[axis]
							if tc.name == "unstable" && count > 4 {
								pos++
							}
							if tc.name == "wrong axis" {
								body[1] = 1
							}
							body = realNumber(body, 3, pos)
						}
					case motorHomeCommand:
						if q.message(7).int(2) != 1 || homed[axis] {
							t.Error("wrong direction or unnecessary reset")
						}
						order += string(rune('0' + axis))
						if tc.name == "cancel" {
							cancel()
							continue
						}
						if tc.name == "failed" {
							body = append(body, 16, 198, 142, 255, 255, 255, 255, 255, 255, 255, 1)
						} else {
							homed[axis] = true
						}
					case motorStopCommand:
						if tc.name != "cancel" || axis != 2 {
							t.Error("unexpected stop")
						}
						id = motorHomeCommand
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
			positions, err := d.HomeMotors(ctx, func(string) {})
			d.Close()
			if got := <-finished; got != tc.order {
				t.Fatalf("reset order %q, want %q", got, tc.order)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %s", err, tc.wantErr)
				}
				if tc.name == "cancel" && !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
				return
			}
			if err != nil || *positions.Rotation != 142.17 || *positions.Pitch != 11.9475 {
				t.Fatal(positions, err)
			}
		})
	}
}
