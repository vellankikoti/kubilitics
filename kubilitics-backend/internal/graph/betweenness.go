package graph

// computeBetweennessCentrality implements Brandes' algorithm for
// unweighted-graph betweenness centrality: for every node, the fraction of
// shortest paths between all other pairs of nodes that pass through it.
// This replaces the dead PageRank-based structural-importance signal
// (see docs/ai/KNOWN-ISSUES.md) with the mathematically correct measure of
// "how many shortest paths run through this node" — what "structural
// exposure" should mean when no real traffic (OTel) data is available.
//
// Reference: Brandes, U. (2001). "A faster algorithm for betweenness
// centrality." Journal of Mathematical Sociology, 25(2), 163-177.
// Standard textbook algorithm, O(V·E) for unweighted graphs — one BFS per
// source node, accumulating shortest-path counts on the way out and
// dependency values on the way back in via a reverse topological order
// (the stack built during the BFS).
//
// The graph is treated as undirected for centrality purposes (edges from
// adj, combining forward+reverse) since "how many shortest paths of
// dependency flow through this node" doesn't care about direction — a
// Service sitting between two Deployments is just as structurally central
// via its reverse edge as its forward edge.
func computeBetweennessCentrality(nodes map[string]struct{}, adj map[string]map[string]bool) map[string]float64 {
	centrality := make(map[string]float64, len(nodes))
	for v := range nodes {
		centrality[v] = 0
	}
	if len(nodes) < 3 {
		// Betweenness is only meaningful with an intermediate node on a
		// path between two others; graphs with fewer than 3 nodes have
		// no such paths by definition.
		return centrality
	}

	for s := range nodes {
		// --- Single-source shortest paths via BFS from s ---
		var stack []string
		pred := make(map[string][]string, len(nodes))
		sigma := make(map[string]float64, len(nodes)) // number of shortest paths from s to v
		dist := make(map[string]int, len(nodes))
		for v := range nodes {
			pred[v] = nil
			sigma[v] = 0
			dist[v] = -1
		}
		sigma[s] = 1
		dist[s] = 0
		queue := []string{s}

		for len(queue) > 0 {
			v := queue[0]
			queue = queue[1:]
			stack = append(stack, v)
			for w := range adj[v] {
				// Found w for the first time?
				if dist[w] < 0 {
					queue = append(queue, w)
					dist[w] = dist[v] + 1
				}
				// Shortest path to w via v?
				if dist[w] == dist[v]+1 {
					sigma[w] += sigma[v]
					pred[w] = append(pred[w], v)
				}
			}
		}

		// --- Accumulate dependencies, processing nodes in reverse order
		// of distance from s (the stack is already in BFS-discovery
		// order, so popping it gives the correct reverse-topological
		// order for this step) ---
		delta := make(map[string]float64, len(nodes))
		for i := len(stack) - 1; i >= 0; i-- {
			w := stack[i]
			for _, v := range pred[w] {
				if sigma[w] != 0 {
					delta[v] += (sigma[v] / sigma[w]) * (1 + delta[w])
				}
			}
			if w != s {
				centrality[w] += delta[w]
			}
		}
	}

	// Undirected accumulation above double-counts each pair (once from
	// each direction's BFS source), halve to get the standard convention.
	for v := range centrality {
		centrality[v] /= 2
	}

	// Normalize to [0, 1] by the maximum possible value for this graph
	// size ((n-1)(n-2)/2 for undirected graphs), the standard
	// normalization so scores are comparable across clusters of
	// different sizes.
	n := float64(len(nodes))
	maxPossible := (n - 1) * (n - 2) / 2
	if maxPossible > 0 {
		for v := range centrality {
			centrality[v] /= maxPossible
		}
	}

	return centrality
}

// buildUndirectedAdjacency merges forward and reverse adjacency maps into
// a single undirected view, for callers (like betweenness centrality) that
// care about path structure, not dependency direction.
func buildUndirectedAdjacency(forward, reverse map[string]map[string]bool) map[string]map[string]bool {
	undirected := make(map[string]map[string]bool, len(forward)+len(reverse))
	merge := func(adj map[string]map[string]bool) {
		for src, targets := range adj {
			if undirected[src] == nil {
				undirected[src] = make(map[string]bool, len(targets))
			}
			for tgt := range targets {
				undirected[src][tgt] = true
				if undirected[tgt] == nil {
					undirected[tgt] = make(map[string]bool)
				}
				undirected[tgt][src] = true
			}
		}
	}
	merge(forward)
	merge(reverse)
	return undirected
}
