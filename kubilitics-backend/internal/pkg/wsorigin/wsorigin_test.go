package wsorigin

import "testing"

func TestAllowed(t *testing.T) {
	cfg := []string{"https://kubilitics.example.com", "http://10.0.0.5:8080/"}
	cases := []struct {
		origin string
		want   bool
	}{
		{"http://localhost", true},
		{"http://localhost:5173", true},
		{"https://localhost:8190", true},
		{"tauri://localhost", true},
		{"http://tauri.localhost", true},
		{"http://127.0.0.1:8190", true},
		{"http://[::1]:8190", true},
		{"https://kubilitics.example.com", true},
		{"HTTPS://Kubilitics.Example.com", true},
		{"http://10.0.0.5:8080", true},
		// attacks / non-matches
		{"http://localhost.evil.com", false},
		{"http://localhost@evil.com", false},
		{"https://evil.com", false},
		{"https://kubilitics.example.com.evil.com", false},
		{"http://kubilitics.example.com", false}, // scheme must match
		{"https://kubilitics.example.com:444", false},
		{"null", false},
		{"", false},
		{"javascript://localhost", false},
		{"http://localhost/evil/path", false},
	}
	for _, c := range cases {
		if got := Allowed(c.origin, cfg); got != c.want {
			t.Errorf("Allowed(%q) = %v, want %v", c.origin, got, c.want)
		}
	}
}
