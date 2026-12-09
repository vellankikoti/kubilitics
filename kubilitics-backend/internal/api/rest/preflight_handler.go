package rest

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/kubilitics/kubilitics-backend/internal/cluster/preflight"
)

// PreflightService is what the handler needs from preflight.Service.
type PreflightService interface {
	Snapshot() map[string]preflight.Result
	Recheck(keys []string)
	Refresh()
}

// PreflightHandler serves the per-cluster "can I use it right now" verdicts
// that power the landing page. It is read-only with respect to clusters:
// it observes, it never logs in or changes credentials.
type PreflightHandler struct {
	svc PreflightService
}

func NewPreflightHandler(svc PreflightService) *PreflightHandler {
	return &PreflightHandler{svc: svc}
}

type preflightResponse struct {
	Results  map[string]preflight.Result `json:"results"`
	InFlight int                         `json:"in_flight"`
}

// GetPreflight handles GET /api/v1/preflight. It answers immediately from the
// cache (targets not probed yet are reported as "checking") and nudges the
// service so verdicts that are due for a re-check start refreshing.
func (h *PreflightHandler) GetPreflight(w http.ResponseWriter, _ *http.Request) {
	h.svc.Refresh()
	results := h.svc.Snapshot()
	if results == nil {
		results = map[string]preflight.Result{}
	}
	inFlight := 0
	for _, r := range results {
		if r.State == preflight.StateChecking {
			inFlight++
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(preflightResponse{Results: results, InFlight: inFlight})
}

// Recheck handles POST /api/v1/preflight/recheck. An empty body rechecks every
// cluster; {"identity_keys":[...]} rechecks only those.
func (h *PreflightHandler) Recheck(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		http.Error(w, "could not read request body", http.StatusBadRequest)
		return
	}
	var req struct {
		IdentityKeys []string `json:"identity_keys"`
	}
	if strings.TrimSpace(string(raw)) != "" {
		if err := json.Unmarshal(raw, &req); err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
	}
	h.svc.Recheck(req.IdentityKeys)
	w.WriteHeader(http.StatusAccepted)
}
