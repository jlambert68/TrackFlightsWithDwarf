package api

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/jlambert/trackflights/internal/flight"
)

// A draft keeps both locations even when its motor calibration is no longer
// valid. Loaded calibrations are dormant until the operator explicitly opts in.
type savedPosition struct {
	Host           string
	Camera, Target flight.Landmark
	Fit            *skyAlignment `json:",omitempty"`
}

func positionInputs(host string, req planeSettings) savedPosition {
	return savedPosition{Host: host, Camera: flight.Landmark{Latitude: req.Latitude, Longitude: req.Longitude, Height: req.Height}, Target: *req.Landmark}
}

// Called only after the camera session finished cleanly, with planes.mu held.
func (s *Server) acceptAlignment(a *skyAlignment) error {
	s.planes.state.Alignment = a
	s.planes.state.State = "True north and elevation aligned"
	if a.Landmark == nil {
		return nil
	}
	return s.storePositioning(savedPosition{
		Host: a.Host, Camera: flight.Landmark{Latitude: a.Latitude, Longitude: a.Longitude, Height: a.Height},
		Target: *a.Landmark, Fit: a,
	})
}

func (p savedPosition) site() flight.Site {
	return flight.Site{Latitude: p.Camera.Latitude, Longitude: p.Camera.Longitude, Height: p.Camera.Height}
}

func (p savedPosition) reusable(host string, now time.Time) bool {
	a := p.Fit
	return p.Host == host && a.usable(host, p.site(), now) && a.Landmark != nil && *a.Landmark == p.Target &&
		math.Abs(a.AzScale) == 1 && math.Abs(a.ElScale) == 1 && math.Abs(a.AzOffset) <= 180 && math.Abs(a.ElOffset) <= 450
}

func (s *Server) positioningFile() string {
	return filepath.Join(s.dataRoot, "config", "dwarf-positioning.json")
}

func (s *Server) loadPositioning() {
	b, err := os.ReadFile(s.positioningFile())
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var saved savedPosition
	if err != nil || json.Unmarshal(b, &saved) != nil || saved.Host == "" {
		s.logger.Warn("Could not load DWARF positioning")
		return
	}
	if _, err := saved.site().LandmarkView(saved.Target); err != nil {
		s.logger.Warn("Ignoring invalid DWARF positioning", "error", err)
		return
	}
	s.planes.saved = &saved
}

// Caller holds planes.mu. Replace the file atomically, and never mutate a
// published record while a status response is being encoded.
func (s *Server) storePositioning(saved savedPosition) error {
	file := s.positioningFile()
	if err := os.MkdirAll(filepath.Dir(file), 0750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".positioning-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(saved)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), file); err != nil {
		return err
	}
	s.planes.saved = &saved
	return nil
}

func (s *Server) forgetMotorFit() error {
	if saved := s.planes.saved; saved != nil && saved.Fit != nil {
		draft := *saved
		draft.Fit = nil
		return s.storePositioning(draft)
	}
	return nil
}

func (s *Server) choosePositioning(w http.ResponseWriter, r *http.Request) {
	if !planeAction(w, r) {
		return
	}
	var req struct {
		At     time.Time
		Choice string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil || req.At.IsZero() ||
		(req.Choice != "reuse" && req.Choice != "new") {
		http.Error(w, "Choose saved or new positioning.", 400)
		return
	}
	p := &s.planes
	p.mu.Lock()
	defer p.mu.Unlock()
	host := s.currentConfig().Dwarf.Host
	saved := p.saved
	if p.state.Running || saved == nil || saved.Host != host || saved.Fit == nil || !saved.Fit.At.Equal(req.At) {
		http.Error(w, "Positioning changed or camera busy. Review the current settings.", 409)
		return
	}
	if req.Choice == "reuse" {
		if !saved.reusable(host, time.Now()) {
			http.Error(w, "Saved positioning expired or invalid. Position the camera again.", 409)
			return
		}
		p.state = planeState{Alignment: saved.Fit, State: "Saved landmark alignment restored"}
	} else {
		if err := s.forgetMotorFit(); err != nil {
			http.Error(w, "Could not reset saved positioning.", 500)
			return
		}
		p.state = planeState{State: "Ready for new positioning"}
	}
	v := p.state
	v.SavedPosition = p.saved
	v.CanReuse = p.saved.reusable(host, time.Now())
	writeJSON(w, 200, v)
}
