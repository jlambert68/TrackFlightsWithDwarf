package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const trackingNamesFile = "track_names.json"
const sampleTrackingNamesFile = "sample-event.json"

// trackingNames uses the old tracker's per-event JSON format. Sample names
// live under the data root so the bundled fixture is never modified.
func (s *Server) trackingNames(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id {
		http.NotFound(w, r)
		return
	}
	rootPath, relativeID := s.trackingEventRoot(id)
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	event, err := root.OpenRoot(relativeID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer event.Close()
	f, err := event.Open("event.json")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	info, err := f.Stat()
	f.Close()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}

	namesDir := event
	if id == sampleEventID {
		path := filepath.Join(s.dataRoot, "tracking-names")
		if err := os.MkdirAll(path, 0750); err != nil {
			http.Error(w, "cannot open names", 500)
			return
		}
		namesDir, err = os.OpenRoot(path)
		if err != nil {
			http.Error(w, "cannot open names", 500)
			return
		}
		defer namesDir.Close()
	}
	nameFile := trackingNamesFile
	if id == sampleEventID {
		nameFile = sampleTrackingNamesFile
	}
	s.tracking.namesMu.Lock()
	defer s.tracking.namesMu.Unlock()
	names, err := readTrackingNames(namesDir, nameFile)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, names)
		return
	}
	track, err := strconv.Atoi(r.PathValue("track"))
	if err != nil || track < 1 || track > 1000000000 {
		http.Error(w, "invalid track", 400)
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || len(input.Name) > 256 {
		http.Error(w, "invalid name", 400)
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	key := strconv.Itoa(track)
	if input.Name == "" {
		delete(names, key)
	} else {
		names[key] = input.Name
	}
	data, err := json.MarshalIndent(names, "", "  ")
	if err != nil {
		http.Error(w, "cannot save name", 500)
		return
	}
	if err := writeTrackingJSON(namesDir, nameFile, data); err != nil {
		http.Error(w, "cannot save name", 500)
		return
	}
	writeJSON(w, 200, names)
}

func readTrackingNames(root *os.Root, name string) (map[string]string, error) {
	names := map[string]string{}
	file, err := root.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, errors.New("cannot read names")
	}
	defer file.Close()
	if err := json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&names); err != nil || names == nil {
		return nil, errors.New("invalid saved names")
	}
	return names, nil
}

func writeTrackingJSON(dir *os.Root, name string, data []byte) error {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := "." + name + "-" + hex.EncodeToString(nonce[:])
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return dir.Rename(tmp, name)
}
