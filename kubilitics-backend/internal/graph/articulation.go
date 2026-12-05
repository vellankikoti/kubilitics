package graph

// computeArticulationPoints implements Tarjan's algorithm for finding cut
// vertices (articulation points) in an undirected graph: nodes whose
// removal disconnects the graph. This is the standard graph-theoretic
// definition of a structural single point of failure — a resource with no
// alternate path, independent of replica count (which is what the
// capacity-based SPOF check in spof.go covers instead).
//
// Reference: Tarjan, R. E. (1972). "Depth-first search and linear graph
// algorithms." SIAM Journal on Computing, 1(2), 146-160. Standard
// discovery-time/low-link DFS algorithm, O(V+E).
//
// Implemented iteratively (not recursively) to avoid stack-depth risk on
// large clusters, same style as the existing BFS helpers in snapshot.go.
// adj should be the undirected adjacency from buildUndirectedAdjacency —
// articulation points are a property of undirected connectivity, the same
// adjacency betweenness.go already builds.
func computeArticulationPoints(nodes map[string]struct{}, adj map[string]map[string]bool) map[string]bool {
	result := make(map[string]bool, len(nodes))

	disc := make(map[string]int, len(nodes))
	low := make(map[string]int, len(nodes))
	visited := make(map[string]bool, len(nodes))
	parent := make(map[string]string, len(nodes))
	childCount := make(map[string]int, len(nodes)) // DFS-tree child count, for root handling
	timer := 0

	// iterFrame tracks one stack frame of the iterative DFS: the current
	// node, and an iterator position into its neighbor set (map iteration
	// order is unspecified but stable for the duration of one DFS, which
	// is all that correctness here requires).
	type iterFrame struct {
		node      string
		neighbors []string
		nextIdx   int
	}

	for root := range nodes {
		if visited[root] {
			continue
		}
		visited[root] = true
		disc[root] = timer
		low[root] = timer
		timer++

		neighborsOf := func(n string) []string {
			ns := make([]string, 0, len(adj[n]))
			for nb := range adj[n] {
				ns = append(ns, nb)
			}
			return ns
		}

		stack := []iterFrame{{node: root, neighbors: neighborsOf(root)}}

		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			if top.nextIdx < len(top.neighbors) {
				next := top.neighbors[top.nextIdx]
				top.nextIdx++
				if next == parent[top.node] {
					continue // never walk back through the tree edge to the parent
				}
				if !visited[next] {
					visited[next] = true
					disc[next] = timer
					low[next] = timer
					timer++
					parent[next] = top.node
					childCount[top.node]++
					stack = append(stack, iterFrame{node: next, neighbors: neighborsOf(next)})
				} else {
					// Back edge: tightens this node's low-link.
					if disc[next] < low[top.node] {
						low[top.node] = disc[next]
					}
				}
				continue
			}

			// All neighbors processed — pop this frame and propagate its
			// low-link up to the parent, checking the articulation-point
			// condition on the way.
			stack = stack[:len(stack)-1]
			p := parent[top.node]
			if p == "" {
				continue // root, handled separately below
			}
			if low[top.node] < low[p] {
				low[p] = low[top.node]
			}
			if low[top.node] >= disc[p] && parent[p] != "" {
				// p is not the DFS root (it has a parent) and this child's
				// subtree can't reach above p — removing p disconnects it.
				result[p] = true
			}
		}

		// Root is an articulation point iff it has more than one child
		// subtree in the DFS tree (standard Tarjan root-case handling,
		// not caught by the low[]>=disc[] check above since the root has
		// no parent to disconnect from).
		if childCount[root] > 1 {
			result[root] = true
		}
	}

	return result
}
