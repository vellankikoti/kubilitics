package rest

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/cluster/discovery"
	"github.com/kubilitics/kubilitics-backend/internal/cluster/identity"
)

func TestPresenceEndpoint_InitialSnapshotShape(t *testing.T) {
	h := NewPresenceHandler(&nullDiscoveryManager{}, nil, false)
	req := httptest.NewRequest("GET", "/api/v1/presence", nil)
	rec := httptest.NewRecorder()
	h.GetSnapshot(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status: %d", rec.Code)
	}
	var snap PresenceSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if snap.Discovered == nil {
		t.Fatal("discovered must be []DiscoveredCluster not null")
	}
	if snap.Registered == nil {
		t.Fatal("registered must be [] not null")
	}
	if snap.Connected == nil {
		t.Fatal("connected must be [] not null")
	}
}

// nullDiscoveryManager is a placeholder used until Phase 2 wires the real one.
type nullDiscoveryManager struct{}

func (n *nullDiscoveryManager) Snapshot() PresenceSnapshot {
	return PresenceSnapshot{
		Discovered: []DiscoveredCluster{},
		Registered: []RegisteredCluster{},
		Connected:  []ConnectedCluster{},
	}
}

func (n *nullDiscoveryManager) Events(ctx context.Context) <-chan discovery.DiscoveryEvent {
	ch := make(chan discovery.DiscoveryEvent)
	close(ch)
	return ch
}

func (n *nullDiscoveryManager) Refresh(ctx context.Context) error { return nil }

// stubStreamer satisfies DiscoveryManager and forwards injected events on
// the provided channel. Used by TestPresenceSSE_ForwardsEvents.
type stubStreamer struct {
	events chan discovery.DiscoveryEvent
}

func (s *stubStreamer) Snapshot() PresenceSnapshot {
	return PresenceSnapshot{
		Discovered: []DiscoveredCluster{},
		Registered: []RegisteredCluster{},
		Connected:  []ConnectedCluster{},
	}
}

func (s *stubStreamer) Events(ctx context.Context) <-chan discovery.DiscoveryEvent {
	return s.events
}

func (s *stubStreamer) Refresh(ctx context.Context) error { return nil }

func TestPresenceSSE_ForwardsEvents(t *testing.T) {
	mgr := &stubStreamer{events: make(chan discovery.DiscoveryEvent, 4)}
	h := NewPresenceHandler(mgr, nil, false)
	srv := httptest.NewServer(http.HandlerFunc(h.StreamEvents))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("sse: %v", err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("expected SSE content-type, got %q", resp.Header.Get("Content-Type"))
	}

	// Inject an event.
	mgr.events <- discovery.DiscoveryEvent{
		Kind: discovery.EventAdd,
		Cluster: discovery.DiscoveredCluster{
			Identity: identity.LogicalIdentity{Name: "c1", ServerURL: "https://c1"},
		},
	}

	scanner := bufio.NewScanner(resp.Body)
	seen := false
	deadline := time.After(2 * time.Second)
	for !seen {
		select {
		case <-deadline:
			t.Fatal("no SSE frame within 2s")
		default:
			if scanner.Scan() && strings.HasPrefix(scanner.Text(), "data: ") {
				seen = true
			}
		}
	}
}

// recordingDiscoveryManager tracks whether Refresh was called, so tests can
// assert RemoveKubeconfigContext triggers it on success.
type recordingDiscoveryManager struct {
	nullDiscoveryManager
	refreshed bool
}

func (r *recordingDiscoveryManager) Refresh(ctx context.Context) error {
	r.refreshed = true
	return nil
}

func TestRemoveKubeconfigContext_ForbiddenInClusterMode(t *testing.T) {
	h := NewPresenceHandler(&nullDiscoveryManager{}, []string{"/home/u/.kube/config"}, false /* allowKubeconfigMutation */)
	body := strings.NewReader(`{"kubeconfig_path":"/home/u/.kube/config","context_name":"anything"}`)
	req := httptest.NewRequest("DELETE", "/api/v1/presence/kubeconfig-context", body)
	rec := httptest.NewRecorder()
	h.RemoveKubeconfigContext(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403 in in-cluster mode, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRemoveKubeconfigContext_RejectsPathNotInAllowlist(t *testing.T) {
	h := NewPresenceHandler(&recordingDiscoveryManager{}, []string{"/home/u/.kube/config"}, true)
	body := strings.NewReader(`{"kubeconfig_path":"/etc/passwd","context_name":"anything"}`)
	req := httptest.NewRequest("DELETE", "/api/v1/presence/kubeconfig-context", body)
	rec := httptest.NewRecorder()
	h.RemoveKubeconfigContext(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403 for a path outside the allowlist, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRemoveKubeconfigContext_RequiresContextNameAndPath(t *testing.T) {
	h := NewPresenceHandler(&recordingDiscoveryManager{}, []string{"/home/u/.kube/config"}, true)
	body := strings.NewReader(`{"kubeconfig_path":"/home/u/.kube/config"}`)
	req := httptest.NewRequest("DELETE", "/api/v1/presence/kubeconfig-context", body)
	rec := httptest.NewRecorder()
	h.RemoveKubeconfigContext(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for a missing context_name, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRemoveKubeconfigContext_HappyPathRemovesAndRefreshes(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/config"
	if err := os.WriteFile(path, []byte("apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster: {server: \"https://c\"}\ncontexts:\n- name: ctx\n  context: {cluster: c, user: u}\nusers:\n- name: u\n  user: {token: x}\ncurrent-context: \"\"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	mgr := &recordingDiscoveryManager{}
	h := NewPresenceHandler(mgr, []string{path}, true)
	body := strings.NewReader(`{"kubeconfig_path":` + strconv.Quote(path) + `,"context_name":"ctx"}`)
	req := httptest.NewRequest("DELETE", "/api/v1/presence/kubeconfig-context", body)
	rec := httptest.NewRecorder()
	h.RemoveKubeconfigContext(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("want 204, got %d: %s", rec.Code, rec.Body.String())
	}
	if !mgr.refreshed {
		t.Error("expected a successful removal to trigger a discovery Refresh")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if strings.Contains(string(raw), "name: ctx\n") {
		t.Error("context should have been removed from the file")
	}
}

// presenceHandlerTest_UnusedImport ensures http import is referenced even if
// the test shape changes; Go's unused-import rule is strict.
var _ = http.StatusOK
