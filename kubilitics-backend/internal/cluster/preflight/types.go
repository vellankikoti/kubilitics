// Package preflight answers one question per kubeconfig context, before the
// user clicks anything: "can I use this cluster right now, and if not, why?"
//
// Design: docs/superpowers/specs/2026-12-09-cluster-landing-preflight-design.md
//
// Hard rules: preflight only observes. It never logs in, never stores
// credentials, never writes a kubeconfig, and never triggers an interactive
// credential flow.
package preflight

import "time"

// State is the single verdict for a cluster.
type State string

const (
	StateReady         State = "ready"
	StateLoginRequired State = "login_required"
	StateUnreachable   State = "unreachable"
	StatePluginMissing State = "plugin_missing"
	StatePluginFailed  State = "plugin_failed"
	StateInvalidConfig State = "invalid_config"
	StateChecking      State = "checking"
)

// Heals reports whether a verdict can change on its own with time (a VPN
// coming up, a cluster restarting), and so may be re-probed on a timer.
// An expired login, a missing plugin or a broken kubeconfig cannot heal
// itself: re-probing those only sends repeated 401s to the cluster.
func (s State) Heals() bool {
	return s == StateReady || s == StateUnreachable
}

// Result is the verdict plus everything the UI needs to explain it.
// No field may ever contain a credential or kubeconfig content.
type Result struct {
	State         State     `json:"state"`
	Reason        string    `json:"reason,omitempty"`
	Hint          string    `json:"hint,omitempty"`
	ServerVersion string    `json:"server_version,omitempty"`
	LatencyMs     int64     `json:"latency_ms,omitempty"`
	User          string    `json:"user,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
}
