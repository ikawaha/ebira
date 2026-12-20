package httpguard

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuard(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	tests := []struct {
		name       string
		listenHost string
		method     string
		host       string
		headers    map[string]string
		want       int
	}{
		{name: "localhost", method: "GET", host: "localhost:8080", want: http.StatusNoContent},
		{name: "loopback v4", method: "GET", host: "127.0.0.1:8080", want: http.StatusNoContent},
		{name: "loopback v6", method: "GET", host: "[::1]:8080", want: http.StatusNoContent},
		{name: "upper case", method: "GET", host: "LocalHost:8080", want: http.StatusNoContent},
		{name: "DNS rebinding", method: "GET", host: "evil.example:8080", want: http.StatusMisdirectedRequest},
		{name: "listen host", listenHost: "ebira.local", method: "GET", host: "ebira.local:8080", want: http.StatusNoContent},
		{name: "wildcard listen host adds nothing", listenHost: "0.0.0.0", method: "GET", host: "0.0.0.0:8080", want: http.StatusMisdirectedRequest},
		{name: "no browser headers (TUI, curl, MCP)", method: "POST", host: "localhost:8080", want: http.StatusNoContent},
		{name: "same origin", method: "POST", host: "localhost:8080", headers: map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://localhost:8080"}, want: http.StatusNoContent},
		{name: "cross site", method: "POST", host: "localhost:8080", headers: map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}, want: http.StatusForbidden},
		{name: "other port on localhost", method: "DELETE", host: "localhost:8080", headers: map[string]string{"Origin": "http://localhost:3000"}, want: http.StatusForbidden},
		{name: "opaque origin", method: "POST", host: "localhost:8080", headers: map[string]string{"Origin": "null"}, want: http.StatusForbidden},
		{name: "sandboxed frame", method: "PATCH", host: "localhost:8080", headers: map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "null"}, want: http.StatusForbidden},
		{name: "frame moved by a sandboxed note", method: "GET", host: "localhost:8080", headers: map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "iframe", "Sec-Fetch-Mode": "navigate"}, want: http.StatusForbidden},
		{name: "framed by another port", method: "GET", host: "localhost:8080", headers: map[string]string{"Sec-Fetch-Site": "same-site", "Sec-Fetch-Dest": "frame"}, want: http.StatusForbidden},
		{name: "frame of the page", method: "GET", host: "localhost:8080", headers: map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "iframe"}, want: http.StatusNoContent},
		{name: "link from another site", method: "GET", host: "localhost:8080", headers: map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate"}, want: http.StatusNoContent},
		{name: "cross site read", method: "GET", host: "localhost:8080", headers: map[string]string{"Sec-Fetch-Site": "cross-site"}, want: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/notes", nil)
			req.Host = tt.host
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			Guard(ok, tt.listenHost).ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
			if rec.Code == http.StatusNoContent {
				if got := rec.Header().Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
					t.Errorf("Cross-Origin-Resource-Policy = %q", got)
				}
				if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
					t.Errorf("X-Content-Type-Options = %q", got)
				}
			}
		})
	}
}
