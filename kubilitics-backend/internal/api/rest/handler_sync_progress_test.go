package rest

// Proves buildClusterSummary actually surfaces InformerManager.SyncProgress()
// on the response (models.ClusterSummary's InformerCachesSynced/Total) — the
// API half of the fix whose per-kind counting logic is unit-tested directly
// in internal/k8s/informer_sync_progress_test.go. The frontend uses these
// fields to show real warm-up progress instead of an undifferentiated
// spinner (docs/ai/KNOWN-ISSUES.md's slow-connect entry).

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/models"
)

func TestBuildClusterSummary_SurfacesInformerSyncProgress(t *testing.T) {
	clusterID := uuid.New().String()
	clientset := k8sfake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns1"}},
	)
	client := k8s.NewClientForTest(clientset)
	im := k8s.NewInformerManager(client)
	defer im.Stop()

	// Start registers every informer AND waits for the initial sync against
	// this fake (near-instant) clientset, so by the time it returns,
	// SyncProgress should report every registered kind as synced.
	if err := im.Start(context.Background()); err != nil {
		t.Fatalf("informer manager start: %v", err)
	}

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
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var env summaryEnvelope
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data == nil {
		t.Fatal("expected a data payload")
	}
	if env.Data.InformerCachesTotal == 0 {
		t.Fatal("expected InformerCachesTotal > 0 — Start() registered every informer")
	}
	if env.Data.InformerCachesSynced != env.Data.InformerCachesTotal {
		t.Errorf("InformerCachesSynced = %d, InformerCachesTotal = %d — expected all synced after Start() completed against a fake (near-instant) clientset",
			env.Data.InformerCachesSynced, env.Data.InformerCachesTotal)
	}
}
