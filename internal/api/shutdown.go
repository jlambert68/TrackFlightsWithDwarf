package api

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

func isLocalBackendRequest(r *http.Request) bool {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !isLoopbackIP(remoteHost) {
		return false
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = strings.Trim(r.Host, "[]")
	}
	return strings.EqualFold(host, "localhost") || isLoopbackIP(host)
}

func isLoopbackIP(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func shutdownBackend(w http.ResponseWriter, r *http.Request, shutdown func()) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	origin := r.Header.Get("Origin")
	if !isLocalBackendRequest(r) || r.Header.Get("X-TrackFlights-Action") != "shutdown" ||
		(origin != "" && !strings.EqualFold(origin, scheme+"://"+r.Host)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Open TrackFlights on localhost to shut down the backend"})
		return
	}
	w.WriteHeader(http.StatusAccepted)
	shutdown()
}
