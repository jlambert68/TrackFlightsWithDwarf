package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jlambert/trackflights/internal/dwarf"
	"github.com/jlambert/trackflights/internal/flight"
	"github.com/jlambert/trackflights/internal/jobs"
)

type planeQueue struct {
	mu    sync.Mutex
	items map[string]capture
	slot  chan struct{}
}
type observation struct {
	At     time.Time
	Target flight.Target
	Camera flight.Angles
	Locked bool
}
type capture struct {
	ID, Host, ICAO, Reason, Status, Error string
	Start, End                            time.Time
	Test                                  bool
	ShutterMS                             int
	Before                                dwarf.Album
	Samples                               []observation
	Files                                 []clip
}
type clip struct {
	Media     dwarf.Media
	Name, Job string
	Result    *localResults
}

func (s *Server) captureRoot() string { return filepath.Join(s.dataRoot, "plane-captures") }
func (s *Server) saveCapture(c capture) error {
	dir := s.captureRoot()
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, c.ID+".json")
	if err = os.WriteFile(file+".tmp", b, 0600); err != nil {
		return err
	}
	if err = os.Rename(file+".tmp", file); err != nil {
		return err
	}
	s.media.mu.Lock()
	defer s.media.mu.Unlock()
	c.Files = slices.Clone(c.Files)
	s.media.items[c.ID] = c
	return nil
}
func (s *Server) recoverCaptures() {
	s.media.items = make(map[string]capture)
	s.media.slot = make(chan struct{}, 1)
	var pending []capture
	entries, _ := os.ReadDir(s.captureRoot())
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var c capture
		b, err := os.ReadFile(filepath.Join(s.captureRoot(), e.Name()))
		if err != nil || json.Unmarshal(b, &c) != nil || c.ID+".json" != e.Name() {
			s.logger.Warn("Unreadable plane capture", "file", e.Name())
			continue
		}
		if c.Status == "recording" {
			c.End = time.Now().UTC()
			c.Reason = "interrupted"
			c.Status = "finalizing"
		}
		s.media.items[c.ID] = c
		pending = append(pending, c)
	}
	for _, c := range pending {
		if c.Status != "complete" && c.Status != "failed" {
			s.enqueue(c)
		}
	}
}
func (s *Server) downloads(w http.ResponseWriter, r *http.Request) {
	s.media.mu.Lock()
	items := []capture{}
	for _, c := range s.media.items {
		c.Samples = nil
		c.Before = dwarf.Album{}
		items = append(items, c)
	}
	s.media.mu.Unlock()
	slices.SortFunc(items, func(a, b capture) int { return b.Start.Compare(a.Start) })
	writeJSON(w, 200, map[string]any{"items": items})
}
func (s *Server) retryCapture(w http.ResponseWriter, r *http.Request) {
	if !planeAction(w, r) {
		return
	}
	s.media.mu.Lock()
	c, ok := s.media.items[r.PathValue("id")]
	if ok && c.Status == "failed" {
		c.Status = "finalizing"
		c.Error = ""
		s.media.items[c.ID] = c
	} else {
		ok = false
	}
	s.media.mu.Unlock()
	if !ok {
		http.Error(w, "capture is not retryable", 409)
		return
	}
	s.enqueue(c)
	w.WriteHeader(202)
}
func (s *Server) enqueue(c capture) {
	c.Files = slices.Clone(c.Files)
	s.jobs.Start("plane-media", func(ctx context.Context, progress func(float64, string)) error {
		err := s.processCapture(ctx, &c, progress)
		if ctx.Err() != nil {
			c.Status = "failed"
			c.Error = "Interrupted. Retry to resume."
			// Leave recoverable work on disk during server shutdown.
			s.media.mu.Lock()
			c.Files = slices.Clone(c.Files)
			s.media.items[c.ID] = c
			s.media.mu.Unlock()
			return ctx.Err()
		}
		if err != nil {
			c.Error = err.Error()
			c.Status = "failed"
		} else {
			c.Status = "complete"
		}
		return errors.Join(err, s.saveCapture(c))
	})
}
func waitPlane(ctx context.Context, t time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(t):
		return nil
	}
}
func (s *Server) locate(ctx context.Context, c *capture, client *dwarf.Client) error {
	var previous []dwarf.Media
	var err error
	for attempt := 0; attempt < 12; attempt++ {
		if e := waitPlane(ctx, time.Duration(min(5, attempt+1))*time.Second); e != nil {
			return e
		}
		var album dwarf.Album
		album, err = client.Album(ctx)
		if err != nil {
			continue
		}
		files := album.NewFiles(c.Before, c.Start, c.End)
		if len(files) == 0 || !slices.Equal(files, previous) {
			previous = files
			continue
		}
		slices.SortFunc(files, func(a, b dwarf.Media) int { return strings.Compare(a.Path, b.Path) })
		// Split segments must form a continuous sequence. Never guess between overlapping recordings.
		for i, m := range files {
			if m.Size <= 0 {
				return errors.New("video has no size, retry after finalization")
			}
			if i > 0 {
				prior := files[i-1]
				gap := m.Modified - prior.Modified - prior.Duration
				if prior.Duration <= 0 || gap < -1 || gap > 2 {
					return errors.New("ambiguous album matches, review on camera")
				}
			}
			c.Files = append(c.Files, clip{Media: m, Name: fmt.Sprintf("plane-%s-%03d.mp4", c.ID, i)})
		}
		return nil
	}
	return errors.Join(errors.New("no stable new telephoto recording in album"), err)
}
func (s *Server) processCapture(ctx context.Context, c *capture, progress func(float64, string)) error {
	client := dwarf.NewClient(c.Host)
	if len(c.Files) == 0 {
		if err := s.locate(ctx, c, client); err != nil {
			c.Files = nil
			return err
		}
	}
	// Identify recordings promptly even if a prior clip is still being analysed.
	select {
	case s.media.slot <- struct{}{}:
		defer func() { <-s.media.slot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.trackingRoot(), 0750); err != nil {
		return err
	}
	if err := os.MkdirAll(s.trackingEventsRoot(), 0750); err != nil {
		return err
	}
	for i := range c.Files {
		f := &c.Files[i]
		if f.Result != nil {
			continue
		}
		if filepath.Base(f.Name) != f.Name || !strings.HasPrefix(f.Name, "plane-") {
			return errors.New("invalid capture filename")
		}
		s.media.mu.Lock()
		for _, other := range s.media.items {
			if other.Host == c.Host && other.ID != c.ID {
				for _, file := range other.Files {
					if file.Media.Path == f.Media.Path {
						s.media.mu.Unlock()
						return fmt.Errorf("album entry already assigned to %s", other.ID)
					}
				}
			}
		}
		s.media.mu.Unlock()
		c.Status = "downloading"
		if err := s.saveCapture(*c); err != nil {
			return err
		}
		dest := filepath.Join(s.trackingRoot(), f.Name)
		if dwarf.VerifyFile(ctx, dest, f.Media.Size) != nil {
			var err error
			for attempt := 0; attempt < 3; attempt++ {
				if attempt > 0 {
					if e := waitPlane(ctx, time.Duration(attempt)*3*time.Second); e != nil {
						return e
					}
				}
				if attempt > 0 {
					if album, e := client.Album(ctx); e == nil {
						for _, m := range album.Files {
							if m.Path == f.Media.Path && m.Size > 0 {
								f.Media = m
							}
						}
					}
				}
				if err = client.Download(ctx, f.Media, dest); err == nil {
					break
				}
			}
			if err != nil {
				if ctx.Err() == nil {
					_ = os.Rename(dest+".part", dest+".quarantine")
				}
				return err
			}
		}
		if f.Job != "" {
			if result := s.recoveredResult(f.Name); result != nil {
				f.Result = result
				continue
			}
		}
		c.Status = "queued"
		if err := s.saveCapture(*c); err != nil {
			return err
		}
		var result localResults
		var job jobs.Job
		for {
			var busy bool
			job, busy = s.submitTracking(func(workerCtx context.Context, update func(float64, string)) error {
				opts := trackingOptions{}
				if c.Test {
					area := 500.
					opts.MinArea = &area
				}
				return s.runTracking(workerCtx, trackingWorkerPath(), "file", dest, "general", true, false, false, opts, nil, update, &result)
			})
			if !busy {
				break
			}
			if err := waitPlane(ctx, time.Second); err != nil {
				return err
			}
		}
		if job.ID == "" {
			return errors.New("tracking worker not scheduled")
		}
		f.Job = job.ID
		c.Status = "processing"
		if err := s.saveCapture(*c); err != nil {
			s.jobs.Cancel(job.ID)
			return err
		}
		for job.State == jobs.Running || job.State == jobs.Queued {
			if err := waitPlane(ctx, 500*time.Millisecond); err != nil {
				s.jobs.Cancel(job.ID)
				return err
			}
			job = s.jobs.Get(job.ID)
			progress(job.Progress, job.Message)
		}
		if job.State != jobs.Succeeded {
			return fmt.Errorf("video analysis %s: %s", job.State, job.Error)
		}
		f.Result = &result
		if err := s.saveCapture(*c); err != nil {
			return err
		}
	}
	return nil
}
func (s *Server) discardEmpty(c capture) {
	s.media.mu.Lock()
	defer s.media.mu.Unlock()
	delete(s.media.items, c.ID)
	_ = os.Remove(filepath.Join(s.captureRoot(), c.ID+".json"))
}

// A worker may have finished writing its session before the server exited.
// Only a matching completed session is proof that the input was processed.
func (s *Server) recoveredResult(input string) *localResults {
	entries, _ := os.ReadDir(s.trackingEventsRoot())
	var result localResults
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.trackingEventsRoot(), entry.Name(), "event.json"))
		if err != nil {
			continue
		}
		var v struct {
			Source, Type string
			NoTracks     bool `json:"no_tracks"`
		}
		if json.Unmarshal(b, &v) != nil || v.Source != input {
			continue
		}
		if v.Type == "tracking_session" {
			result.Session = entry.Name()
			result.NoTracks = v.NoTracks
		} else {
			result.Events = append(result.Events, entry.Name())
		}
	}
	if result.Session == "" {
		return nil
	}
	return &result
}
