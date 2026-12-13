package api

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
)

type trackingEventListItem struct {
	ID              string          `json:"id"`
	Summary         json.RawMessage `json:"summary"`
	TrackedObjects  *int            `json:"trackedObjects,omitempty"`
	DurationSeconds *float64        `json:"durationSeconds,omitempty"`
	SavedObjects    *int            `json:"savedObjects,omitempty"`
}

func (s *Server) readTrackingEventListItem(root *os.Root, id string) (trackingEventListItem, error) {
	file, err := root.Open(filepath.Join(id, "event.json"))
	if err != nil {
		return trackingEventListItem{}, err
	}
	var summary json.RawMessage
	err = json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&summary)
	file.Close()
	if err != nil {
		return trackingEventListItem{}, err
	}
	item := trackingEventListItem{ID: id, Summary: summary}
	var result struct {
		Type          string   `json:"type"`
		Frames        int      `json:"frames"`
		NoTracks      bool     `json:"no_tracks"`
		UniqueObjects *int     `json:"unique_objects"`
		Duration      *float64 `json:"duration_seconds"`
		ReviewFrames  int      `json:"untracked_detection_frames"`
	}
	if json.Unmarshal(summary, &result) != nil {
		return item, nil
	}
	item.TrackedObjects = result.UniqueObjects
	item.DurationSeconds = result.Duration
	if result.NoTracks {
		zero := 0
		item.TrackedObjects = &zero
	} else if result.Type == "tracking_session" && (item.TrackedObjects == nil || item.DurationSeconds == nil) {
		if stats, ok := s.trackingEventFrameStats(root, id); ok {
			if item.TrackedObjects == nil {
				item.TrackedObjects = &stats.objects
			}
			if item.DurationSeconds == nil && result.Frames > 0 && stats.fps > 0 {
				duration := float64(result.Frames) / stats.fps
				if !math.IsInf(duration, 0) {
					item.DurationSeconds = &duration
				}
			}
		}
	}
	if result.ReviewFrames > 0 {
		if event, err := root.OpenRoot(id); err == nil {
			if saved, err := readSavedDetections(event); err == nil {
				count := len(saved)
				item.SavedObjects = &count
			}
			event.Close()
		}
	}
	return item, nil
}

type trackingFrameStats struct {
	fps     float64
	objects int
}

type cachedTrackingFrameStats struct {
	info  os.FileInfo
	stats trackingFrameStats
	ok    bool
}

func (s *Server) trackingEventFrameStats(root *os.Root, id string) (trackingFrameStats, bool) {
	name := filepath.Join(id, "tracking.json")
	file, err := root.Open(name)
	if err != nil {
		return trackingFrameStats{}, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return trackingFrameStats{}, false
	}

	// The events view polls regularly. Read each version of a recording's
	// metadata once and keep only the statistics needed by the table.
	s.tracking.frameStatsMu.Lock()
	defer s.tracking.frameStatsMu.Unlock()
	key := filepath.Join(root.Name(), name)
	cached, ok := s.tracking.frameStats[key]
	if ok && os.SameFile(cached.info, info) && cached.info.Size() == info.Size() && cached.info.ModTime().Equal(info.ModTime()) {
		return cached.stats, cached.ok
	}
	stats, err := readTrackingFrameStats(file)
	if s.tracking.frameStats == nil {
		s.tracking.frameStats = make(map[string]cachedTrackingFrameStats)
	}
	s.tracking.frameStats[key] = cachedTrackingFrameStats{info: info, stats: stats, ok: err == nil}
	return stats, err == nil
}

func readTrackingFrameStats(file io.Reader) (trackingFrameStats, error) {
	var stats trackingFrameStats
	dec := json.NewDecoder(file)
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return stats, errors.New("invalid tracking metadata")
	}
	seen := map[int]struct{}{}
	foundFrames := false
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return stats, err
		}
		switch key {
		case "fps":
			if err := dec.Decode(&stats.fps); err != nil {
				return stats, err
			}
		case "frames":
			if token, err := dec.Token(); err != nil || token != json.Delim('[') {
				return stats, errors.New("invalid tracking frames")
			}
			foundFrames = true
			var frame struct {
				Tracks []struct {
					ID     int `json:"id"`
					Missed int `json:"missed_frames"`
				} `json:"tracks"`
			}
			for dec.More() {
				clear(frame.Tracks)
				frame.Tracks = frame.Tracks[:0]
				if err := dec.Decode(&frame); err != nil {
					return stats, err
				}
				for _, track := range frame.Tracks {
					if track.ID > 0 && track.Missed == 0 {
						seen[track.ID] = struct{}{}
					}
				}
			}
			if _, err := dec.Token(); err != nil {
				return stats, err
			}
		default:
			var ignored json.RawMessage
			if err := dec.Decode(&ignored); err != nil {
				return stats, err
			}
		}
	}
	if _, err := dec.Token(); err != nil {
		return stats, err
	}
	if !foundFrames {
		return stats, errors.New("missing tracking frames")
	}
	stats.objects = len(seen)
	return stats, nil
}
