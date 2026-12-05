package graph

import "testing"

// TestComputeBetweennessCentrality_SimplePath verifies against a hand-worked
// example: a 3-node path A-B-C. B sits on the only shortest path between A
// and C, so it must have maximum (normalized 1.0) centrality while the
// endpoints have 0 — the textbook minimal betweenness-centrality example.
func TestComputeBetweennessCentrality_SimplePath(t *testing.T) {
	nodes := map[string]struct{}{"A": {}, "B": {}, "C": {}}
	forward := map[string]map[string]bool{
		"A": {"B": true},
		"B": {"C": true},
	}
	adj := buildUndirectedAdjacency(forward, nil)

	centrality := computeBetweennessCentrality(nodes, adj)

	if got := centrality["B"]; got != 1.0 {
		t.Errorf("centrality[B] = %v, want 1.0 (B is the sole intermediary on the only A-C path)", got)
	}
	if got := centrality["A"]; got != 0 {
		t.Errorf("centrality[A] = %v, want 0 (endpoint, never an intermediary)", got)
	}
	if got := centrality["C"]; got != 0 {
		t.Errorf("centrality[C] = %v, want 0 (endpoint, never an intermediary)", got)
	}
}

// TestComputeBetweennessCentrality_StarGraph verifies the hub of a star
// graph (one center, N leaves, no leaf-to-leaf edges) has the maximum
// centrality in the graph and every leaf has zero — leaves are never on a
// shortest path between two other nodes since every path must go through
// the hub.
func TestComputeBetweennessCentrality_StarGraph(t *testing.T) {
	nodes := map[string]struct{}{"hub": {}, "leaf1": {}, "leaf2": {}, "leaf3": {}}
	forward := map[string]map[string]bool{
		"hub": {"leaf1": true, "leaf2": true, "leaf3": true},
	}
	adj := buildUndirectedAdjacency(forward, nil)

	centrality := computeBetweennessCentrality(nodes, adj)

	for _, leaf := range []string{"leaf1", "leaf2", "leaf3"} {
		if got := centrality[leaf]; got != 0 {
			t.Errorf("centrality[%s] = %v, want 0", leaf, got)
		}
	}
	if centrality["hub"] <= 0 {
		t.Errorf("centrality[hub] = %v, want > 0 (every leaf-leaf path passes through it)", centrality["hub"])
	}
	// The hub should strictly exceed every leaf.
	for _, leaf := range []string{"leaf1", "leaf2", "leaf3"} {
		if centrality["hub"] <= centrality[leaf] {
			t.Errorf("hub centrality (%v) should exceed leaf %s centrality (%v)", centrality["hub"], leaf, centrality[leaf])
		}
	}
}

// TestComputeBetweennessCentrality_DisconnectedNode verifies a node with no
// edges at all gets zero centrality and doesn't panic or distort other
// nodes' scores — a real scenario (e.g. an orphaned ConfigMap) that must
// not break snapshot building.
func TestComputeBetweennessCentrality_DisconnectedNode(t *testing.T) {
	nodes := map[string]struct{}{"A": {}, "B": {}, "C": {}, "isolated": {}}
	forward := map[string]map[string]bool{
		"A": {"B": true},
		"B": {"C": true},
	}
	adj := buildUndirectedAdjacency(forward, nil)

	centrality := computeBetweennessCentrality(nodes, adj)

	if got := centrality["isolated"]; got != 0 {
		t.Errorf("centrality[isolated] = %v, want 0", got)
	}
	if got := centrality["B"]; got <= 0 {
		t.Errorf("centrality[B] = %v, want > 0 (unaffected by the isolated node)", got)
	}
}

// TestComputeBetweennessCentrality_TinyGraphsReturnZero verifies the
// documented early-return for graphs with fewer than 3 nodes (no possible
// intermediary), rather than dividing by a non-positive maxPossible.
func TestComputeBetweennessCentrality_TinyGraphsReturnZero(t *testing.T) {
	for _, nodes := range []map[string]struct{}{
		{},
		{"A": {}},
		{"A": {}, "B": {}},
	} {
		centrality := computeBetweennessCentrality(nodes, map[string]map[string]bool{})
		for k, v := range centrality {
			if v != 0 {
				t.Errorf("centrality[%s] = %v, want 0 for a %d-node graph", k, v, len(nodes))
			}
		}
	}
}
