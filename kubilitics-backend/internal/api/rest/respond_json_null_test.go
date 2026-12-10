package rest

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// API-1 regression: the Secret consumers payload used to emit
// `"statefulSets": null`, which crashed the UI on `.slice`.
func TestRespondJSON_NeverEmitsNullCollections(t *testing.T) {
	var matching []Ref
	resp := ConsumersResponse{Pods: matching}
	rec := httptest.NewRecorder()
	respondJSON(rec, 200, resp)
	body := rec.Body.String()
	if strings.Contains(body, "null") {
		t.Fatalf("collection serialised as null: %s", body)
	}
	for _, k := range []string{`"pods":[]`, `"deployments":[]`, `"statefulSets":[]`, `"daemonSets":[]`, `"jobs":[]`, `"cronJobs":[]`} {
		if !strings.Contains(body, k) {
			t.Fatalf("missing %s in %s", k, body)
		}
	}
}

func TestRespondJSON_TopLevelNilSlice(t *testing.T) {
	rec := httptest.NewRecorder()
	respondJSON(rec, 200, []string(nil))
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("got %q", rec.Body.String())
	}
}
