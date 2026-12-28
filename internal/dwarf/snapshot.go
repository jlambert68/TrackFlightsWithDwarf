// Package dwarf reads DWARF 3 video-mode telemetry over the local device APIs.
package dwarf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Pointing struct {
	AzimuthDeg   *float64 `json:"azimuth_deg,omitempty"`
	ElevationDeg *float64 `json:"elevation_deg,omitempty"`
}

func (p Pointing) Validate() error {
	if p.AzimuthDeg != nil && !inRange(*p.AzimuthDeg, 0, 360) {
		return errors.New("azimuth must be between 0 and 360 degrees")
	}
	if p.ElevationDeg != nil && !inRange(*p.ElevationDeg, -90, 90) {
		return errors.New("elevation must be between -90 and 90 degrees")
	}
	return nil
}

type Snapshot struct {
	CapturedAt       time.Time `json:"captured_at"`
	Lens             string    `json:"lens"`
	ExposureMS       *float64  `json:"exposure_ms,omitempty"`
	ExposurePresetMS *float64  `json:"exposure_preset_ms,omitempty"`
	ExposureMode     string    `json:"exposure_mode,omitempty"`
	Gain             *float64  `json:"gain,omitempty"`
	GainPreset       *float64  `json:"gain_preset,omitempty"`
	GainMode         string    `json:"gain_mode,omitempty"`
	FocusPosition    *int      `json:"focus_position,omitempty"`
	Pointing
	AzimuthSource     string          `json:"azimuth_source,omitempty"`
	ElevationSource   string          `json:"elevation_source,omitempty"`
	LastCalibration   *Pointing       `json:"last_calibration,omitempty"`
	Gyro              *Gyro           `json:"gyro,omitempty"`
	MotorPositions    *MotorPositions `json:"motor_positions,omitempty"`
	BatteryPercent    *int            `json:"battery_percent,omitempty"`
	CameraTemperature *int            `json:"camera_temperature_c,omitempty"`
	Width             *int            `json:"width,omitempty"`
	Height            *int            `json:"height,omitempty"`
	HorizontalFOVDeg  *float64        `json:"horizontal_fov_deg,omitempty"`
	VerticalFOVDeg    *float64        `json:"vertical_fov_deg,omitempty"`
	ShootingMode      *int            `json:"shooting_mode_id,omitempty"`
	Settings          []Setting       `json:"camera_settings,omitempty"`
	Errors            []string        `json:"errors,omitempty"`
}

type Setting struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
	Label string          `json:"label,omitempty"`
	Mode  *int            `json:"mode,omitempty"`
}

type Gyro struct {
	Roll  *float64 `json:"roll_deg,omitempty"`
	Pitch *float64 `json:"pitch_deg,omitempty"`
	Yaw   *float64 `json:"yaw_deg,omitempty"`
}

type MotorPositions struct {
	Rotation *float64 `json:"rotation,omitempty"`
	Pitch    *float64 `json:"pitch,omitempty"`
}

func (s *Snapshot) ApplyManualPointing(p Pointing) {
	if p.AzimuthDeg != nil {
		s.AzimuthDeg = p.AzimuthDeg
		s.AzimuthSource = "manual"
	}
	if p.ElevationDeg != nil {
		s.ElevationDeg = p.ElevationDeg
		s.ElevationSource = "manual"
	}
}

func inRange(value, min, max float64) bool {
	return value >= min && value <= max
}

type Client struct {
	httpURL   string
	socketURL string
	http      *http.Client
}

func NewClient(host string) *Client {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	return &Client{
		httpURL:   "http://" + net.JoinHostPort(host, "8082"),
		socketURL: "ws://" + net.JoinHostPort(host, "9900"),
		http: &http.Client{
			Transport:     &http.Transport{IdleConnTimeout: 15 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Read returns the fields the active device made available and reports errors
// separately so a failure in one endpoint does not discard other measurements.
func (c *Client) Read(ctx context.Context, lens string) Snapshot {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result := Snapshot{CapturedAt: time.Now().UTC(), Lens: lens}
	cameraID := 0
	if lens == "wide" {
		cameraID = 1
	}
	type cameraResult struct {
		catalog cameraCatalog
		err     error
	}
	camera := make(chan cameraResult, 1)
	go func() {
		catalog, err := c.cameraSettings(ctx, cameraID)
		camera <- cameraResult{catalog, err}
	}()
	// Keep time for the mode-specific catalog even when a gyro query
	// goes unanswered. Auto Capture has its own telephoto exposure setting.
	deviceCtx, stop := context.WithTimeout(ctx, 2*time.Second)
	result.Errors = c.readDevice(deviceCtx, cameraID, &result)
	stop()
	settings := <-camera
	if result.ShootingMode != nil && *result.ShootingMode == 6 {
		settings.catalog, settings.err = c.modeSettings(ctx, cameraID, 6)
	}
	if settings.err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("Video settings: %v", settings.err))
	} else {
		settings.catalog.apply(&result)
	}
	return result
}

// The normal-mode catalog includes the selected settings for the Video
// technique (4) and the option labels needed to decode exposure indices.
type cameraCatalog struct {
	Special map[string]cameraParameter `json:"specialParams"`
	General []cameraParameter          `json:"generalParams"`
}

type cameraParameter struct {
	ID      uint64            `json:"paramId"`
	Name    string            `json:"name"`
	Current json.RawMessage   `json:"currentValue"`
	Mode    *int              `json:"currentMode"`
	Values  []json.RawMessage `json:"values"`
}

func (c *Client) cameraSettings(ctx context.Context, cameraID int) (cameraCatalog, error) {
	return c.modeSettings(ctx, cameraID, 1)
}
func (c *Client) modeSettings(ctx context.Context, cameraID, mode int) (cameraCatalog, error) {
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, c.httpURL+"/shootingMode/getParamAndSetting", strings.NewReader(fmt.Sprintf(`{"modeId":%d}`, mode)))
	if err != nil {
		return cameraCatalog{}, err
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(httpRequest)
	if err != nil {
		return cameraCatalog{}, errors.New("camera did not respond")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return cameraCatalog{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var reply struct {
		Code int `json:"code"`
		Data struct {
			ModeID  *int `json:"modeId"`
			Cameras []struct {
				ID int `json:"cameraId"`
				cameraCatalog
			} `json:"cameraParams"`
			Techniques []struct {
				ID int `json:"cameraId"`
				cameraCatalog
			} `json:"shootingTechSettings"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&reply); err != nil {
		return cameraCatalog{}, errors.New("invalid camera settings response")
	}
	if reply.Code != 0 {
		return cameraCatalog{}, fmt.Errorf("device returned code %d", reply.Code)
	}
	if reply.Data.ModeID != nil && *reply.Data.ModeID != mode {
		return cameraCatalog{}, errors.New("camera returned a different shooting mode")
	}
	for _, camera := range reply.Data.Cameras {
		if camera.ID == cameraID {
			for _, technique := range reply.Data.Techniques {
				if technique.ID == cameraID || technique.ID == 15 {
					camera.General = append(camera.General, technique.General...)
				}
			}
			return camera.cameraCatalog, nil
		}
	}
	return cameraCatalog{}, errors.New("requested lens is not in the settings response")
}

func (catalog cameraCatalog) apply(snapshot *Snapshot) {
	for _, key := range slices.Sorted(maps.Keys(catalog.Special)) {
		param := catalog.Special[key]
		setting, ok := param.setting(key)
		if !ok {
			continue
		}
		snapshot.Settings = append(snapshot.Settings, setting)
		switch key {
		case "exp", "exposure":
			snapshot.ExposureMode = modeName(param.Mode)
			if seconds, ok := exposureSeconds(setting.Label); ok {
				ms := seconds * 1000
				if snapshot.ExposureMode == "Manual" {
					snapshot.ExposureMS = &ms
				} else {
					snapshot.ExposurePresetMS = &ms
				}
			}
		case "gain":
			snapshot.GainMode = modeName(param.Mode)
			var gain float64
			if setting.Label != "" {
				gain, ok = parseNumber(setting.Label)
			} else {
				ok = json.Unmarshal(setting.Value, &gain) == nil
			}
			if ok && inRange(gain, 0, 100000) {
				if snapshot.GainMode == "Auto" {
					snapshot.GainPreset = &gain
				} else {
					snapshot.Gain = &gain
				}
			}
		}
	}
	for _, param := range catalog.General {
		if setting, ok := param.setting(""); ok {
			snapshot.Settings = append(snapshot.Settings, setting)
		}
	}
}

func (p cameraParameter) setting(key string) (Setting, bool) {
	if len(p.Current) == 0 || bytes.Equal(p.Current, []byte("null")) {
		return Setting{}, false
	}
	name := p.Name
	if name == "" {
		name = key
	}
	setting := Setting{Name: name, Value: p.Current, Mode: p.Mode}
	for _, value := range p.Values {
		// Firmware uses plain numbers for settings such as gain, and labeled
		// options for settings such as indexed exposure times.
		if len(value) == 0 || value[0] != '{' {
			continue
		}
		var option struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		}
		if json.Unmarshal(value, &option) == nil && bytes.Equal(option.Value, p.Current) {
			setting.Label = option.Name
			break
		}
	}
	return setting, name != ""
}

func modeName(mode *int) string {
	if mode == nil {
		return ""
	}
	switch *mode {
	case 0:
		return "Auto"
	case 1:
		return "Manual"
	default:
		return ""
	}
}

func parseNumber(text string) (float64, bool) {
	number, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	return number, err == nil && !math.IsNaN(number) && !math.IsInf(number, 0)
}

func exposureSeconds(label string) (float64, bool) {
	label = strings.TrimSpace(strings.ToLower(label))
	label = strings.TrimSuffix(strings.TrimSuffix(label, "sec"), "s")
	numerator, denominator, fraction := strings.Cut(label, "/")
	seconds, ok := parseNumber(numerator)
	if fraction {
		divisor, valid := parseNumber(denominator)
		if !valid || divisor <= 0 {
			return 0, false
		}
		seconds /= divisor
	}
	return seconds, ok && inRange(seconds, 0.000001, 600)
}
