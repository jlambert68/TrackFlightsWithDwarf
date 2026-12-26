package api

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type trackingEventListItem struct {
	ID              string                `json:"id"`
	Summary         json.RawMessage       `json:"summary"`
	TrackedObjects  *int                  `json:"trackedObjects,omitempty"`
	DurationSeconds *float64              `json:"durationSeconds,omitempty"`
	SavedObjects    *int                  `json:"savedObjects,omitempty"`
	NamedObjects    []namedTrackingObject `json:"namedObjects,omitempty"`
}

type namedTrackingObject struct {
	ID              int                    `json:"id"`
	Name            string                 `json:"name"`
	SavedDetection  bool                   `json:"savedDetection,omitempty"`
	StartTimeMS     *int64                 `json:"startTimeMs,omitempty"`
	DurationSeconds *float64               `json:"durationSeconds,omitempty"`
	ThumbnailPath   string                 `json:"thumbnailPath,omitempty"`
	Preview         *trackingObjectPreview `json:"preview,omitempty"`
}

type trackingObjectPreview struct {
	SourceFrame int             `json:"sourceFrame,omitempty"`
	FrameWidth  int             `json:"frameWidth"`
	FrameHeight int             `json:"frameHeight"`
	Box         trackedFrameBox `json:"box"`
}

type trackedFrameBox struct {
	X      int `json:"box_x"`
	Y      int `json:"box_y"`
	Width  int `json:"box_width"`
	Height int `json:"box_height"`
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
	} else {
		names := s.trackingEventNames(root, id)
		needsStats := result.Type == "tracking_session" && (item.TrackedObjects == nil || item.DurationSeconds == nil)
		var stats trackingFrameStats
		if needsStats || len(names) > 0 {
			if parsed, ok := s.trackingEventFrameStats(root, id); ok {
				stats = parsed
				if needsStats && item.TrackedObjects == nil {
					item.TrackedObjects = &stats.objects
				}
				if needsStats && item.DurationSeconds == nil && result.Frames > 0 && stats.fps > 0 {
					duration := float64(result.Frames) / stats.fps
					if !math.IsInf(duration, 0) {
						item.DurationSeconds = &duration
					}
				}
			}
		}
		item.NamedObjects = namedTrackingObjects(root, id, names, stats)
	}
	if result.ReviewFrames > 0 {
		if event, err := root.OpenRoot(id); err == nil {
			if saved, err := readSavedDetections(event); err == nil {
				count := len(saved)
				item.SavedObjects = &count
				item.NamedObjects = append(item.NamedObjects, namedSavedDetections(event, saved)...)
			}
			event.Close()
		}
	}
	sortNamedObjects(item.NamedObjects)
	return item, nil
}

// Saved detections and tracks have separate ID spaces. A saved name refers
// to the specific frame chosen during review, even in a video with no tracks.
func namedSavedDetections(event *os.Root, saved map[int]savedDetection) []namedTrackingObject {
	var objects []namedTrackingObject
	pending := make(map[int]int)
	for id, detection := range saved {
		name := strings.TrimSpace(detection.Name)
		if name == "" || id <= 0 || detection.SourceFrame <= 0 {
			continue
		}
		pending[id] = len(objects)
		objects = append(objects, namedTrackingObject{ID: id, Name: name, SavedDetection: true})
	}
	if len(objects) == 0 {
		return nil
	}
	// Keep names visible even if the review file is missing or incomplete.
	_ = walkReviewFrames(event, func(frame reviewFrame) bool {
		for _, d := range frame.Detections {
			index, ok := pending[d.ID]
			if !ok || saved[d.ID].SourceFrame != frame.SourceFrame {
				continue
			}
			obj := &objects[index]
			obj.StartTimeMS = &frame.TimeMS
			if d.Width > 0 && d.Height > 0 && frame.FrameWidth > 0 && frame.FrameHeight > 0 {
				obj.Preview = &trackingObjectPreview{
					SourceFrame: frame.SourceFrame, FrameWidth: frame.FrameWidth, FrameHeight: frame.FrameHeight,
					Box: trackedFrameBox{X: d.X, Y: d.Y, Width: d.Width, Height: d.Height},
				}
			}
			delete(pending, d.ID)
		}
		return len(pending) > 0
	})
	return objects
}

func (s *Server) trackingEventNames(root *os.Root, id string) map[string]string {
	var names map[string]string
	if id == sampleEventID {
		dir, err := os.OpenRoot(filepath.Join(s.dataRoot, "tracking-names"))
		if err == nil {
			defer dir.Close()
			names, _ = readTrackingNames(dir, sampleTrackingNamesFile)
		}
	} else {
		names, _ = readTrackingNames(root, filepath.Join(id, trackingNamesFile))
	}
	return names
}

func namedTrackingObjects(root *os.Root, eventID string, names map[string]string, stats trackingFrameStats) []namedTrackingObject {
	objects := make([]namedTrackingObject, 0, len(names))
	fps := stats.fps
	if fps <= 0 {
		fps = 10
	}
	for key, savedName := range names {
		id, err := strconv.Atoi(key)
		name := strings.TrimSpace(savedName)
		if err != nil || id < 1 || id > 1000000000 || name == "" || key != strconv.Itoa(id) {
			continue
		}
		object := namedTrackingObject{ID: id, Name: name}
		dir := trackingObjectCropDir(id)
		entries, _ := fs.ReadDir(root.FS(), filepath.ToSlash(filepath.Join(eventID, dir)))
		for _, entry := range entries {
			if entry.Type().IsRegular() && objectCropName.MatchString(entry.Name()) {
				object.ThumbnailPath = dir + "/" + entry.Name()
				break
			}
		}
		if track, ok := stats.tracks[id]; ok && track.firstTimeMS >= 0 {
			object.StartTimeMS = &track.firstTimeMS
			if track.lastTimeMS >= track.firstTimeMS {
				seconds := math.Round(float64(track.lastTimeMS-track.firstTimeMS)+1000/fps) / 1000
				if !math.IsInf(seconds, 0) {
					object.DurationSeconds = &seconds
				}
			}
			if object.ThumbnailPath == "" && track.box.Width > 0 && track.box.Height > 0 && stats.width > 0 && stats.height > 0 {
				object.Preview = &trackingObjectPreview{SourceFrame: track.sourceFrame,
					FrameWidth: stats.width, FrameHeight: stats.height, Box: track.box}
			}
		}
		objects = append(objects, object)
	}
	return objects
}

func sortNamedObjects(objects []namedTrackingObject) {
	sort.SliceStable(objects, func(i, j int) bool {
		a, b := objects[i], objects[j]
		if a.StartTimeMS == nil && b.StartTimeMS != nil {
			return false
		}
		if a.StartTimeMS != nil {
			if b.StartTimeMS == nil {
				return true
			}
			if *a.StartTimeMS != *b.StartTimeMS {
				return *a.StartTimeMS < *b.StartTimeMS
			}
		}
		return a.ID < b.ID
	})
}

type trackingFrameStats struct {
	fps           float64
	objects       int
	width, height int
	tracks        map[int]trackedFrameStats
}

type trackedFrameStats struct {
	firstTimeMS int64
	lastTimeMS  int64
	sourceFrame int
	box         trackedFrameBox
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
	stats.tracks = make(map[int]trackedFrameStats)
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
		case "width":
			if err := dec.Decode(&stats.width); err != nil {
				return stats, err
			}
		case "height":
			if err := dec.Decode(&stats.height); err != nil {
				return stats, err
			}
		case "frames":
			if token, err := dec.Token(); err != nil || token != json.Delim('[') {
				return stats, errors.New("invalid tracking frames")
			}
			foundFrames = true
			var frame struct {
				SourceFrame int   `json:"source_frame"`
				TimeMS      int64 `json:"time_ms"`
				Tracks      []struct {
					ID     int `json:"id"`
					Missed int `json:"missed_frames"`
					trackedFrameBox
				} `json:"tracks"`
			}
			firstSourceFrame := 0
			for dec.More() {
				frame.SourceFrame = 0
				frame.TimeMS = -1
				clear(frame.Tracks)
				frame.Tracks = frame.Tracks[:0]
				if err := dec.Decode(&frame); err != nil {
					return stats, err
				}
				if firstSourceFrame == 0 && frame.SourceFrame > 0 {
					firstSourceFrame = frame.SourceFrame
				}
				for _, track := range frame.Tracks {
					if track.ID <= 0 || track.Missed != 0 {
						continue
					}
					record, ok := stats.tracks[track.ID]
					if !ok {
						record.firstTimeMS = frame.TimeMS
						record.box = track.trackedFrameBox
						if firstSourceFrame > 0 && frame.SourceFrame >= firstSourceFrame {
							record.sourceFrame = frame.SourceFrame - firstSourceFrame + 1
						}
					}
					record.lastTimeMS = frame.TimeMS
					stats.tracks[track.ID] = record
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
	stats.objects = len(stats.tracks)
	return stats, nil
}
