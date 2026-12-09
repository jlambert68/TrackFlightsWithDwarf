package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type exportedDetection struct {
	ID          int    `json:"detection_id"`
	Name        string `json:"name"`
	Note        string `json:"note"`
	SourceFrame int    `json:"source_frame"`
	TimeMS      int64  `json:"time_ms"`
	Timestamp   string `json:"timestamp"`
	Image       string `json:"image"`
}

func (s *Server) trackingExportSavedDetections(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	event, err := s.openTrackingReview(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer event.Close()
	saved, err := readSavedDetections(event)
	if err != nil {
		http.Error(w, "could not read saved objects", http.StatusInternalServerError)
		return
	}
	if len(saved) == 0 {
		http.Error(w, "no saved objects to export", http.StatusNotFound)
		return
	}

	input, source, segment, err := s.openTrackingOriginal(id)
	if err != nil {
		http.Error(w, "original recording is unavailable", http.StatusNotFound)
		return
	}
	defer input.Close()
	if segment.frames != 0 {
		http.Error(w, "original recording is unavailable", http.StatusNotFound)
		return
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		http.Error(w, "FFmpeg is required to export close-ups", http.StatusServiceUnavailable)
		return
	}

	// Complete the archive before sending headers so a failed crop cannot
	// leave the user with a partial download.
	bundle, err := os.CreateTemp("", "trackflights-objects-*.zip")
	if err != nil {
		http.Error(w, "could not prepare saved objects export", http.StatusInternalServerError)
		return
	}
	defer os.Remove(bundle.Name())
	defer bundle.Close()
	archive := zip.NewWriter(bundle)
	if err := writeSavedObjectsArchive(r.Context(), archive, event, input, ffmpeg, id, filepath.Base(source), saved); err != nil {
		s.logger.Warn("saved objects export failed", "session", id, "error", err)
		http.Error(w, "could not export every saved close-up", http.StatusUnprocessableEntity)
		return
	}
	if err := archive.Close(); err != nil {
		http.Error(w, "could not finish saved objects export", http.StatusInternalServerError)
		return
	}
	filename := id + "-saved-objects.zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filename, time.Time{}, bundle)
}

func writeSavedObjectsArchive(ctx context.Context, archive *zip.Writer, event *os.Root, input *os.File, ffmpeg, id, source string, saved map[int]savedDetection) error {
	objects := make([]exportedDetection, 0, len(saved))
	var exportErr error
	err := walkReviewFrames(event, func(frame reviewFrame) bool {
		exportErr = ctx.Err()
		if exportErr != nil {
			return false
		}
		var original image.Image
		for _, detection := range frame.Detections {
			object, marked := saved[detection.ID]
			if !marked || object.SourceFrame != frame.SourceFrame {
				continue
			}
			// Several saved objects can share a frame. Decode it once at
			// native resolution, then crop each object from those pixels.
			if original == nil {
				data, err := readTrackingStill(ctx, ffmpeg, input, frame.TimeMS, "", []string{"-c:v", "png", "-threads", "1"})
				if err != nil {
					exportErr = fmt.Errorf("decode source frame %d: %w", frame.SourceFrame, err)
					return false
				}
				original, exportErr = png.Decode(bytes.NewReader(data))
				if exportErr != nil {
					return false
				}
			}
			name := fmt.Sprintf("images/object-%d-frame-%d.png", detection.ID, frame.SourceFrame)
			exportErr = writeSavedObjectCrop(archive, name, original, detection)
			if exportErr != nil {
				return false
			}
			ms := frame.TimeMS
			objects = append(objects, exportedDetection{
				ID: detection.ID, SourceFrame: frame.SourceFrame, TimeMS: ms, Image: name,
				Name: object.Name, Note: object.Note,
				Timestamp: fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000),
			})
		}
		return len(objects) < len(saved)
	})
	if err != nil {
		return err
	}
	if exportErr != nil {
		return exportErr
	}
	if len(objects) != len(saved) {
		return fmt.Errorf("found %d of %d saved objects in the review", len(objects), len(saved))
	}
	manifest, err := archive.Create("manifest.json")
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(manifest)
	encoder.SetIndent("", "  ")
	return encoder.Encode(struct {
		Version int                 `json:"version"`
		Session string              `json:"session"`
		Source  string              `json:"source"`
		Objects []exportedDetection `json:"objects"`
	}{1, id, source, objects})
}

func writeSavedObjectCrop(archive *zip.Writer, name string, original image.Image, detection reviewDetection) error {
	bounds := original.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if detection.X < 0 || detection.Y < 0 || detection.X >= width || detection.Y >= height || detection.Width < 1 || detection.Height < 1 {
		return fmt.Errorf("invalid box for detection %d", detection.ID)
	}
	// Match the context and edge handling of the interactive close-up.
	boxWidth := min(detection.Width, width-detection.X)
	boxHeight := min(detection.Height, height-detection.Y)
	size := max(96, 3*max(boxWidth, boxHeight))
	cropWidth, cropHeight := min(width, size), min(height, size)
	x := max(0, min(width-cropWidth, detection.X+(boxWidth-cropWidth+1)/2))
	y := max(0, min(height-cropHeight, detection.Y+(boxHeight-cropHeight+1)/2))
	crop := image.NewNRGBA(image.Rect(0, 0, cropWidth, cropHeight))
	draw.Draw(crop, crop.Bounds(), original, bounds.Min.Add(image.Pt(x, y)), draw.Src)
	output, err := archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		return err
	}
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	return encoder.Encode(output, crop)
}
