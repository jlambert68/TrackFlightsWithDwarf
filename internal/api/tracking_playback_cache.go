package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

type videoPreparation struct {
	done chan struct{}
	err  error
}

func (s *Server) trackingPlaybackPath(source string, info os.FileInfo, fps float64, segment videoSegment) string {
	key := fmt.Sprintf("%s\x00%d\x00%d\x00%.12g", source, info.Size(), info.ModTime().UnixNano(), fps)
	if segment.frames > 0 {
		key += fmt.Sprintf("\x00%d\x00%d", segment.start, segment.frames)
	}
	return filepath.Join(s.dataRoot, "tracking-playback", fmt.Sprintf("%x.mp4", sha256.Sum256([]byte(key))))
}

func playbackFileReady(path string) (bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("playback destination is not a regular file")
	}
	return info.Size() > 0, nil
}

func (s *Server) serveTrackingVideo(w http.ResponseWriter, r *http.Request, input *os.File, sourceKey string, fps float64, segment videoSegment, conversion originalVideoConversion) {
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	cachePath := s.trackingPlaybackPath(sourceKey, info, fps, segment)
	preparation, err := s.prepareTrackingVideo(input, cachePath, fps, segment, conversion)
	if preparation != nil {
		select {
		case <-r.Context().Done():
			return
		case <-preparation.done:
			err = preparation.err
		}
	}
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			http.Error(w, "playback preparation was canceled", http.StatusServiceUnavailable)
		} else if errors.Is(err, exec.ErrNotFound) {
			http.Error(w, "FFmpeg is required to prepare video playback", http.StatusServiceUnavailable)
		} else {
			s.logger.Warn("could not prepare tracking video", "error", err)
			http.Error(w, "could not prepare video for playback", http.StatusInternalServerError)
		}
		return
	}
	if conversion.id != "" {
		s.setOriginalVideoProgress(conversion.id, 100)
	}
	video, err := os.Open(cachePath)
	if err != nil {
		http.Error(w, "cannot open converted video", http.StatusInternalServerError)
		return
	}
	defer video.Close()
	stat, err := video.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		http.Error(w, "cannot access converted video", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, "tracked.mp4", stat.ModTime(), video)
}

func (s *Server) prepareTrackingVideo(input *os.File, cachePath string, fps float64, segment videoSegment, conversion originalVideoConversion) (*videoPreparation, error) {
	s.tracking.videoMu.Lock()
	defer s.tracking.videoMu.Unlock()
	if ready, err := playbackFileReady(cachePath); ready || err != nil {
		return nil, err
	}
	if pending := s.tracking.videoPreparations[cachePath]; pending != nil {
		return pending, nil
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}
	// Reopen the already resolved file so preparation can outlive the browser's
	// request without resolving the original path again.
	source, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", input.Fd()))
	if err != nil {
		return nil, err
	}
	pending := &videoPreparation{done: make(chan struct{})}
	if s.tracking.videoPreparations == nil {
		s.tracking.videoPreparations = make(map[string]*videoPreparation)
	}
	s.tracking.videoPreparations[cachePath] = pending
	if conversion.id != "" {
		s.setOriginalVideoProgress(conversion.id, 0)
	}
	job := s.jobs.Start("video-playback", func(ctx context.Context, _ func(float64, string)) error {
		err := s.encodeTrackingPlayback(ctx, ffmpeg, source, cachePath, fps, segment, conversion)
		source.Close()
		if err != nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil && conversion.id != "" {
			s.setOriginalVideoProgress(conversion.id, 100)
		}
		s.tracking.videoMu.Lock()
		delete(s.tracking.videoPreparations, cachePath)
		pending.err = err
		close(pending.done)
		s.tracking.videoMu.Unlock()
		return err
	})
	if job.ID == "" {
		delete(s.tracking.videoPreparations, cachePath)
		source.Close()
		return nil, context.Canceled
	}
	return pending, nil
}

func (s *Server) encodeTrackingPlayback(ctx context.Context, ffmpeg string, input *os.File, cachePath string, fps float64, segment videoSegment, conversion originalVideoConversion) error {
	s.tracking.videoEncoderMu.Lock()
	defer s.tracking.videoEncoderMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if ready, err := playbackFileReady(cachePath); ready || err != nil {
		return err
	}
	dir := filepath.Dir(cachePath)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".video-*.mp4")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Close(); err != nil {
		return err
	}

	filter := "pad=ceil(iw/2)*2:ceil(ih/2)*2"
	if fps > 0 {
		filter = fmt.Sprintf("setpts=N/(%.12g*TB),%s", fps, filter)
	}
	if segment.frames > 0 {
		filter = fmt.Sprintf("trim=start_frame=%d:end_frame=%d,%s", segment.start, segment.start+segment.frames, filter)
	}
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", "/proc/self/fd/3", "-an"}
	if fps > 0 {
		args = append(args, "-r", strconv.FormatFloat(fps, 'g', 12, 64))
	}
	args = append(args, "-vf", filter, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-movflags", "+faststart", tempPath)
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	cmd.ExtraFiles = []*os.File{input}
	if err := s.convertTrackingVideo(ctx, cmd, input, conversion); err != nil {
		return err
	}
	if ready, err := playbackFileReady(tempPath); err != nil {
		return err
	} else if !ready {
		return fmt.Errorf("encoded playback file is empty")
	}
	return os.Rename(tempPath, cachePath)
}
