package handlers

import (
	"net/http/httptest"
	"testing"
)

// SEC-2: the chat WebSocket must not accept arbitrary web origins.
func TestCheckChatOrigin(t *testing.T) {
	SetAllowedOrigins([]string{"https://hub.example.com"})
	cases := map[string]bool{
		"":                          true, // non-browser client
		"http://localhost:5173":     true,
		"tauri://localhost":         true,
		"https://hub.example.com":   true,
		"https://evil.com":          false,
		"http://localhost.evil.com": false,
		"http://hub.example.com":    false,
	}
	for origin, want := range cases {
		r := httptest.NewRequest("GET", "/ws", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if got := checkChatOrigin(r); got != want {
			t.Errorf("origin %q: got %v want %v", origin, got, want)
		}
	}
}
