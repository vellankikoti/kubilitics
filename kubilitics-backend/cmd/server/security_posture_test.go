package main

import (
	"testing"

	"github.com/kubilitics/kubilitics-backend/internal/config"
)

func TestSecurityPostureWarnings(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.Config
		bind string
		want int
	}{
		{"desktop default", config.Config{AuthMode: "disabled"}, "127.0.0.1", 0},
		{"ipv6 loopback", config.Config{}, "::1", 0},
		{"in-cluster no auth", config.Config{AuthMode: "disabled"}, "0.0.0.0", 1},
		{"empty mode counts as disabled", config.Config{}, "0.0.0.0", 1},
		{"in-cluster with auth", config.Config{AuthMode: "required"}, "0.0.0.0", 0},
		{"wildcard origin", config.Config{AuthMode: "required", AllowedOrigins: []string{"*"}}, "0.0.0.0", 1},
	}
	for _, c := range cases {
		cfg := c.cfg
		if got := len(securityPostureWarnings(&cfg, c.bind)); got != c.want {
			t.Errorf("%s: got %d warnings, want %d", c.name, got, c.want)
		}
	}
}
