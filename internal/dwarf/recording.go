package dwarf

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	RecordingFile = "dwarf-camera.json"
	readInterval  = 5 * time.Second
	preRollWindow = 20 * time.Second
)

// Source identifies the live DWARF stream and any manually measured pointing.
type Source struct {
	Host string `json:"host"`
	Lens string `json:"lens"`
	Pointing
}

type Recording struct {
	mu      sync.Mutex
	samples []Snapshot
	open    bool
	cancel  context.CancelFunc
	done    chan struct{}
}

// StartRecording samples independently of video decoding. A slow or offline
// camera API must not hold up the recording.
func StartRecording(source Source) *Recording {
	ctx, cancel := context.WithCancel(context.Background())
	r := &Recording{cancel: cancel, done: make(chan struct{})}
	client := NewClient(source.Host)
	go func() {
		defer close(r.done)
		defer client.http.CloseIdleConnections()
		ticker := time.NewTicker(readInterval)
		defer ticker.Stop()
		for {
			sample := client.Read(ctx, source.Lens)
			sample.ApplyManualPointing(source.Pointing)
			if ctx.Err() != nil {
				return
			}
			r.add(sample)
			select {
			case <-ticker.C:
			case <-ctx.Done():
				return
			}
		}
	}()
	return r
}

func (r *Recording) add(sample Snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samples = append(r.samples, sample)
	if !r.open {
		r.trim(sample.CapturedAt.Add(-preRollWindow))
	}
}

func (r *Recording) trim(earliest time.Time) {
	first := 0
	for first < len(r.samples) && r.samples[first].CapturedAt.Before(earliest) {
		first++
	}
	copy(r.samples, r.samples[first:])
	clear(r.samples[len(r.samples)-first:])
	r.samples = r.samples[:len(r.samples)-first]
}

func (r *Recording) BeginEvent() {
	r.mu.Lock()
	r.open = true
	r.mu.Unlock()
}

func (r *Recording) SaveEvent(directory string, source Source) error {
	file, err := os.Open(filepath.Join(directory, "event.json"))
	if err != nil {
		return err
	}
	defer file.Close()
	var period struct {
		StartedAt time.Time `json:"started_at"`
		EndedAt   time.Time `json:"ended_at"`
	}
	if err = json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&period); err != nil {
		return err
	}
	if period.StartedAt.IsZero() || period.EndedAt.Before(period.StartedAt) {
		return errors.New("invalid event times for DWARF metadata")
	}
	r.mu.Lock()
	samples := []Snapshot{}
	var preceding *Snapshot
	earliest := period.StartedAt.Add(-2 * readInterval)
	for _, sample := range r.samples {
		if sample.CapturedAt.Before(period.StartedAt) && !sample.CapturedAt.Before(earliest) {
			preceding = &sample
		}
		if !sample.CapturedAt.Before(period.StartedAt) && !sample.CapturedAt.After(period.EndedAt) {
			samples = append(samples, sample)
		}
	}
	if len(samples) != 0 {
		preceding = nil
	}
	r.open = false
	r.trim(period.EndedAt.Add(-preRollWindow))
	r.mu.Unlock()
	return WriteJSON(directory, RecordingFile, struct {
		StartedAt       time.Time  `json:"started_at"`
		EndedAt         time.Time  `json:"ended_at"`
		Lens            string     `json:"lens"`
		Manual          Pointing   `json:"manual_pointing"`
		Samples         []Snapshot `json:"samples"`
		PrecedingSample *Snapshot  `json:"preceding_sample,omitempty"`
	}{period.StartedAt, period.EndedAt, source.Lens, source.Pointing, samples, preceding})
}

func (r *Recording) Close() {
	r.cancel()
	<-r.done
}

// WriteJSON publishes a complete document so the replay UI never reads a
// partially written snapshot.
func WriteJSON(directory, filename string, data any) error {
	tmp, err := os.CreateTemp(directory, ".dwarf-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	encoder := json.NewEncoder(tmp)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(data), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(directory, filename))
}
