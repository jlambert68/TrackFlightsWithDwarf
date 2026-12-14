package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type videoSegment struct{ start, frames int }

// trackingEventVideo converts older MJPEG/AVI event recordings once, without
// changing the original, then serves the MP4 with range support for seeking.
func (s *Server) trackingEventVideo(w http.ResponseWriter, r *http.Request) {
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
	input, err := root.Open(filepath.Join(relativeID, "tracked.avi"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer input.Close()
	s.serveTrackingVideo(w, r, input, rootPath+"/"+relativeID+"/tracked.avi", 0, videoSegment{}, originalVideoConversion{})
}

// openTrackingOriginal only opens an event's saved original or an uploaded
// session input. It never accepts a path supplied by the HTTP client.
func (s *Server) openTrackingOriginal(id string) (*os.File, string, videoSegment, error) {
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id {
		return nil, "", videoSegment{}, os.ErrNotExist
	}
	rootPath, relativeID := s.trackingEventRoot(id)
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, "", videoSegment{}, err
	}
	defer root.Close()
	for _, name := range []string{"original.mp4", "original.avi"} {
		f, err := root.Open(filepath.Join(relativeID, name))
		if err == nil {
			if info, e := f.Stat(); e == nil && info.Mode().IsRegular() {
				return f, filepath.Join(rootPath, relativeID, name), videoSegment{}, nil
			}
			f.Close()
		}
	}
	manifest, err := root.Open(filepath.Join(relativeID, "event.json"))
	if err != nil {
		return nil, "", videoSegment{}, err
	}
	var summary struct {
		Type   string `json:"type"`
		Source string `json:"source"`
	}
	err = json.NewDecoder(io.LimitReader(manifest, 1<<20)).Decode(&summary)
	manifest.Close()
	if err != nil {
		return nil, "", videoSegment{}, err
	}
	if summary.Type != "tracking_session" {
		return s.recoverEventOriginal(root, rootPath, relativeID)
	}
	f, path, err := s.openTrackingSessionSource(summary.Source)
	return f, path, videoSegment{}, err
}

func (s *Server) openTrackingSessionSource(source string) (*os.File, string, error) {
	if source == "" || filepath.Base(source) != source || !isVideo(source) {
		return nil, "", os.ErrNotExist
	}
	inputDir := s.trackingRoot()
	if source == "tele-sample.mp4" {
		inputDir = filepath.Join("testdata", "tracking")
	}
	inputs, err := os.OpenRoot(inputDir)
	if err != nil {
		return nil, "", err
	}
	defer inputs.Close()
	f, err := inputs.Open(source)
	if err != nil {
		return nil, "", err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, "", os.ErrNotExist
	}
	return f, filepath.Join(inputDir, source), nil
}

type trackingTimeline struct {
	fps        float64
	firstFrame int
	firstTime  int64
	frames     int
}

// Read the first timestamp and, for an event, verify its saved source frame
// numbers are contiguous. Metadata is streamed rather than loaded in memory.
func readTrackingTimeline(root *os.Root, id string, firstOnly bool) (trackingTimeline, error) {
	var result trackingTimeline
	f, err := root.Open(filepath.Join(id, "tracking.json"))
	if err != nil {
		return result, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return result, fmt.Errorf("invalid tracking metadata")
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return result, err
		}
		switch key {
		case "fps":
			if err := dec.Decode(&result.fps); err != nil {
				return result, err
			}
		case "frames":
			token, err := dec.Token()
			if err != nil || token != json.Delim('[') {
				return result, fmt.Errorf("invalid frames")
			}
			for dec.More() {
				var frame struct {
					SourceFrame int   `json:"source_frame"`
					TimeUnixNS  int64 `json:"time_unix_ns"`
				}
				if err := dec.Decode(&frame); err != nil {
					return result, err
				}
				if result.frames == 0 {
					result.firstFrame, result.firstTime = frame.SourceFrame, frame.TimeUnixNS
				}
				if frame.SourceFrame < 1 || frame.SourceFrame > 1_000_000_000 {
					return result, fmt.Errorf("invalid source frame")
				}
				if frame.SourceFrame != result.firstFrame+result.frames {
					return result, fmt.Errorf("source frames are not contiguous")
				}
				result.frames++
				if firstOnly {
					break
				}
			}
			if result.frames == 0 || result.firstFrame < 1 || result.firstTime <= 0 || result.fps <= 0 || result.fps > 240 || math.IsNaN(result.fps) || math.IsInf(result.fps, 0) {
				return result, fmt.Errorf("missing timeline information")
			}
			return result, nil
		default:
			var ignored json.RawMessage
			if err := dec.Decode(&ignored); err != nil {
				return result, err
			}
		}
	}
	return result, fmt.Errorf("tracking frames not found")
}

// Older event clips have no source reference. Recover one only when exactly
// one full session's first-frame timestamp and frame rate match the event.
func (s *Server) recoverEventOriginal(root *os.Root, rootPath, id string) (*os.File, string, videoSegment, error) {
	event, err := readTrackingTimeline(root, id, false)
	if err != nil {
		return nil, "", videoSegment{}, os.ErrNotExist
	}
	f, err := root.Open(filepath.Join(id, "event.json"))
	if err != nil {
		return nil, "", videoSegment{}, err
	}
	var summary struct {
		Frames int `json:"frames"`
	}
	err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&summary)
	f.Close()
	if err != nil || summary.Frames != event.frames {
		return nil, "", videoSegment{}, os.ErrNotExist
	}
	entries, err := os.ReadDir(rootPath)
	if err != nil {
		return nil, "", videoSegment{}, err
	}
	matchedSource := ""
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "session-") {
			continue
		}
		id := entry.Name()
		timeline, err := readTrackingTimeline(root, id, true)
		if err != nil || timeline.firstFrame != 1 || math.Abs(timeline.fps-event.fps) > 0.000001 {
			continue
		}
		f, err := root.Open(filepath.Join(id, "event.json"))
		if err != nil {
			continue
		}
		var session struct {
			Type   string `json:"type"`
			Source string `json:"source"`
			Frames int    `json:"frames"`
		}
		err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&session)
		f.Close()
		if err != nil || session.Type != "tracking_session" || session.Frames < event.firstFrame-1+event.frames {
			continue
		}
		offset := time.Duration(float64(event.firstFrame-1) * float64(time.Second) / event.fps)
		if delta := event.firstTime - (timeline.firstTime + int64(offset)); delta < -int64(time.Millisecond) || delta > int64(time.Millisecond) {
			continue
		}
		source, _, err := s.openTrackingSessionSource(session.Source)
		if err != nil {
			continue
		}
		source.Close()
		if matchedSource != "" {
			return nil, "", videoSegment{}, fmt.Errorf("multiple matching source sessions")
		}
		matchedSource = session.Source
	}
	if matchedSource == "" {
		return nil, "", videoSegment{}, os.ErrNotExist
	}
	source, path, err := s.openTrackingSessionSource(matchedSource)
	if err != nil {
		return nil, "", videoSegment{}, err
	}
	return source, path, videoSegment{start: event.firstFrame - 1, frames: event.frames}, nil
}

func (s *Server) trackingOriginalVideo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	input, sourceKey, segment, err := s.openTrackingOriginal(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer input.Close()
	if r.URL.Query().Get("direct") == "1" {
		if !canUseOriginalMP4(sourceKey, segment) {
			http.NotFound(w, r)
			return
		}
		stat, err := input.Stat()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "original.mp4", stat.ModTime(), input)
		return
	}
	fps, conversion := s.originalVideoConversionSettings(id, segment)
	s.serveTrackingVideo(w, r, input, sourceKey, fps, segment, conversion)
}

// Use the recorded tracking FPS for frame-accurate playback even when an
// uploaded source has irregular timestamps.
func (s *Server) originalVideoConversionSettings(id string, segment videoSegment) (float64, originalVideoConversion) {
	fps := 0.0
	conversion := originalVideoConversion{id: id, frames: segment.frames}
	rootPath, relativeID := s.trackingEventRoot(id)
	if root, err := os.OpenRoot(rootPath); err == nil {
		if conversion.frames == 0 {
			conversion.frames = trackingEventFrameCount(root, relativeID)
		}
		if f, err := root.Open(filepath.Join(relativeID, "tracking.json")); err == nil {
			var header struct {
				FPS float64 `json:"fps"`
			}
			// Decode only the header: tracking.json can contain a very large frames array.
			dec := json.NewDecoder(f)
			if token, err := dec.Token(); err == nil && token == json.Delim('{') {
				for dec.More() {
					key, err := dec.Token()
					if err != nil || key == "frames" {
						break
					}
					if key == "fps" {
						if dec.Decode(&header.FPS) != nil {
							break
						}
					} else {
						var value json.RawMessage
						if dec.Decode(&value) != nil {
							break
						}
					}
				}
			}
			if header.FPS > 0 && header.FPS <= 240 && !math.IsNaN(header.FPS) && !math.IsInf(header.FPS, 0) {
				fps = header.FPS
			}
			f.Close()
		}
		root.Close()
	}
	return fps, conversion
}

func trackingEventFrameCount(root *os.Root, id string) int {
	file, err := root.Open(filepath.Join(id, "event.json"))
	if err != nil {
		return 0
	}
	defer file.Close()
	var summary struct {
		Frames int `json:"frames"`
	}
	if json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&summary) != nil {
		return 0
	}
	return summary.Frames
}

func canUseOriginalMP4(source string, segment videoSegment) bool {
	return segment.frames == 0 && strings.EqualFold(filepath.Ext(source), ".mp4")
}

func (s *Server) trackingOriginalVideoTiming(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	input, source, segment, err := s.openTrackingOriginal(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer input.Close()
	stat, err := input.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	fps, conversion := s.originalVideoConversionSettings(id, segment)
	path := s.trackingPlaybackPath(source, stat, fps, segment)
	if ready, _ := playbackFileReady(path); ready {
		var timing *mp4PlaybackTimeline
		if prepared, err := os.Open(path); err == nil {
			if info, err := prepared.Stat(); err == nil && info.Mode().IsRegular() {
				timing = readMP4PlaybackTimeline(prepared, info.Size())
			}
			prepared.Close()
		}
		if timing != nil && conversion.frames > 0 && conversion.frames != len(timing.FrameTimes) {
			timing = nil
		}
		writeJSON(w, http.StatusOK, struct {
			Prepared bool `json:"prepared"`
			*mp4PlaybackTimeline
		}{Prepared: true, mp4PlaybackTimeline: timing})
		return
	}
	var timing *mp4PlaybackTimeline
	if canUseOriginalMP4(source, segment) {
		timing = readMP4PlaybackTimeline(input, stat.Size())
	}
	if timing != nil && conversion.frames > 0 && conversion.frames != len(timing.FrameTimes) {
		timing = nil
	}
	writeJSON(w, http.StatusOK, timing)
}

// Decode one original frame for detection review without creating a video.
func (s *Server) trackingReviewFrame(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	timeMS, err := strconv.ParseInt(query.Get("time_ms"), 10, 64)
	if err != nil || timeMS < 0 {
		http.Error(w, "invalid frame timestamp", http.StatusBadRequest)
		return
	}
	thumbnail := query.Get("thumbnail") == "1"
	filter := "scale=w='min(1600,iw)':h='min(1200,ih)':force_original_aspect_ratio=decrease"
	if thumbnail {
		filter = "scale=w='min(128,iw)':h='min(128,ih)':force_original_aspect_ratio=decrease"
	}
	imageArgs := []string{"-q:v", "3", "-c:v", "mjpeg"}
	contentType := "image/jpeg"
	if query.Has("crop") {
		values := strings.Split(query.Get("crop"), ",")
		if len(values) != 4 {
			http.Error(w, "invalid frame crop", http.StatusBadRequest)
			return
		}
		var bounds [4]int64
		for i, value := range values {
			number, err := strconv.ParseInt(value, 10, 31)
			if err != nil || number < 0 || (i >= 2 && number == 0) {
				http.Error(w, "invalid frame crop", http.StatusBadRequest)
				return
			}
			bounds[i] = number
		}
		filter = fmt.Sprintf("crop=%d:%d:%d:%d:exact=1,%s", bounds[2], bounds[3], bounds[0], bounds[1], filter)
		imageArgs = []string{"-c:v", "png", "-threads", "1"}
		contentType = "image/png"
	}
	input, source, segment, err := s.openTrackingOriginal(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer input.Close()
	if thumbnail && query.Has("source_frame") {
		frame, err := strconv.ParseInt(query.Get("source_frame"), 10, 31)
		if err != nil || frame < 1 || segment.frames > 0 && frame > int64(segment.frames) {
			http.Error(w, "invalid source frame", http.StatusBadRequest)
			return
		}
		// Tracking uses a fixed frame clock. Seek using the original MP4's
		// presentation time so irregular frame intervals don't shift the crop.
		if info, err := input.Stat(); err == nil && strings.EqualFold(filepath.Ext(source), ".mp4") {
			index := frame - 1 + int64(segment.start)
			if timeline := readMP4PlaybackTimeline(input, info.Size()); timeline != nil && index < int64(len(timeline.FrameTimes)) {
				timeMS = int64(timeline.FrameTimes[index] * 1000)
				segment = videoSegment{}
			}
		}
	}
	if segment.frames > 0 {
		http.NotFound(w, r)
		return
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		http.Error(w, "FFmpeg is required to show review frames", http.StatusServiceUnavailable)
		return
	}
	image, err := readTrackingStill(r.Context(), ffmpeg, input, timeMS, filter, imageArgs)
	if err != nil {
		http.Error(w, "could not read the original frame", http.StatusUnprocessableEntity)
		return
	}
	if thumbnail {
		w.Header().Set("Cache-Control", "private, max-age=3600")
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(image)
}

func readTrackingStill(ctx context.Context, ffmpeg string, input *os.File, timeMS int64, filter string, imageArgs []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	timestamp := fmt.Sprintf("%d.%03d", timeMS/1000, timeMS%1000)
	args := []string{"-nostdin", "-loglevel", "error", "-ss", timestamp, "-i", "/proc/self/fd/3",
		"-map", "0:v:0", "-frames:v", "1"}
	if filter != "" {
		args = append(args, "-vf", filter)
	}
	args = append(args, imageArgs...)
	args = append(args, "-f", "image2pipe", "pipe:1")
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	cmd.ExtraFiles = []*os.File{input}
	data, err := cmd.Output()
	if err == nil && len(data) == 0 {
		err = io.ErrUnexpectedEOF
	}
	return data, err
}
