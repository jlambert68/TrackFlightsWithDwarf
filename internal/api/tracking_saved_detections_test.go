package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSavedDetectionsKeepSelectedFrameAndCanBeRemoved(t *testing.T) {
	server := newTestServer(t)
	results := filepath.Join(server.trackingEventsRoot(), "session-review")
	if err := os.MkdirAll(results, 0750); err != nil {
		t.Fatal(err)
	}
	for name, payload := range map[string]string{
		"event.json":                `{"type":"tracking_session"}`,
		"untracked-detections.json": `{"version":1,"frames":[{"source_frame":31,"detections":[{"id":7},{"id":11}]},{"source_frame":32,"detections":[{"id":7}]}]}`,
		savedDetectionsFile:         `{"7":31}`,
	} {
		if err := os.WriteFile(filepath.Join(results, name), []byte(payload), 0640); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/v1/tracking/events/session-review/saved-detections"
	request := func(method, suffix, body string, status int, want map[int]int) {
		t.Helper()
		res := httptest.NewRecorder()
		server.Handler().ServeHTTP(res, httptest.NewRequest(method, path+suffix, strings.NewReader(body)))
		if res.Code != status {
			t.Fatalf("%s %s: %d %q", method, suffix, res.Code, res.Body.String())
		}
		if want != nil {
			var got map[int]int
			if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("saved detections: %v, want %v (%v)", got, want, err)
			}
		}
	}

	request(http.MethodGet, "", "", http.StatusOK, map[int]int{7: 31})
	request(http.MethodPut, "/11", `{"source_frame":32}`, http.StatusNotFound, nil)
	request(http.MethodPatch, "/11", `{"name":"Unsaved object"}`, http.StatusNotFound, nil)
	request(http.MethodPut, "/7", `{"source_frame":32}`, http.StatusOK, map[int]int{7: 32})
	request(http.MethodPatch, "/7", `{"name":"  Brief flash  ","note":"First line\nSecond line"}`, http.StatusOK, nil)
	request(http.MethodPut, "/11", `{"source_frame":31}`, http.StatusOK, map[int]int{7: 32, 11: 31})

	restarted := newTestServer(t)
	restarted.dataRoot = server.dataRoot
	server = restarted
	request(http.MethodGet, "", "", http.StatusOK, map[int]int{7: 32, 11: 31})
	res := httptest.NewRecorder()
	server.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, path+"?details=1", nil))
	var details map[int]savedDetection
	wantDetails := savedDetection{SourceFrame: 32, Name: "Brief flash", Note: "First line\nSecond line"}
	if err := json.Unmarshal(res.Body.Bytes(), &details); res.Code != http.StatusOK || err != nil || details[7] != wantDetails {
		t.Fatalf("saved details after restart: %d %q (%v)", res.Code, res.Body.String(), err)
	}
	request(http.MethodDelete, "/7", "", http.StatusOK, map[int]int{11: 31})
	request(http.MethodGet, "", "", http.StatusOK, map[int]int{11: 31})
}

func TestExportSavedDetectionsIncludesOriginalCropsAndTimestamps(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is required for the export integration test")
	}
	server := newTestServer(t)
	results := filepath.Join(server.trackingEventsRoot(), "session-review")
	for _, path := range []string{results, server.trackingRoot()} {
		if err := os.MkdirAll(path, 0750); err != nil {
			t.Fatal(err)
		}
	}
	for name, payload := range map[string]string{
		"event.json":                `{"type":"tracking_session","source":"input.mp4"}`,
		"untracked-detections.json": `{"version":1,"frames":[{"source_frame":2,"time_ms":100,"detections":[{"id":7,"x":13,"y":40,"width":20,"height":20},{"id":8,"x":90,"y":80,"width":10,"height":10},{"id":9,"x":80,"y":80,"width":10,"height":10}]},{"source_frame":3,"time_ms":200,"detections":[{"id":7,"x":16,"y":40,"width":20,"height":20},{"id":10,"x":16,"y":40,"width":20,"height":20}]}]}`,
		savedDetectionsFile:         `{"7":{"source_frame":2,"name":"Flash","note":"Appears at the left\nCheck the next frame."},"8":2,"10":3}`,
	} {
		if err := os.WriteFile(filepath.Join(results, name), []byte(payload), 0640); err != nil {
			t.Fatal(err)
		}
	}
	writeTrackingTestVideo(t, ffmpeg, filepath.Join(server.trackingRoot(), "input.mp4"), true)
	res := httptest.NewRecorder()
	server.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/tracking/events/session-review/saved-objects.zip", nil))
	if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("export returned %d: %s", res.Code, res.Body.String())
	}
	archive, err := zip.NewReader(bytes.NewReader(res.Body.Bytes()), int64(res.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	manifestFile, err := archive.Open("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	defer manifestFile.Close()
	var manifest struct {
		Source  string              `json:"source"`
		Objects []exportedDetection `json:"objects"`
	}
	want := []exportedDetection{
		{ID: 7, Name: "Flash", Note: "Appears at the left\nCheck the next frame.", SourceFrame: 2, TimeMS: 100, Timestamp: "00:00:00.100", Image: "images/object-7-frame-2.png"},
		{ID: 8, SourceFrame: 2, TimeMS: 100, Timestamp: "00:00:00.100", Image: "images/object-8-frame-2.png"},
		{ID: 10, SourceFrame: 3, TimeMS: 200, Timestamp: "00:00:00.200", Image: "images/object-10-frame-3.png"},
	}
	if err := json.NewDecoder(manifestFile).Decode(&manifest); err != nil || manifest.Source != "input.mp4" || !reflect.DeepEqual(manifest.Objects, want) || len(archive.File) != 4 {
		t.Fatalf("unexpected archive manifest: %+v (%v)", manifest, err)
	}
	for _, object := range want {
		file, err := archive.Open(object.Image)
		if err != nil {
			t.Fatal(err)
		}
		crop, err := png.Decode(file)
		file.Close()
		if err != nil || crop.Bounds().Dx() != 96 || crop.Bounds().Dy() != 96 {
			t.Fatalf("invalid crop for %d: %v", object.ID, err)
		}
		if object.ID == 8 {
			continue
		}
		left := 10 + 3*(object.SourceFrame-1)
		for _, x := range []int{left + 1, left + 18} {
			r, _, _, _ := crop.At(x, 50).RGBA()
			if r < 40000 {
				t.Fatalf("crop %d did not use source frame %d", object.ID, object.SourceFrame)
			}
		}
	}
}
