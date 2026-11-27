package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBackendShutdownRequiresLocalRequest(t *testing.T) {
	server := newTestServer(t)
	stops := 0
	handler := server.HandlerWithShutdown(func() { stops++ })
	for _, tc := range []struct {
		name, host, remote, origin, action string
		local, allowed                     bool
	}{
		{"localhost", "localhost:8080", "127.0.0.1:2000", "http://localhost:8080", "shutdown", true, true},
		{"IPv6 loopback", "[::1]:8080", "[::1]:2000", "http://[::1]:8080", "shutdown", true, true},
		{"remote", "localhost:8080", "192.168.1.5:2000", "http://localhost:8080", "shutdown", false, false},
		{"nonlocal host", "example.org:8080", "127.0.0.1:2000", "http://example.org:8080", "shutdown", false, false},
		{"other origin", "localhost:8080", "127.0.0.1:2000", "http://localhost:9090", "shutdown", true, false},
		{"missing action header", "localhost:8080", "127.0.0.1:2000", "", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statusReq := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/api/v1/status", nil)
			statusReq.RemoteAddr = tc.remote
			status := httptest.NewRecorder()
			handler.ServeHTTP(status, statusReq)
			var capabilities struct {
				CanShutdownBackend bool `json:"canShutdownBackend"`
			}
			if err := json.NewDecoder(status.Body).Decode(&capabilities); err != nil || capabilities.CanShutdownBackend != tc.local {
				t.Fatalf("local shutdown capability: %+v, %v", capabilities, err)
			}

			before := stops
			req := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/api/v1/shutdown", nil)
			req.RemoteAddr = tc.remote
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("X-TrackFlights-Action", tc.action)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			expectedStatus, expectedStops := http.StatusForbidden, before
			if tc.allowed {
				expectedStatus, expectedStops = http.StatusAccepted, before+1
			}
			if response.Code != expectedStatus || stops != expectedStops {
				t.Fatalf("shutdown returned %d and called stop %d times", response.Code, stops-before)
			}
		})
	}
}
