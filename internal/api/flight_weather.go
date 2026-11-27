package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jlambert/trackflights/internal/weather"
)

func (s *Server) flightWeather(w http.ResponseWriter, r *http.Request) {
	var at time.Time
	if raw := r.URL.Query().Get("at"); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil || parsed.IsZero() || parsed.After(time.Now()) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "A valid past replay time is required"})
			return
		}
		at = parsed
	}
	cfg := s.currentConfig().Flight
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	grid, err := s.weather.Lookup(ctx, cfg.Latitude, cfg.Longitude, cfg.WeatherGridSpacing(), at)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, grid)
	case errors.Is(err, context.Canceled):
		return
	case errors.Is(err, weather.ErrNoData):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, weather.ErrDecoder):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
	default:
		s.logger.Warn("SMHI weather unavailable", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "SMHI weather is temporarily unavailable"})
	}
}
