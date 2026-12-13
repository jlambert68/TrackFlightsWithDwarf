package main

import (
	"net"
	"testing"
)

func TestBrowserURLUsesBoundAddress(t *testing.T) {
	for _, tt := range []struct {
		host string
		want string
	}{
		{"127.0.0.1", "http://127.0.0.1:8081/"},
		{"0.0.0.0", "http://127.0.0.1:8081/"},
		{"192.0.2.1", "http://192.0.2.1:8081/"},
		{"::1", "http://[::1]:8081/"},
		{"::", "http://[::1]:8081/"},
	} {
		if got := browserURL(&net.TCPAddr{IP: net.ParseIP(tt.host), Port: 8081}); got != tt.want {
			t.Errorf("browser URL for %s = %q, want %q", tt.host, got, tt.want)
		}
	}
}
