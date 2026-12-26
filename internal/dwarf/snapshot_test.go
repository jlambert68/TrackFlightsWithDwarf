package dwarf

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protowire"
)

func embedded(data []byte, key protowire.Number, fields []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(data, key, protowire.BytesType), fields)
}

func realNumber(data []byte, key protowire.Number, value float64) []byte {
	return protowire.AppendFixed64(protowire.AppendTag(data, key, protowire.Fixed64Type), math.Float64bits(value))
}

func TestReadVideoSnapshot(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /shootingMode/getParamAndSetting", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ModeID int `json:"modeId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ModeID != 1 {
			http.Error(w, "unexpected mode", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"code":0,"data":{"modeId":1,"cameraParams":[{"cameraId":0,
			"specialParams":{"exp":{"currentMode":1,"currentValue":21,"values":[{"name":"1/2000","value":21}]},
			"gain":{"currentMode":1,"currentValue":0,"values":[0,1]}},"generalParams":[{"name":"Filter","currentValue":0,"values":[{"name":"VIS","value":0}]}]}],
			"shootingTechSettings":[{"cameraId":15,"generalParams":[{"name":"videoFormat","currentValue":0,"values":[0]}]}]}}`)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		for range 4 {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				t.Error(err)
				return
			}
			req := decodeMessage(data)
			var payload []byte
			var replyType uint64 = 1
			switch req.int(5) {
			case deviceStateCommand:
				replyType = 3
				focus := embedded(nil, 2, appendInt(nil, 1, 580))
				payload = embedded(nil, 4, focus)
				battery := embedded(nil, 9, appendInt(nil, 1, 70))
				calibration := realNumber(realNumber(nil, 1, 12), 2, 15)
				payload = embedded(payload, 6, embedded(battery, 10, calibration))
			case gyroAttitudeCommand:
				payload = realNumber(realNumber(nil, 5, 245), 6, 80)
			case motorPositionCommand:
				id := uint64(req.message(7).int(1))
				payload = realNumber(appendInt(nil, 1, id), 3, 10*float64(id))
			default:
				t.Errorf("unexpected DWARF command %d", req.int(5))
				return
			}
			packet := embedded(appendInt(appendInt(nil, 5, uint64(req.int(5))), 6, replyType), 7, payload)
			if err := conn.Write(r.Context(), websocket.MessageBinary, packet); err != nil {
				t.Error(err)
				return
			}
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client := Client{httpURL: server.URL, socketURL: strings.Replace(server.URL, "http:", "ws:", 1), http: server.Client()}
	snapshot := client.Read(context.Background(), "tele")
	if len(snapshot.Errors) != 0 || snapshot.CapturedAt.IsZero() ||
		snapshot.ExposureMS == nil || *snapshot.ExposureMS != .5 || snapshot.Gain == nil || *snapshot.Gain != 0 ||
		snapshot.FocusPosition == nil || *snapshot.FocusPosition != 580 || snapshot.BatteryPercent == nil || *snapshot.BatteryPercent != 70 ||
		snapshot.AzimuthDeg == nil || *snapshot.AzimuthDeg != 245 || snapshot.ElevationDeg == nil || *snapshot.ElevationDeg != 80 ||
		snapshot.LastCalibration == nil || *snapshot.LastCalibration.AzimuthDeg != 12 || snapshot.MotorPositions == nil ||
		len(snapshot.Settings) != 4 || snapshot.Settings[2].Label != "VIS" || snapshot.Settings[3].Name != "videoFormat" {
		t.Fatalf("unexpected DWARF snapshot: %+v", snapshot)
	}
}

func TestSaveEventUsesReadingsFromItsOwnTimeRange(t *testing.T) {
	event := t.TempDir()
	start := time.Date(2026, 12, 15, 13, 30, 0, 0, time.UTC)
	end := start.Add(9 * time.Second)
	if err := WriteJSON(event, "event.json", map[string]time.Time{"started_at": start, "ended_at": end}); err != nil {
		t.Fatal(err)
	}
	recorder := &Recording{}
	recorder.add(Snapshot{CapturedAt: start.Add(-time.Second), Lens: "tele"})
	recorder.BeginEvent()
	recorder.add(Snapshot{CapturedAt: start.Add(4 * time.Second), Lens: "tele"})
	recorder.add(Snapshot{CapturedAt: end.Add(time.Second), Lens: "tele"})
	if err := recorder.SaveEvent(event, Source{Lens: "tele"}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(event, RecordingFile))
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Samples         []Snapshot
		PrecedingSample *Snapshot `json:"preceding_sample"`
	}
	if err := json.Unmarshal(body, &saved); err != nil || len(saved.Samples) != 1 ||
		!saved.Samples[0].CapturedAt.Equal(start.Add(4*time.Second)) || saved.PrecedingSample != nil {
		t.Fatalf("wrong event samples: %s (%v)", body, err)
	}
	shortStart := start.Add(5 * time.Second)
	if err := WriteJSON(event, "event.json", map[string]time.Time{"started_at": shortStart, "ended_at": end}); err != nil {
		t.Fatal(err)
	}
	if err := recorder.SaveEvent(event, Source{Lens: "tele"}); err != nil {
		t.Fatal(err)
	}
	body, err = os.ReadFile(filepath.Join(event, RecordingFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &saved); err != nil || len(saved.Samples) != 0 ||
		saved.PrecedingSample == nil || !saved.PrecedingSample.CapturedAt.Equal(shortStart.Add(-time.Second)) {
		t.Fatalf("wrong preceding sample: %s (%v)", body, err)
	}
}

func TestAutoSettingsStayPresets(t *testing.T) {
	var catalog cameraCatalog
	if err := json.Unmarshal([]byte(`{"specialParams":{
		"exp":{"currentMode":0,"currentValue":72,"values":[{"name":"1/40 s","value":72}]},
		"gain":{"currentMode":0,"currentValue":15}
	}}`), &catalog); err != nil {
		t.Fatal(err)
	}
	snapshot := Snapshot{}
	catalog.apply(&snapshot)
	if snapshot.ExposureMS != nil || snapshot.Gain != nil || snapshot.ExposurePresetMS == nil ||
		*snapshot.ExposurePresetMS != 25 || snapshot.GainPreset == nil || *snapshot.GainPreset != 15 {
		t.Fatalf("auto-mode settings must not be reported as measured exposure or gain: %+v", snapshot)
	}
}
