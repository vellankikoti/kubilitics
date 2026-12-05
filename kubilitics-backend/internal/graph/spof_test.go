package graph

import (
	"testing"

	"github.com/kubilitics/kubilitics-backend/internal/models"
)

// newSPOFTestSnapshot builds a minimal hand-constructed snapshot for one
// node. maxReplicas mirrors what builder.go always populates in a real
// snapshot (NodeMaxReplicas defaults to the current replica count when no
// HPA exists, or the HPA's real ceiling when one does) — callers testing
// an HPA-backed scenario must pass a realistic ceiling here, since the
// zero-value default (no headroom at all) would otherwise make every
// HPA-backed case look capacity-exceeded regardless of real headroom.
func newSPOFTestSnapshot(kind string, replicas int, hasHPA bool, maxReplicas int32, fanIn int) *GraphSnapshot {
	snap := &GraphSnapshot{}
	snap.EnsureMaps()
	key := "Deployment/default/app"
	if kind != "" {
		key = kind + "/default/app"
	}
	snap.Nodes[key] = models.ResourceRef{Kind: kindOr(kind, "Deployment"), Namespace: "default", Name: "app"}
	snap.NodeReplicas[key] = replicas
	snap.NodeHasHPA[key] = hasHPA
	snap.NodeMaxReplicas[key] = maxReplicas
	if fanIn > 0 {
		snap.Reverse[key] = make(map[string]bool, fanIn)
		for i := 0; i < fanIn; i++ {
			depKey := "Deployment/default/dependent"
			snap.Reverse[key][depKey+string(rune('0'+i))] = true
		}
	}
	return snap
}

func kindOr(kind, fallback string) string {
	if kind == "" {
		return fallback
	}
	return kind
}

func TestIsSPOF(t *testing.T) {
	tests := []struct {
		name        string
		kind        string
		replicas    int
		hasHPA      bool
		maxReplicas int32
		fanIn       int
		want        bool
	}{
		{"single replica with dependent is SPOF", "Deployment", 1, false, 1, 1, true},
		{"zero replicas with dependent is SPOF", "Deployment", 0, false, 0, 1, true},
		{
			// Feature 3's deliberate, documented widening from the old
			// "replicas<=1" rule: losing 1 of 3 replicas with no HPA gives
			// a 1.5x load factor, over cascade.go's 1.2x overload
			// threshold — the same math the cascade engine uses, now
			// consistent here too. Confirmed live: a real 2-replica
			// no-HPA coredns Deployment cascades exactly this way.
			"few replicas with no HPA headroom now IS a capacity SPOF (Feature 3 widening)",
			"Deployment", 3, false, 3, 1, true,
		},
		{
			// Enough replicas that losing one stays under the overload
			// threshold (10/9 ≈ 1.11 < 1.2) — real redundancy, not SPOF.
			"many replicas with no HPA is not SPOF (real redundancy absorbs one loss)",
			"Deployment", 10, false, 10, 1, false,
		},
		{
			// replicas=1 is deliberately NOT used here: losing your only
			// replica is always 0 surviving capacity, which cascade.go's
			// own formula (and this one, kept consistent with it) treats
			// as unconditionally capacity-exceeded regardless of HPA — an
			// autoscaler can't prevent the outage window from losing the
			// one replica that currently exists, only help recovery
			// afterward. HPA headroom only becomes meaningful once there's
			// at least one other replica to survive on while it reacts.
			"HPA with real headroom protects a multi-replica workload from capacity SPOF",
			"Deployment", 2, true, 10, 1, false,
		},
		{"no dependents is not SPOF", "Deployment", 1, false, 1, 0, false},
		{"DaemonSet is never a capacity SPOF regardless of replica count", "DaemonSet", 1, false, 1, 5, false},
		{
			// This is the exact compliance_bridge.go drift case: its old
			// inline check (replicas<=1 && fanIn>0) ignored HasHPA entirely.
			// Using replicas=2 (not 1, see note above) so HPA headroom is
			// the thing actually being tested, not the always-exceeded
			// zero-surviving-replicas case.
			"HPA-backed workload with high fan-in and real headroom is not SPOF (compliance_bridge drift case)",
			"Deployment", 2, true, 10, 3, false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := newSPOFTestSnapshot(tt.kind, tt.replicas, tt.hasHPA, tt.maxReplicas, tt.fanIn)
			key := tt.kind + "/default/app"
			got := snap.IsSPOF(key)
			if got != tt.want {
				t.Errorf("IsSPOF() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsSPOF_UnknownNode(t *testing.T) {
	snap := &GraphSnapshot{}
	snap.EnsureMaps()
	if snap.IsSPOF("Deployment/default/missing") {
		t.Error("IsSPOF() on an unknown node should be false, not panic or default true")
	}
}

// TestGraphSnapshot_ScoreNode_MatchesFreeFunctionShape verifies the method
// wrapper (used by simulation/preview on an already-built snapshot) derives
// its NodeScoreInput correctly and produces a score in range with risks
// consistent with a SPOF-shaped node, mirroring TestScoreNode_* in
// scoring_v2_test.go for the free-function path used by builder.go.
func TestGraphSnapshot_ScoreNode_MatchesFreeFunctionShape(t *testing.T) {
	snap := &GraphSnapshot{}
	snap.EnsureMaps()
	key := "Deployment/default/spof"
	depKey := "Service/default/dep"
	snap.Nodes[key] = models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "spof"}
	snap.Nodes[depKey] = models.ResourceRef{Kind: "Service", Namespace: "default", Name: "dep"}
	snap.NodeReplicas[key] = 1
	snap.NodeHasHPA[key] = false
	snap.NodeHasPDB[key] = false
	snap.Reverse[key] = map[string]bool{depKey: true}
	snap.Forward[depKey] = map[string]bool{key: true}

	score, risks := snap.ScoreNode(key)
	if score < 0 || score > 100 {
		t.Errorf("ScoreNode() score out of bounds: %.2f", score)
	}
	if !snap.IsSPOF(key) {
		t.Fatal("test fixture should be SPOF-shaped")
	}
	foundSPOFRisk := false
	for _, r := range risks {
		if r.Title == "Single Point of Failure" {
			foundSPOFRisk = true
		}
	}
	if !foundSPOFRisk {
		t.Errorf("expected a 'Single Point of Failure' risk indicator from the method wrapper, got %+v", risks)
	}
}

func TestGraphSnapshot_ScoreNode_UnknownNode(t *testing.T) {
	snap := &GraphSnapshot{}
	snap.EnsureMaps()
	score, risks := snap.ScoreNode("Deployment/default/missing")
	if score != 0 || risks != nil {
		t.Errorf("ScoreNode() on an unknown node should return (0, nil), got (%.2f, %+v)", score, risks)
	}
}

// TestIsSPOF_TopologicalArticulationPointOverridesHealthyCapacity proves
// the case the old capacity-only rule could never catch: a resource with a
// healthy replica count and real HPA headroom (so CapacitySPOF is false)
// is still correctly flagged IsSPOF when it's a genuine graph articulation
// point — no alternate path exists at all, independent of replica count.
// This is the headline reason Feature 3 added topological SPOF detection
// rather than only refining the capacity heuristic.
func TestIsSPOF_TopologicalArticulationPointOverridesHealthyCapacity(t *testing.T) {
	snap := &GraphSnapshot{}
	snap.EnsureMaps()
	key := "Service/default/bridge-svc"
	snap.Nodes[key] = models.ResourceRef{Kind: "Service", Namespace: "default", Name: "bridge-svc"}
	snap.NodeReplicas[key] = 10  // healthy
	snap.NodeHasHPA[key] = true  // autoscaled
	snap.NodeMaxReplicas[key] = 20
	// Would be capacity-SPOF=false on its own: 10 replicas, HPA, no
	// dependents even configured here — but NodeArticulationPoint says
	// it's a genuine cut vertex (set directly, as BuildSnapshot would via
	// computeArticulationPoints, to isolate this one condition).
	snap.NodeArticulationPoint[key] = true

	if !snap.IsSPOF(key) {
		t.Error("a genuine articulation point must be IsSPOF even with a healthy replica count and HPA — that's the whole point of the topological half of the check")
	}
}
