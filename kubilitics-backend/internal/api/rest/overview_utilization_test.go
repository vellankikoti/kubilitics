package rest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gorilla/mux"
	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/models"
	"github.com/kubilitics/kubilitics-backend/internal/service"
	"k8s.io/client-go/kubernetes/fake"
)

// cachedOverviewService serves a ready hot-cache overview that, like the real
// OverviewCache, carries no utilization.
type cachedOverviewService struct{ mockClusterServiceWithClient }

func (c *cachedOverviewService) GetOverview(string) (*models.ClusterOverview, bool) {
	return &models.ClusterOverview{Counts: models.OverviewCounts{Nodes: 3}}, true
}

type fakeMetricsSvc struct {
	service.MetricsService
	calls atomic.Int32
	fail  atomic.Bool
}

func (f *fakeMetricsSvc) GetClusterUtilizationWithClient(context.Context, *k8s.Client) (*service.ClusterUtilization, error) {
	f.calls.Add(1)
	if f.fail.Load() {
		return nil, errors.New("metrics api unavailable")
	}
	return &service.ClusterUtilization{CPUUsedCores: 2, CPUCapacityCores: 8, MemoryUsedGiB: 30, MemoryCapacityGiB: 100}, nil
}

func getOverview(t *testing.T, h *Handler, id string) models.ClusterOverview {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/"+id+"/overview", nil)
	req = mux.SetURLVars(req, map[string]string{"clusterId": id})
	rr := httptest.NewRecorder()
	h.GetClusterOverview(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	var ov models.ClusterOverview
	if err := json.Unmarshal(rr.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	return ov
}

// Regression: the fast (cached) overview path returned NO utilization, so the
// capacity card said "install metrics-server" on clusters where it was running.
func TestOverview_CachedPathIncludesUtilization(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	utilCache = map[string]utilEntry{} // isolate from other tests
	ms := &fakeMetricsSvc{}
	h := &Handler{
		clusterService: &cachedOverviewService{mockClusterServiceWithClient{client: k8s.NewClientForTest(fake.NewSimpleClientset())}},
		metricsService: ms,
	}

	ov := getOverview(t, h, id)
	if ov.Utilization == nil {
		t.Fatal("cached overview must include utilization when metrics-server is available")
	}
	if ov.Utilization.CPUPercent != 25 || ov.Utilization.MemoryPercent != 30 {
		t.Fatalf("want 25%% cpu / 30%% mem, got %+v", ov.Utilization)
	}

	getOverview(t, h, id)
	getOverview(t, h, id)
	if n := ms.calls.Load(); n != 1 {
		t.Fatalf("repeated polls must reuse the 30s cache; metrics called %d times", n)
	}
}

func TestOverview_TransientMetricsFailureKeepsLastGoodValue(t *testing.T) {
	id := "22222222-2222-4222-8222-222222222222"
	utilCache = map[string]utilEntry{}
	ms := &fakeMetricsSvc{}
	h := &Handler{
		clusterService: &cachedOverviewService{mockClusterServiceWithClient{client: k8s.NewClientForTest(fake.NewSimpleClientset())}},
		metricsService: ms,
	}
	if getOverview(t, h, id).Utilization == nil {
		t.Fatal("setup: first call should have utilization")
	}
	// expire the entry, then fail the metrics API
	utilMu.Lock()
	e := utilCache[id]
	e.at = e.at.Add(-2 * utilizationTTL)
	utilCache[id] = e
	utilMu.Unlock()
	ms.fail.Store(true)

	if getOverview(t, h, id).Utilization == nil {
		t.Fatal("a transient metrics failure must not flip the card back to 'install metrics-server'")
	}
}
