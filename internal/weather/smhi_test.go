package weather

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLookupCachesForecastAndExactHistoricalHourSeparately(t *testing.T) {
	now := time.Date(2026, 11, 27, 9, 12, 0, 0, time.UTC)
	hour := now.Truncate(time.Hour)
	previous := hour.Add(-time.Hour)
	client := NewClient(t.TempDir())
	client.now = func() time.Time { return now }
	var forecasts, analyses atomic.Int32
	client.http.Transport = fixtureTransport(func(req *http.Request) (*http.Response, error) {
		var series string
		switch req.URL.Host {
		case "opendata-download-metfcst.smhi.se":
			forecasts.Add(1)
			series = fmt.Sprintf(`{"time":%q,"data":{"air_temperature":3,"cloud_area_fraction":4,"cloud_base_altitude":9999}}`, hour.Format(time.RFC3339))
		case "opendata-download-metanalys.smhi.se":
			analyses.Add(1)
			series = fmt.Sprintf(`{"time":%q,"data":{"air_temperature":2}},{"time":%q,"data":{"air_temperature":-2,"cloud_area_fraction":2,"cloud_base_altitude":0}}`, hour.Format(time.RFC3339), previous.Format(time.RFC3339))
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"timeSeries":[` + series + `]}`))}, nil
	})

	live, err := client.Lookup(t.Context(), 59.32332, 18.48035, 10, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	center := live.Cells[live.Center]
	if live.Source != forecast || !live.ValidAt.Equal(hour) || *center.TemperatureC != 3 || *center.CloudCover != 0.5 || center.CloudBaseM != nil {
		t.Fatalf("wrong forecast: %v, %+v", live.ValidAt, center.Conditions)
	}
	replay, err := client.Lookup(t.Context(), 59.32332, 18.48035, 10, previous.Add(42*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	center = replay.Cells[replay.Center]
	if replay.Source != analysis || !replay.ValidAt.Equal(previous) || *center.TemperatureC != -2 || *center.CloudCover != 0.25 || *center.CloudBaseM != 0 {
		t.Fatalf("wrong analysis: %v, %+v", replay.ValidAt, center.Conditions)
	}

	// A fresh client must be able to load both grids from JSON while SMHI is offline.
	cached := NewClient(client.root)
	cached.now = client.now
	cached.http.Transport = fixtureTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unexpected uncached request")
	})
	for _, at := range []time.Time{{}, previous} {
		got, err := cached.Lookup(t.Context(), 59.32332, 18.48035, 10, at)
		if err != nil || len(got.Cells) != 49 {
			t.Fatalf("cached grid for %v: %d cells, %v", at, len(got.Cells), err)
		}
	}
	if forecasts.Load() != 49 || analyses.Load() != 49 {
		t.Fatalf("upstream requests: forecast %d, analysis %d", forecasts.Load(), analyses.Load())
	}

	_, err = client.Lookup(t.Context(), 59.32332, 18.48035, 10, previous.Add(-time.Hour))
	if !errors.Is(err, ErrNoData) {
		t.Fatalf("missing historical hour was replaced: %v", err)
	}
}

func TestSampleGridHasConfiguredSpacing(t *testing.T) {
	const lat, lon = 59.32332, 18.48035
	for _, spacing := range []int{5, 10, 25} {
		cells := sampleGrid(lat, lon, spacing)
		center := cells[len(cells)/2]
		if math.Abs(center.Latitude-lat) > 1e-8 || math.Abs(center.Longitude-lon) > 1e-8 {
			t.Fatalf("grid misplaced: %+v", center)
		}
		north := cells[len(cells)/2-gridWidth]
		km := (north.Latitude - center.Latitude) * math.Pi / 180 * 6371.0088
		if math.Abs(km-float64(spacing)) > 1e-6 {
			t.Fatalf("spacing %d km produced %f km", spacing, km)
		}
	}
}

func TestMissingValuesAreOmittedFromJSON(t *testing.T) {
	data, err := json.Marshal(pointConditions(map[string]float64{
		"cloud_area_fraction": 0, "cloud_base_altitude": 9999, "visibility_in_air": 9999,
	}))
	if err != nil || string(data) != `{"cloudCover":0}` {
		t.Fatalf("clear-sky JSON %s: %v", data, err)
	}
}
