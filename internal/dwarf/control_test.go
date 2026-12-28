package dwarf

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Reproduce the observed type-3 replies, asynchronous Airplane activation,
// and mode-6 exposure catalog. The two lock/record cycles are simulated.
func TestControlHandoff(t *testing.T) {
	var manual atomic.Bool
	var stops atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /shootingMode/getParamAndSetting", func(w http.ResponseWriter, r *http.Request) {
		mode := 0
		if manual.Load() {
			mode = 1
		}
		fmt.Fprintf(w, `{"code":0,"data":{"modeId":6,"cameraParams":[{"cameraId":0,"specialParams":{"exp":{"paramId":432627039204278273,"currentMode":%d,"currentValue":51,"values":[{"name":"1/200","value":51}]}}}]}}`, mode)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		armed := false
		reply := func(id, typ int, b []byte) {
			p := appendInt(appendInt(nil, 5, uint64(id)), 6, uint64(typ))
			_ = conn.Write(r.Context(), websocket.MessageBinary, embedded(p, 7, b))
		}
		for {
			_, b, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			q := decodeMessage(b)
			id := q.int(5)
			var body []byte
			switch id {
			case 16405:
				var active []byte
				if armed {
					active = embedded(nil, 8, []byte{8, 3, 16, 6})
				}
				body = embedded([]byte{8, 6}, 2, embedded(nil, 1, active))
				body = embedded(body, 6, []byte{34, 4, 8, 9, 32, 1, 74, 2, 8, 100})
				body = embedded(body, 8, []byte{10, 0})
			case 16404, 16402:
				body = []byte{16, 6}
			case 16700:
				if hex.EncodeToString(q[7].data) != "0e08818080808080c0800610011833" {
					t.Error("wrong exposure packet")
				}
				manual.Store(true)
				body = []byte{8, 1}
			case 14802:
				if q.message(7).int(1) != 6 || armed {
					t.Error("invalid arming")
				}
				armed = true
				reply(15231, 2, []byte{8, 2, 16, 6})
				reply(15275, 2, []byte{8, 1})
				continue
			case 14803:
				if !armed {
					t.Error("duplicate stop")
				}
				armed = false
				stops.Add(1)
				reply(15275, 2, nil)
			case 14007, 14008:
				if armed {
					t.Error("motion during detection")
				}
			case 11049:
				body = realNumber(realNumber(nil, 5, 45), 6, 20)
			default:
				t.Errorf("unexpected command %d", id)
			}
			reply(id, 3, body)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := &Client{httpURL: srv.URL, socketURL: "ws" + strings.TrimPrefix(srv.URL, "http"), http: srv.Client()}
	ctx := t.Context()
	d, err := client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Verify(ctx) == nil {
		t.Fatal("accepted Auto preset")
	}
	if err = d.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = d.Step(ctx, 2, 1); err != nil {
			t.Fatal(err)
		}
		if a, e, err := d.Pointing(ctx); err != nil || a != 45 || e != 20 {
			t.Fatal(a, e, err)
		}
		if err = d.Arm(ctx); err != nil || !d.Locked || !d.Recording {
			t.Fatal(err)
		}
		if d.Step(ctx, 3, 1) == nil {
			t.Fatal("slew while armed")
		}
		if err = d.End(ctx); err != nil || !d.Recorded || d.Recording {
			t.Fatal(err)
		}
	}
	if stops.Load() != 2 {
		t.Fatal(stops.Load())
	}
}
func TestAlbumIdentity(t *testing.T) {
	now := time.Now()
	old := Media{Path: "old", Modified: now.Unix()}
	fresh := Media{Path: "new", Modified: now.Add(time.Hour).Unix()}
	before := Album{Files: []Media{old}, Offset: time.Hour}
	after := Album{Files: []Media{old, fresh, fresh, {Path: "late", Modified: now.Add(2 * time.Hour).Unix()}}}
	files := after.NewFiles(before, now, now.Add(time.Minute))
	if len(files) != 1 || files[0] != fresh {
		t.Fatal(files)
	}
	if err := VerifyFile(t.Context(), t.TempDir()+"/missing", 100); err == nil {
		t.Fatal("accepted missing recording")
	}
}
