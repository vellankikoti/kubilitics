package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kubilitics/kubilitics-backend/internal/cluster/preflight"
)

type fakePreflight struct {
	results   map[string]preflight.Result
	rechecked [][]string
	refreshed int
}

func (f *fakePreflight) Snapshot() map[string]preflight.Result { return f.results }
func (f *fakePreflight) Recheck(keys []string)                 { f.rechecked = append(f.rechecked, keys) }
func (f *fakePreflight) Refresh()                              { f.refreshed++ }

func getPreflight(t *testing.T, svc PreflightService) (int, map[string]json.RawMessage) {
	t.Helper()
	rec := httptest.NewRecorder()
	NewPreflightHandler(svc).GetPreflight(rec, httptest.NewRequest(http.MethodGet, "/api/v1/preflight", nil))
	var body map[string]json.RawMessage
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func TestGetPreflight_ShapeAndNeverNullResults(t *testing.T) {
	code, body := getPreflight(t, &fakePreflight{results: nil})
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	if string(body["results"]) != "{}" {
		t.Fatalf(`results = %s, want {} (never null)`, body["results"])
	}
	if string(body["in_flight"]) != "0" {
		t.Fatalf("in_flight = %s, want 0", body["in_flight"])
	}
}

func TestGetPreflight_CountsChecking(t *testing.T) {
	svc := &fakePreflight{results: map[string]preflight.Result{
		"a": {State: preflight.StateReady},
		"b": {State: preflight.StateChecking},
		"c": {State: preflight.StateChecking},
	}}
	_, body := getPreflight(t, svc)
	if string(body["in_flight"]) != "2" {
		t.Fatalf("in_flight = %s, want 2", body["in_flight"])
	}
	var results map[string]preflight.Result
	if err := json.Unmarshal(body["results"], &results); err != nil || results["a"].State != preflight.StateReady {
		t.Fatalf("results = %s (%v)", body["results"], err)
	}
}

func TestGetPreflight_TriggersRefreshSoStaleVerdictsHeal(t *testing.T) {
	svc := &fakePreflight{}
	getPreflight(t, svc)
	if svc.refreshed != 1 {
		t.Fatalf("Refresh called %d times, want 1", svc.refreshed)
	}
}

func recheck(t *testing.T, svc PreflightService, body string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	NewPreflightHandler(svc).Recheck(rec, httptest.NewRequest(http.MethodPost, "/api/v1/preflight/recheck", strings.NewReader(body)))
	return rec.Code
}

func TestRecheck_EmptyBodyMeansAll(t *testing.T) {
	svc := &fakePreflight{}
	if code := recheck(t, svc, ""); code != http.StatusAccepted {
		t.Fatalf("status %d, want 202", code)
	}
	if len(svc.rechecked) != 1 || len(svc.rechecked[0]) != 0 {
		t.Fatalf("rechecked = %v, want one call with no keys (= all)", svc.rechecked)
	}
}

func TestRecheck_PassesKeys(t *testing.T) {
	svc := &fakePreflight{}
	if code := recheck(t, svc, `{"identity_keys":["a|https://x"]}`); code != http.StatusAccepted {
		t.Fatalf("status %d", code)
	}
	if got := svc.rechecked[0]; len(got) != 1 || got[0] != "a|https://x" {
		t.Fatalf("keys = %v", got)
	}
}

func TestRecheck_RejectsMalformedJSON(t *testing.T) {
	svc := &fakePreflight{}
	if code := recheck(t, svc, `{not json`); code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", code)
	}
	if len(svc.rechecked) != 0 {
		t.Fatal("must not recheck on a malformed body")
	}
}
