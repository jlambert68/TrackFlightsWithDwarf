package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const savedDetectionsFile = "saved-detections.json"

type savedDetection struct {
	SourceFrame int    `json:"source_frame"`
	Name        string `json:"name"`
	Note        string `json:"note"`
}

func (d *savedDetection) UnmarshalJSON(data []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		type record savedDetection
		return json.Unmarshal(data, (*record)(d))
	}
	// Older reviews stored just the source frame number.
	return json.Unmarshal(data, &d.SourceFrame)
}

func (s *Server) trackingSavedDetections(w http.ResponseWriter, r *http.Request) {
	event, err := s.openTrackingReview(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer event.Close()

	var detection, sourceFrame int
	var details struct {
		Name *string `json:"name"`
		Note *string `json:"note"`
	}
	if r.Method != http.MethodGet {
		detection, err = strconv.Atoi(r.PathValue("detection"))
		if err != nil || detection < 1 {
			http.Error(w, "invalid detection ID", http.StatusBadRequest)
			return
		}
	}
	if r.Method == http.MethodPut {
		var input struct {
			SourceFrame int `json:"source_frame"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil || input.SourceFrame < 1 {
			http.Error(w, "invalid source frame", http.StatusBadRequest)
			return
		}
		sourceFrame = input.SourceFrame
		found, err := hasReviewDetection(event, sourceFrame, detection)
		if err != nil {
			http.Error(w, "cannot read review data", http.StatusInternalServerError)
			return
		}
		if !found {
			http.NotFound(w, r)
			return
		}
	}
	if r.Method == http.MethodPatch {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&details) != nil ||
			(details.Name != nil && utf8.RuneCountInString(*details.Name) > 256) ||
			(details.Note != nil && utf8.RuneCountInString(*details.Note) > 4096) {
			http.Error(w, "invalid saved object name or note", http.StatusBadRequest)
			return
		}
	}

	s.tracking.savedDetectionsMu.Lock()
	defer s.tracking.savedDetectionsMu.Unlock()
	saved, err := readSavedDetections(event)
	if err != nil {
		http.Error(w, "cannot read saved detections", http.StatusInternalServerError)
		return
	}
	if r.Method != http.MethodGet {
		current, exists := saved[detection]
		switch r.Method {
		case http.MethodPut:
			current.SourceFrame = sourceFrame
			saved[detection] = current
		case http.MethodPatch:
			if !exists {
				http.NotFound(w, r)
				return
			}
			if details.Name != nil {
				current.Name = strings.TrimSpace(*details.Name)
			}
			if details.Note != nil {
				current.Note = *details.Note
			}
			saved[detection] = current
		case http.MethodDelete:
			delete(saved, detection)
		}
		data, err := json.Marshal(saved)
		if err == nil {
			err = writeTrackingJSON(event, savedDetectionsFile, data)
		}
		if err != nil {
			http.Error(w, "cannot update saved detections", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("details") == "1" || r.Method == http.MethodPatch {
		writeJSON(w, http.StatusOK, saved)
		return
	}
	frames := make(map[int]int, len(saved))
	for id, detection := range saved {
		frames[id] = detection.SourceFrame
	}
	writeJSON(w, http.StatusOK, frames)
}

func (s *Server) openTrackingReview(id string) (*os.Root, error) {
	if !filepath.IsLocal(id) || id == "." || filepath.Base(id) != id || id == sampleEventID {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(s.trackingEventsRoot())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	event, err := root.OpenRoot(id)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"event.json", "untracked-detections.json"} {
		if info, err := event.Stat(name); err != nil || !info.Mode().IsRegular() {
			event.Close()
			return nil, os.ErrNotExist
		}
	}
	return event, nil
}

func readSavedDetections(event *os.Root) (map[int]savedDetection, error) {
	saved := map[int]savedDetection{}
	file, err := event.Open(savedDetectionsFile)
	if errors.Is(err, os.ErrNotExist) {
		return saved, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := json.NewDecoder(file).Decode(&saved); err != nil {
		return nil, err
	}
	if saved == nil {
		return nil, errors.New("invalid saved detections")
	}
	return saved, nil
}

type reviewDetection struct {
	ID     int `json:"id"`
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type reviewFrame struct {
	FrameWidth  int               `json:"-"`
	FrameHeight int               `json:"-"`
	SourceFrame int               `json:"source_frame"`
	TimeMS      int64             `json:"time_ms"`
	Detections  []reviewDetection `json:"detections"`
}

func hasReviewDetection(event *os.Root, sourceFrame, detection int) (bool, error) {
	found := false
	err := walkReviewFrames(event, func(frame reviewFrame) bool {
		if frame.SourceFrame == sourceFrame {
			for _, observed := range frame.Detections {
				if observed.ID == detection {
					found = true
					break
				}
			}
		}
		return frame.SourceFrame < sourceFrame
	})
	return found, err
}

// Stream the frame array and stop when visit returns false.
func walkReviewFrames(event *os.Root, visit func(reviewFrame) bool) error {
	file, err := event.Open("untracked-detections.json")
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return errors.New("invalid detection review header")
	}
	var width, height int
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		if key == "width" || key == "height" {
			dimension := &width
			if key == "height" {
				dimension = &height
			}
			if err := decoder.Decode(dimension); err != nil {
				return err
			}
			continue
		}
		if key != "frames" {
			var value json.RawMessage
			if err := decoder.Decode(&value); err != nil {
				return err
			}
			continue
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
			return errors.New("invalid detection review frames")
		}
		for decoder.More() {
			frame := reviewFrame{FrameWidth: width, FrameHeight: height}
			if err := decoder.Decode(&frame); err != nil {
				return err
			}
			if !visit(frame) {
				return nil
			}
		}
		_, err = decoder.Token()
		return err
	}
	return errors.New("missing detection review frames")
}
