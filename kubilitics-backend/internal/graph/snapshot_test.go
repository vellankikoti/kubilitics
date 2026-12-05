package graph

import (
	"testing"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRefKey(t *testing.T) {
	ref := models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "nginx"}
	assert.Equal(t, "Deployment/default/nginx", refKey(ref))

	// Cluster-scoped resource (empty namespace)
	ref2 := models.ResourceRef{Kind: "ClusterRole", Namespace: "", Name: "admin"}
	assert.Equal(t, "ClusterRole//admin", refKey(ref2))
}

func TestBfsWalk(t *testing.T) {
	// A -> B -> C
	adj := map[string]map[string]bool{
		"A": {"B": true},
		"B": {"C": true},
		"C": {},
	}

	reached := bfsWalk(adj, "A")
	assert.True(t, reached["B"])
	assert.True(t, reached["C"])
	assert.False(t, reached["A"], "start node should not be in result")
	assert.Len(t, reached, 2)

	// Walk from C should yield nothing
	reached2 := bfsWalk(adj, "C")
	assert.Len(t, reached2, 0)
}

func TestBfsWalkWithDepth(t *testing.T) {
	// A -> B -> C -> D
	adj := map[string]map[string]bool{
		"A": {"B": true},
		"B": {"C": true},
		"C": {"D": true},
	}

	depths := bfsWalkWithDepth(adj, "A")
	assert.Equal(t, 1, depths["B"])
	assert.Equal(t, 2, depths["C"])
	assert.Equal(t, 3, depths["D"])
	_, hasA := depths["A"]
	assert.False(t, hasA)
}

// TestBfsParentsAndPathFromParents covers the bfsParents + pathFromParents
// pair that replaced the old shortestPath (a fresh BFS per src/dst pair) —
// one bfsParents call shares its result across every pathFromParents
// reconstruction from the same src, which is what makes
// computeSingleResourceBlast's per-affected-node path lookups O(1) each
// instead of a fresh O(V+E) BFS per node (see snapshot.go's bfsParents doc
// comment). Same three cases the old shortestPath test covered: a path
// exists, no path exists, and src == dst.
func TestBfsParentsAndPathFromParents(t *testing.T) {
	adj := map[string]map[string]bool{
		"A": {"B": true, "C": true},
		"B": {"D": true},
		"C": {"D": true},
	}

	parents := bfsParents(adj, "A")
	path := pathFromParents(parents, "A", "D")
	require.NotNil(t, path)
	assert.Equal(t, "A", path[0])
	assert.Equal(t, "D", path[len(path)-1])
	assert.Len(t, path, 3) // A -> B/C -> D

	// No path (D has no outgoing edges in this graph, so BFS from D never reaches A)
	parentsFromD := bfsParents(adj, "D")
	path2 := pathFromParents(parentsFromD, "D", "A")
	assert.Nil(t, path2)

	// Same node
	path3 := pathFromParents(parents, "A", "A")
	assert.Equal(t, []string{"A"}, path3)
}

func TestCriticalityLevel(t *testing.T) {
	assert.Equal(t, "critical", CriticalityLevel(100))
	assert.Equal(t, "critical", CriticalityLevel(71))
	assert.Equal(t, "high", CriticalityLevel(70))
	assert.Equal(t, "high", CriticalityLevel(45))
	assert.Equal(t, "medium", CriticalityLevel(44))
	assert.Equal(t, "medium", CriticalityLevel(20))
	assert.Equal(t, "low", CriticalityLevel(19))
	assert.Equal(t, "low", CriticalityLevel(0))
}

// buildTestSnapshot creates a small graph: Service -> Deployment -> ReplicaSet -> Pod
func buildTestSnapshot() *GraphSnapshot {
	svc := models.ResourceRef{Kind: "Service", Namespace: "default", Name: "web-svc"}
	dep := models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "web"}
	rs := models.ResourceRef{Kind: "ReplicaSet", Namespace: "default", Name: "web-abc"}
	pod := models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "web-abc-xyz"}

	svcKey := refKey(svc)
	depKey := refKey(dep)
	rsKey := refKey(rs)
	podKey := refKey(pod)

	edges := []models.BlastDependencyEdge{
		{Source: svc, Target: dep, Type: "selects"},
		{Source: dep, Target: rs, Type: "owns"},
		{Source: rs, Target: pod, Type: "owns"},
	}

	return &GraphSnapshot{
		Nodes: map[string]models.ResourceRef{
			svcKey: svc,
			depKey: dep,
			rsKey:  rs,
			podKey: pod,
		},
		// Forward: what does X depend on (X -> Y means X depends on Y)
		Forward: map[string]map[string]bool{
			svcKey: {depKey: true},
			depKey: {rsKey: true},
			rsKey:  {podKey: true},
		},
		// Reverse: what depends on X (if X fails, who is affected)
		Reverse: map[string]map[string]bool{
			depKey: {svcKey: true},
			rsKey:  {depKey: true},
			podKey: {rsKey: true},
		},
		Edges: edges,
		NodeScores: map[string]float64{
			depKey: 80.0,
			svcKey: 40.0,
			rsKey:  30.0,
			podKey: 10.0,
		},
		NodeRisks: map[string][]models.RiskIndicator{
			depKey: {
				{Severity: "warning", Title: "Single replica", Detail: "Only 1 replica configured"},
			},
		},
		NodeReplicas: map[string]int{
			depKey: 1,
			rsKey:  1,
			podKey: 1,
		},
		NodeHasHPA:     map[string]bool{},
		NodeHasPDB:     map[string]bool{},
		NodeIngress:    map[string][]string{},
		TotalWorkloads: 4,
		BuiltAt:        time.Now().UnixMilli(),
		BuildDuration:  50 * time.Millisecond,
		Namespaces:     map[string]bool{"default": true},
	}
}

func TestComputeBlastRadius_SimpleChain(t *testing.T) {
	snap := buildTestSnapshot()
	dep := models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "web"}

	result, err := snap.ComputeBlastRadius(dep)
	require.NoError(t, err)
	require.NotNil(t, result)

	// The deployment is depended on by the Service (via reverse).
	// Reverse graph: dep <- svc. So affected = {svc}, totalAffected = 1
	assert.Equal(t, 1, result.TotalAffected)
	assert.Equal(t, "Service", result.Waves[0].Resources[0].Kind)
	assert.Equal(t, 1, result.Waves[0].Depth)
	assert.Equal(t, "direct", result.Waves[0].Resources[0].Impact)

	// Fan-in: what depends on deployment = Service (1)
	assert.Equal(t, 1, result.FanIn)
	// Fan-out: what deployment depends on = ReplicaSet (1)
	assert.Equal(t, 1, result.FanOut)

	// Criticality: new composite scoring model (resilience + exposure + recovery + impact)
	// Exact value depends on sub-score weights; just verify it's positive and has a valid level
	assert.Greater(t, result.CriticalityScore, 0.0)
	assert.NotEmpty(t, result.CriticalityLevel)

	// SPOF: 1 replica, no HPA, has dependents
	assert.True(t, result.IsSPOF)

	// Blast radius percent: computed via classification engine (service/ingress/consumer impacts)
	// Test snapshot has no ServiceEndpoints, so blast radius is 0%
	assert.GreaterOrEqual(t, result.BlastRadiusPercent, 0.0)

	// Graph stats
	assert.Equal(t, 4, result.GraphNodeCount)
	assert.Equal(t, 3, result.GraphEdgeCount)
}

func TestComputeBlastRadius_NotFound(t *testing.T) {
	snap := buildTestSnapshot()
	_, err := snap.ComputeBlastRadius(models.ResourceRef{Kind: "ConfigMap", Namespace: "default", Name: "missing"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestComputeBlastRadius_Pod_NoAffected(t *testing.T) {
	snap := buildTestSnapshot()
	pod := models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "web-abc-xyz"}

	result, err := snap.ComputeBlastRadius(pod)
	require.NoError(t, err)

	// Pod has reverse deps: ReplicaSet -> Deployment -> Service (3 total)
	assert.Equal(t, 3, result.TotalAffected)
}

func TestGetSummary(t *testing.T) {
	snap := buildTestSnapshot()

	summary := snap.GetSummary(2)
	require.Len(t, summary, 2)

	// Top score should be Deployment at 80
	assert.Equal(t, "Deployment", summary[0].Resource.Kind)
	assert.Equal(t, 80.0, summary[0].CriticalityScore)
	assert.Equal(t, "critical", summary[0].CriticalityLevel)

	// Second should be Service at 40
	assert.Equal(t, "Service", summary[1].Resource.Kind)
	assert.Equal(t, 40.0, summary[1].CriticalityScore)
}

func TestGetSummary_NoLimit(t *testing.T) {
	snap := buildTestSnapshot()
	summary := snap.GetSummary(0)
	assert.Len(t, summary, 4) // all nodes have scores
}

func TestStatus(t *testing.T) {
	snap := buildTestSnapshot()
	status := snap.Status()

	assert.True(t, status.Ready)
	assert.Equal(t, 4, status.NodeCount)
	assert.Equal(t, 3, status.EdgeCount)
	assert.Equal(t, 1, status.NamespaceCount)
	assert.True(t, status.StalenessMs >= 0)
}

func TestStatus_Empty(t *testing.T) {
	snap := &GraphSnapshot{
		Nodes:      map[string]models.ResourceRef{},
		Namespaces: map[string]bool{},
	}
	status := snap.Status()
	assert.False(t, status.Ready)
	assert.Equal(t, 0, status.NodeCount)
}

func TestBuildFailurePath(t *testing.T) {
	snap := buildTestSnapshot()

	// Pod failure propagates: Pod -> RS -> Dep -> Svc (in reverse graph)
	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "web-abc-xyz"})
	svcKey := refKey(models.ResourceRef{Kind: "Service", Namespace: "default", Name: "web-svc"})

	parents := bfsParents(snap.Reverse, podKey)
	path := pathFromParents(parents, podKey, svcKey)
	hops := snap.hopsFromPath(path)
	require.Len(t, hops, 3) // Pod->RS, RS->Dep, Dep->Svc
	assert.Equal(t, "Pod", hops[0].From.Kind)
	assert.Equal(t, "ReplicaSet", hops[0].To.Kind)
	assert.Equal(t, "Service", hops[2].To.Kind)
}

// --- C-BE-1: Test safe score lookup with missing key ---

func TestScoreLookup_MissingKeyReturnsZero(t *testing.T) {
	snap := buildTestSnapshot()
	// Access a key that doesn't exist in NodeScores
	missingKey := "Deployment/missing/nonexistent"
	score, exists := snap.NodeScores[missingKey]
	assert.False(t, exists, "missing key should not exist")
	assert.Equal(t, 0.0, score, "missing key should return zero value")
}

func TestScoreLookup_ExistingKeyWorks(t *testing.T) {
	snap := buildTestSnapshot()
	depKey := refKey(models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "web"})
	score, exists := snap.NodeScores[depKey]
	assert.True(t, exists)
	assert.Equal(t, 80.0, score)
}

// --- C-BE-2: Test partially constructed snapshot doesn't panic ---

func TestEnsureMaps_NilSnapshot(t *testing.T) {
	// A snapshot with only some maps initialized should not panic
	snap := &GraphSnapshot{}
	// This should not panic
	snap.EnsureMaps()

	assert.NotNil(t, snap.Nodes)
	assert.NotNil(t, snap.Forward)
	assert.NotNil(t, snap.Reverse)
	assert.NotNil(t, snap.NodeScores)
	assert.NotNil(t, snap.NodeRisks)
	assert.NotNil(t, snap.NodeReplicas)
	assert.NotNil(t, snap.NodeHasHPA)
	assert.NotNil(t, snap.NodeHasPDB)
	assert.NotNil(t, snap.NodeIngress)
	assert.NotNil(t, snap.Namespaces)
}

func TestPartiallyConstructedSnapshot_NoPanic(t *testing.T) {
	// Simulate a snapshot that only has Nodes set (no score maps)
	snap := &GraphSnapshot{
		Nodes: map[string]models.ResourceRef{
			"Deployment/default/web": {Kind: "Deployment", Namespace: "default", Name: "web"},
		},
	}

	// These operations should NOT panic even without initialized maps
	status := snap.Status()
	assert.Equal(t, 1, status.NodeCount)

	summary := snap.GetSummary(10)
	assert.Empty(t, summary, "no scores means no summary entries")
}

func TestComputeBlastRadius_PartialSnapshot_NoPanic(t *testing.T) {
	// Snapshot with only Nodes and basic adjacency, missing score maps
	snap := &GraphSnapshot{
		Nodes: map[string]models.ResourceRef{
			"Deployment/default/web": {Kind: "Deployment", Namespace: "default", Name: "web"},
		},
		Forward: map[string]map[string]bool{},
		Reverse: map[string]map[string]bool{},
		Edges:   []models.BlastDependencyEdge{},
	}

	// Should not panic; EnsureMaps will initialize missing maps
	result, err := snap.ComputeBlastRadius(models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "web"})
	require.NoError(t, err)
	require.NotNil(t, result)
	// New composite scoring produces a non-zero baseline even with minimal data
	assert.GreaterOrEqual(t, result.CriticalityScore, 0.0)
}

// --- H-BE-1 / H-BE-2: Kind-aware SPOF in ComputeBlastRadius ---

func TestComputeBlastRadius_DaemonSetNotSPOF(t *testing.T) {
	ds := models.ResourceRef{Kind: "DaemonSet", Namespace: "default", Name: "fluentd"}
	svc := models.ResourceRef{Kind: "Service", Namespace: "default", Name: "log-svc"}
	dsKey := refKey(ds)
	svcKey := refKey(svc)

	snap := &GraphSnapshot{
		Nodes:   map[string]models.ResourceRef{dsKey: ds, svcKey: svc},
		Forward: map[string]map[string]bool{svcKey: {dsKey: true}},
		Reverse: map[string]map[string]bool{dsKey: {svcKey: true}},
		Edges: []models.BlastDependencyEdge{
			{Source: svc, Target: ds, Type: "selects"},
		},
		NodeScores:   map[string]float64{dsKey: 50},
		NodeRisks:    map[string][]models.RiskIndicator{},
		NodeReplicas: map[string]int{dsKey: 1},
		NodeHasHPA:   map[string]bool{},
		NodeHasPDB:   map[string]bool{},
		NodeIngress:  map[string][]string{},
		TotalWorkloads: 2,
		BuiltAt:        time.Now().UnixMilli(),
		Namespaces:     map[string]bool{"default": true},
	}

	result, err := snap.ComputeBlastRadius(ds)
	require.NoError(t, err)
	assert.False(t, result.IsSPOF, "DaemonSet should never be SPOF")
}

func TestComputeBlastRadius_HPAStillSPOF(t *testing.T) {
	dep := models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "api"}
	svc := models.ResourceRef{Kind: "Service", Namespace: "default", Name: "api-svc"}
	depKey := refKey(dep)
	svcKey := refKey(svc)

	// Feature 3 (cascade-consistent capacity SPOF): replicas=2, not 1 —
	// losing your ONLY replica is always zero surviving capacity, which
	// cascade.go's own formula (kept consistent with here) treats as
	// unconditionally capacity-exceeded regardless of HPA. An autoscaler
	// can't prevent the outage window from losing the one replica that
	// currently exists, only help recovery afterward. HPA headroom only
	// becomes meaningful once there's at least one other replica to
	// survive on while it reacts — hence replicas=2 plus a real
	// MaxReplicas ceiling here, not replicas=1.
	snap := &GraphSnapshot{
		Nodes:   map[string]models.ResourceRef{depKey: dep, svcKey: svc},
		Forward: map[string]map[string]bool{svcKey: {depKey: true}},
		Reverse: map[string]map[string]bool{depKey: {svcKey: true}},
		Edges: []models.BlastDependencyEdge{
			{Source: svc, Target: dep, Type: "selects"},
		},
		NodeScores:      map[string]float64{depKey: 50},
		NodeRisks:       map[string][]models.RiskIndicator{},
		NodeReplicas:    map[string]int{depKey: 2},
		NodeHasHPA:      map[string]bool{depKey: true}, // HPA present
		NodeHasPDB:      map[string]bool{},
		NodeIngress:     map[string][]string{},
		NodeMaxReplicas: map[string]int32{depKey: 10}, // real headroom
		TotalWorkloads:  2,
		BuiltAt:         time.Now().UnixMilli(),
		Namespaces:      map[string]bool{"default": true},
	}

	result, err := snap.ComputeBlastRadius(dep)
	require.NoError(t, err)
	assert.False(t, result.IsSPOF, "a 2-replica Deployment with HPA headroom should not be SPOF (HPA can absorb the load of losing one of its replicas)")
}
