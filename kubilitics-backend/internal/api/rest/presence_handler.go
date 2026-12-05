package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/kubilitics/kubilitics-backend/internal/cluster/discovery"
	"github.com/kubilitics/kubilitics-backend/internal/cluster/presence"
)

// Type aliases so existing callers keep using rest.PresenceSnapshot etc.
// even after the shared types were extracted to internal/cluster/presence
// (to break the rest ↔ discovery import cycle that Task 2.7 would
// otherwise have created).
type (
	DiscoveredCluster = presence.DiscoveredCluster
	RegisteredCluster = presence.RegisteredCluster
	ConnectedCluster  = presence.ConnectedCluster
	PresenceSnapshot  = presence.Snapshot
)

// DiscoveryManager is the interface the presence handler talks to.
// Phase 2.7 extends it with Events to power SSE. Refresh lets
// RemoveKubeconfigContext make the removal visible immediately instead of
// waiting for the kubeconfig file watcher's debounce.
type DiscoveryManager interface {
	Snapshot() PresenceSnapshot
	Events(ctx context.Context) <-chan discovery.DiscoveryEvent
	Refresh(ctx context.Context) error
}

// PresenceHandler serves GET /api/v1/presence.
type PresenceHandler struct {
	mgr DiscoveryManager
	// allowedKubeconfigPaths restricts RemoveKubeconfigContext to exactly the
	// paths the backend's own KubeconfigFileSource is configured to watch
	// (the same list resolveKubeconfigPaths() produces in cmd/server/main.go)
	// — never an arbitrary path taken from the request body, which would
	// otherwise let any caller of this endpoint delete a context from an
	// arbitrary file on the backend host.
	allowedKubeconfigPaths map[string]bool
	// allowKubeconfigMutation is false in config.ModeInCluster (Team Server /
	// Helm deployment): in that mode the backend's local kubeconfig belongs
	// to whoever deployed it, not to whichever remote browser user happens
	// to be connected, so mutating it on their behalf is both wrong and
	// dangerous in a shared deployment — mirrors Headlamp's own
	// desktop-only cluster-deletion rule.
	allowKubeconfigMutation bool
}

func NewPresenceHandler(mgr DiscoveryManager, allowedKubeconfigPaths []string, allowKubeconfigMutation bool) *PresenceHandler {
	allowed := make(map[string]bool, len(allowedKubeconfigPaths))
	for _, p := range allowedKubeconfigPaths {
		allowed[p] = true
	}
	return &PresenceHandler{mgr: mgr, allowedKubeconfigPaths: allowed, allowKubeconfigMutation: allowKubeconfigMutation}
}

// GetSnapshot returns the current presence snapshot as JSON.
func (h *PresenceHandler) GetSnapshot(w http.ResponseWriter, r *http.Request) {
	snap := h.mgr.Snapshot()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snap)
}

// RemoveKubeconfigContext handles DELETE /api/v1/presence/kubeconfig-context.
// It permanently removes one context from a real kubeconfig file so a dead
// or duplicate discovered cluster stops reappearing on every refresh —
// docs/ai/KNOWN-ISSUES.md's "stale/duplicate cluster entries" entry has the
// full root-cause writeup. Desktop/browser mode only, and only for a path
// this backend process was itself configured to watch (see
// allowedKubeconfigPaths' doc comment) — both are hard requirements, not
// just the happy path.
func (h *PresenceHandler) RemoveKubeconfigContext(w http.ResponseWriter, r *http.Request) {
	if !h.allowKubeconfigMutation {
		http.Error(w, "removing a kubeconfig context is only available in desktop/personal mode", http.StatusForbidden)
		return
	}
	var req struct {
		KubeconfigPath string `json:"kubeconfig_path"`
		ContextName    string `json:"context_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.ContextName == "" || req.KubeconfigPath == "" {
		http.Error(w, "kubeconfig_path and context_name are required", http.StatusBadRequest)
		return
	}
	if !h.allowedKubeconfigPaths[req.KubeconfigPath] {
		http.Error(w, "kubeconfig_path is not one of this backend's configured kubeconfig files", http.StatusForbidden)
		return
	}

	if err := discovery.RemoveContext(req.KubeconfigPath, req.ContextName); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Best-effort: make the removal visible immediately instead of waiting
	// for the file watcher's 500ms debounce. A refresh failure here doesn't
	// mean the removal failed — the file write above already succeeded.
	_ = h.mgr.Refresh(r.Context())

	w.WriteHeader(http.StatusNoContent)
}

// StreamEvents serves Server-Sent Events for presence updates.
// The response is kept open for the lifetime of the request; each
// DiscoveryEvent from the manager is written as a `data: {...}\n\n` frame.
func (h *PresenceHandler) StreamEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	// Flush headers early so clients see the content-type immediately —
	// well-behaved SSE consumers should not have to wait for the first
	// event to confirm the stream is open.
	flusher.Flush()

	ctx := r.Context()
	ch := h.mgr.Events(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(evt)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b) // nosemgrep: go.lang.security.audit.xss.no-fprintf-to-responsewriter.no-fprintf-to-responsewriter
			flusher.Flush()
		}
	}
}
