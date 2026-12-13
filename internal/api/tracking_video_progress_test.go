package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jlambert/trackflights/internal/jobs"
)

func TestOriginalVideoPreparationSurvivesDisconnectAndIsReused(t *testing.T) {
	s := newTestServer(t)
	dir := filepath.Join(s.trackingEventsRoot(), "event")
	if err := os.MkdirAll(dir, 0750); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"event.json":   `{"frames":10}`,
		"original.avi": "video bytes",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0640); err != nil {
			t.Fatal(err)
		}
	}

	fakeBin := t.TempDir()
	release := filepath.Join(fakeBin, "release")
	t.Setenv("PATH", fakeBin)
	t.Setenv("TRACKFLIGHTS_PROGRESS_TEST_RELEASE", release)
	script := `#!/bin/sh
test "$1 $2" = "-progress pipe:1" || exit 1
for target do :; done
printf 'frame=3\nprogress=continue\n'
while [ ! -f "$TRACKFLIGHTS_PROGRESS_TEST_RELEASE" ]; do /bin/sleep .02; done
printf 'frame=10\nprogress=end\n'
/bin/cp /proc/self/fd/3 "$target"
`
	if err := os.WriteFile(filepath.Join(fakeBin, "ffmpeg"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.jobs.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	handler := s.Handler()
	percent := func(id string) int {
		t.Helper()
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/"+id+"/original-video-progress", nil))
		var payload struct {
			Percent *int `json:"percent"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); res.Code != http.StatusOK || err != nil || payload.Percent == nil {
			t.Fatalf("progress response: %d %q (%v)", res.Code, res.Body.String(), err)
		}
		return *payload.Percent
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	requestCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	video := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequestWithContext(requestCtx, http.MethodGet, "/api/v1/tracking/events/event/original-video", nil))
		video <- res
	}()
	for percent("event") != 30 {
		select {
		case <-ctx.Done():
			t.Fatal("did not report conversion progress")
		case res := <-video:
			t.Fatalf("conversion stopped early: %d %q", res.Code, res.Body.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if got := percent("another-event"); got != 0 {
		t.Fatalf("unrelated event progress = %d", got)
	}
	disconnect()
	select {
	case res := <-video:
		if res.Body.Len() != 0 {
			t.Fatalf("disconnected request received %q", res.Body.String())
		}
	case <-ctx.Done():
		t.Fatal("disconnected request kept waiting for preparation")
	}
	status := httptest.NewRecorder()
	handler.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/event/original-video-timing", nil))
	if status.Code != http.StatusOK || status.Body.String() != "null\n" {
		t.Fatalf("unfinished video was offered for playback: %d %q", status.Code, status.Body.String())
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for percent("event") != 100 {
		select {
		case <-ctx.Done():
			t.Fatal("preparation did not finish in the background")
		case <-time.After(10 * time.Millisecond):
		}
	}
	files, err := os.ReadDir(filepath.Join(s.dataRoot, "tracking-playback"))
	if err != nil || len(files) != 1 || files[0].Name()[0] == '.' {
		t.Fatalf("expected one finished playback file: %v %v", files, err)
	}
	if err := os.Remove(filepath.Join(fakeBin, "ffmpeg")); err != nil {
		t.Fatal(err)
	}
	restarted := NewServer(s.logger, s.currentConfig(), s.store, jobs.NewManager(t.Context()), s.flights, s.dataRoot).Handler()
	status = httptest.NewRecorder()
	restarted.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/event/original-video-timing", nil))
	if status.Code != http.StatusOK || status.Body.String() != "{\"prepared\":true}\n" {
		t.Fatalf("saved video not reported by the restarted server: %d %q", status.Code, status.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/event/original-video", nil)
	req.Header.Set("Range", "bytes=0-4")
	res := httptest.NewRecorder()
	restarted.ServeHTTP(res, req)
	if res.Code != http.StatusPartialContent || res.Body.String() != "video" {
		t.Fatalf("reopened playback without FFmpeg: %d %q", res.Code, res.Body.String())
	}
}
