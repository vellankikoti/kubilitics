package service

import (
	"context"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
)

// User-reported regression (2026-12-06): a Dashboard showed "Cluster Health:
// 100, Grade A, Good State" directly beside "Cluster Capacity: 0 nodes, 0
// active pods" for the SAME cluster at the SAME moment. Root cause:
// StartClusterCache seeds entry.overview with a fixed placeholder
// (Score:100, Grade:A, healthy, all-zero Counts) the instant a cluster
// connects, and GetOverview returned it immediately with no signal telling
// it apart from a genuinely-computed result. On a small test cluster the
// real data arrives and overwrites it within milliseconds — invisible; on a
// real ~1788-pod cluster the window is long enough to see. These tests
// prove the placeholder is marked Ready:false until the informers actually
// finish their first sync.
func TestOverviewCache_PlaceholderIsNotReadyBeforeSyncCompletes(t *testing.T) {
	const clusterID = "c1"
	// A pod already present when the informer starts — this is what should
	// show up in Counts.Pods ONLY once Ready flips true, not before.
	clientset := fake.NewSimpleClientset(testPod("pod-a", "Running"))
	client := k8s.NewClientForTest(clientset)

	c := NewOverviewCache()
	if err := c.StartClusterCache(context.Background(), clusterID, client); err != nil {
		t.Fatalf("StartClusterCache: %v", err)
	}
	defer c.StopClusterCache(clusterID)

	// Immediately after StartClusterCache returns, the informer's initial
	// sync cannot possibly have completed yet (it runs in a background
	// goroutine this call doesn't wait for) — GetOverview must report
	// Ready:false right now, not the placeholder's hardcoded 100/Grade A.
	ov, ok := c.GetOverview(clusterID)
	if !ok {
		t.Fatal("expected GetOverview to return the placeholder immediately, got ok=false")
	}
	if ov.Ready {
		t.Fatal("Ready = true immediately after StartClusterCache — the informer cannot have synced yet; " +
			"this is exactly the bug: a placeholder served as if it were a real, confirmed result")
	}
	if ov.Health.Score != 100 || ov.Health.Grade != "A" {
		t.Errorf("sanity check: placeholder's own values changed unexpectedly (score=%d grade=%s) — test assumptions may be stale", ov.Health.Score, ov.Health.Grade)
	}
}

func TestOverviewCache_FlipsReadyOnceInformerSyncCompletes(t *testing.T) {
	const clusterID = "c1"
	clientset := fake.NewSimpleClientset(
		testPod("pod-a", "Running"),
		testPod("pod-b", "Running"),
	)
	client := k8s.NewClientForTest(clientset)

	c := NewOverviewCache()
	if err := c.StartClusterCache(context.Background(), clusterID, client); err != nil {
		t.Fatalf("StartClusterCache: %v", err)
	}
	defer c.StopClusterCache(clusterID)

	deadline := time.Now().Add(5 * time.Second)
	for {
		ov, ok := c.GetOverview(clusterID)
		if ok && ov.Ready {
			if ov.Counts.Pods != 2 {
				t.Fatalf("Ready=true but Counts.Pods=%d, want 2 — Ready must only flip once the real count is actually in place", ov.Counts.Pods)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("Ready never flipped to true within 5s of a fake clientset's (near-instant) sync")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
