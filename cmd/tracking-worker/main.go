//go:build opencv

// tracking-worker runs the OpenCV tracker and emits newline-delimited updates.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/objecttracking/engine"
	"gocv.io/x/gocv"
)

func main() {
	input := flag.String("input", "", "input file or RTSP URL")
	mode := flag.String("mode", "file", "file or live")
	output := flag.String("output", "", "event output directory")
	original := flag.Bool("original", false, "record unannotated event video")
	mask := flag.Bool("mask", false, "record motion-mask event video")
	fullVideo := flag.Bool("full-video", false, "save a full annotated video for file input")
	minArea := flag.Float64("min-area", -1, "minimum detection area")
	slowSpeed := flag.Float64("slow-speed", -1, "minimum slow track speed")
	fastSpeed := flag.Float64("fast-speed", -1, "minimum fast track speed")
	threshold := flag.Float64("threshold", -1, "foreground threshold")
	trackingAreaPercent := flag.Float64("tracking-area-percent", 100, "percentage of frame height to track (1–100), centered vertically")
	profile := flag.String("profile", "general", "general or rolling_ball")
	dwarfMetadata := flag.String("dwarf-metadata", "", "DWARF live telemetry source and optional measured pointing in JSON")
	flag.Parse()
	if *input == "" || *output == "" || (*mode != "file" && *mode != "live") || (*profile != "general" && *profile != "rolling_ball") {
		fmt.Fprintln(os.Stderr, "invalid tracking arguments")
		os.Exit(2)
	}
	if *fullVideo && *mode != "file" {
		fmt.Fprintln(os.Stderr, "full video export requires a recorded video")
		os.Exit(2)
	}
	if !(*trackingAreaPercent >= 1 && *trackingAreaPercent <= 100) {
		fmt.Fprintln(os.Stderr, "tracking area must be between 1 and 100 percent")
		os.Exit(2)
	}
	var dwarfSource dwarf.Source
	if *dwarfMetadata != "" && (*mode != "live" || json.Unmarshal([]byte(*dwarfMetadata), &dwarfSource) != nil ||
		dwarfSource.Host == "" || (dwarfSource.Lens != "tele" && dwarfSource.Lens != "wide") || dwarfSource.Validate() != nil) {
		fmt.Fprintln(os.Stderr, "invalid DWARF metadata source")
		os.Exit(2)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)
	done := make(chan struct{})
	defer close(done)
	stopCh := make(chan struct{})
	go func() {
		select {
		case <-stop:
			close(stopCh)
		case <-done:
		}
	}()
	enc := json.NewEncoder(os.Stdout)
	lastUpdate := time.Time{}
	inputLabel := "live stream"
	if *mode == "file" {
		inputLabel = "video file"
	}
	settings := engine.DefaultTrackingSettingsForProfile(*profile)
	settings.TrackingROIHeightFrac = *trackingAreaPercent / 100
	if *minArea >= 0 {
		settings.MinArea = *minArea
	}
	if *slowSpeed >= 0 {
		settings.SlowMinSpeed = *slowSpeed
	}
	if *fastSpeed >= 0 {
		settings.MinSpeed = *fastSpeed
	}
	if *threshold >= 0 {
		settings.ForegroundThreshold = *threshold
	}
	if settings.MinArea >= settings.MaxArea || settings.SlowMinSpeed > settings.MinSpeed || settings.ForegroundThreshold > 255 {
		fmt.Fprintln(os.Stderr, "invalid tracking thresholds")
		os.Exit(2)
	}
	var sessionDir, fullVideoPath string
	var review *detectionReview
	if *mode == "file" {
		if err := os.MkdirAll(*output, 0750); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var err error
		sessionDir, err = os.MkdirTemp(*output, "session-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		review, err = openDetectionReview(sessionDir)
		if err != nil {
			os.RemoveAll(sessionDir)
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if *fullVideo {
		fullVideoPath = filepath.Join(sessionDir, "tracked.avi")
	}
	frames := 0
	foundTracks := false
	var videoInfo engine.TrackerReady
	tracker := engine.TrackerEngine{Config: engine.TrackerConfig{Input: *input, InputLabel: inputLabel, OutputDir: *output, FullVideoPath: fullVideoPath, RecordEvents: true, ExportOriginalVideo: *original, ExportMaskVideo: *mask, FallbackFPS: 30, PreviewFPS: 3, PreviewMaxWidth: 960, Settings: settings}, Stop: stopCh, Hooks: engine.TrackerHooks{
		OnReady: func(info engine.TrackerReady) error {
			videoInfo = info
			return enc.Encode(map[string]any{"type": "ready", "width": info.Width, "height": info.Height, "fps": info.FPS, "totalFrames": info.TotalFrames})
		},
		OnFrame: func(u *engine.FrameUpdate) error {
			frames = u.SourceFrame
			foundTracks = foundTracks || len(u.Metadata.Tracks) > 0
			if !u.HasDisplay() && time.Since(lastUpdate) < time.Second {
				return nil
			}
			lastUpdate = time.Now()
			data := map[string]any{"type": "frame", "frame": u.SourceFrame, "progress": u.Progress, "fixedLength": u.HasFixedLength, "detections": u.DetectionCount, "tracks": u.TrackCount, "fast": u.FastCount, "slow": u.SlowCount, "recording": u.Recording, "status": u.StatusText}
			if u.HasDisplay() {
				buf, err := gocv.IMEncode(gocv.JPEGFileExt, u.Display)
				if err == nil {
					data["jpeg"] = base64.StdEncoding.EncodeToString(buf.GetBytes())
					buf.Close()
				}
			}
			return enc.Encode(data)
		},
		OnEventSaved: func(dir string) error { return enc.Encode(map[string]any{"type": "event", "directory": dir}) },
	}}
	if review != nil {
		tracker.Hooks.OnDetections = review.observe
	}
	var telemetry *dwarf.Recording
	var openEventDir string
	if dwarfSource.Host != "" {
		telemetry = dwarf.StartRecording(dwarfSource)
		tracker.Hooks.OnEventStart = func(dir string) error {
			openEventDir = dir
			telemetry.BeginEvent()
			return nil
		}
		tracker.Hooks.OnEventSaved = func(dir string) error {
			if err := telemetry.SaveEvent(dir, dwarfSource); err != nil {
				fmt.Fprintln(os.Stderr, "save DWARF metadata:", err)
			} else {
				openEventDir = ""
			}
			return enc.Encode(map[string]any{"type": "event", "directory": dir})
		}
	}
	err := tracker.Run()
	if telemetry != nil {
		telemetry.Close()
		if openEventDir != "" {
			if err := telemetry.SaveEvent(openEventDir, dwarfSource); err != nil {
				fmt.Fprintln(os.Stderr, "save DWARF metadata:", err)
			}
		}
	}
	if review != nil {
		if err == nil && frames == 0 {
			err = errors.New("input video did not deliver any frames")
		}
		if err == nil {
			var reviewFrames int
			reviewFrames, err = review.finish(stopCh, sessionDir, videoInfo)
			if err == nil {
				err = finishFileSession(stopCh, sessionDir, fullVideoPath, filepath.Base(*input), frames, reviewFrames, foundTracks, enc)
			}
		}
		review.close()
	}
	if err != nil {
		if sessionDir != "" {
			os.RemoveAll(sessionDir)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func finishFileSession(stop <-chan struct{}, dir, video, source string, frames, reviewFrames int, foundTracks bool, enc *json.Encoder) error {
	select {
	case <-stop:
		return engine.ErrStopTracking
	default:
	}
	summary := map[string]any{"type": "tracking_session", "source": source, "frames": frames, "created_at": time.Now().UTC()}
	if reviewFrames > 0 {
		summary["untracked_detection_frames"] = reviewFrames
	}
	if foundTracks && video != "" {
		if err := exportFullVideo(stop, dir, video, enc); err != nil {
			return err
		}
		summary["tracked_video"] = "tracked.mp4"
	}
	if !foundTracks {
		if err := os.Remove(filepath.Join(dir, "tracking.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.RemoveAll(filepath.Join(dir, "track_crops")); err != nil {
			return err
		}
		summary["no_tracks"] = true
	}
	data, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "event.json"), data, 0640); err != nil {
		return err
	}
	return enc.Encode(map[string]any{"type": "session", "directory": dir, "no_tracks": !foundTracks})
}

func exportFullVideo(stop <-chan struct{}, dir, input string, enc *json.Encoder) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = enc.Encode(map[string]any{"type": "export", "status": "Encoding full tracked video"})
	output := filepath.Join(dir, "tracked.mp4")
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", input, "-an", "-vf", "pad=ceil(iw/2)*2:ceil(ih/2)*2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-movflags", "+faststart", output)
	if data, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("encode tracked video: %w: %s", err, data)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Remove(input)
}
