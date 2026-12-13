package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrackingUploadRejectsOversizedRequest(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tracking/inputs", nil)
	req.ContentLength = maxTrackingVideoBytes + (1 << 20) + 1
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusRequestEntityTooLarge || !strings.Contains(res.Body.String(), "10 GiB") {
		t.Fatalf("oversized upload: %d %q", res.Code, res.Body.String())
	}
}

func TestTrackingUploadDiscardsIncompleteVideo(t *testing.T) {
	s := newTestServer(t)
	var data bytes.Buffer
	writer := multipart.NewWriter(&data)
	part, err := writer.CreateFormFile("video", "interrupted.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("partial file with no closing multipart boundary")); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tracking/inputs", &data)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("incomplete upload: %d %q", res.Code, res.Body.String())
	}
	files, err := os.ReadDir(s.trackingRoot())
	if err != nil || len(files) != 0 {
		t.Fatalf("incomplete upload left files: %v, %v", files, err)
	}
}

func TestTrackingVideoAndWorker(t *testing.T) {
	s := newTestServer(t)
	worker := filepath.Join(t.TempDir(), "worker")
	argsFile := filepath.Join(t.TempDir(), "worker-args")
	t.Setenv("TRACKFLIGHTS_TEST_ARGS_FILE", argsFile)
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$TRACKFLIGHTS_TEST_ARGS_FILE\"\nprintf '%s\\n' '{\"type\":\"frame\",\"frame\":42,\"progress\":0.5,\"status\":\"tracking\",\"jpeg\":\"/9j/2Q==\"}'\n"
	if err := os.WriteFile(worker, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKFLIGHTS_TRACKING_WORKER", worker)
	var data bytes.Buffer
	form := multipart.NewWriter(&data)
	part, err := form.CreateFormFile("video", "test.mp4")
	if err != nil {
		t.Fatal(err)
	}
	part.Write([]byte("fixture"))
	form.Close()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tracking/inputs", &data)
	request.Header.Set("Content-Type", form.FormDataContentType())
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, request)
	if res.Code != 201 {
		t.Fatal(res.Code, res.Body.String())
	}
	var upload struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &upload); err != nil {
		t.Fatal(err)
	}
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/v1/tracking/start", strings.NewReader(`{"mode":"file","input":"`+upload.ID+`","profile":"general","trackingAreaPercent":75}`)))
	if res.Code != 202 {
		t.Fatal(res.Code, res.Body.String())
	}
	var job struct {
		ID string `json:"id"`
	}
	json.Unmarshal(res.Body.Bytes(), &job)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && s.jobs.Get(job.ID).State != "succeeded" {
		time.Sleep(10 * time.Millisecond)
	}
	if j := s.jobs.Get(job.ID); j.State != "succeeded" {
		t.Fatalf("tracking: %+v", j)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil || !strings.Contains(string(args), "-original=true\n") {
		t.Fatalf("original event video is not enabled by default: %s %v", args, err)
	}
	if !strings.Contains(string(args), "-tracking-area-percent\n75\n") {
		t.Fatalf("tracking area did not reach the worker: %s", args)
	}
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/preview", nil))
	if res.Code != 200 || !bytes.Equal(res.Body.Bytes(), []byte{0xff, 0xd8, 0xff, 0xd9}) {
		t.Fatalf("preview %d %x", res.Code, res.Body.Bytes())
	}
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/v1/tracking/start", strings.NewReader(`{"mode":"file","input":"`+upload.ID+`","profile":"general","threshold":256}`)))
	if res.Code != 400 {
		t.Fatalf("invalid threshold status %d", res.Code)
	}
	for _, invalidArea := range []string{"0", "101"} {
		res = httptest.NewRecorder()
		body := `{"mode":"file","input":"` + upload.ID + `","profile":"general","trackingAreaPercent":` + invalidArea + `}`
		s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/v1/tracking/start", strings.NewReader(body)))
		if res.Code != 400 {
			t.Fatalf("tracking area %s: got status %d, want 400", invalidArea, res.Code)
		}
	}
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/v1/tracking/start", strings.NewReader(`{"mode":"file","input":"../secret.mp4","profile":"general"}`)))
	if res.Code != 400 {
		t.Fatalf("traversal status %d", res.Code)
	}
}
func TestTrackingEventFilesAreConfined(t *testing.T) {
	s := newTestServer(t)
	root := s.trackingEventsRoot()
	if err := os.MkdirAll(filepath.Join(root, "event-one"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "event-one", "event.json"), []byte(`{"count":1}`), 0644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.json")
	os.WriteFile(outside, []byte(`{"secret":true}`), 0644)
	os.Symlink(outside, filepath.Join(root, "event-one", "escape.json"))
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events", nil))
	if res.Code != 200 || !strings.Contains(res.Body.String(), "event-one") {
		t.Fatal(res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/event-one/files/escape.json", nil))
	if res.Code != 404 {
		t.Fatalf("symlink escaped root: %d", res.Code)
	}
}

func TestTrackingObjectNamesPersistAndStayInsideEvent(t *testing.T) {
	s := newTestServer(t)
	dir := filepath.Join(s.trackingEventsRoot(), "event-one")
	if err := os.MkdirAll(dir, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "event.json"), []byte(`{}`), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "track_names.json"), []byte(`{"2":"Existing"}`), 0640); err != nil {
		t.Fatal(err)
	}
	cropDir := filepath.Join(dir, "track_crops", "object_0032")
	if err := os.MkdirAll(cropDir, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cropDir, "frame_000010_000001000ms.jpg"), []byte("image"), 0640); err != nil {
		t.Fatal(err)
	}
	cropRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(cropRes, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/event-one/objects/32/crops", nil))
	if cropRes.Code != 200 || !strings.Contains(cropRes.Body.String(), "frame_000010_000001000ms.jpg") {
		t.Fatalf("crop list: %d %s", cropRes.Code, cropRes.Body.String())
	}
	files := httptest.NewRecorder()
	s.Handler().ServeHTTP(files, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/event-one/files", nil))
	var listing struct{ ObjectThumbnails map[int]string }
	if files.Code != http.StatusOK || json.Unmarshal(files.Body.Bytes(), &listing) != nil ||
		listing.ObjectThumbnails[32] != "track_crops/object_0032/frame_000010_000001000ms.jpg" {
		t.Fatalf("object thumbnails: %d %s", files.Code, files.Body.String())
	}
	put := httptest.NewRecorder()
	s.Handler().ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/v1/tracking/events/event-one/names/32", strings.NewReader(`{"name":"Helicopter"}`)))
	if put.Code != 200 {
		t.Fatal(put.Code, put.Body.String())
	}
	get := httptest.NewRecorder()
	s.Handler().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/event-one/names", nil))
	var names map[string]string
	if err := json.Unmarshal(get.Body.Bytes(), &names); err != nil || names["32"] != "Helicopter" || names["2"] != "Existing" {
		t.Fatalf("names: %s (%v)", get.Body.String(), err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "track_names.json"))
	if err != nil || !strings.Contains(string(data), "Helicopter") {
		t.Fatalf("names not saved: %s %v", data, err)
	}
	invalid := httptest.NewRecorder()
	s.Handler().ServeHTTP(invalid, httptest.NewRequest(http.MethodPut, "/api/v1/tracking/events/event-one/names/0", strings.NewReader(`{"name":"bad"}`)))
	if invalid.Code != 400 {
		t.Fatalf("invalid id: %d", invalid.Code)
	}
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"secret":"safe"}`), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "track_names.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "track_names.json")); err != nil {
		t.Fatal(err)
	}
	blocked := httptest.NewRecorder()
	s.Handler().ServeHTTP(blocked, httptest.NewRequest(http.MethodPut, "/api/v1/tracking/events/event-one/names/1", strings.NewReader(`{"name":"bad"}`)))
	if blocked.Code == 200 {
		t.Fatal("followed names symlink outside event")
	}
	data, _ = os.ReadFile(outside)
	if string(data) != `{"secret":"safe"}` {
		t.Fatalf("outside file modified: %s", data)
	}
}

func TestTrackingOpenCVIntegration(t *testing.T) {
	worker := os.Getenv("TRACKFLIGHTS_INTEGRATION_WORKER")
	if worker == "" {
		t.Skip("set TRACKFLIGHTS_INTEGRATION_WORKER to run the OpenCV integration test")
	}
	s := newTestServer(t)
	t.Setenv("TRACKFLIGHTS_TRACKING_WORKER", worker)
	video, err := os.ReadFile(filepath.Join("..", "..", "testdata", "tracking", "tele-sample.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	form := multipart.NewWriter(&data)
	part, err := form.CreateFormFile("video", "sample.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(video); err != nil {
		t.Fatal(err)
	}
	form.Close()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tracking/inputs", &data)
	request.Header.Set("Content-Type", form.FormDataContentType())
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, request)
	if res.Code != 201 {
		t.Fatal(res.Code, res.Body.String())
	}
	var upload struct {
		ID string `json:"id"`
	}
	json.Unmarshal(res.Body.Bytes(), &upload)
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/v1/tracking/start", strings.NewReader(`{"mode":"file","input":"`+upload.ID+`","profile":"general","trackingAreaPercent":75,"minArea":6,"slowSpeed":10,"fastSpeed":40,"threshold":200}`)))
	if res.Code != 202 {
		t.Fatal(res.Code, res.Body.String())
	}
	var job struct {
		ID string `json:"id"`
	}
	json.Unmarshal(res.Body.Bytes(), &job)
	deadline := time.Now().Add(20 * time.Second)
	var preview bool
	for time.Now().Before(deadline) {
		s.tracking.mu.Lock()
		preview = len(s.tracking.preview) > 0
		s.tracking.mu.Unlock()
		if preview {
			break
		}
		if j := s.jobs.Get(job.ID); j.State == "failed" {
			t.Fatal(j.Error)
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.jobs.Cancel(job.ID)
	deadline = time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		state := s.jobs.Get(job.ID).State
		if state == "cancelled" || state == "succeeded" || state == "failed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !preview {
		t.Fatal("tracking worker did not produce a preview")
	}
	if state := s.jobs.Get(job.ID).State; state != "cancelled" && state != "succeeded" {
		t.Fatalf("worker did not stop: %s", state)
	}
}

func TestTrackingFullVideoIntegration(t *testing.T) {
	worker := os.Getenv("TRACKFLIGHTS_INTEGRATION_WORKER")
	if worker == "" {
		t.Skip("set TRACKFLIGHTS_INTEGRATION_WORKER to run the OpenCV integration test")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is required")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe is required")
	}
	s := newTestServer(t)
	t.Setenv("TRACKFLIGHTS_TRACKING_WORKER", worker)
	if err := os.MkdirAll(s.trackingRoot(), 0750); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(s.trackingRoot(), "input.mp4")
	writeTrackingTestVideo(t, "ffmpeg", input, true)
	runTrackingFile(t, s, `{"mode":"file","input":"input.mp4","profile":"general","fullVideo":true}`)
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events", nil))
	var listing struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, item := range listing.Items {
		if strings.HasPrefix(item.ID, "session-") {
			id = item.ID
		}
	}
	if id == "" {
		t.Fatalf("missing session: %s", res.Body.String())
	}
	output := filepath.Join(s.trackingEventsRoot(), id, "tracked.mp4")
	metadata, err := os.ReadFile(filepath.Join(s.trackingEventsRoot(), id, "tracking.json"))
	if err != nil {
		t.Fatalf("full session tracking metadata: %v", err)
	}
	var tracking struct {
		Frames []json.RawMessage `json:"frames"`
	}
	if err := json.Unmarshal(metadata, &tracking); err != nil || len(tracking.Frames) != 30 {
		t.Fatalf("full session tracking frames: %d, %v", len(tracking.Frames), err)
	}
	probe := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-count_frames", "-show_entries", "stream=codec_name,nb_read_frames", "-of", "csv=p=0", output)
	if out, err := probe.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "h264,30" {
		t.Fatalf("unexpected video: %v: %s", err, out)
	}
	res = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/"+id+"/files/tracked.mp4", nil)
	request.Header.Set("Range", "bytes=0-31")
	s.Handler().ServeHTTP(res, request)
	if res.Code != http.StatusPartialContent || res.Body.Len() != 32 {
		t.Fatalf("video range request: %d %d", res.Code, res.Body.Len())
	}
}

func TestTrackingFullVideoIntegrationNoMotion(t *testing.T) {
	worker := os.Getenv("TRACKFLIGHTS_INTEGRATION_WORKER")
	if worker == "" {
		t.Skip("set TRACKFLIGHTS_INTEGRATION_WORKER to run the OpenCV integration test")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required to generate the test input")
	}
	for _, test := range []struct {
		name   string
		moving bool
		body   string
	}{
		{"with full export", false, `{"mode":"file","input":"input.mp4","profile":"general","fullVideo":true}`},
		{"without full export", false, `{"mode":"file","input":"input.mp4","profile":"rolling_ball","fullVideo":false}`},
		{"with motion below the speed threshold", true, `{"mode":"file","input":"input.mp4","profile":"general","fullVideo":true,"slowSpeed":10000,"fastSpeed":10000}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newTestServer(t)
			t.Setenv("TRACKFLIGHTS_TRACKING_WORKER", worker)
			if err := os.MkdirAll(s.trackingRoot(), 0750); err != nil {
				t.Fatal(err)
			}
			writeTrackingTestVideo(t, ffmpeg, filepath.Join(s.trackingRoot(), "input.mp4"), test.moving)
			t.Setenv("PATH", t.TempDir()) // The worker needs no ffmpeg executable for this result.
			if message := runTrackingFile(t, s, test.body); message != "No moving objects tracked" {
				t.Fatalf("unexpected completion message %q", message)
			}

			res := httptest.NewRecorder()
			s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events", nil))
			var listing struct {
				Items []struct {
					ID      string `json:"id"`
					Summary struct {
						Source       string `json:"source"`
						Frames       int    `json:"frames"`
						NoTracks     bool   `json:"no_tracks"`
						TrackedVideo string `json:"tracked_video"`
						ReviewFrames int    `json:"untracked_detection_frames"`
					} `json:"summary"`
				} `json:"items"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &listing); err != nil || len(listing.Items) != 1 {
				t.Fatalf("expected one tracking result: %v: %s", err, res.Body.String())
			}
			item := listing.Items[0]
			if item.Summary.Source != "input.mp4" || item.Summary.Frames != 30 || !item.Summary.NoTracks || item.Summary.TrackedVideo != "" {
				t.Fatalf("unexpected result: %+v", item)
			}
			dir := filepath.Join(s.trackingEventsRoot(), item.ID)
			files, err := os.ReadDir(dir)
			if err != nil || len(files) == 0 || files[0].Name() != "event.json" {
				t.Fatalf("missing result manifest: %v, %v", files, err)
			}
			if !test.moving {
				if len(files) != 1 || item.Summary.ReviewFrames != 0 {
					t.Fatalf("still video saved unexpected files: %v", files)
				}
				return
			}
			if len(files) != 2 || files[1].Name() != "untracked-detections.json" || item.Summary.ReviewFrames == 0 {
				t.Fatalf("expected only the manifest and detection review: %v", files)
			}
			data, err := os.ReadFile(filepath.Join(dir, files[1].Name()))
			if err != nil {
				t.Fatal(err)
			}
			var review struct {
				Width  int `json:"width"`
				Height int `json:"height"`
				Frames []struct {
					SourceFrame int               `json:"source_frame"`
					TimeMS      int               `json:"time_ms"`
					Detections  []json.RawMessage `json:"detections"`
				} `json:"frames"`
			}
			if err := json.Unmarshal(data, &review); err != nil || review.Width != 160 || review.Height != 120 || len(review.Frames) != item.Summary.ReviewFrames || len(review.Frames[0].Detections) == 0 {
				t.Fatalf("invalid review data: %v: %s", err, data)
			}
			t.Setenv("PATH", filepath.Dir(ffmpeg))
			res = httptest.NewRecorder()
			route := fmt.Sprintf("/api/v1/tracking/events/%s/review-frame?time_ms=%d", item.ID, review.Frames[0].TimeMS)
			s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, route, nil))
			if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "image/jpeg" {
				t.Fatalf("review image: %d %q", res.Code, res.Body.String())
			}
			image, err := jpeg.Decode(res.Body)
			if err != nil || image.Bounds().Dx() != 160 || image.Bounds().Dy() != 120 {
				t.Fatalf("invalid review image: %v", err)
			}
			// The square moves three pixels each frame. Both inside edges
			// should be bright only at the requested frame position.
			left := 10 + 3*(review.Frames[0].SourceFrame-1)
			for _, x := range []int{left + 1, left + 18} {
				r, _, _, _ := image.At(x, 50).RGBA()
				if r < 40000 {
					t.Fatalf("review image does not show the square at frame %d", review.Frames[0].SourceFrame)
				}
			}
			res = httptest.NewRecorder()
			cropRoute := fmt.Sprintf("%s&crop=%d,35,29,31", route, left-3)
			s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, cropRoute, nil))
			if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("review crop: %d %q", res.Code, res.Body.String())
			}
			crop, err := png.Decode(res.Body)
			if err != nil || crop.Bounds().Dx() != 29 || crop.Bounds().Dy() != 31 {
				t.Fatalf("invalid review crop: %v", err)
			}
			for _, x := range []int{4, 21} {
				r, _, _, _ := crop.At(x, 15).RGBA()
				if r < 40000 {
					t.Fatalf("review crop does not show the square at frame %d", review.Frames[0].SourceFrame)
				}
			}
			res = httptest.NewRecorder()
			s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, route+"&crop=0,0,0,10", nil))
			if res.Code != http.StatusBadRequest {
				t.Fatalf("invalid review crop status: %d", res.Code)
			}
		})
	}
}

func writeTrackingTestVideo(t *testing.T, ffmpeg, path string, moving bool) {
	t.Helper()
	args := []string{"-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "color=black:s=160x120:r=10"}
	if moving {
		args = append(args, "-vf", "geq=lum='if(between(X,10+3*N,29+3*N)*between(Y,40,59),235,16)':cb=128:cr=128")
	}
	args = append(args, "-frames:v", "30", "-c:v", "mpeg4", path)
	if out, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
		t.Fatalf("create video: %v: %s", err, out)
	}
}

func runTrackingFile(t *testing.T, s *Server, body string) string {
	t.Helper()
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/v1/tracking/start", strings.NewReader(body)))
	if res.Code != http.StatusAccepted {
		t.Fatal(res.Code, res.Body.String())
	}
	var job struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		state := s.jobs.Get(job.ID)
		switch state.State {
		case "succeeded":
			return state.Message
		case "failed", "cancelled":
			t.Fatalf("tracking: %+v", state)
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.jobs.Cancel(job.ID)
	t.Fatalf("tracking did not finish: %+v", s.jobs.Get(job.ID))
	return ""
}
