package spof

import "testing"

// TestDetermineSPOFReason_TopologicalCauseForNonWorkloadKind proves the
// Phase 0 P1 fix: a ConfigMap (Replicas=0, no real replica concept)
// flagged IsSPOF solely because it's a genuine articulation point must
// get the topological reason, not the old "Single replica" text — which
// was nonsensical for a kind that has no replicas at all (0<=1 always
// looked true).
func TestDetermineSPOFReason_TopologicalCauseForNonWorkloadKind(t *testing.T) {
	node := NodeInfo{Kind: "ConfigMap", Replicas: 0, HasPDB: false, IsArticulationPoint: true}
	score := ScoreInfo{FanIn: 3}

	reason, code := determineSPOFReason(node, score)
	if code != "topological-bridge" {
		t.Errorf("expected reason code %q, got %q", "topological-bridge", code)
	}
	if reason == "Single replica — no redundancy if this pod fails" {
		t.Error("a ConfigMap must never get the replica-based reason — it has no replica concept")
	}
}

// TestDetermineSPOFReason_TopologicalCauseWinsOverCapacitySignals documents
// the deliberate priority order: a workload that is BOTH a genuine
// articulation point AND single-replica still reports the topological
// cause — a real cut vertex doesn't go away with more replicas, so it's
// the more fundamental finding.
func TestDetermineSPOFReason_TopologicalCauseWinsOverCapacitySignals(t *testing.T) {
	node := NodeInfo{Kind: "Deployment", Replicas: 1, HasPDB: false, IsArticulationPoint: true}
	score := ScoreInfo{FanIn: 1}

	_, code := determineSPOFReason(node, score)
	if code != "topological-bridge" {
		t.Errorf("expected the topological reason to take priority even when capacity signals also apply, got code %q", code)
	}
}

// TestDetermineSPOFReason_CapacityReasonsUnchangedWhenNotArticulationPoint
// pins the existing capacity-based branches as non-regressions.
func TestDetermineSPOFReason_CapacityReasonsUnchangedWhenNotArticulationPoint(t *testing.T) {
	tests := []struct {
		name     string
		node     NodeInfo
		score    ScoreInfo
		wantCode string
	}{
		{"critical hub", NodeInfo{Replicas: 1}, ScoreInfo{FanIn: 6}, "critical-hub"},
		{"single replica", NodeInfo{Replicas: 1}, ScoreInfo{FanIn: 2}, "single-replica"},
		{"no pdb", NodeInfo{Replicas: 3, HasPDB: false}, ScoreInfo{FanIn: 1}, "no-pdb"},
		{"generic fallback", NodeInfo{Replicas: 3, HasPDB: true}, ScoreInfo{FanIn: 1}, "spof"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, code := determineSPOFReason(tt.node, tt.score)
			if code != tt.wantCode {
				t.Errorf("expected code %q, got %q", tt.wantCode, code)
			}
		})
	}
}

// TestGenerateRemediations_TopologicalBridgeForNonWorkloadKindSkipsNonsense
// proves generateRemediations no longer suggests scaling/HPA/PDB/
// topology-spread for a ConfigMap-shaped SPOF — only the redundant-path
// remediation, which is the only one that actually applies.
func TestGenerateRemediations_TopologicalBridgeForNonWorkloadKindSkipsNonsense(t *testing.T) {
	node := NodeInfo{Kind: "ConfigMap", Replicas: 0, HasPDB: false, HasHPA: false, IsArticulationPoint: true}
	score := ScoreInfo{FanIn: 3}

	rems := generateRemediations(node, score)
	if len(rems) != 1 {
		t.Fatalf("expected exactly 1 remediation (redundant-path) for a non-workload topological bridge, got %d: %+v", len(rems), rems)
	}
	if rems[0].Type != "redundant-path" {
		t.Errorf("expected the single remediation to be redundant-path, got %q", rems[0].Type)
	}
}

// TestGenerateRemediations_WorkloadBridgeGetsBothRedundantPathAndCapacityAdvice
// confirms a workload that's both a bridge AND under-replicated gets
// both pieces of independently-valid advice, not just one.
func TestGenerateRemediations_WorkloadBridgeGetsBothRedundantPathAndCapacityAdvice(t *testing.T) {
	node := NodeInfo{Kind: "Deployment", Replicas: 1, HasPDB: false, HasHPA: false, IsArticulationPoint: true}
	score := ScoreInfo{FanIn: 1}

	rems := generateRemediations(node, score)
	types := make(map[string]bool, len(rems))
	for _, r := range rems {
		types[r.Type] = true
	}
	for _, want := range []string{"redundant-path", "scale", "hpa", "pdb", "topology-spread"} {
		if !types[want] {
			t.Errorf("expected remediation type %q among %+v", want, rems)
		}
	}
}

// TestGenerateRemediations_NonArticulationNonWorkloadGetsNoRemediations
// is an edge case worth pinning explicitly: a non-workload kind that
// ISN'T an articulation point (so capacity checks never fire for it
// either, since graph.capacityScoredKinds never contains it in
// isSPOFFromSignals — see internal/graph/spof.go) would never reach
// generateRemediations in production (IsSPOF would be false), but if it
// somehow did, this must not panic and should return an empty, not nil,
// slice is not required — just documenting the shape.
func TestGenerateRemediations_NonArticulationNonWorkloadGetsNoRemediations(t *testing.T) {
	node := NodeInfo{Kind: "ConfigMap", Replicas: 0, IsArticulationPoint: false}
	score := ScoreInfo{FanIn: 0}

	rems := generateRemediations(node, score)
	if len(rems) != 0 {
		t.Errorf("expected no remediations for a non-articulation, non-workload node, got %+v", rems)
	}
}
