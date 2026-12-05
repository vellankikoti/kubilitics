package graph

import (
	"fmt"
	"testing"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/models"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestBuildSnapshot_RegistersAllResourceKinds(t *testing.T) {
	replicas := int32(2)
	res := &ClusterResources{
		Pods: []corev1.Pod{
			{ObjectMeta: metav1.ObjectMeta{Name: "web-abc", Namespace: "default", Labels: map[string]string{"app": "web"}}},
		},
		Deployments: []appsv1.Deployment{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
				},
			},
		},
		Services: []corev1.Service{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "web-svc", Namespace: "default"},
				Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
			},
		},
		ConfigMaps: []corev1.ConfigMap{
			{ObjectMeta: metav1.ObjectMeta{Name: "app-config", Namespace: "default"}},
		},
	}

	snap := BuildSnapshot(res, false, nil, nil)

	// Verify all 4 resource kinds appear as nodes
	expected := map[string]bool{
		"Pod/default/web-abc":          true,
		"Deployment/default/web":       true,
		"Service/default/web-svc":      true,
		"ConfigMap/default/app-config": true,
	}

	for key := range expected {
		if _, ok := snap.Nodes[key]; !ok {
			t.Errorf("expected node %s to be registered, but it was not found", key)
		}
	}

	// Verify basic snapshot fields
	// TotalWorkloads = Deployments + StatefulSets + DaemonSets + Services + Jobs + CronJobs = 1 + 1 = 2
	if snap.TotalWorkloads != 2 {
		t.Errorf("expected TotalWorkloads=2 (1 deployment + 1 service), got %d", snap.TotalWorkloads)
	}
	if snap.BuiltAt == 0 {
		t.Error("expected BuiltAt to be non-zero")
	}
	if len(snap.Namespaces) == 0 {
		t.Error("expected at least one namespace")
	}
	if !snap.Namespaces["default"] {
		t.Error("expected 'default' namespace to be tracked")
	}

	// Verify scores are populated for all nodes
	for key := range snap.Nodes {
		if _, ok := snap.NodeScores[key]; !ok {
			t.Errorf("expected NodeScores to contain key %s", key)
		}
	}

	// Verify edges were created (Service selects Deployment via pod)
	if len(snap.Edges) == 0 {
		t.Error("expected at least one edge (Service -> Deployment)")
	}
}

// TestBuildSnapshot_PodNodeResolvesOwnerReplicasForScoring reproduces a bug
// confirmed live against a real kind cluster: a Deployment with replicas=2
// (not a SPOF) and its two Pods were all showing IsSPOF=true via the
// canonical NodeScores/IsSPOF path, because a bare Pod node's own
// NodeReplicas entry is always 0 (replica counts only resolve for
// Deployment/StatefulSet/DaemonSet kinds) and nothing resolved it up to the
// owning Deployment before scoring — unlike the single-resource blast-radius
// detail path, which already did this resolution. Fixed in builder.go's
// per-node scoring loop.
func TestBuildSnapshot_PodNodeResolvesOwnerReplicasForScoring(t *testing.T) {
	const ns = "default"
	controllerTrue := true
	replicas := int32(2)

	deployment := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "coredns", Namespace: ns, UID: "dep-uid"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "coredns"}},
		},
	}
	replicaSet := appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "coredns-rs", Namespace: ns, UID: "rs-uid",
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "Deployment", Name: "coredns", UID: "dep-uid", Controller: &controllerTrue},
			},
		},
	}
	podLabels := map[string]string{"app": "coredns"}
	pod1 := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "coredns-1", Namespace: ns, Labels: podLabels,
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "ReplicaSet", Name: "coredns-rs", UID: "rs-uid", Controller: &controllerTrue},
			},
		},
	}
	pod2 := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "coredns-2", Namespace: ns, Labels: podLabels,
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "ReplicaSet", Name: "coredns-rs", UID: "rs-uid", Controller: &controllerTrue},
			},
		},
	}
	// A Service selecting the pods gives them fan-in > 0 — the other half
	// of the capacity-SPOF trigger condition (see spof.go).
	service := corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "coredns-svc", Namespace: ns},
		Spec:       corev1.ServiceSpec{Selector: podLabels},
	}

	res := &ClusterResources{
		Deployments: []appsv1.Deployment{deployment},
		ReplicaSets: []appsv1.ReplicaSet{replicaSet},
		Pods:        []corev1.Pod{pod1, pod2},
		Services:    []corev1.Service{service},
	}

	snap := BuildSnapshot(res, false, nil, nil)

	for _, podKey := range []string{"Pod/default/coredns-1", "Pod/default/coredns-2"} {
		// Feature 3's deliberate, documented widening: a 2-replica, no-HPA
		// workload with a dependent now correctly flags as a capacity SPOF
		// (loadFactor 2.0 > cascadeOverloadThreshold, no HPA headroom) —
		// this is the exact real coredns scenario confirmed live in
		// Features 1 and 2 (losing 1 of 2 replicas cascades to break a
		// dependent Service). This test's point is that the Pod correctly
		// RESOLVES its owner's replica count for scoring (see below), not
		// that the result should be "not SPOF."
		if !snap.IsSPOF(podKey) {
			t.Errorf("%s should be IsSPOF — its owning Deployment has only 2 replicas and no HPA, matching the cascade-consistent capacity rule", podKey)
		}
		if _, ok := snap.Nodes[podKey]; !ok {
			t.Fatalf("test setup error: %s not registered as a node", podKey)
		}
		// The fix stores the resolved owner replica count directly into
		// NodeReplicas for the Pod's own entry too (the same `replicas`
		// local variable feeds both ScoreNode and this map), which is
		// correct: it's what keeps IsSPOF (which reads NodeReplicas
		// directly, not via a separate resolution step) consistent with
		// NodeScores for the same node.
		if got := snap.NodeReplicas[podKey]; got != 2 {
			t.Errorf("NodeReplicas[%s] = %d, expected 2 (resolved from the owning Deployment)", podKey, got)
		}
	}
}

// TestBuildSnapshot_DaemonSetOwnedPodNotSPOF reproduces a second bug found
// live against the same kind cluster, surfacing only after fixing the
// Deployment case above: kindnet/kube-proxy pods (owned by DaemonSets) were
// still flagged IsSPOF=true, because the DaemonSet exclusion in
// isSPOFFromSignals checked the POD's own kind ("Pod", which never matches
// "DaemonSet"), not its owner's. DaemonSets run exactly one pod per node by
// design, so neither the DaemonSet object nor any pod it owns is a
// meaningful SPOF candidate — even when, as in a 1-node cluster,
// DesiredNumberScheduled resolves to 1 (making the naive replicas<=1 check
// pass).
func TestBuildSnapshot_DaemonSetOwnedPodNotSPOF(t *testing.T) {
	const ns = "kube-system"
	controllerTrue := true

	daemonSet := appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "kindnet", Namespace: ns, UID: "ds-uid"},
		Status:     appsv1.DaemonSetStatus{DesiredNumberScheduled: 1}, // single-node cluster
	}
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "kindnet-abc", Namespace: ns,
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "DaemonSet", Name: "kindnet", UID: "ds-uid", Controller: &controllerTrue},
			},
		},
	}
	// A Service selecting the pod gives it fan-in > 0 — the other half of
	// the naive SPOF trigger condition.
	service := corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "kindnet-svc", Namespace: ns},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{}},
	}

	res := &ClusterResources{
		DaemonSets: []appsv1.DaemonSet{daemonSet},
		Pods:       []corev1.Pod{pod},
		Services:   []corev1.Service{service},
	}

	snap := BuildSnapshot(res, false, nil, nil)

	if snap.IsSPOF("DaemonSet/kube-system/kindnet") {
		t.Error("the DaemonSet object itself should not be IsSPOF")
	}
	if snap.IsSPOF("Pod/kube-system/kindnet-abc") {
		t.Error("a pod owned by a DaemonSet should not be IsSPOF, even when DesiredNumberScheduled resolves replicas to 1")
	}
}

// TestBuildSnapshot_NodeMaxReplicas verifies the cascade model's capacity
// ceiling resolves correctly: an HPA-backed workload gets its real
// MaxReplicas, a non-HPA workload's ceiling equals its current replica
// count (no headroom), and a Pod resolves to its OWNER's ceiling, not its
// own (meaningless) entry — same resolution pattern as NodeReplicas.
func TestBuildSnapshot_NodeMaxReplicas(t *testing.T) {
	const ns = "default"
	controllerTrue := true
	scaledReplicas := int32(2)
	plainReplicas := int32(3)

	scaled := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "scaled", Namespace: ns, UID: "scaled-uid"},
		Spec:       appsv1.DeploymentSpec{Replicas: &scaledReplicas},
	}
	hpa := autoscalingv1.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{Name: "scaled-hpa", Namespace: ns},
		Spec: autoscalingv1.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv1.CrossVersionObjectReference{Kind: "Deployment", Name: "scaled"},
			MaxReplicas:    10,
		},
	}
	plain := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "plain", Namespace: ns, UID: "plain-uid"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &plainReplicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "plain"}},
		},
	}
	plainRS := appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "plain-rs", Namespace: ns, UID: "plain-rs-uid",
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "Deployment", Name: "plain", UID: "plain-uid", Controller: &controllerTrue},
			},
		},
	}
	plainPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "plain-1", Namespace: ns, Labels: map[string]string{"app": "plain"},
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "ReplicaSet", Name: "plain-rs", UID: "plain-rs-uid", Controller: &controllerTrue},
			},
		},
	}

	res := &ClusterResources{
		Deployments: []appsv1.Deployment{scaled, plain},
		ReplicaSets: []appsv1.ReplicaSet{plainRS},
		HPAs:        []autoscalingv1.HorizontalPodAutoscaler{hpa},
		Pods:        []corev1.Pod{plainPod},
	}

	snap := BuildSnapshot(res, false, nil, nil)

	if got := snap.NodeMaxReplicas["Deployment/default/scaled"]; got != 10 {
		t.Errorf("HPA-backed Deployment/scaled: NodeMaxReplicas = %d, want 10 (from the HPA's MaxReplicas)", got)
	}
	if got := snap.NodeMaxReplicas["Deployment/default/plain"]; got != 3 {
		t.Errorf("non-HPA Deployment/plain: NodeMaxReplicas = %d, want 3 (no autoscaler = no headroom, ceiling equals current replicas)", got)
	}
	if got := snap.NodeMaxReplicas["Pod/default/plain-1"]; got != 3 {
		t.Errorf("Pod/plain-1: NodeMaxReplicas = %d, want 3 (resolved from its owning Deployment's ceiling, not its own meaningless entry)", got)
	}
}

// buildWideFanInBundle returns a ClusterResources with one Service and
// `ingressCount` Ingresses that all route to it via DefaultBackend. Blast
// radius of the Service then has `ingressCount` affected nodes — the shape
// that made computeSingleResourceBlast's old per-affected-node
// buildFailurePath (a fresh BFS over the whole Reverse graph, every time)
// expensive: each of those re-runs touches the entire graph, not just the
// one hop to its own Ingress.
func buildWideFanInBundle(ingressCount int) *ClusterResources {
	res := &ClusterResources{
		Services: []corev1.Service{
			{ObjectMeta: metav1.ObjectMeta{Name: "shared-svc", Namespace: "default"}},
		},
	}
	for i := 0; i < ingressCount; i++ {
		res.Ingresses = append(res.Ingresses, networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("ing-%d", i), Namespace: "default"},
			Spec: networkingv1.IngressSpec{
				DefaultBackend: &networkingv1.IngressBackend{
					Service: &networkingv1.IngressServiceBackend{Name: "shared-svc"},
				},
			},
		})
	}
	return res
}

// TestComputeSingleResourceBlast_WideFanIn_CompletesQuickly is a scale
// regression guard for the bfsParents/pathFromParents optimization. Measured
// directly (git-stash the fix and rerun to reproduce): at 2000 affected
// nodes the old per-node fresh-BFS approach took ~880ms; the fix brings it
// to ~40ms — a ~22x improvement at this modest scale, growing further at
// real cluster scale since the old approach was O(affectedNodes * (V+E)).
// 300ms is a deliberately generous ceiling (comfortably above the fixed
// ~40ms, comfortably below the broken ~880ms) so this stays stable on
// slower CI hardware while still catching a reintroduced O(n*(V+E)) pattern.
func TestComputeSingleResourceBlast_WideFanIn_CompletesQuickly(t *testing.T) {
	const ingressCount = 2000
	snap := BuildSnapshot(buildWideFanInBundle(ingressCount), false, nil, nil)
	target := models.ResourceRef{Kind: "Service", Namespace: "default", Name: "shared-svc"}

	start := time.Now()
	result, err := snap.ComputeBlastRadius(target)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("ComputeBlastRadius: %v", err)
	}
	if result.TotalAffected != ingressCount {
		t.Fatalf("expected %d affected nodes, got %d", ingressCount, result.TotalAffected)
	}
	if elapsed > 300*time.Millisecond {
		t.Errorf("ComputeBlastRadius with %d affected nodes took %v — expected well under 300ms; "+
			"likely a reintroduced per-affected-node BFS re-run", ingressCount, elapsed)
	}
}

func BenchmarkComputeSingleResourceBlast_WideFanIn(b *testing.B) {
	snap := BuildSnapshot(buildWideFanInBundle(2000), false, nil, nil)
	target := models.ResourceRef{Kind: "Service", Namespace: "default", Name: "shared-svc"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = snap.ComputeBlastRadius(target)
	}
}

// TestBuildSnapshot_FailurePathUsesRealEdgeTypes is a correctness seal for
// precomputing the edge-type lookup index in BuildSnapshot (instead of
// snapshot.go's edgeType() doing a full linear scan of s.Edges per hop, per
// affected node — O(affectedNodes * pathLength * totalEdges) in
// computeSingleResourceBlast, the dominant cost in Blast Radius at scale).
// Runs buildFailurePath against a snapshot built by the real BuildSnapshot
// (not the hand-constructed buildTestSnapshot() helper other tests use,
// which never populates the new index and exercises the fallback path
// instead) to prove the indexed lookup finds the real edges the inference
// functions produced, not just the "dependency" fallback placeholder.
func TestBuildSnapshot_FailurePathUsesRealEdgeTypes(t *testing.T) {
	replicas := int32(1)
	res := &ClusterResources{
		Pods: []corev1.Pod{
			{ObjectMeta: metav1.ObjectMeta{Name: "web-abc", Namespace: "default", Labels: map[string]string{"app": "web"}}},
		},
		Deployments: []appsv1.Deployment{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
				},
			},
		},
		Services: []corev1.Service{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "web-svc", Namespace: "default"},
				Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
			},
		},
	}
	snap := BuildSnapshot(res, false, nil, nil)

	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "web-abc"})
	svcKey := refKey(models.ResourceRef{Kind: "Service", Namespace: "default", Name: "web-svc"})

	parents := bfsParents(snap.Reverse, podKey)
	path := pathFromParents(parents, podKey, svcKey)
	hops := snap.hopsFromPath(path)
	if len(hops) == 0 {
		t.Fatal("expected a non-empty failure path from Pod to Service")
	}
	for _, h := range hops {
		if h.EdgeType == "" || h.EdgeType == "dependency" {
			t.Errorf("hop %s/%s -> %s/%s: EdgeType %q looks like the no-match fallback, expected a real inferred type",
				h.From.Kind, h.From.Name, h.To.Kind, h.To.Name, h.EdgeType)
		}
	}
}

// TestBuildSnapshot_ServicePodLabelsCorrectAcrossMultipleServices is a
// correctness seal for optimizing Step 5c's service-pod-label lookup, which
// did a linear scan of res.Pods per endpoint address (O(endpoints*pods) —
// near-O(n²) in practice, since most pods sit behind exactly one service).
// Multiple services/pods here so an index-based rewrite can't accidentally
// mix up which pod's labels belong to which service.
func TestBuildSnapshot_ServicePodLabelsCorrectAcrossMultipleServices(t *testing.T) {
	res := &ClusterResources{
		Pods: []corev1.Pod{
			{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default", Labels: map[string]string{"app": "web", "tier": "frontend"}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "api-1", Namespace: "default", Labels: map[string]string{"app": "api", "tier": "backend"}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "other-ns", Labels: map[string]string{"app": "web", "tier": "other-ns-frontend"}}},
		},
		Endpoints: []corev1.Endpoints{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "web-svc", Namespace: "default"},
				Subsets: []corev1.EndpointSubset{{
					Addresses: []corev1.EndpointAddress{
						{TargetRef: &corev1.ObjectReference{Kind: "Pod", Name: "web-1", Namespace: "default"}},
					},
				}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "api-svc", Namespace: "default"},
				Subsets: []corev1.EndpointSubset{{
					Addresses: []corev1.EndpointAddress{
						{TargetRef: &corev1.ObjectReference{Kind: "Pod", Name: "api-1", Namespace: "default"}},
					},
				}},
			},
			{
				// Same pod name as default/web-1, but a different namespace —
				// must not be cross-matched by name alone.
				ObjectMeta: metav1.ObjectMeta{Name: "web-svc", Namespace: "other-ns"},
				Subsets: []corev1.EndpointSubset{{
					Addresses: []corev1.EndpointAddress{
						{TargetRef: &corev1.ObjectReference{Kind: "Pod", Name: "web-1", Namespace: "other-ns"}},
					},
				}},
			},
		},
	}

	snap := BuildSnapshot(res, false, nil, nil)

	if got := snap.ServicePodLabels["Service/default/web-svc"]["tier"]; got != "frontend" {
		t.Errorf("Service/default/web-svc: expected tier=frontend, got %q", got)
	}
	if got := snap.ServicePodLabels["Service/default/api-svc"]["tier"]; got != "backend" {
		t.Errorf("Service/default/api-svc: expected tier=backend, got %q", got)
	}
	if got := snap.ServicePodLabels["Service/other-ns/web-svc"]["tier"]; got != "other-ns-frontend" {
		t.Errorf("Service/other-ns/web-svc: expected tier=other-ns-frontend, got %q — cross-namespace pod-name collision", got)
	}
}

func TestBuildSnapshot_EmptyResources(t *testing.T) {
	res := &ClusterResources{}

	snap := BuildSnapshot(res, false, nil, nil)

	if snap == nil {
		t.Fatal("expected non-nil snapshot")
	}
	if len(snap.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(snap.Nodes))
	}
	if len(snap.Edges) != 0 {
		t.Errorf("expected 0 edges, got %d", len(snap.Edges))
	}
	if snap.TotalWorkloads != 0 {
		t.Errorf("expected TotalWorkloads=0, got %d", snap.TotalWorkloads)
	}
	if snap.BuiltAt == 0 {
		t.Error("expected BuiltAt to be non-zero")
	}
	if snap.Nodes == nil {
		t.Error("expected Nodes map to be initialized (not nil)")
	}
	if snap.Forward == nil {
		t.Error("expected Forward map to be initialized (not nil)")
	}
	if snap.Reverse == nil {
		t.Error("expected Reverse map to be initialized (not nil)")
	}
}

func TestBuildSnapshot_ReplicaCount(t *testing.T) {
	replicas := int32(3)
	res := &ClusterResources{
		Deployments: []appsv1.Deployment{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "prod"},
				Spec: appsv1.DeploymentSpec{
					Replicas: &replicas,
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
				},
			},
		},
	}

	snap := BuildSnapshot(res, false, nil, nil)

	key := "Deployment/prod/api"
	if got := snap.NodeReplicas[key]; got != 3 {
		t.Errorf("expected replica count 3 for %s, got %d", key, got)
	}
}

// --- C-BE-4: collectResources nil response doesn't crash BuildSnapshot ---

func TestBuildSnapshot_NilResources(t *testing.T) {
	// BuildSnapshot should not panic when passed nil ClusterResources
	snap := BuildSnapshot(nil, false, nil, nil)

	if snap == nil {
		t.Fatal("expected non-nil snapshot from nil resources")
	}
	if snap.Nodes == nil {
		t.Error("expected Nodes map to be initialized")
	}
	if snap.Forward == nil {
		t.Error("expected Forward map to be initialized")
	}
	if snap.Reverse == nil {
		t.Error("expected Reverse map to be initialized")
	}
	if snap.NodeScores == nil {
		t.Error("expected NodeScores map to be initialized")
	}
	if snap.NodeRisks == nil {
		t.Error("expected NodeRisks map to be initialized")
	}
	if snap.NodeReplicas == nil {
		t.Error("expected NodeReplicas map to be initialized")
	}
	if snap.NodeHasHPA == nil {
		t.Error("expected NodeHasHPA map to be initialized")
	}
	if snap.NodeHasPDB == nil {
		t.Error("expected NodeHasPDB map to be initialized")
	}
	if snap.NodeIngress == nil {
		t.Error("expected NodeIngress map to be initialized")
	}
	if snap.BuiltAt == 0 {
		t.Error("expected BuiltAt to be non-zero")
	}
	if len(snap.Nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(snap.Nodes))
	}
}

func TestGetReplicaCountFromResources(t *testing.T) {
	replicas := int32(5)
	res := &ClusterResources{
		Deployments: []appsv1.Deployment{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
			},
		},
	}

	got := getReplicaCountFromResources(res, "Deployment", "web", "default")
	if got != 5 {
		t.Errorf("expected 5, got %d", got)
	}

	got = getReplicaCountFromResources(res, "Service", "web", "default")
	if got != 0 {
		t.Errorf("expected 0 for Service kind, got %d", got)
	}

	got = getReplicaCountFromResources(res, "Deployment", "missing", "default")
	if got != 0 {
		t.Errorf("expected 0 for missing deployment, got %d", got)
	}
}

// TestBuildSnapshot_SharedConfigMapIsArticulationPoint proves the existing
// Tarjan implementation (articulation.go, unmodified by Intelligence
// Phase 2) correctly picks up the new ConfigMap/Secret/PVC/NetworkPolicy
// edges without any algorithm change: a ConfigMap mounted by two Pods in
// otherwise-disconnected workload clusters is now a genuine graph cut
// vertex, where before this fix it was always an isolated node (never a
// cut vertex, never connected to anything at all).
func TestBuildSnapshot_SharedConfigMapIsArticulationPoint(t *testing.T) {
	podA := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "cfg", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "shared"}},
			}}},
		},
	}
	podB := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "default"},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "cfg", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "shared"}},
			}}},
		},
	}
	cm := corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "default"}}

	res := &ClusterResources{
		Pods:       []corev1.Pod{podA, podB},
		ConfigMaps: []corev1.ConfigMap{cm},
	}
	snap := BuildSnapshot(res, false, nil, nil)

	cmKey := refKey(models.ResourceRef{Kind: "ConfigMap", Namespace: "default", Name: "shared"})
	if !snap.NodeArticulationPoint[cmKey] {
		t.Error("a ConfigMap bridging two otherwise-disconnected pods should be a Tarjan articulation point now that it has real edges")
	}
	// The capacity-SPOF allowlist fix must still keep IsSPOF's TOPOLOGICAL
	// half meaningful for this kind (only the capacity half is excluded).
	if !snap.IsSPOF(cmKey) {
		t.Error("IsSPOF should be true via the topological (articulation-point) condition, independent of the capacity-SPOF allowlist")
	}
}

// TestBuildSnapshot_DaemonSetPodBridgingSharedConfigMapNotSPOF reproduces
// the exact scenario found live on a real kind cluster after wiring
// ConfigMap edges: a DaemonSet-owned pod (kindnet-h82bb) whose ONLY other
// connection is a "mounts" edge to a ConfigMap shared with many other
// pods becomes a genuine Tarjan articulation point (its DaemonSet's
// entire connection to the rest of the graph routes through it) — but
// must still report IsSPOF=false, since DaemonSet pods are excluded from
// both halves of IsSPOF, not just the capacity half.
func TestBuildSnapshot_DaemonSetPodBridgingSharedConfigMapNotSPOF(t *testing.T) {
	ds := appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "kindnet", Namespace: "kube-system"},
		Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "kindnet"}}},
	}
	dsPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "kindnet-h82bb", Namespace: "kube-system", Labels: map[string]string{"app": "kindnet"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "DaemonSet", Name: "kindnet"}}},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "ca", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "kube-root-ca.crt"}},
			}}},
		},
	}
	// Other, unrelated pods also mount the same ConfigMap, making it a
	// real shared hub (fan-in > 1) — not just a 1:1 reference.
	otherPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "coredns-1", Namespace: "kube-system"},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "ca", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "kube-root-ca.crt"}},
			}}},
		},
	}
	cm := corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "kube-root-ca.crt", Namespace: "kube-system"}}

	res := &ClusterResources{
		Pods:       []corev1.Pod{dsPod, otherPod},
		DaemonSets: []appsv1.DaemonSet{ds},
		ConfigMaps: []corev1.ConfigMap{cm},
	}
	snap := BuildSnapshot(res, false, nil, nil)

	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "kube-system", Name: "kindnet-h82bb"})
	if !snap.NodeArticulationPoint[podKey] {
		t.Fatal("precondition failed: the DaemonSet pod should be a genuine articulation point in this fixture (DaemonSet's only path to the rest of the graph)")
	}
	if snap.IsSPOF(podKey) {
		t.Error("a DaemonSet-owned pod must never be IsSPOF, even when it's a genuine articulation point — DaemonSets run one pod per node by design, that pod failing is expected and self-healing")
	}
}

// TestBuildSnapshot_NodeBridgingTwoUnrelatedPodsIsArticulationPoint proves
// the existing, unmodified Tarjan implementation picks up the new
// Pod->Node scheduling edges: a Node whose ONLY connections are to two
// otherwise-unrelated, standalone Pods (no shared owner, no other edges)
// is correctly detected as the sole bridge between them — the standard
// "3-node path" cut-vertex shape, now exercised through Node instead of
// a hand-built fixture.
//
// Note on scope, found while writing this test: co-locating ALL of one
// Deployment's replicas on a single Node does NOT by itself make that
// Node a Tarjan articulation point — the Deployment's own "owns" edges
// already connect its replicas to each other independent of node
// placement, so an alternate path exists and the Node isn't a cut
// vertex. Detecting "this Deployment has zero node-level redundancy" is
// a different, simpler aggregation question (count distinct NodeNames
// across a workload's pods) than graph connectivity — not solved by
// this pass, and not claimed to be; recorded here rather than silently
// discovered and left undocumented.
func TestBuildSnapshot_NodeBridgingTwoUnrelatedPodsIsArticulationPoint(t *testing.T) {
	node := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-1"}}
	podA := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "standalone-a", Namespace: "default"},
		Spec:       corev1.PodSpec{NodeName: "worker-1"},
	}
	podB := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "standalone-b", Namespace: "default"},
		Spec:       corev1.PodSpec{NodeName: "worker-1"},
	}

	res := &ClusterResources{
		Pods:     []corev1.Pod{podA, podB},
		K8sNodes: []corev1.Node{node},
	}
	snap := BuildSnapshot(res, false, nil, nil)

	nodeKey := refKey(models.ResourceRef{Kind: "Node", Namespace: "", Name: "worker-1"})
	if !snap.NodeArticulationPoint[nodeKey] {
		t.Error("a Node bridging two otherwise-unconnected pods should be a Tarjan articulation point now that it has real scheduling edges")
	}
	if !snap.IsSPOF(nodeKey) {
		t.Error("a Node must NOT be excluded from IsSPOF — unlike a DaemonSet pod, a Node being a genuine structural bridge is a real, valuable finding")
	}
}

// buildServiceResilienceFixture builds a Service fronting a single
// Deployment (via a Pod matching the Service's selector), with an
// Ingress routing to the Service so it has real, nonzero exposure —
// without a dependent, Severity would legitimately be 0 and dominate
// the RPN product regardless of Resilience, masking the fix being
// tested here (see docs/ai/KNOWN-ISSUES.md's RPN criticality entry).
func buildServiceResilienceFixture(replicas int32, hasHPA, hasPDB bool) *ClusterResources {
	dep := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
		},
	}
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api-1", Namespace: "default", Labels: map[string]string{"app": "api"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "api-rs"}}},
	}
	svc := corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "api"}},
	}
	ing := networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "api-ingress", Namespace: "default"},
		Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
			Host: "api.example.com",
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Backend: networkingv1.IngressBackend{
					Service: &networkingv1.IngressServiceBackend{Name: "api"},
				}}},
			}},
		}}},
	}
	res := &ClusterResources{
		Pods:        []corev1.Pod{pod},
		Deployments: []appsv1.Deployment{dep},
		Services:    []corev1.Service{svc},
		Ingresses:   []networkingv1.Ingress{ing},
	}
	if hasHPA {
		res.HPAs = []autoscalingv1.HorizontalPodAutoscaler{{
			ObjectMeta: metav1.ObjectMeta{Name: "api-hpa", Namespace: "default"},
			Spec: autoscalingv1.HorizontalPodAutoscalerSpec{
				ScaleTargetRef: autoscalingv1.CrossVersionObjectReference{Kind: "Deployment", Name: "api"},
				MaxReplicas:    10,
			},
		}}
	}
	if hasPDB {
		res.PDBs = []policyv1.PodDisruptionBudget{{
			ObjectMeta: metav1.ObjectMeta{Name: "api-pdb", Namespace: "default"},
			Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}}},
		}}
	}
	return res
}

// TestBuildSnapshot_ServiceResilienceReflectsFragileBackingWorkload
// proves the Phase 0 P1 fix end to end through BuildSnapshot: a Service
// fronting a fragile (1-replica, no HPA/PDB) backing Deployment must
// score a HIGHER overall criticality than one fronting a robust (5
// replicas, HPA+PDB) backing Deployment — the opposite was true before
// this fix (both scored identically, since Resilience was always a flat
// 100 regardless of backing posture).
func TestBuildSnapshot_ServiceResilienceReflectsFragileBackingWorkload(t *testing.T) {
	fragile := BuildSnapshot(buildServiceResilienceFixture(1, false, false), false, nil, nil)
	robust := BuildSnapshot(buildServiceResilienceFixture(5, true, true), false, nil, nil)

	svcKey := refKey(models.ResourceRef{Kind: "Service", Namespace: "default", Name: "api"})
	fragileScore := fragile.NodeScores[svcKey]
	robustScore := robust.NodeScores[svcKey]
	if fragileScore <= robustScore {
		t.Errorf("a Service fronting a fragile backing workload should score higher criticality than one fronting a robust one: fragile=%.2f, robust=%.2f", fragileScore, robustScore)
	}
}

// TestBuildSnapshot_ServiceWithUnmatchedSelectorKeepsFlat100Resilience
// pins the deliberate no-signal fallback end to end: a Service whose
// selector matches no pods at all has no backing workload to resolve,
// so Resilience stays the old flat 100 — which forces Occurrence to 0
// and the whole RPN product to 0, even though the Service has real
// exposure via its Ingress. Confirms the fallback is preserved through
// the full scoring pipeline, not just the isolated formula.
func TestBuildSnapshot_ServiceWithUnmatchedSelectorKeepsFlat100Resilience(t *testing.T) {
	svc := corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "orphan", Namespace: "default"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "nonexistent"}},
	}
	ing := networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "orphan-ingress", Namespace: "default"},
		Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
			Host: "orphan.example.com",
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Backend: networkingv1.IngressBackend{
					Service: &networkingv1.IngressServiceBackend{Name: "orphan"},
				}}},
			}},
		}}},
	}
	res := &ClusterResources{Services: []corev1.Service{svc}, Ingresses: []networkingv1.Ingress{ing}}
	snap := BuildSnapshot(res, false, nil, nil)

	svcKey := refKey(models.ResourceRef{Kind: "Service", Namespace: "default", Name: "orphan"})
	if snap.NodeScores[svcKey] != 0 {
		t.Errorf("a Service with no resolvable backing workload should score 0 overall criticality (Resilience=100 forces Occurrence=0), got %.2f", snap.NodeScores[svcKey])
	}
}

// TestBuildSnapshot_ServiceTakesWorstOfMultipleBackingWorkloads proves
// the worst-case-dominates rule: a Service whose broad selector matches
// pods from TWO distinct owners (one fragile, one robust) must score as
// if it only fronted the fragile one — not an average of the two.
func TestBuildSnapshot_ServiceTakesWorstOfMultipleBackingWorkloads(t *testing.T) {
	fragileReplicas := int32(1)
	robustReplicas := int32(5)
	fragileDep := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "fragile", Namespace: "default"},
		Spec: appsv1.DeploymentSpec{Replicas: &fragileReplicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "fragile", "tier": "backend"}}},
	}
	robustDep := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "robust", Namespace: "default"},
		Spec: appsv1.DeploymentSpec{Replicas: &robustReplicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "robust", "tier": "backend"}}},
	}
	fragilePod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "fragile-1", Namespace: "default", Labels: map[string]string{"app": "fragile", "tier": "backend"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "fragile-rs"}}},
	}
	robustPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "robust-1", Namespace: "default", Labels: map[string]string{"app": "robust", "tier": "backend"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "robust-rs"}}},
	}
	svc := corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "default"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"tier": "backend"}},
	}
	res := &ClusterResources{
		Pods:        []corev1.Pod{fragilePod, robustPod},
		Deployments: []appsv1.Deployment{fragileDep, robustDep},
		Services:    []corev1.Service{svc},
		HPAs: []autoscalingv1.HorizontalPodAutoscaler{{
			ObjectMeta: metav1.ObjectMeta{Name: "robust-hpa", Namespace: "default"},
			Spec: autoscalingv1.HorizontalPodAutoscalerSpec{
				ScaleTargetRef: autoscalingv1.CrossVersionObjectReference{Kind: "Deployment", Name: "robust"},
				MaxReplicas:    10,
			},
		}},
	}
	snap := BuildSnapshot(res, false, nil, nil)

	svcKey := refKey(models.ResourceRef{Kind: "Service", Namespace: "default", Name: "shared"})
	if snap.NodeReplicas[svcKey] != 1 {
		t.Errorf("a Service selecting both a fragile (1-replica) and robust (5-replica) workload should resolve to the WORST (1), got %d", snap.NodeReplicas[svcKey])
	}
	if snap.NodeHasHPA[svcKey] {
		t.Error("the worst-case backing workload (fragile, no HPA) should win over the robust (HPA-backed) one — resolving to HasHPA=true here would mean averaging, not worst-case")
	}
}
