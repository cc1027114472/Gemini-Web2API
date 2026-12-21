package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		name      string
		origin    string
		host      string
		forwarded string
		remote    string
		want      bool
	}{
		{"no_origin", "", "127.0.0.1:8007", "", "192.0.2.1:1234", true},
		{"direct_same_origin", "http://example.com", "example.com", "", "192.0.2.1:1234", true},
		{"direct_cross_origin", "http://evil.example", "example.com", "", "192.0.2.1:1234", false},
		{"case_insensitive_host", "https://EXAMPLE.com", "example.com", "", "192.0.2.1:1234", true},
		{"loopback_proxy_forwarded_host", "https://38.55.146.64", "127.0.0.1:8007", "38.55.146.64", "127.0.0.1:54321", true},
		{"loopback_proxy_forwarded_host_with_port", "http://38.55.146.64:8080", "127.0.0.1:8007", "38.55.146.64:8080", "127.0.0.1:54321", true},
		{"ipv6_loopback_proxy", "https://example.com", "127.0.0.1:8007", "example.com", "[::1]:54321", true},
		{"remote_peer_cannot_spoof_forwarded_host", "https://evil.example", "127.0.0.1:8007", "evil.example", "198.51.100.4:54321", false},
		{"proxied_origin_still_mismatch", "https://evil.example", "127.0.0.1:8007", "38.55.146.64", "127.0.0.1:54321", false},
		{"null_origin", "null", "127.0.0.1:8007", "127.0.0.1:8007", "127.0.0.1:54321", false},
		{"first_forwarded_host_wins", "https://example.com", "127.0.0.1:8007", "example.com, inner.proxy", "127.0.0.1:54321", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodDelete, "http://"+tc.host+"/api/accounts/x", nil)
			request.Host = tc.host
			request.RemoteAddr = tc.remote
			if tc.origin != "" {
				request.Header.Set("Origin", tc.origin)
			}
			if tc.forwarded != "" {
				request.Header.Set("X-Forwarded-Host", tc.forwarded)
			}
			if got := sameOrigin(request); got != tc.want {
				t.Fatalf("sameOrigin() = %v, want %v", got, tc.want)
			}
		})
	}
}
