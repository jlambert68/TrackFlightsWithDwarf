// Package weather samples SMHI's forecast and analysis grids for the flight map.
package weather

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	forecast   = "forecast"
	analysis   = "analysis"
	gridRadius = 3
	gridWidth  = 2*gridRadius + 1
)

var (
	ErrNoData  = errors.New("SMHI has no weather for this area and hour")
	ErrDecoder = errors.New("older SMHI replay weather requires GDAL (gdal-bin)")
)

type Grid struct {
	Source      string    `json:"source"`
	SpacingKM   int       `json:"spacingKm"`
	ValidAt     time.Time `json:"validAt"`
	RetrievedAt time.Time `json:"retrievedAt"`
	Center      int       `json:"center"`
	Cells       []Cell    `json:"cells"`
}

type Cell struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	*Conditions
}

type Conditions struct {
	TemperatureC *float64 `json:"temperatureC,omitempty"`
	WindMPS      *float64 `json:"windMps,omitempty"`
	VisibilityKM *float64 `json:"visibilityKm,omitempty"`
	CloudCover   *float64 `json:"cloudCover,omitempty"`
	CloudBaseM   *float64 `json:"cloudBaseM,omitempty"`
	CloudTopM    *float64 `json:"cloudTopM,omitempty"`
}

type Client struct {
	root         string
	forecastURL  string
	analysisURL  string
	archiveURL   string
	http         *http.Client
	now          func() time.Time
	pointSlots   chan struct{}
	archiveSlots chan struct{}
	mu           sync.Mutex
	pending      map[string]chan struct{}
}

func NewClient(root string) *Client {
	return &Client{
		root:         root,
		forecastURL:  "https://opendata-download-metfcst.smhi.se/api/category/snow1g/version/1",
		analysisURL:  "https://opendata-download-metanalys.smhi.se/api/category/mesan2g/version/3",
		archiveURL:   "https://opendata-download-grid-archive.smhi.se/data/9",
		http:         &http.Client{Timeout: 45 * time.Second},
		now:          time.Now,
		pointSlots:   make(chan struct{}, 8),
		archiveSlots: make(chan struct{}, 1),
		pending:      make(map[string]chan struct{}),
	}
}

func (c *Client) Lookup(ctx context.Context, lat, lon float64, spacing int, at time.Time) (Grid, error) {
	now := c.now().UTC()
	lat = math.Round(lat*1e5) / 1e5
	lon = math.Round(lon*1e5) / 1e5
	location := fmt.Sprintf("%.5f_%.5f_%dkm", lat, lon, spacing)
	result := Grid{Source: forecast, SpacingKM: spacing, RetrievedAt: now, Center: gridWidth * gridWidth / 2}
	path := filepath.Join(c.root, forecast, location+".json")
	if !at.IsZero() {
		at = at.UTC().Truncate(time.Hour)
		result.Source, result.ValidAt = analysis, at
		path = filepath.Join(c.root, analysis, location, at.Format("20060102T15")+".json")
	}
	unlock, err := c.lock(ctx, path)
	if err != nil {
		return Grid{}, err
	}
	defer unlock()

	cached := readGrid(path)
	if len(cached.Cells) > 0 && (result.Source == analysis || now.Sub(cached.RetrievedAt) < 15*time.Minute) {
		return cached, nil
	}

	result.Cells = sampleGrid(lat, lon, spacing)
	switch {
	case result.Source == forecast:
		result.ValidAt = now.Round(time.Hour)
		err = c.points(ctx, &result, c.forecastURL)
	case now.Sub(at) < 24*time.Hour:
		err = c.points(ctx, &result, c.analysisURL)
		if errors.Is(err, ErrNoData) && at.Before(now.Truncate(24*time.Hour)) {
			err = c.archive(ctx, &result)
		}
	default:
		err = c.archive(ctx, &result)
	}
	if err != nil {
		if result.Source == forecast && len(cached.Cells) > 0 && now.Sub(cached.RetrievedAt) < 2*time.Hour && ctx.Err() == nil {
			return cached, nil
		}
		return Grid{}, err
	}
	if ctx.Err() != nil {
		return Grid{}, ctx.Err()
	}
	if err := writeGrid(path, result); err != nil {
		return Grid{}, fmt.Errorf("save weather: %w", err)
	}
	return result, nil
}

// Coalesce requests for an hour/location while letting canceled requests leave the queue.
func (c *Client) lock(ctx context.Context, key string) (func(), error) {
	for {
		c.mu.Lock()
		done := c.pending[key]
		if done == nil {
			done = make(chan struct{})
			c.pending[key] = done
			c.mu.Unlock()
			return func() {
				c.mu.Lock()
				delete(c.pending, key)
				close(done)
				c.mu.Unlock()
			}, nil
		}
		c.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func sampleGrid(lat, lon float64, spacing int) []Cell {
	const earthRadiusKM = 6371.0088
	const radians = math.Pi / 180
	latitude, longitude := lat*radians, lon*radians
	cells := make([]Cell, 0, gridWidth*gridWidth)
	for row := gridRadius; row >= -gridRadius; row-- {
		for column := -gridRadius; column <= gridRadius; column++ {
			north, east := float64(row*spacing), float64(column*spacing)
			distance := math.Hypot(north, east) / earthRadiusKM
			bearing := math.Atan2(east, north)
			phi := math.Asin(math.Sin(latitude)*math.Cos(distance) + math.Cos(latitude)*math.Sin(distance)*math.Cos(bearing))
			lambda := longitude + math.Atan2(math.Sin(bearing)*math.Sin(distance)*math.Cos(latitude), math.Cos(distance)-math.Sin(latitude)*math.Sin(phi))
			cells = append(cells, Cell{Latitude: phi / radians, Longitude: math.Mod(lambda/radians+540, 360) - 180})
		}
	}
	return cells
}

type timeStep struct {
	Time time.Time          `json:"time"`
	Data map[string]float64 `json:"data"`
}

func (c *Client) points(ctx context.Context, result *Grid, endpoint string) error {
	isForecast := result.Source == forecast
	times := make([]time.Time, len(result.Cells))
	failures := make([]error, len(result.Cells))
	var workers sync.WaitGroup
	workerCount := cap(c.pointSlots)
	for worker := range workerCount {
		workers.Go(func() {
			for index := worker; index < len(result.Cells) && ctx.Err() == nil; index += workerCount {
				cell := &result.Cells[index]
				step, err := c.point(ctx, endpoint, *cell, result.ValidAt, isForecast)
				if err != nil {
					failures[index] = err
					continue
				}
				cell.Conditions = pointConditions(step.Data)
				times[index] = step.Time
			}
		})
	}
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}

	validAt := times[result.Center]
	if validAt.IsZero() {
		for _, step := range times {
			if !step.IsZero() {
				validAt = step
				break
			}
		}
	}
	if validAt.IsZero() {
		for _, err := range failures {
			if err != nil && !errors.Is(err, ErrNoData) {
				return err
			}
		}
		return ErrNoData
	}
	// A forecast run can roll over while the grid loads. Keep each grid at one valid time.
	for i, step := range times {
		if !step.Equal(validAt) {
			result.Cells[i].Conditions = nil
		}
	}
	result.ValidAt = validAt
	return nil
}

func (c *Client) point(ctx context.Context, endpoint string, cell Cell, at time.Time, forecast bool) (timeStep, error) {
	select {
	case c.pointSlots <- struct{}{}:
		defer func() { <-c.pointSlots }()
	case <-ctx.Done():
		return timeStep{}, ctx.Err()
	}

	address := fmt.Sprintf("%s/geotype/point/lon/%.5f/lat/%.5f/data.json", endpoint, cell.Longitude, cell.Latitude)
	if forecast {
		address += "?timeseries=3&parameters=air_temperature,wind_speed,visibility_in_air,cloud_area_fraction,cloud_base_altitude,cloud_top_altitude"
	}
	res, err := c.get(ctx, address)
	if err != nil {
		return timeStep{}, err
	}
	defer res.Body.Close()
	var response struct {
		TimeSeries []timeStep `json:"timeSeries"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&response); err != nil {
		return timeStep{}, err
	}
	var closest timeStep
	for _, step := range response.TimeSeries {
		if len(step.Data) == 0 || step.Time.IsZero() {
			continue
		}
		if step.Time.Equal(at) {
			return step, nil
		}
		if forecast && step.Time.Sub(at).Abs() <= 3*time.Hour &&
			(closest.Time.IsZero() || step.Time.Sub(at).Abs() < closest.Time.Sub(at).Abs()) {
			closest = step
		}
	}
	if closest.Time.IsZero() {
		return timeStep{}, ErrNoData
	}
	return closest, nil
}

func pointConditions(data map[string]float64) *Conditions {
	conditions := &Conditions{
		TemperatureC: value(data, "air_temperature", -100, 70),
		WindMPS:      value(data, "wind_speed", 0, 125),
		VisibilityKM: value(data, "visibility_in_air", 0, 1000),
		CloudCover:   value(data, "cloud_area_fraction", 0, 8),
		CloudBaseM:   value(data, "cloud_base_altitude", 0, 20000),
		CloudTopM:    value(data, "cloud_top_altitude", 0, 24000),
	}
	if conditions.CloudCover != nil {
		*conditions.CloudCover /= 8 // JSON endpoints report oktas.
	}
	return conditions
}

func value(data map[string]float64, key string, minValue, maxValue float64) *float64 {
	n, ok := data[key]
	if !ok || math.IsNaN(n) || n < minValue || n > maxValue || n == 9999 {
		return nil
	}
	return &n
}

func (c *Client) get(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	res.Body.Close()
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusNotFound {
		return nil, ErrNoData
	}
	return nil, fmt.Errorf("SMHI returned %s", res.Status)
}

func readGrid(path string) Grid {
	file, err := os.Open(path)
	if err != nil {
		return Grid{}
	}
	defer file.Close()
	var result Grid
	if json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&result) != nil || len(result.Cells) != gridWidth*gridWidth {
		return Grid{}
	}
	return result
}

func writeGrid(path string, result Grid) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".weather-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	err = errors.Join(encoder.Encode(result), file.Close())
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
