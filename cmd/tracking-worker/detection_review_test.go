//go:build opencv

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jlambert/trackflights/internal/objecttracking/engine"
)

func TestDetectionReviewKeepsSingleFrameCandidatesAndExcludesAcceptedIDs(t *testing.T) {
	dir := t.TempDir()
	review, err := openDetectionReview(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer review.close()

	blink := engine.DetectionObservation{ID: 1, X: 20, Y: 40, Width: 11, Height: 8}
	laterAccepted := engine.DetectionObservation{ID: 2, X: 150, Y: 50, Width: 90, Height: 30}
	if err := review.observe(engine.FrameMetadata{SourceFrame: 3, TimeMS: 200}, []engine.DetectionObservation{blink, laterAccepted}); err != nil {
		t.Fatal(err)
	}
	if err := review.observe(engine.FrameMetadata{SourceFrame: 4, TimeMS: 300}, []engine.DetectionObservation{laterAccepted}); err != nil {
		t.Fatal(err)
	}
	accepted := engine.FrameMetadata{SourceFrame: 5, TimeMS: 400, Tracks: []engine.TrackMetadata{{ID: 2}}}
	if err := review.observe(accepted, []engine.DetectionObservation{laterAccepted}); err != nil {
		t.Fatal(err)
	}
	count, err := review.finish(nil, dir, engine.TrackerReady{Width: 320, Height: 240, FPS: 10})
	if err != nil || count != 1 {
		t.Fatalf("finish: got %d review frames, %v", count, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "untracked-detections.json"))
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Frames []detectionReviewFrame `json:"frames"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Frames) != 1 {
		t.Fatalf("unexpected frames: %+v", result.Frames)
	}
	frame := result.Frames[0]
	if frame.SourceFrame != 3 || frame.TimeMS != 200 || len(frame.Detections) != 1 || frame.Detections[0] != blink {
		t.Fatalf("unexpected frame: %+v", frame)
	}
}
