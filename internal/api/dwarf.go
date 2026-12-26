package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/jlambert/trackflights/internal/config"
	"github.com/jlambert/trackflights/internal/dwarf"
)

func (s *Server) dwarfSnapshot(w http.ResponseWriter, r *http.Request) {
	var pointing dwarf.Pointing
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := body.Decode(&pointing); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "Invalid DWARF pointing values.", http.StatusBadRequest)
		return
	}
	if err := pointing.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	camera := s.currentConfig().Dwarf
	if strings.TrimSpace(camera.Host) == "" {
		http.Error(w, "Enter the DWARF address in Settings first.", http.StatusBadRequest)
		return
	}
	snapshot := dwarf.NewClient(camera.Host).Read(r.Context(), camera.Camera)
	snapshot.ApplyManualPointing(pointing)
	if r.Context().Err() != nil {
		return
	}
	dir := filepath.Join(s.dataRoot, "dwarf-snapshots")
	filename := snapshot.CapturedAt.Format("2006-01-02T150405.000000000Z") + ".json"
	err := os.MkdirAll(dir, 0750)
	if err == nil {
		err = dwarf.WriteJSON(dir, filename, snapshot)
	}
	if err != nil {
		s.logger.Warn("could not save DWARF snapshot", "error", err)
		http.Error(w, "Could not save DWARF snapshot.", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Snapshot dwarf.Snapshot `json:"snapshot"`
		Filename string         `json:"filename"`
	}{snapshot, filename})
}

func dwarfRecordingSource(camera config.DwarfConfig, stream *url.URL, pointing dwarf.Pointing) *dwarf.Source {
	dwarfHost := strings.Trim(strings.TrimSpace(camera.Host), "[]")
	if dwarfHost == "" || !strings.EqualFold(stream.Hostname(), dwarfHost) {
		return nil
	}
	var lens string
	switch stream.Path {
	case "/ch0/stream0":
		lens = "tele"
	case "/ch1/stream0":
		lens = "wide"
	default:
		return nil
	}
	return &dwarf.Source{Host: dwarfHost, Lens: lens, Pointing: pointing}
}
