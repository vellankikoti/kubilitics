package graph

// capacityScoredKinds are the only kinds that have a genuine "replica
// count that can lose one unit of capacity" concept — the capacity-SPOF
// check below is meaningless for anything else. Pod is deliberately
// excluded here too: a Pod's excludeKind is always resolved to its
// OWNER's kind before this function is called (see builder.go/IsSPOF),
// never passed as "Pod" itself.
//
// Before this allowlist existed, every other kind fell through to
// getReplicaCountFromResources returning 0, which the surviving<=0
// branch below treats as "unconditionally capacity-exceeded" the moment
// fanIn>0 — a real, pre-existing false positive for any Service fronted
// by an Ingress (replicas=0, fanIn=1 → flagged SPOF with a meaningless
// "0 replicas" reason), and would have made every ConfigMap/Secret/PVC/
// NetworkPolicy wired up by Intelligence Phase 2's new edges immediately
// flag as a capacity SPOF too — those kinds don't have "replicas" at
// all. The topological (articulation-point) half of IsSPOF is untouched
// by this and remains a valid, separate signal for all of these kinds.
var capacityScoredKinds = map[string]bool{
	"Deployment":  true,
	"StatefulSet": true,
	"ReplicaSet":  true,
}

// isSPOFFromSignals is the canonical CAPACITY-based SPOF rule — one of the
// two conditions IsSPOF combines (the other being topological
// articulation-point membership, see articulation.go). It answers "would
// losing exactly one unit of this resource's capacity cascade beyond
// itself," using the SAME load-factor/HPA-ceiling arithmetic as
// cascade.go's per-workload capacity check (cascadeOverloadThreshold) —
// deliberately kept consistent with the cascade model rather than an
// independently-invented threshold, so a resource the cascade engine
// already shows cascading (e.g. a 2-replica, no-HPA workload with a
// dependent) is also flagged as a SPOF here. That's a documented, real
// widening from the old "replicas<=1" rule — see
// docs/ai/KNOWN-ISSUES.md for the coredns example confirmed live.
//
// excludeKind is the kind to check against capacityScoredKinds — normally
// the node's own kind, but for a Pod it must be the POD'S OWNER's kind,
// not "Pod" itself. DaemonSets run one pod per node by design, so neither
// the DaemonSet controller object nor any individual pod it owns is a
// meaningful capacity-SPOF candidate — excluded via capacityScoredKinds
// not containing "DaemonSet", same as every non-workload kind. Confirmed live against a
// real kind cluster: kindnet/kube-proxy pods were still flagged SPOF after
// fixing Pod-owner replica resolution, because the exclusion checked the
// Pod's own kind ("Pod") instead of its DaemonSet owner's.
//
// Exported as a free function (not just the IsSPOF method below) because
// computeSingleResourceBlast and detectRisks need to call it with
// Pod-owner-resolved replicas/HPA/maxReplicas values instead of a bare
// Pod node's own (meaningless — replica counts and HPAs bind to the
// owning Deployment/StatefulSet, never to an individual Pod) snapshot
// entries. Every other caller that used to inline this check (simulation,
// the REST SPOF/compliance handlers, fleet aggregation, autopilot) should
// call the IsSPOF method instead — see docs/ai/KNOWN-ISSUES.md for the
// drifted copies this replaces.
func isSPOFFromSignals(excludeKind string, replicas int, hasHPA bool, maxReplicas int32, fanIn int) bool {
	if !capacityScoredKinds[excludeKind] || fanIn <= 0 {
		return false
	}
	surviving := replicas - 1
	if surviving <= 0 {
		return true // losing the only/last replica is unconditionally a SPOF
	}
	loadFactor := float64(replicas) / float64(surviving)
	return loadFactor > cascadeOverloadThreshold && (!hasHPA || surviving >= int(maxReplicas))
}

// resolvePodOwnerKey converts a Pod's refKey ("Pod/namespace/name") to the
// short "namespace/name" key format PodOwners is actually keyed by, and
// returns the owning workload's refKey. A direct `s.PodOwners[refKeyFormatted]`
// lookup silently misses every time — this mismatch was a real,
// pre-existing bug (not introduced in this pass) in computeNodeDrain and
// computeSingleResourceBlast's own Pod-metadata resolution; see
// docs/ai/KNOWN-ISSUES.md.
func (s *GraphSnapshot) resolvePodOwnerKey(podKey string) (string, bool) {
	ref, ok := s.Nodes[podKey]
	if !ok || ref.Kind != "Pod" {
		return "", false
	}
	ownerKey, ok := s.PodOwners[ref.Namespace+"/"+ref.Name]
	return ownerKey, ok
}

// IsSPOF returns whether the node identified by key is a single point of
// failure: EITHER a graph articulation point (topological SPOF — no
// alternate path at all, independent of replica count; see
// articulation.go) OR a capacity SPOF (would lose cascade-worthy capacity
// if one unit failed; see isSPOFFromSignals above). These are
// deliberately two separate, independently-grounded conditions combined
// with OR, not one blended heuristic — they're genuinely different
// failure mechanisms (network reliability analysis treats structural
// connectivity and capacity/flow analysis as separate concerns).
//
// For a Pod, the SPOF-exclusion kind is resolved to its owner's kind (see
// isSPOFFromSignals) — replicas/HPA/maxReplicas for a bare Pod key are
// already the owner-resolved values stored by BuildSnapshot's per-node
// loop, but the *kind* used for the DaemonSet exclusion must be resolved
// separately here since the node's own ref.Kind is always "Pod".
//
// The DaemonSet exclusion applies to BOTH halves, not just capacity.
// Confirmed live (Intelligence Phase 2) against a real kind cluster after
// wiring ConfigMap edges: kindnet-h82bb/kube-proxy-z79fc became genuine
// Tarjan articulation points the moment they got a second real edge (a
// "mounts" edge to kube-root-ca.crt, the auto-injected per-namespace CA
// bundle every pod in kube-system happened to reference) on top of their
// existing "owns" edge from the DaemonSet — their DaemonSet's ENTIRE
// connection to the rest of the graph routed through that one pod. This
// is topologically correct (removing that pod really does disconnect the
// DaemonSet from everything else in THIS graph), but DaemonSets run one
// pod per node by design: that pod failing is expected, self-healing,
// and not a structural outage risk the way a Deployment-managed bridge
// would be — the exact "a node that is an articulation point in a
// simplified undirected graph is not automatically a real-world single
// point of failure" case. Excluding DaemonSet from both halves keeps
// IsSPOF's two conditions consistent instead of protecting it from one
// and not the other.
func (s *GraphSnapshot) IsSPOF(key string) bool {
	ref, ok := s.Nodes[key]
	if !ok {
		return false
	}
	excludeKind := ref.Kind
	if ref.Kind == "Pod" {
		if ownerKey, ok := s.resolvePodOwnerKey(key); ok {
			if owner, ok := s.Nodes[ownerKey]; ok {
				excludeKind = owner.Kind
			}
		}
	}
	if excludeKind == "DaemonSet" {
		return false
	}
	if s.NodeArticulationPoint[key] {
		return true
	}
	return isSPOFFromSignals(excludeKind, s.NodeReplicas[key], s.NodeHasHPA[key], s.NodeMaxReplicas[key], len(s.Reverse[key]))
}
