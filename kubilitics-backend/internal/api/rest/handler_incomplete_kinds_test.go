package rest

// User-reported regression (2026-12-06): a real ~1788-pod OpenShift cluster
// showed contradictory data across the UI — a sidebar badge reading a real
// cached Deployments count next to a Pods count of 0, a health score of
// "100% Grade A" computed from an empty pod list, and a capacity card
// reading "0 nodes, 0 active pods" — all for the same cluster, because a
// resource kind whose cache hadn't finished syncing (or whose live fallback
// failed) produced a confident, indistinguishable-from-real zero. This test
// proves IncompleteKinds lets a per-kind "don't know yet" be told apart from
// a confirmed zero, so frontend consumers can stop treating the former as
// the latter.

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/models"
)

func TestBuildClusterSummary_IncompleteKindsNamesColdKindsNotJustCountsThem(t *testing.T) {
	clusterID := uuid.New().String()
	inner := k8sfake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns1"}},
	)
	client := k8s.NewClientForTest(inner)

	// Informer manager exists but was never Start()ed — every cachedList()
	// call misses, exactly "reachable but still warming up" (reachable
	// doesn't require a synced cache; see cmd/server/reachability_checker.go).
	im := k8s.NewInformerManager(client)
	defer im.Stop()

	cluster := &models.Cluster{ID: clusterID, Name: clusterID, Context: clusterID, Status: "connected"}
	mockSvc := &mockClusterService{
		clusterMap:      map[string]*models.Cluster{clusterID: cluster},
		clusters:        []*models.Cluster{cluster},
		clientMap:       map[string]*k8s.Client{clusterID: client},
		informerManager: im,
	}
	h := NewHandler(mockSvc, nil, nil, nil, &mockEventsService{}, nil, nil, nil, nil, nil, nil, nil)
	router := mux.NewRouter()
	api := router.PathPrefix("/api/v1").Subrouter()
	SetupRoutes(api, h)

	rec := doSummaryRequest(router, clusterID)

	var env summaryEnvelope
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data == nil {
		t.Fatal("expected a data payload")
	}
	if !env.Data.Reachable {
		t.Error("Reachable = false, want true — a cold cache is not the same fact as an unreachable cluster")
	}
	if len(env.Data.IncompleteKinds) == 0 {
		t.Fatal("IncompleteKinds is empty — every cache-backed kind was cold in this test, so this must list them, not just bump a counter in HealthReason's prose")
	}
	foundPods := false
	for _, k := range env.Data.IncompleteKinds {
		if k == "pods" {
			foundPods = true
		}
	}
	if !foundPods {
		t.Errorf("IncompleteKinds = %v, want it to include \"pods\" by name so a frontend consumer can key off it per-kind, not just know SOME kind failed", env.Data.IncompleteKinds)
	}
	// Still exactly 0 unique kinds' worth of signal, not 30 raw trackErr
	// calls deduplicated incorrectly or duplicated per kind — each cold
	// kind that goes through both the "not tracked" check and a live
	// fallback must appear, but a kind hit only once shouldn't appear twice
	// confusingly. Loose bound: must be <= the ~24 cache-backed kinds.
	if len(env.Data.IncompleteKinds) > 24 {
		t.Errorf("IncompleteKinds has %d entries, want at most 24 (the cache-backed kinds) — got: %v", len(env.Data.IncompleteKinds), env.Data.IncompleteKinds)
	}
}
