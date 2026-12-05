package graph

import (
	"testing"

	"github.com/kubilitics/kubilitics-backend/internal/models"
)

// cascadeFixture builds a minimal GraphSnapshot for one workload (with N
// replicas, optional HPA ceiling) owning N pods, plus one dependent Service
// pointing at the workload — enough structure to exercise capacity math and
// propagation without the noise of a full cluster fixture.
func cascadeFixture(workloadReplicas int, hasHPA bool, maxReplicas int32) (*GraphSnapshot, models.ResourceRef, []models.ResourceRef) {
	snap := &GraphSnapshot{}
	snap.EnsureMaps()

	dep := models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "app"}
	depKey := refKey(dep)
	svc := models.ResourceRef{Kind: "Service", Namespace: "default", Name: "app-svc"}
	svcKey := refKey(svc)

	snap.Nodes[depKey] = dep
	snap.Nodes[svcKey] = svc
	snap.NodeReplicas[depKey] = workloadReplicas
	snap.NodeHasHPA[depKey] = hasHPA
	snap.NodeMaxReplicas[depKey] = maxReplicas

	snap.Forward[svcKey] = map[string]bool{depKey: true}
	snap.Reverse[depKey] = map[string]bool{svcKey: true}
	snap.Edges = []models.BlastDependencyEdge{{Source: svc, Target: dep, Type: "selects"}}

	var pods []models.ResourceRef
	for i := 0; i < workloadReplicas; i++ {
		pod := models.ResourceRef{Kind: "Pod", Namespace: "default", Name: nthPodName(i)}
		podKey := refKey(pod)
		snap.Nodes[podKey] = pod
		snap.PodOwners[pod.Namespace+"/"+pod.Name] = depKey
		pods = append(pods, pod)
	}

	snap.TotalWorkloads = 2
	return snap, dep, pods
}

func nthPodName(i int) string {
	return "app-pod-" + string(rune('a'+i))
}

// (a) Small loss relative to total capacity, no HPA: losing 1 of 10
// replicas (loadFactor 10/9 ≈ 1.11) stays under cascadeOverloadThreshold
// (1.2) — the workload absorbs it, no cascade.
func TestSimulateCascade_SmallLossDoesNotCascade(t *testing.T) {
	snap, dep, pods := cascadeFixture(10, false, 10)
	result := SimulateCascade(snap, pods[0], FailureModePodCrash)

	if result.Triggered {
		t.Errorf("expected no cascade for a small loss (1 of 10 replicas), got Triggered=true, waves=%+v", result.Waves)
	}
	depKey := refKey(dep)
	svcKey := refKey(models.ResourceRef{Kind: "Service", Namespace: "default", Name: "app-svc"})
	if cascadeContains(result, depKey) {
		t.Error("the owning Deployment should not appear as cascade-failed for a small loss")
	}
	if cascadeContains(result, svcKey) {
		t.Error("the dependent Service should not be affected when the workload survives capacity")
	}
}

// (b) Total loss: losing all replicas of a 2-replica workload (e.g. both
// pods on a drained node) must cascade — there's no surviving capacity at
// all, and the dependent Service must be marked cascade-failed too.
func TestSimulateCascade_TotalLossCascadesToDependent(t *testing.T) {
	snap, dep, pods := cascadeFixture(2, false, 2)
	// Simulate both pods scheduled on the same drained node.
	node := models.ResourceRef{Kind: "Node", Name: "worker-1"}
	snap.Nodes[refKey(node)] = node
	snap.PodNodes = map[string]string{}
	for _, p := range pods {
		snap.PodNodes[refKey(p)] = "worker-1"
	}

	result := SimulateCascade(snap, node, FailureModeNodeDrain)

	if !result.Triggered {
		t.Fatalf("expected a cascade when all replicas are lost, got Triggered=false, waves=%+v", result.Waves)
	}
	depKey := refKey(dep)
	svcKey := refKey(models.ResourceRef{Kind: "Service", Namespace: "default", Name: "app-svc"})
	if !cascadeContains(result, depKey) {
		t.Error("the owning Deployment should be cascade-failed when it loses all replicas")
	}
	if !cascadeContains(result, svcKey) {
		t.Error("the dependent Service should cascade-fail too — its only backing workload is gone")
	}
}

// (c) HPA headroom prevents cascade: losing 2 of 3 replicas (loadFactor 3,
// well over the overload threshold) does NOT cascade when an HPA with
// sufficient MaxReplicas headroom exists — the model assumes the
// autoscaler can react, same as the documented assumption in cascade.go.
func TestSimulateCascade_HPAHeadroomPreventsCascade(t *testing.T) {
	snap, dep, pods := cascadeFixture(3, true, 10)
	node := models.ResourceRef{Kind: "Node", Name: "worker-1"}
	snap.Nodes[refKey(node)] = node
	snap.PodNodes = map[string]string{
		refKey(pods[0]): "worker-1",
		refKey(pods[1]): "worker-1",
	}

	result := SimulateCascade(snap, node, FailureModeNodeDrain)

	depKey := refKey(dep)
	if cascadeContains(result, depKey) {
		t.Errorf("HPA headroom (MaxReplicas=10, survivingReplicas=1) should prevent cascade even at loadFactor=3, waves=%+v", result.Waves)
	}
}

// (d) Cascade correctly stops propagating at a node whose capacity held:
// a workload that survives its own capacity check must not drag its
// dependents into the cascade, verified by checking the wave structure
// directly (no wave beyond the initial-failure/capacity-check waves).
func TestSimulateCascade_StopsPropagatingAtSurvivingNode(t *testing.T) {
	snap, _, pods := cascadeFixture(10, false, 10)
	result := SimulateCascade(snap, pods[0], FailureModePodCrash)

	for _, w := range result.Waves {
		if w.Depth >= 2 {
			t.Errorf("expected no propagation waves (depth >= 2) when the workload survives capacity, got wave at depth %d: %+v", w.Depth, w.Resources)
		}
	}
}

// cascadeContains reports whether key actually cascade-failed: present in
// wave 0 (always a direct, true failure) or in a later wave with
// CapacityExceeded=true. Later waves also report surviving workloads (for
// explainability — showing the load factor even when capacity held), so
// mere presence in the waves list is not the same as having failed.
func cascadeContains(result *models.CascadeAnalysis, key string) bool {
	for _, w := range result.Waves {
		for _, r := range w.Resources {
			if refKey(r.Resource) != key {
				continue
			}
			if w.Depth == 0 || r.CapacityExceeded {
				return true
			}
		}
	}
	return false
}
