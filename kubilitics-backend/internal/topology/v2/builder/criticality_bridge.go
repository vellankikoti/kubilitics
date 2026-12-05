package builder

import (
	"github.com/kubilitics/kubilitics-backend/internal/graph"
	v2 "github.com/kubilitics/kubilitics-backend/internal/topology/v2"
)

// CriticalityScore is the response shape for a topology node's criticality
// info. It mirrors the shape the now-deleted PageRank-based ScoreNodes used
// to produce (see docs/ai/KNOWN-ISSUES.md) so REST responses and the
// frontend (useCriticalityScores.ts) don't need to change — only the
// values' source does.
type CriticalityScore struct {
	NodeID          string  `json:"nodeId"`
	Score           float64 `json:"score"`
	Level           string  `json:"level"`
	FanIn           int     `json:"fanIn"`
	FanOut          int     `json:"fanOut"`
	BlastRadius     int     `json:"blastRadius"`
	DependencyDepth int     `json:"dependencyDepth"`
	IsSPOF          bool    `json:"isSPOF"`
	Confidence      string  `json:"confidence"` // "scored" or "unscored"
}

// ScoreNodesFromGraph computes CriticalityScore for every topology node by
// looking up the canonical graph engine's NodeScores/IsSPOF (see
// internal/graph/scoring_v2.go and internal/graph/spof.go) instead of
// topology/v2's own PageRank scorer, which this replaces — PageRank was a
// weaker structural-centrality signal than the graph engine's exact-BFS
// impact score already is, and its SPOF rule fired on ownership edges
// (ReplicaSet→Deployment etc., which are almost always 1:1) rather than
// meaningfully detecting true single points of failure.
//
// Both representations key nodes the same way ("Kind/Namespace/Name"), so
// this is a map lookup, not a conversion. topology/v2 models some node
// kinds graph.GraphSnapshot doesn't (RBAC objects, bare Node, ConfigMap) —
// those get Confidence="unscored" rather than a fabricated score, a
// deliberate and documented gap, not a silent one.
//
// BlastRadius and DependencyDepth are still computed from topology/v2's own
// edge structure (BuildReverseIndex / maxDepth) since those are genuinely
// topology-shape metrics independent of which criticality algorithm is
// used, not duplicated scoring logic.
func ScoreNodesFromGraph(nodes []v2.TopologyNode, edges []v2.TopologyEdge, snap *graph.GraphSnapshot) []CriticalityScore {
	if len(nodes) == 0 {
		return nil
	}

	forward := make(map[string][]string, len(nodes))
	for i := range edges {
		forward[edges[i].Source] = append(forward[edges[i].Source], edges[i].Target)
	}
	ri := BuildReverseIndex(edges)

	scores := make([]CriticalityScore, 0, len(nodes))
	for i := range nodes {
		id := nodes[i].ID

		var score float64
		var level, confidence string
		var isSPOF bool
		if snap != nil {
			if sc, ok := snap.NodeScores[id]; ok {
				score = sc
				level = graph.CriticalityLevel(sc)
				isSPOF = snap.IsSPOF(id)
				confidence = "scored"
			}
		}
		if confidence == "" {
			confidence = "unscored"
		}

		scores = append(scores, CriticalityScore{
			NodeID:          id,
			Score:           score,
			Level:           level,
			FanIn:           len(ri.GetDependents(id)),
			FanOut:          len(ri.GetDependencies(id)),
			BlastRadius:     len(ri.GetImpact(id, 100)),
			DependencyDepth: maxDepth(id, forward, make(map[string]bool)),
			IsSPOF:          isSPOF,
			Confidence:      confidence,
		})
	}
	return scores
}

// maxDepth computes the longest dependency chain starting from nodeID using DFS.
func maxDepth(nodeID string, forward map[string][]string, visited map[string]bool) int {
	if visited[nodeID] {
		return 0 // cycle protection
	}
	visited[nodeID] = true
	defer func() { visited[nodeID] = false }()

	best := 0
	for _, child := range forward[nodeID] {
		d := 1 + maxDepth(child, forward, visited)
		if d > best {
			best = d
		}
	}
	return best
}
