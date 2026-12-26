package dwarf

import (
	"context"
	"fmt"
	"math"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protowire"
)

// V3 DWARF 3 command IDs from the community protocol inventory and dwarfii_api.
// These queries do not start a capture, move a motor, or acquire the app lock.
const (
	deviceStateCommand   = 16405
	gyroAttitudeCommand  = 11049
	motorPositionCommand = 14011
)

type query struct {
	module, command uint64
	payload         []byte
	label           string
}

func (q query) packet() []byte {
	// DWARF 3 V3 wire profile 1.20, device ID 4. Message type 0 is request.
	var packet []byte
	for index, value := range []uint64{1, 20, 4, q.module, q.command} {
		packet = appendInt(packet, protowire.Number(index+1), value)
	}
	if len(q.payload) > 0 {
		packet = protowire.AppendBytes(protowire.AppendTag(packet, 7, protowire.BytesType), q.payload)
	}
	return protowire.AppendString(protowire.AppendTag(packet, 8, protowire.BytesType), "0000DAF3-0000-1000-8000-00805F9B34FB")
}

func appendInt(data []byte, field protowire.Number, value uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(data, field, protowire.VarintType), value)
}

func (c *Client) readDevice(ctx context.Context, cameraID int, snapshot *Snapshot) []string {
	conn, _, err := websocket.Dial(ctx, c.socketURL, &websocket.DialOptions{HTTPClient: c.http})
	if err != nil {
		return []string{"Device status: camera did not respond over WebSocket"}
	}
	defer conn.CloseNow()
	conn.SetReadLimit(128 << 10)
	queries := []query{
		{module: 14, command: deviceStateCommand, label: "Device status"},
		{module: 3, command: gyroAttitudeCommand, payload: appendInt(nil, 1, 250), label: "Gyro attitude"},
		{module: 6, command: motorPositionCommand, payload: appendInt(nil, 1, 1), label: "Rotation motor"},
		{module: 6, command: motorPositionCommand, payload: appendInt(nil, 1, 2), label: "Pitch motor"},
	}
	for _, request := range queries {
		if err := conn.Write(ctx, websocket.MessageBinary, request.packet()); err != nil {
			return []string{"Device status: could not send status queries"}
		}
	}
	replies := make(map[string]bool)
	failures := []string{}
	for len(replies) < len(queries) {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if kind != websocket.MessageBinary {
			continue
		}
		packet := decodeMessage(data)
		// DWARF 3 firmware using wire version 1.8 replies to these status
		// queries with type 3. Newer firmware also uses type 1.
		if typ := packet.int(6); typ != 1 && typ != 3 {
			continue
		}
		response := packet.message(7)
		if response == nil {
			continue
		}
		var label string
		var code int
		switch packet.int(5) {
		case deviceStateCommand:
			label, code = "Device status", response.int(7)
			if code == 0 {
				applyDeviceState(snapshot, response, cameraID)
			}
		case gyroAttitudeCommand:
			label, code = "Gyro attitude", response.int(1)
			if code == 0 {
				applyGyro(snapshot, response)
			}
		case motorPositionCommand:
			code = response.int(2)
			switch response.int(1) {
			case 1:
				label = "Rotation motor"
			case 2:
				label = "Pitch motor"
			default:
				continue
			}
			if code == 0 {
				if snapshot.MotorPositions == nil {
					snapshot.MotorPositions = &MotorPositions{}
				}
				if response.int(1) == 1 {
					snapshot.MotorPositions.Rotation = response.number(3)
				} else {
					snapshot.MotorPositions.Pitch = response.number(3)
				}
			}
		}
		if label != "" && !replies[label] {
			replies[label] = true
			if code == -14520 && packet.int(5) == motorPositionCommand {
				failures = append(failures, label+": motor has no position reference (code -14520)")
			} else if code != 0 {
				failures = append(failures, fmt.Sprintf("%s: device returned code %d", label, code))
			}
		}
	}
	for _, request := range queries {
		if !replies[request.label] {
			failures = append(failures, request.label+": no response")
		}
	}
	return failures
}

func applyDeviceState(snapshot *Snapshot, state message, cameraID int) {
	snapshot.ShootingMode = state.intField(1)
	if camera := state.message(protowire.Number(2 + cameraID)); camera != nil {
		snapshot.HorizontalFOVDeg = camera.number(3)
		snapshot.VerticalFOVDeg = camera.number(4)
		snapshot.Width, snapshot.Height = camera.intField(5), camera.intField(6)
		snapshot.CameraTemperature = camera.message(7).intField(1)
	}
	// Older firmware only reports a focus position for the telephoto lens.
	focusField := protowire.Number(4)
	if cameraID == 1 {
		focusField = 10
	}
	if focus := state.message(focusField).message(2); focus != nil {
		position := focus.int(1)
		snapshot.FocusPosition = &position
	}
	device := state.message(6)
	if battery := device.message(9); battery != nil {
		percentage := battery.int(1)
		snapshot.BatteryPercent = &percentage
	}
	if calibration := device.message(10); calibration != nil {
		pointing := Pointing{AzimuthDeg: calibration.number(1), ElevationDeg: calibration.number(2)}
		if pointing != (Pointing{}) {
			snapshot.LastCalibration = &pointing
		}
	}
}

func applyGyro(snapshot *Snapshot, response message) {
	gyro := Gyro{Roll: response.number(2), Pitch: response.number(3), Yaw: response.number(4)}
	if gyro != (Gyro{}) {
		snapshot.Gyro = &gyro
	}
	if azimuth := response.number(5); azimuth != nil && inRange(*azimuth, 0, 360) {
		snapshot.AzimuthDeg, snapshot.AzimuthSource = azimuth, "dwarf_gyro"
	}
	if elevation := response.number(6); elevation != nil && inRange(*elevation, -90, 90) {
		snapshot.ElevationDeg, snapshot.ElevationSource = elevation, "dwarf_gyro"
	}
}

type field struct {
	kind protowire.Type
	data []byte
}

type message map[protowire.Number]field

func decodeMessage(data []byte) message {
	fields := make(message)
	for len(data) > 0 {
		number, kind, tagSize := protowire.ConsumeTag(data)
		if tagSize < 0 {
			return nil
		}
		data = data[tagSize:]
		size := protowire.ConsumeFieldValue(number, kind, data)
		if size < 0 {
			return nil
		}
		fields[number] = field{kind, data[:size]}
		data = data[size:]
	}
	return fields
}

func (m message) intField(key protowire.Number) *int {
	f, ok := m[key]
	if !ok || f.kind != protowire.VarintType {
		return nil
	}
	value, _ := protowire.ConsumeVarint(f.data)
	result := int(int32(value))
	return &result
}

func (m message) int(key protowire.Number) int {
	if value := m.intField(key); value != nil {
		return *value
	}
	return 0
}

func (m message) number(key protowire.Number) *float64 {
	f, ok := m[key]
	if !ok || f.kind != protowire.Fixed64Type {
		return nil
	}
	bits, _ := protowire.ConsumeFixed64(f.data)
	value := math.Float64frombits(bits)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func (m message) message(key protowire.Number) message {
	f, ok := m[key]
	if !ok || f.kind != protowire.BytesType {
		return nil
	}
	data, _ := protowire.ConsumeBytes(f.data)
	return decodeMessage(data)
}
