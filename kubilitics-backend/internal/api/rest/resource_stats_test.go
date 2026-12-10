package rest

// Regression tests for the aggregate endpoints that replaced the frontend's
// previous pattern of fetching full, unbounded resource lists (all pods, all
// ConfigMaps, etc.) just to compute counts. GetConfigMapStats also fixes a
// real correctness bug, not just a perf one: the old per-ConfigMap consumer
// query was capped at the first 100 items, so "In Use"/"Unused" silently
// misreported on any cluster with more than 100 ConfigMaps. The 150-item
// test below proves the fix covers the full set, not just the perf path.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/kubilitics/kubilitics-backend/internal/config"
	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/models"
)

// newSyncedStatsHandler builds a router backed by a real InformerManager
// (started against a fake clientset seeded with objs), so the cache-hit
// path under test is the real thing, not a hand-rolled stand-in.
func newSyncedStatsHandler(t *testing.T, objs ...runtime.Object) (router *mux.Router, clusterID string) {
	t.Helper()
	clusterID = uuid.New().String()
	clientset := k8sfake.NewSimpleClientset(objs...)
	client := k8s.NewClientForTest(clientset)
	im := k8s.NewInformerManager(client)
	t.Cleanup(im.Stop)
	if err := im.Start(context.Background()); err != nil {
		t.Fatalf("informer start: %v", err)
	}

	cluster := &models.Cluster{ID: clusterID, Name: clusterID, Context: clusterID, Status: "connected"}
	mockSvc := &mockClusterService{
		clusterMap:      map[string]*models.Cluster{clusterID: cluster},
		clusters:        []*models.Cluster{cluster},
		clientMap:       map[string]*k8s.Client{clusterID: client},
		informerManager: im,
	}
	h := NewHandler(mockSvc, nil, nil, nil, &mockEventsService{}, nil, nil, nil, nil, nil, nil, nil)
	router = mux.NewRouter()
	api := router.PathPrefix("/api/v1").Subrouter()
	SetupRoutes(api, h)
	return router, clusterID
}

func TestGetPodCountsByNode_GroupsFromCache(t *testing.T) {
	pods := []runtime.Object{
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "default"}, Spec: corev1.PodSpec{NodeName: "node-a"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p2", Namespace: "default"}, Spec: corev1.PodSpec{NodeName: "node-a"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p3", Namespace: "default"}, Spec: corev1.PodSpec{NodeName: "node-b"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p4", Namespace: "default"}, Spec: corev1.PodSpec{}}, // unscheduled, no NodeName
	}
	router, clusterID := newSyncedStatsHandler(t, pods...)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods/counts-by-node", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var counts map[string]int
	if err := json.NewDecoder(rec.Body).Decode(&counts); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if counts["node-a"] != 2 {
		t.Errorf("node-a = %d, want 2", counts["node-a"])
	}
	if counts["node-b"] != 1 {
		t.Errorf("node-b = %d, want 1", counts["node-b"])
	}
	if _, ok := counts[""]; ok {
		t.Error("unscheduled pod (empty NodeName) must not appear as a key")
	}
}

func TestGetConfigMapStats_InUseCorrectAcross150Items(t *testing.T) {
	// 150 ConfigMaps — strictly more than the old per-item query's hardcoded
	// 100-item cap — referenced ones span past index 100.
	const total = 150
	var objs []runtime.Object
	for i := 0; i < total; i++ {
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("cm-%03d", i), Namespace: "default"},
			Data:       map[string]string{"k": "v"},
		}
		if i%10 == 0 {
			b := true
			cm.Immutable = &b
		}
		objs = append(objs, cm)
	}
	// Reference exactly the even-indexed ConfigMaps (75 of 150), including
	// several past index 100 — the regime the old 100-item cap silently
	// dropped.
	for i := 0; i < total; i += 2 {
		objs = append(objs, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("pod-%03d", i), Namespace: "default"},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{
					Name: "cfg",
					VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: fmt.Sprintf("cm-%03d", i)},
						},
					},
				}},
			},
		})
	}
	router, clusterID := newSyncedStatsHandler(t, objs...)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/configmaps/stats", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var stats ConfigMapStats
	if err := json.NewDecoder(rec.Body).Decode(&stats); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if stats.Total != total {
		t.Errorf("Total = %d, want %d", stats.Total, total)
	}
	if stats.InUse != 75 {
		t.Errorf("InUse = %d, want 75 — the old per-item query capped at 100 ConfigMaps would have undercounted this", stats.InUse)
	}
	if stats.Unused != total-75 {
		t.Errorf("Unused = %d, want %d", stats.Unused, total-75)
	}
	if stats.Immutable != 15 {
		t.Errorf("Immutable = %d, want 15 (every 10th of %d)", stats.Immutable, total)
	}
	// Per-row usage must come from this one response (no per-item /consumers calls).
	if len(stats.UsedBy) != 75 {
		t.Errorf("len(UsedBy) = %d, want 75", len(stats.UsedBy))
	}
	if stats.UsedBy["default/cm-120"] != 1 {
		t.Errorf("UsedBy[default/cm-120] = %d, want 1 (past the old 100-row cap)", stats.UsedBy["default/cm-120"])
	}
	if _, ok := stats.UsedBy["default/cm-001"]; ok {
		t.Error("unreferenced ConfigMap must not appear in UsedBy")
	}
}

func TestGetConfigMapStats_UsedByCountsPodsOnce(t *testing.T) {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "a"}}
	mk := func(name string, refs int) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "a"}}
		for i := 0; i < refs; i++ { // same map via several volumes: still one pod
			p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{
				Name: fmt.Sprintf("v%d", i),
				VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: "shared"}}},
			})
		}
		return p
	}
	// a pod in another namespace referencing "shared" must not count
	other := mk("p-other", 1)
	other.Namespace = "b"
	router, clusterID := newSyncedStatsHandler(t, cm, mk("p1", 3), mk("p2", 1), other)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/configmaps/stats", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var stats ConfigMapStats
	if err := json.NewDecoder(rec.Body).Decode(&stats); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := stats.UsedBy["a/shared"]; got != 2 {
		t.Errorf("UsedBy[a/shared] = %d, want 2 pods", got)
	}
}

func TestGetSecretStats_TypeCounts(t *testing.T) {
	objs := []runtime.Object{
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"}, Type: corev1.SecretTypeOpaque},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s2", Namespace: "default"}, Type: corev1.SecretTypeTLS},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s3", Namespace: "default"}, Type: corev1.SecretTypeDockerConfigJson},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s4", Namespace: "default"}, Type: corev1.SecretTypeServiceAccountToken},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s5", Namespace: "default"}}, // no Type set -> treated as Opaque
	}
	router, clusterID := newSyncedStatsHandler(t, objs...)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/secrets/stats", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var stats SecretStats
	if err := json.NewDecoder(rec.Body).Decode(&stats); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if stats.Total != 5 {
		t.Errorf("Total = %d, want 5", stats.Total)
	}
	if stats.Opaque != 2 {
		t.Errorf("Opaque = %d, want 2", stats.Opaque)
	}
	if stats.TLS != 1 || stats.Docker != 1 || stats.SA != 1 {
		t.Errorf("TLS/Docker/SA = %d/%d/%d, want 1/1/1", stats.TLS, stats.Docker, stats.SA)
	}
}

func TestGetPVCStats_PhaseCounts(t *testing.T) {
	objs := []runtime.Object{
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "default"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "p2", Namespace: "default"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "p3", Namespace: "default"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "p4", Namespace: "default"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost}},
	}
	router, clusterID := newSyncedStatsHandler(t, objs...)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/persistentvolumeclaims/stats", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var stats PVCStats
	if err := json.NewDecoder(rec.Body).Decode(&stats); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if stats.Total != 4 || stats.Bound != 2 || stats.Pending != 1 || stats.Lost != 1 {
		t.Errorf("got %+v, want Total=4 Bound=2 Pending=1 Lost=1", stats)
	}
}

func TestGetPodCountsByNode_FallsBackToLiveListWhenCacheUnavailable(t *testing.T) {
	// mockClusterServiceWithClient's GetInformerManager always returns nil —
	// proves the live-fallback path (not just the cache-hit path) works.
	clusterID := "test-cluster"
	clientset := k8sfake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "default"}, Spec: corev1.PodSpec{NodeName: "node-a"}},
	)
	client := k8s.NewClientForTest(clientset)

	cluster := &models.Cluster{ID: clusterID, Name: clusterID, Context: "test-ctx", Status: "connected"}
	mockSvc := &mockClusterServiceWithClient{
		clusters: []*models.Cluster{cluster},
		client:   client,
	}
	h := NewHandler(mockSvc, nil, &config.Config{}, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := mux.NewRouter()
	api := router.PathPrefix("/api/v1").Subrouter()
	SetupRoutes(api, h)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/pods/counts-by-node", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var counts map[string]int
	if err := json.NewDecoder(rec.Body).Decode(&counts); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if counts["node-a"] != 1 {
		t.Errorf("node-a = %d, want 1 (via live-list fallback, nil InformerManager)", counts["node-a"])
	}
}

func TestGetServiceStats_EndpointsAndUnhealthy(t *testing.T) {
	sel := map[string]string{"app": "x"}
	svc := func(name string, typ corev1.ServiceType, selector map[string]string) *corev1.Service {
		return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "d"},
			Spec: corev1.ServiceSpec{Type: typ, Selector: selector}}
	}
	ep := func(name string, ready, notReady int) *discoveryv1.EndpointSlice {
		f := false
		sl := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: name + "-abc", Namespace: "d", Labels: map[string]string{serviceNameLabel: name}}}
		for i := 0; i < ready; i++ {
			sl.Endpoints = append(sl.Endpoints, discoveryv1.Endpoint{Addresses: []string{"10.0.0.1"}}) // nil Ready == ready
		}
		for i := 0; i < notReady; i++ {
			sl.Endpoints = append(sl.Endpoints, discoveryv1.Endpoint{Addresses: []string{"10.0.0.2"}, Conditions: discoveryv1.EndpointConditions{Ready: &f}})
		}
		return sl
	}
	router, clusterID := newSyncedStatsHandler(t,
		svc("healthy", corev1.ServiceTypeClusterIP, sel), ep("healthy", 2, 0),
		svc("partial", corev1.ServiceTypeClusterIP, sel), ep("partial", 1, 1),
		svc("none", corev1.ServiceTypeClusterIP, sel), ep("none", 0, 0),
		svc("noep", corev1.ServiceTypeClusterIP, sel), // no Endpoints object at all
		svc("external", corev1.ServiceTypeExternalName, nil),
		svc("manual", corev1.ServiceTypeClusterIP, nil), ep("manual", 0, 0), // selector-less: not expected to have pods
	)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+clusterID+"/resources/services/stats", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var got ServiceStats
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if e := got.Endpoints["d/healthy"]; e.Ready != 2 || e.Total != 2 {
		t.Errorf("healthy = %+v, want 2/2", e)
	}
	if e := got.Endpoints["d/partial"]; e.Ready != 1 || e.Total != 2 {
		t.Errorf("partial = %+v, want 1/2", e)
	}
	want := map[string]bool{"d/partial": true, "d/none": true, "d/noep": true}
	if len(got.Unhealthy) != len(want) {
		t.Fatalf("unhealthy = %v, want %v", got.Unhealthy, want)
	}
	for _, k := range got.Unhealthy {
		if !want[k] {
			t.Errorf("unexpected unhealthy %q", k)
		}
	}
}
