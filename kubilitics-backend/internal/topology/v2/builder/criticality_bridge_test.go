package builder

import (
	"testing"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/graph"
	"github.com/kubilitics/kubilitics-backend/internal/models"
	v2 "github.com/kubilitics/kubilitics-backend/internal/topology/v2"
)

func TestScoreNodesFromGraph_Empty(t *testing.T) {
	if got := ScoreNodesFromGraph(nil, nil, nil); got != nil {
		t.Errorf("expected nil for empty node list, got %+v", got)
	}
}

func TestScoreNodesFromGraph_MatchesGraphSnapshot(t *testing.T) {
	nodes := []v2.TopologyNode{
		{ID: "Deployment/default/api", Kind: "Deployment", Name: "api", Namespace: "default"},
		{ID: "Service/default/api", Kind: "Service", Name: "api", Namespace: "default"},
	}
	edges := []v2.TopologyEdge{
		{ID: "e1", Source: "Service/default/api", Target: "Deployment/default/api", RelationshipType: "selector"},
	}

	snap := &graph.GraphSnapshot{}
	snap.EnsureMaps()
	snap.Nodes["Deployment/default/api"] = models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "api"}
	snap.NodeScores["Deployment/default/api"] = 62.5
	snap.NodeReplicas["Deployment/default/api"] = 1
	snap.NodeHasHPA["Deployment/default/api"] = false
	snap.Reverse["Deployment/default/api"] = map[string]bool{"Service/default/api": true}
	// Note: "Service/default/api" is intentionally absent from snap.Nodes —
	// topology/v2 models more node kinds than graph.GraphSnapshot does, and
	// this exercises the "unscored" fallback for exactly that case.

	scores := ScoreNodesFromGraph(nodes, edges, snap)
	if len(scores) != 2 {
		t.Fatalf("expected 2 scores, got %d", len(scores))
	}

	byID := make(map[string]CriticalityScore, len(scores))
	for _, s := range scores {
		byID[s.NodeID] = s
	}

	dep := byID["Deployment/default/api"]
	if dep.Confidence != "scored" {
		t.Errorf("expected Deployment to be scored, got confidence=%q", dep.Confidence)
	}
	if dep.Score != 62.5 {
		t.Errorf("expected score to match graph.NodeScores exactly, got %.2f", dep.Score)
	}
	if dep.Level != graph.CriticalityLevel(62.5) {
		t.Errorf("expected level to match graph.CriticalityLevel, got %q", dep.Level)
	}
	if !dep.IsSPOF {
		t.Error("expected Deployment to be flagged SPOF (replicas=1, no HPA, fanIn=1)")
	}
	if dep.FanIn != 1 {
		t.Errorf("expected FanIn=1 (one dependent: the Service), got %d", dep.FanIn)
	}

	svc := byID["Service/default/api"]
	if svc.Confidence != "unscored" {
		t.Errorf("expected Service (absent from graph snapshot) to be unscored, got confidence=%q", svc.Confidence)
	}
	if svc.Score != 0 || svc.Level != "" || svc.IsSPOF {
		t.Errorf("expected zero-value score/level/isSPOF for an unscored node, got %+v", svc)
	}
}

func TestScoreNodesFromGraph_NilSnapshot(t *testing.T) {
	nodes := []v2.TopologyNode{{ID: "Deployment/default/api"}}
	scores := ScoreNodesFromGraph(nodes, nil, nil)
	if len(scores) != 1 {
		t.Fatalf("expected 1 score, got %d", len(scores))
	}
	if scores[0].Confidence != "unscored" {
		t.Errorf("expected unscored with a nil snapshot, got %+v", scores[0])
	}
}

func TestMaxDepth_SimpleChain(t *testing.T) {
	forward := map[string][]string{
		"a": {"b"},
		"b": {"c"},
	}
	if d := maxDepth("a", forward, make(map[string]bool)); d != 2 {
		t.Errorf("expected depth 2 for a->b->c, got %d", d)
	}
}

func TestMaxDepth_CycleProtection(t *testing.T) {
	forward := map[string][]string{
		"a": {"b"},
		"b": {"a"},
	}
	// Must terminate, not infinite-loop; exact value isn't the point here.
	done := make(chan int, 1)
	go func() { done <- maxDepth("a", forward, make(map[string]bool)) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("maxDepth did not terminate on a cyclic graph")
	}
}
