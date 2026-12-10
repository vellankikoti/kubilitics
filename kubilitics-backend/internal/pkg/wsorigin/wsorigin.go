// Package wsorigin validates the Origin header of WebSocket upgrades.
//
// Browsers do not apply CORS to WebSocket handshakes, so the server must check
// Origin itself or any web page the user visits can open a socket to the local
// backend and drive shell/exec/AI endpoints (cross-site WebSocket hijacking).
// The previous checks used string prefixes ("http://localhost" matched
// "http://localhost.evil.com") or accepted every origin.
package wsorigin

import (
	"net/url"
	"strings"
)

// loopbackHosts are the only hostnames always trusted (desktop app via Tauri,
// local dev server). Matching is on the parsed hostname, never a string prefix.
var loopbackHosts = map[string]bool{
	"localhost":       true,
	"127.0.0.1":       true,
	"::1":             true,
	"tauri.localhost": true, // Tauri on Windows/Android serves from http(s)://tauri.localhost
}

var trustedSchemes = map[string]bool{"http": true, "https": true, "tauri": true}

// Allowed reports whether a non-empty Origin header is trusted: a loopback
// origin, or an exact scheme://host[:port] match against `allowed`.
// An empty origin is the caller's decision (non-browser clients send none).
func Allowed(origin string, allowed []string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Host == "" || !trustedSchemes[strings.ToLower(u.Scheme)] {
		return false
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return false // an Origin is scheme://host[:port] only
	}
	if loopbackHosts[strings.ToLower(u.Hostname())] {
		return true
	}
	want := canonical(u)
	for _, a := range allowed {
		au, err := url.Parse(strings.TrimSpace(a))
		if err != nil || au.Host == "" {
			continue
		}
		if canonical(au) == want {
			return true
		}
	}
	return false
}

func canonical(u *url.URL) string {
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}
