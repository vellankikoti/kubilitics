package simulation

import (
	"github.com/kubilitics/kubilitics-backend/internal/graph"
	"github.com/kubilitics/kubilitics-backend/internal/intelligence/health"
	"github.com/kubilitics/kubilitics-backend/internal/models"
)

// rescoreSnapshot recomputes criticality scores and risk indicators on the
// given (mutated) snapshot, writing directly into NodeScores/NodeRisks.
// Calls the one canonical per-node scoring function (graph.GraphSnapshot's
// ScoreNode method, same one BuildSnapshot uses) instead of this package's
// own lightweight PageRank-based formula, which used to ignore several of
// its own input signals (IsDataStore/IsIngressExposed/IsSPOF/HasHPA/HasPDB)
// — see docs/ai/KNOWN-ISSUES.md.
//
// NodeRisks is now refreshed here too: the old version only recomputed
// NodeScores after a mutation, leaving risk indicators stale relative to
// the mutated graph.
func rescoreSnapshot(snap *graph.GraphSnapshot) {
	snap.NodeScores = make(map[string]float64, len(snap.Nodes))
	snap.NodeRisks = make(map[string][]models.RiskIndicator, len(snap.Nodes))
	for key := range snap.Nodes {
		score, risks := snap.ScoreNode(key)
		snap.NodeScores[key] = score
		snap.NodeRisks[key] = risks
	}
}

// computeHealthScore delegates to the canonical namespace-structural health
// engine (internal/intelligence/health, the same one backing /health and
// /risk-ranking) instead of this package's own ad hoc linear formula.
// rescoreSnapshot is called exactly twice per simulation request (once for
// the baseline snapshot, once for the mutated clone — see engine.go), not
// in a hot loop, so there is no performance reason to keep a cheaper,
// inconsistent formula here.
func computeHealthScore(snap *graph.GraphSnapshot) float64 {
	report := health.ComputeHealthReport("simulation", health.NewSnapshotAdapter(snap))
	return report.Score
}

// countSPOFs returns the total number of single-points-of-failure in the
// snapshot, using the canonical graph.GraphSnapshot.IsSPOF rule. Unlike the
// function this replaces, it does not restrict candidates to
// Deployment/StatefulSet/DaemonSet — IsSPOF already only fires for nodes
// with real fan-in and excludes DaemonSets itself, and no other canonical
// SPOF consumer (the /spofs endpoint, health scoring) applies a kind
// allowlist either; narrowing it here was an undocumented inconsistency,
// not an intentional scoping decision.
func countSPOFs(snap *graph.GraphSnapshot) int {
	count := 0
	for key := range snap.Nodes {
		if snap.IsSPOF(key) {
			count++
		}
	}
	return count
}
