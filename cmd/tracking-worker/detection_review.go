//go:build opencv

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jlambert/trackflights/internal/objecttracking/engine"
)

type detectionReviewFrame struct {
	SourceFrame int                           `json:"source_frame"`
	TimeMS      int64                         `json:"time_ms"`
	Detections  []engine.DetectionObservation `json:"detections"`
}

type detectionReview struct {
	spool    *os.File
	buffer   *bufio.Writer
	encoder  *json.Encoder
	accepted map[int]bool
}

func openDetectionReview(dir string) (*detectionReview, error) {
	spool, err := os.CreateTemp(dir, ".detections-*")
	if err != nil {
		return nil, err
	}
	buffer := bufio.NewWriter(spool)
	return &detectionReview{spool: spool, buffer: buffer, encoder: json.NewEncoder(buffer), accepted: make(map[int]bool)}, nil
}

func (r *detectionReview) close() {
	r.spool.Close()
	os.Remove(r.spool.Name())
}

func (r *detectionReview) observe(meta engine.FrameMetadata, observations []engine.DetectionObservation) error {
	for _, track := range meta.Tracks {
		r.accepted[track.ID] = true
	}
	candidates := observations[:0]
	for _, detection := range observations {
		if !r.accepted[detection.ID] {
			candidates = append(candidates, detection)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	return r.encoder.Encode(detectionReviewFrame{SourceFrame: meta.SourceFrame, TimeMS: meta.TimeMS, Detections: candidates})
}

// Exclude every observation of IDs that qualified as tracks, including their
// detections from before qualification. The spool keeps long runs off the heap.
func (r *detectionReview) finish(stop <-chan struct{}, dir string, info engine.TrackerReady) (int, error) {
	if err := r.buffer.Flush(); err != nil {
		return 0, err
	}
	if _, err := r.spool.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	decoder := json.NewDecoder(r.spool)
	var file *os.File
	defer func() {
		if file != nil {
			file.Close()
		}
	}()
	var output *bufio.Writer
	var encoder *json.Encoder
	var frame detectionReviewFrame
	count := 0
	for {
		select {
		case <-stop:
			return 0, engine.ErrStopTracking
		default:
		}
		if err := decoder.Decode(&frame); err != nil {
			if err == io.EOF {
				break
			}
			return 0, err
		}
		remaining := frame.Detections[:0]
		for _, detection := range frame.Detections {
			if !r.accepted[detection.ID] {
				remaining = append(remaining, detection)
			}
		}
		if len(remaining) == 0 {
			continue
		}
		frame.Detections = remaining
		if file == nil {
			var err error
			file, err = os.OpenFile(filepath.Join(dir, "untracked-detections.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
			if err != nil {
				return 0, err
			}
			output = bufio.NewWriter(file)
			encoder = json.NewEncoder(output)
			if _, err := fmt.Fprintf(output, `{"version":1,"width":%d,"height":%d,"fps":%g,"frames":[`, info.Width, info.Height, info.FPS); err != nil {
				return 0, err
			}
		} else if err := output.WriteByte(','); err != nil {
			return 0, err
		}
		if err := encoder.Encode(frame); err != nil {
			return 0, err
		}
		count++
	}
	if file == nil {
		return 0, nil
	}
	if _, err := output.WriteString("]}\n"); err != nil {
		return 0, err
	}
	if err := output.Flush(); err != nil {
		return 0, err
	}
	err := file.Close()
	file = nil
	return count, err
}
