package graph

import "testing"

// TestComputeArticulationPoints_SimplePath verifies against a hand-worked
// example: a 3-node path A-B-C. B is the sole cut vertex — removing it
// disconnects A from C. A and C are leaves, never articulation points.
func TestComputeArticulationPoints_SimplePath(t *testing.T) {
	nodes := map[string]struct{}{"A": {}, "B": {}, "C": {}}
	forward := map[string]map[string]bool{
		"A": {"B": true},
		"B": {"C": true},
	}
	adj := buildUndirectedAdjacency(forward, nil)

	got := computeArticulationPoints(nodes, adj)

	if !got["B"] {
		t.Error("B should be an articulation point — the sole bridge between A and C")
	}
	if got["A"] || got["C"] {
		t.Errorf("A and C are leaves, should never be articulation points, got %+v", got)
	}
}

// TestComputeArticulationPoints_Triangle verifies a fully-connected
// triangle (A-B, B-C, C-A) has NO articulation points — every node has an
// alternate path to every other node, the textbook "no SPOF" case.
func TestComputeArticulationPoints_Triangle(t *testing.T) {
	nodes := map[string]struct{}{"A": {}, "B": {}, "C": {}}
	forward := map[string]map[string]bool{
		"A": {"B": true},
		"B": {"C": true},
		"C": {"A": true},
	}
	adj := buildUndirectedAdjacency(forward, nil)

	got := computeArticulationPoints(nodes, adj)

	for _, n := range []string{"A", "B", "C"} {
		if got[n] {
			t.Errorf("triangle has no articulation points, but %s was flagged: %+v", n, got)
		}
	}
}

// TestComputeArticulationPoints_BridgeBetweenClusters verifies the
// canonical "real SPOF despite healthy replica count" scenario this
// feature exists for: two fully-connected clusters joined by a single
// bridge node. The bridge connects to TWO members of each cluster (not
// just one) so that removing any single cluster member doesn't itself
// disconnect the cluster from the bridge — isolating "is the bridge node
// itself the only articulation point" from "did the fixture accidentally
// make a cluster member one too by only wiring the bridge to it alone."
func TestComputeArticulationPoints_BridgeBetweenClusters(t *testing.T) {
	nodes := map[string]struct{}{
		"A1": {}, "A2": {}, "A3": {}, // cluster A, fully connected
		"bridge": {},
		"B1": {}, "B2": {}, "B3": {}, // cluster B, fully connected
	}
	forward := map[string]map[string]bool{
		"A1":     {"A2": true, "A3": true},
		"A2":     {"A3": true},
		"bridge": {"A2": true, "A3": true, "B1": true, "B2": true},
		"B1":     {"B2": true, "B3": true},
		"B2":     {"B3": true},
	}
	adj := buildUndirectedAdjacency(forward, nil)

	got := computeArticulationPoints(nodes, adj)

	if !got["bridge"] {
		t.Error("bridge should be an articulation point — the sole connection between cluster A and cluster B")
	}
	for _, n := range []string{"A1", "A2", "A3", "B1", "B2", "B3"} {
		if got[n] {
			t.Errorf("%s has alternate paths within its own cluster, should not be an articulation point, got %+v", n, got)
		}
	}
}

func TestComputeArticulationPoints_EmptyAndSingleNode(t *testing.T) {
	if got := computeArticulationPoints(map[string]struct{}{}, map[string]map[string]bool{}); len(got) != 0 {
		t.Errorf("empty graph should have no articulation points, got %+v", got)
	}
	single := map[string]struct{}{"A": {}}
	if got := computeArticulationPoints(single, map[string]map[string]bool{}); got["A"] {
		t.Error("a single isolated node should never be an articulation point")
	}
}
