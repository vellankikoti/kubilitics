package service

import (
	"context"
	"errors"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
)

// User report (2026-12-10): on a large OpenShift cluster the Cluster Health
// card said "Loading cluster health…" forever and the Pods tile said "0 / No
// data". Cause: Ready flipped only when the MAIN factory had synced EVERY
// kind (Secrets, ConfigMaps, RBAC, ~2400 ReplicaSets...). One kind that is
// slow or RBAC-denied for a non-admin user — extremely common on OpenShift —
// kept the overview on its placeholder indefinitely (the 5-minute fallback
// tick also required full sync). The overview only needs Pod/Node/Namespace/
// Deployment/DaemonSet/StatefulSet to be real.
func TestOverviewCache_BecomesReadyWhenEssentialKindsSync_EvenIfAnotherKindNeverSyncs(t *testing.T) {
	const clusterID = "c-restricted"
	clientset := fake.NewSimpleClientset(
		testPod("pod-a", "Running"),
		testPod("pod-b", "Running"),
	)
	// Secrets: RBAC-denied for this user -> that informer retries forever and
	// NEVER syncs (the exact situation on a non-admin OpenShift account).
	clientset.PrependReactor("list", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", errors.New("rbac: list denied"))
	})
	client := k8s.NewClientForTest(clientset)

	c := NewOverviewCache()
	if err := c.StartClusterCache(context.Background(), clusterID, client); err != nil {
		t.Fatalf("StartClusterCache: %v", err)
	}
	defer c.StopClusterCache(clusterID)

	deadline := time.Now().Add(8 * time.Second)
	for {
		ov, ok := c.GetOverview(clusterID)
		if ok && ov.Ready {
			if ov.Counts.Pods != 2 {
				t.Fatalf("Ready=true but Counts.Pods=%d, want 2", ov.Counts.Pods)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("overview still not Ready after 8s: one stuck kind (Secrets) is blocking the whole dashboard")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
