// Package sdr receives rtl_adsb frames and forwards a bounded time window.
package sdr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jlambert/trackflights/internal/flight/adsb"
	"github.com/jlambert/trackflights/internal/sdr/nostrpub"
)

type Frame struct {
	ID       uint64    `json:"id"`
	Frame    string    `json:"frame"`
	Received time.Time `json:"received"`
}
type Service struct {
	mu         sync.Mutex
	frames     []Frame
	next       uint64
	cancel     context.CancelFunc
	client     *http.Client
	running    bool
	lastSignal time.Time
	onSignal   func(string, time.Time)
}

func New() *Service { return &Service{client: &http.Client{Timeout: 5 * time.Second}} }
func (s *Service) prune(now time.Time) {
	n := 0
	for n < len(s.frames) && now.Sub(s.frames[n].Received) > 15*time.Minute {
		n++
	}
	if n > 0 {
		s.frames = append([]Frame(nil), s.frames[n:]...)
	}
}
func (s *Service) SetSignalHandler(handler func(string, time.Time)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onSignal = handler
}
func (s *Service) Add(line string) {
	message, err := adsb.DecodeLine(line)
	if err != nil {
		return
	}
	s.mu.Lock()
	now := time.Now().UTC()
	s.prune(now)
	s.next++
	s.lastSignal = now
	s.frames = append(s.frames, Frame{s.next, line, now})
	handler := s.onSignal
	s.mu.Unlock()
	if handler != nil {
		handler(message.Raw, now)
	}
}

func (s *Service) History(after uint64) []Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(time.Now())
	out := make([]Frame, 0)
	for _, f := range s.frames {
		if f.ID > after {
			out = append(out, f)
		}
	}
	return out
}

// SignalStatus describes valid ADS-B frames received in the last 30 seconds.
func (s *Service) SignalStatus() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return "receiver_unavailable"
	}
	if s.lastSignal.IsZero() || time.Since(s.lastSignal) > 30*time.Second {
		return "no_signal"
	}
	return "receiving"
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/schemas/flight-signals", nostrpub.SchemasHandler)
	mux.HandleFunc("GET /api/v1/schemas/flight-signals/{version}", nostrpub.SchemaHandler)
	mux.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"signal": s.SignalStatus()})
	})
	mux.HandleFunc("GET /api/v1/history", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.History(0))
	})
	mux.HandleFunc("POST /api/v1/subscription", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL string `json:"url"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		u, err := url.Parse(req.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			http.Error(w, "invalid callback URL", 400)
			return
		}
		s.mu.Lock()
		if s.cancel != nil {
			s.cancel()
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.cancel = cancel
		s.mu.Unlock()
		go s.deliver(ctx, req.URL)
		w.WriteHeader(http.StatusAccepted)
	})
	return mux
}

// A subscription replays the retained window and then follows new frames in order.
// Any unsuccessful request ends it; the main application can subscribe again.
func (s *Service) deliver(ctx context.Context, target string) {
	defer s.client.CloseIdleConnections()
	var cursor uint64
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		frames := s.History(cursor)
		if len(frames) > 500 {
			frames = frames[:500]
		}
		body, _ := json.Marshal(frames)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-SDR-Signal", s.SignalStatus())
		resp, err := s.client.Do(req)
		if err != nil {
			return
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return
		}
		if len(frames) > 0 {
			cursor = frames[len(frames)-1].ID
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Service) Read(ctx context.Context, r io.Reader) error {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.Add(strings.TrimSpace(scanner.Text()))
	}
	return scanner.Err()
}
func (s *Service) RunReceiver(ctx context.Context, device, gain, ppm string) error {
	args := []string{"-d", device, "-p", ppm}
	if gain != "" && gain != "auto" {
		args = append(args, "-g", gain)
	}
	cmd := exec.CommandContext(ctx, "rtl_adsb", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("start rtl_adsb for device %q: %w", device, err)
	}
	s.mu.Lock()
	s.running = true
	s.lastSignal = time.Time{}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.running = false; s.mu.Unlock() }()
	readErr := s.Read(ctx, stdout)
	waitErr := cmd.Wait()
	if err := errors.Join(readErr, waitErr); err != nil {
		return fmt.Errorf("rtl_adsb device %q: %w", device, err)
	}
	return nil
}
