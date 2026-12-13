package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type originalVideoConversion struct {
	id     string
	frames int
}

func (s *Server) trackingOriginalVideoProgress(w http.ResponseWriter, r *http.Request) {
	s.tracking.videoProgressMu.Lock()
	percent := s.tracking.videoPercent[r.PathValue("id")]
	s.tracking.videoProgressMu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	var response struct {
		Percent *int `json:"percent"`
	}
	if percent >= 0 {
		response.Percent = &percent
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) setOriginalVideoProgress(id string, percent int) {
	s.tracking.videoProgressMu.Lock()
	if s.tracking.videoPercent == nil {
		s.tracking.videoPercent = make(map[string]int)
	}
	s.tracking.videoPercent[id] = percent
	s.tracking.videoProgressMu.Unlock()
}

func (s *Server) convertTrackingVideo(ctx context.Context, cmd *exec.Cmd, input *os.File, conversion originalVideoConversion) (runErr error) {
	if conversion.id == "" {
		return cmd.Run()
	}
	s.setOriginalVideoProgress(conversion.id, 0)
	defer func() {
		if runErr != nil {
			s.setOriginalVideoProgress(conversion.id, 0)
		}
	}()
	totalFrames := conversion.frames
	var durationUS int64
	if totalFrames <= 0 {
		totalFrames, durationUS = probeProgressTotals(ctx, input)
	}
	if totalFrames <= 0 && durationUS <= 0 {
		s.setOriginalVideoProgress(conversion.id, -1)
		return cmd.Run()
	}

	cmd.Args = append([]string{cmd.Args[0], "-progress", "pipe:1", "-nostats"}, cmd.Args[1:]...)
	stream, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	field, total := "frame", int64(totalFrames)
	if totalFrames <= 0 {
		field, total = "out_time_us", durationUS
	}
	last := 0
	scanner := bufio.NewScanner(stream)
	for scanner.Scan() {
		key, value, _ := strings.Cut(scanner.Text(), "=")
		if key != field {
			continue
		}
		count, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || count <= 0 {
			continue
		}
		// Leave room for muxing and publishing the finished cache file.
		percent := min(int(100*float64(min(count, total))/float64(total)), 99)
		if percent > last {
			s.setOriginalVideoProgress(conversion.id, percent)
			last = percent
		}
	}
	if scanner.Err() != nil {
		_ = cmd.Process.Kill()
	}
	return errors.Join(scanner.Err(), cmd.Wait())
}

func probeProgressTotals(ctx context.Context, input *os.File) (frames int, durationUS int64) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=nb_frames,duration:format=duration", "-of", "json", "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{input}
	data, err := cmd.Output()
	if err != nil {
		return 0, 0
	}
	var result struct {
		Streams []struct {
			Frames   string `json:"nb_frames"`
			Duration string `json:"duration"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if json.Unmarshal(data, &result) != nil || len(result.Streams) == 0 {
		return 0, 0
	}
	frames, _ = strconv.Atoi(result.Streams[0].Frames)
	for _, value := range []string{result.Streams[0].Duration, result.Format.Duration} {
		if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds > 0 && seconds < float64(math.MaxInt64)/1e6 {
			return frames, int64(seconds * 1e6)
		}
	}
	return frames, 0
}
