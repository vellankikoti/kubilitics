package rest

// The stability fix: when an informer manager exists for a cluster (a
// background sync is running) but a kind's cache isn't warm yet, don't
// attempt a live API round trip for it AT ALL — the previous fix
// (liveListTimeout) only bounded how long that round trip could take, so a
// cold connection's response time still depended on the cluster's network
// latency, just with a tighter ceiling. This removes that dependency
// entirely for the ~24 of ~30 kinds with a cache: the background sync
// (already running via GetInformerManager's EnsureActive) fills them in on
// its own, and SyncProgress tells the UI how close it is. See
// docs/ai/KNOWN-ISSUES.md's architecture-level slow-connect follow-up.
//
// This test proves the live call is never ATTEMPTED (not merely bounded)
// by using a pods client that blocks forever if called at all — if the old
// behavior (always attempt a live fallback) were still in effect, this
// request would take ~liveListTimeout (4s) to time out. With the fix, it
// must return near-instantly, because the live call is skipped outright.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/models"
)

func TestBuildClusterSummary_SkipsLiveFallbackEntirelyWhenInformerManagerExistsButCold(t *testing.T) {
	clusterID := uuid.New().String()
	inner := k8sfake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns1"}},
	)
	// Blocks forever if its List is ever actually called — the point of
	// this test is that it must NOT be called.
	blocking := newBlockingPodsClientset(inner)
	client := k8s.NewClientForTest(blocking)

	// A real InformerManager that exists but was never Start()ed: every
	// cachedList("pods") call misses (im.HasSynced() is false), exactly
	// the "background sync running but this kind isn't warm yet" state —
	// except here it's permanently cold, standing in for "still warming
	// up" for the purposes of this test.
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

	start := time.Now()
	rec := doSummaryRequest(router, clusterID)
	elapsed := time.Since(start)

	if elapsed > 1*time.Second {
		t.Fatalf("summary request took %v — expected near-instant; the live fallback for a cold-but-informer-managed kind should never be attempted at all, not merely bounded by liveListTimeout", elapsed)
	}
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
	if env.Data.NodeCount != 1 {
		t.Errorf("NodeCount = %d, want 1 (nodes/namespaces path is separate from the g.Go fan-out and unaffected)", env.Data.NodeCount)
	}
	if env.Data.PodCount != 0 {
		t.Errorf("PodCount = %d, want 0 — pods cache was never warm and the live call must have been skipped, not attempted", env.Data.PodCount)
	}
	if env.Data.HealthReason == "" {
		t.Error("expected HealthReason to note the pending/incomplete data (existing partial-result contract)")
	}

	// The blocking client's List must never have been invoked at all.
	pods, _ := blocking.CoreV1().Pods("").(*blockingPods)
	select {
	case <-pods.parent.started:
		t.Fatal("the pods client's List was called — the live fallback was attempted when it should have been skipped entirely")
	default:
		// Not called — exactly what we want.
	}
}
