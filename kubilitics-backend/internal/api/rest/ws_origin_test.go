package rest

import (
	"net/http/httptest"
	"testing"

	"github.com/kubilitics/kubilitics-backend/internal/config"
)

// SEC-3: prefix matching let "http://localhost.evil.com" hijack exec/shell streams.
func TestWSCheckOrigin_RejectsLookalikeHosts(t *testing.T) {
	h := &Handler{cfg: &config.Config{AllowedOrigins: []string{"https://hub.example.com"}}}
	cases := map[string]bool{
		"":                          true,
		"http://localhost:5173":     true,
		"https://hub.example.com":   true,
		"http://localhost.evil.com": false,
		"https://evil.com":          false,
	}
	for origin, want := range cases {
		r := httptest.NewRequest("GET", "/ws", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if got := h.wsCheckOrigin(r); got != want {
			t.Errorf("origin %q: got %v want %v", origin, got, want)
		}
	}
}
