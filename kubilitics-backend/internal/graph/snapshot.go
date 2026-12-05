package graph

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/models"
	"github.com/kubilitics/kubilitics-backend/internal/otel"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
)

// refKey builds a canonical "Kind/Namespace/Name" key for a ResourceRef.
func refKey(r models.ResourceRef) string {
	return fmt.Sprintf("%s/%s/%s", r.Kind, r.Namespace, r.Name)
}

// GraphSnapshot is an immutable, point-in-time view of the cluster dependency graph.
// It is designed to be swapped atomically (via atomic.Value) so that all blast-radius
// queries can read without locks.
type GraphSnapshot struct {
	Nodes   map[string]models.ResourceRef // refKey -> ref
	Forward map[string]map[string]bool    // source -> targets (what I depend on)
	Reverse map[string]map[string]bool    // target -> sources (what depends on me)
	Edges   []models.BlastDependencyEdge

	NodeScores      map[string]float64 // pre-computed criticality scores
	NodeRisks       map[string][]models.RiskIndicator
	NodeReplicas    map[string]int
	NodeHasHPA      map[string]bool
	NodeHasPDB      map[string]bool
	NodeIngress     map[string][]string // refKey -> ingress hosts
	// NodeBetweenness holds each node's Brandes'-algorithm betweenness
	// centrality (see betweenness.go), normalized to [0,1]. Computed once
	// per BuildSnapshot call and used as the structural-exposure signal
	// when no OTel trace data is available — replaces the dead PageRank
	// machinery this session's scoring-consolidation work orphaned.
	NodeBetweenness map[string]float64
	// NodeMaxReplicas is the capacity ceiling cascade.go's load-
	// redistribution model checks against: the HPA's MaxReplicas when one
	// targets this workload, otherwise equal to its current replica count
	// (no autoscaler means no headroom — the honest worst case, not an
	// optimistic default).
	NodeMaxReplicas map[string]int32
	// NodeArticulationPoint holds, per node, whether it's a graph
	// articulation point (Tarjan's algorithm — see articulation.go): a
	// cut vertex whose removal disconnects the dependency graph. This is
	// the topological-SPOF signal IsSPOF (spof.go) combines with the
	// capacity-based check — a resource can be a genuine single point of
	// failure through having no alternate path at all, independent of
	// replica count.
	NodeArticulationPoint map[string]bool

	PodNodes         map[string]string                  // podKey -> nodeName (from pod.Spec.NodeName)
	PodOwners        map[string]string                  // podKey -> owning workload key (resolved through RS)
	ServiceEndpoints map[string][]corev1.EndpointAddress // svcKey -> ready addresses
	ServicePodLabels map[string]map[string]string        // svcKey -> representative pod labels
	OTelServiceMap   *otel.ServiceMap                    // nullable, from trace data
	PDBs             []policyv1.PodDisruptionBudget      // cluster PDBs for threshold computation

	TotalWorkloads int
	BuiltAt        int64         // unix ms
	BuildDuration  time.Duration
	Namespaces     map[string]bool

	// edgeTypeByPair is a precomputed "fromRefKey->toRefKey" -> edge Type
	// index, built once by BuildSnapshot. edgeType() uses it for an O(1)
	// lookup instead of a linear scan of Edges — buildFailurePath calls
	// edgeType() once per hop per affected node, so at cluster scale this
	// was the dominant cost in a single blast-radius query. Left nil (not
	// populated) on snapshots built by hand rather than via BuildSnapshot
	// (common in tests) — edgeType() falls back to the original linear scan
	// in that case, so this is purely an optimization with no behavior
	// change and no test-construction sites need updating.
	edgeTypeByPair map[string]string
}

// EnsureMaps initializes any nil maps on the snapshot to empty maps.
// Call this defensively before accessing maps on snapshots that may be
// partially constructed (e.g., error recovery, manual construction, cloning).
func (s *GraphSnapshot) EnsureMaps() {
	if s.Nodes == nil {
		s.Nodes = make(map[string]models.ResourceRef)
	}
	if s.Forward == nil {
		s.Forward = make(map[string]map[string]bool)
	}
	if s.Reverse == nil {
		s.Reverse = make(map[string]map[string]bool)
	}
	if s.NodeScores == nil {
		s.NodeScores = make(map[string]float64)
	}
	if s.NodeRisks == nil {
		s.NodeRisks = make(map[string][]models.RiskIndicator)
	}
	if s.NodeReplicas == nil {
		s.NodeReplicas = make(map[string]int)
	}
	if s.NodeHasHPA == nil {
		s.NodeHasHPA = make(map[string]bool)
	}
	if s.NodeHasPDB == nil {
		s.NodeHasPDB = make(map[string]bool)
	}
	if s.NodeIngress == nil {
		s.NodeIngress = make(map[string][]string)
	}
	if s.NodeBetweenness == nil {
		s.NodeBetweenness = make(map[string]float64)
	}
	if s.NodeMaxReplicas == nil {
		s.NodeMaxReplicas = make(map[string]int32)
	}
	if s.NodeArticulationPoint == nil {
		s.NodeArticulationPoint = make(map[string]bool)
	}
	if s.Namespaces == nil {
		s.Namespaces = make(map[string]bool)
	}
	if s.PodNodes == nil {
		s.PodNodes = make(map[string]string)
	}
	if s.PodOwners == nil {
		s.PodOwners = make(map[string]string)
	}
	if s.ServiceEndpoints == nil {
		s.ServiceEndpoints = make(map[string][]corev1.EndpointAddress)
	}
	if s.ServicePodLabels == nil {
		s.ServicePodLabels = make(map[string]map[string]string)
	}
}

// bfsWalk performs a BFS traversal over the adjacency map starting from startKey
// and returns the set of all reachable keys (excluding startKey itself).
func bfsWalk(adj map[string]map[string]bool, startKey string) map[string]bool {
	visited := make(map[string]bool)
	queue := []string{startKey}
	visited[startKey] = true

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for neighbor := range adj[curr] {
			if !visited[neighbor] {
				visited[neighbor] = true
				queue = append(queue, neighbor)
			}
		}
	}

	delete(visited, startKey)
	return visited
}

// bfsWalkWithDepth performs a BFS traversal and returns a map of reachable keys
// to their BFS depth from startKey. startKey itself is not included.
func bfsWalkWithDepth(adj map[string]map[string]bool, startKey string) map[string]int {
	depth := make(map[string]int)
	depth[startKey] = 0
	queue := []string{startKey}

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for neighbor := range adj[curr] {
			if _, seen := depth[neighbor]; !seen {
				depth[neighbor] = depth[curr] + 1
				queue = append(queue, neighbor)
			}
		}
	}

	delete(depth, startKey)
	return depth
}

// bfsParents runs a single BFS from startKey over adj and returns a parent
// map (child key -> parent key) for every node reachable from startKey.
// Reconstructing the shortest path to ANY number of destinations from this
// one map is O(path length) per destination, versus running a fresh BFS
// per destination — the dominant cost in a blast-radius query that builds
// a FailurePath for every affected node (computeSingleResourceBlast used
// to re-run a fresh per-pair BFS once per affected node:
// O(affectedNodes * (V+E)) instead of O(V+E) total).
func bfsParents(adj map[string]map[string]bool, startKey string) map[string]string {
	parent := map[string]string{startKey: ""}
	queue := []string{startKey}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for neighbor := range adj[curr] {
			if _, seen := parent[neighbor]; !seen {
				parent[neighbor] = curr
				queue = append(queue, neighbor)
			}
		}
	}
	return parent
}

// pathFromParents reconstructs the path from src to dst using a parent map
// built by bfsParents(adj, src). Returns nil if dst is unreachable from src.
func pathFromParents(parents map[string]string, src, dst string) []string {
	if src == dst {
		return []string{src}
	}
	if _, reachable := parents[dst]; !reachable {
		return nil
	}
	path := []string{dst}
	for at := dst; at != src; at = parents[at] {
		path = append(path, parents[at])
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path
}

// hopsFromPath builds the PathHop slice for an already-computed path (as
// returned by pathFromParents), used by the bulk per-affected-node
// reconstruction in computeSingleResourceBlast.
func (s *GraphSnapshot) hopsFromPath(path []string) []models.PathHop {
	if len(path) < 2 {
		return nil
	}
	hops := make([]models.PathHop, 0, len(path)-1)
	for i := 0; i < len(path)-1; i++ {
		fromRef := s.Nodes[path[i]]
		toRef := s.Nodes[path[i+1]]
		hops = append(hops, models.PathHop{
			From:     fromRef,
			To:       toRef,
			EdgeType: s.edgeType(path[i+1], path[i]),
			Detail:   fmt.Sprintf("%s/%s -> %s/%s", fromRef.Kind, fromRef.Name, toRef.Kind, toRef.Name),
		})
	}
	return hops
}

// edgeType looks up the edge type between two adjacent nodes. Uses the
// precomputed edgeTypeByPair index when available (O(1)); falls back to a
// linear scan of Edges for snapshots that didn't go through BuildSnapshot
// (e.g. hand-constructed in tests).
func (s *GraphSnapshot) edgeType(fromKey, toKey string) string {
	fromRef := s.Nodes[fromKey]
	toRef := s.Nodes[toKey]
	fromRk, toRk := refKey(fromRef), refKey(toRef)
	if s.edgeTypeByPair != nil {
		if t, ok := s.edgeTypeByPair[fromRk+"->"+toRk]; ok {
			return t
		}
		return "dependency"
	}
	for _, e := range s.Edges {
		if refKey(e.Source) == fromRk && refKey(e.Target) == toRk {
			return e.Type
		}
	}
	return "dependency"
}

// ComputeBlastRadius performs the full blast-radius analysis for a target resource.
// It defaults to workload-deletion failure mode for backward compatibility.
func (s *GraphSnapshot) ComputeBlastRadius(target models.ResourceRef) (*models.BlastRadiusResult, error) {
	return s.ComputeBlastRadiusWithMode(target, FailureModeWorkloadDeletion)
}

// ComputeBlastRadiusWithMode performs the full blast-radius analysis for a target resource
// under the specified failure mode.
func (s *GraphSnapshot) ComputeBlastRadiusWithMode(target models.ResourceRef, failureMode string) (*models.BlastRadiusResult, error) {
	if !ValidFailureMode(failureMode) {
		failureMode = FailureModeWorkloadDeletion
	}

	// For node-drain, delegate to the node-level aggregation.
	if failureMode == FailureModeNodeDrain && target.Kind == "Node" {
		return s.computeNodeDrain(target)
	}

	// For namespace-deletion, delegate to the namespace-level aggregation.
	if failureMode == FailureModeNamespaceDeletion {
		return s.computeNamespaceDeletion(target)
	}

	return s.computeSingleResourceBlast(target, failureMode)
}

// computeNamespaceDeletion sums workload-deletion scores for all workloads in the
// target's namespace (or the namespace itself if kind is Namespace) and caps at 100.
func (s *GraphSnapshot) computeNamespaceDeletion(target models.ResourceRef) (*models.BlastRadiusResult, error) {
	// Determine the namespace to delete
	ns := target.Namespace
	if target.Kind == "Namespace" {
		ns = target.Name
	}
	if ns == "" {
		return nil, fmt.Errorf("namespace-deletion requires a namespace context, got %s/%s/%s", target.Kind, target.Namespace, target.Name)
	}

	// Collect all workloads in the namespace
	var totalScore float64
	var allAffected int
	affectedNS := make(map[string]bool)
	var allWaves []models.BlastWave
	var allRemediations []models.Remediation
	var allRiskIndicators []models.RiskIndicator
	var allDependencyChain []models.BlastDependencyEdge
	seenEdges := make(map[string]bool)

	workloadCount := 0
	for key, ref := range s.Nodes {
		if ref.Namespace != ns {
			continue
		}
		// Only count workload-like kinds
		switch ref.Kind {
		case "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob", "Service":
		default:
			continue
		}
		workloadCount++

		result, err := s.computeSingleResourceBlast(ref, FailureModeWorkloadDeletion)
		if err != nil {
			continue
		}
		_ = key
		totalScore += result.CriticalityScore
		allAffected += result.TotalAffected
		for _, w := range result.Waves {
			for _, r := range w.Resources {
				affectedNS[r.Namespace] = true
			}
		}
		allWaves = append(allWaves, result.Waves...)
		allRemediations = append(allRemediations, result.Remediations...)
		allRiskIndicators = append(allRiskIndicators, result.RiskIndicators...)
		// Dedup dependency-chain edges: every workload in the namespace
		// reruns a full single-resource blast, so the same cross-workload
		// edge can legitimately show up in more than one result.
		for _, e := range result.DependencyChain {
			edgeKey := refKey(e.Source) + "->" + refKey(e.Target)
			if !seenEdges[edgeKey] {
				seenEdges[edgeKey] = true
				allDependencyChain = append(allDependencyChain, e)
			}
		}
	}

	// Cap at 100
	if totalScore > 100.0 {
		totalScore = 100.0
	}

	// Namespace deletion has no single target to scope to — cluster-global.
	confidenceScore, confidenceNote := computeConfidence(s, nil)

	return &models.BlastRadiusResult{
		TargetResource:     target,
		CriticalityScore:   totalScore,
		CriticalityLevel:   CriticalityLevel(totalScore),
		BlastRadiusPercent: 100.0, // namespace deletion affects everything in it
		FailureMode:        FailureModeNamespaceDeletion,
		TotalAffected:      allAffected,
		AffectedNamespaces: len(affectedNS),
		ConfidenceScore:    confidenceScore,
		ConfidenceNote:     confidenceNote,
		Waves:              ensureSlice(allWaves),
		DependencyChain:    ensureEdgeSlice(allDependencyChain),
		RiskIndicators:     ensureRiskSlice(allRiskIndicators),
		Remediations:       ensureRemediationSlice(allRemediations),
		GraphNodeCount:     len(s.Nodes),
		GraphEdgeCount:     len(s.Edges),
		GraphStalenessMs:   time.Now().UnixMilli() - s.BuiltAt,
	}, nil
}

// computeNodeDrain computes the blast radius when a node is drained/cordoned,
// evicting all pods scheduled on it.
func (s *GraphSnapshot) computeNodeDrain(target models.ResourceRef) (*models.BlastRadiusResult, error) {
	cr := classifyImpact(s, target, FailureModeNodeDrain)

	affectedNS := make(map[string]bool)
	for podKey := range cr.LostPods {
		if ref, ok := s.Nodes[podKey]; ok {
			affectedNS[ref.Namespace] = true
		}
	}

	// Build waves from affected workloads. resolvePodOwnerKey handles the
	// refKey vs "namespace/name" key-format mismatch — a direct
	// s.PodOwners[podKey] lookup here (podKey is refKey-format, from
	// cr.LostPods) silently missed on every pod before this existed, a
	// real pre-existing bug: node-drain never actually identified any
	// affected workload in production.
	affectedWorkloads := make(map[string]bool)
	for podKey := range cr.LostPods {
		if ownerKey, ok := s.resolvePodOwnerKey(podKey); ok {
			affectedWorkloads[ownerKey] = true
		}
	}

	var waves []models.BlastWave
	if len(affectedWorkloads) > 0 {
		wave := models.BlastWave{Depth: 0}
		for wKey := range affectedWorkloads {
			if ref, ok := s.Nodes[wKey]; ok {
				wave.Resources = append(wave.Resources, models.AffectedResource{
					Kind:      ref.Kind,
					Name:      ref.Name,
					Namespace: ref.Namespace,
					Impact:    "direct",
					WaveDepth: 0,
				})
			}
		}
		waves = append(waves, wave)
	}

	// Criticality: sum of the canonical per-resource ScoreNode score across
	// every workload actually losing pods on this node, capped at 100 —
	// the same aggregation pattern computeNamespaceDeletion uses. This
	// used to substitute cr.BlastRadiusPct (a single blast-radius
	// percentage) as a stand-in "criticality score", which wasn't
	// comparable to the real 4-factor score the other two failure modes
	// report for the same metric name.
	var criticalityScore float64
	var riskIndicators []models.RiskIndicator
	for wKey := range affectedWorkloads {
		score, risks := s.ScoreNode(wKey)
		criticalityScore += score
		riskIndicators = append(riskIndicators, risks...)
	}
	if criticalityScore > 100.0 {
		criticalityScore = 100.0
	}
	criticalityLevel := CriticalityLevel(criticalityScore)

	// Dependency chain: edges where both endpoints are an affected workload,
	// one of its lost pods, or something that depends on an affected
	// workload (walked via s.Reverse, same adjacency
	// computeSingleResourceBlast's own "allRelevant" uses via
	// bfsWalkWithDepth) — without this reverse walk, a dependent like a
	// Service that points at the drained workload would never show up,
	// since ownership (PodOwners) and graph adjacency (Forward/Reverse)
	// are two different relations in this snapshot.
	allRelevant := make(map[string]bool, len(affectedWorkloads)+len(cr.LostPods))
	for wKey := range affectedWorkloads {
		allRelevant[wKey] = true
		for depKey := range bfsWalk(s.Reverse, wKey) {
			allRelevant[depKey] = true
		}
	}
	for podKey := range cr.LostPods {
		allRelevant[podKey] = true
	}
	var chain []models.BlastDependencyEdge
	for _, e := range s.Edges {
		if allRelevant[refKey(e.Source)] && allRelevant[refKey(e.Target)] {
			chain = append(chain, e)
		}
	}

	cascade := SimulateCascade(s, target, FailureModeNodeDrain)

	return &models.BlastRadiusResult{
		TargetResource:     target,
		FailureMode:        FailureModeNodeDrain,
		CriticalityScore:   criticalityScore,
		CriticalityLevel:   criticalityLevel,
		BlastRadiusPercent: cr.BlastRadiusPct,
		TotalAffected:      len(cr.LostPods),
		AffectedNamespaces: len(affectedNS),
		AffectedServices:   cr.ServiceImpacts,
		AffectedIngresses:  cr.IngressImpacts,
		AffectedConsumers:  cr.ConsumerImpacts,
		ImpactSummary:      cr.ImpactSummary,
		CoverageLevel:      cr.CoverageLevel,
		CoverageNote:       cr.CoverageNote,
		ConfidenceScore:    cr.ConfidenceScore,
		ConfidenceNote:     cr.ConfidenceNote,
		Waves:              ensureSlice(waves),
		DependencyChain:    ensureEdgeSlice(chain),
		RiskIndicators:     ensureRiskSlice(riskIndicators),
		Cascade:            cascade,
		Remediations:       []models.Remediation{},
		IngressHosts:       []string{},
		GraphNodeCount:     len(s.Nodes),
		GraphEdgeCount:     len(s.Edges),
		GraphStalenessMs:   time.Now().UnixMilli() - s.BuiltAt,
	}, nil
}

// computeSingleResourceBlast is the core blast-radius computation for a single resource
// under a given failure mode (pod-crash or workload-deletion).
func (s *GraphSnapshot) computeSingleResourceBlast(target models.ResourceRef, failureMode string) (*models.BlastRadiusResult, error) {
	key := refKey(target)
	if _, ok := s.Nodes[key]; !ok {
		return nil, fmt.Errorf("resource %s not found in graph", key)
	}

	// --- Impact Classification (new engine) ---
	cr := classifyImpact(s, target, failureMode)

	// --- Gather resource metadata ---
	replicas := s.NodeReplicas[key]
	hasHPA := s.NodeHasHPA[key]
	hasPDB := s.NodeHasPDB[key]
	ingressHosts := s.NodeIngress[key]
	fanIn := len(s.Reverse[key])
	fanOut := len(s.Forward[key])

	// Resolve Pod metadata up to owning workload. s.PodOwners is keyed by
	// "namespace/name", not the refKey format `key` is — a direct
	// s.PodOwners[key] lookup here silently missed on every pod before
	// resolvePodOwnerKey existed (a real, pre-existing bug, confirmed live
	// against a kind cluster: this path never actually resolved owner
	// replicas/HPA/PDB for a Pod target).
	ownerKey, hasOwner := s.resolvePodOwnerKey(key)
	excludeKind := target.Kind
	if target.Kind == "Pod" {
		if hasOwner {
			if owner, ok := s.Nodes[ownerKey]; ok {
				excludeKind = owner.Kind
			}
		}
		if replicas == 0 && hasOwner {
			if r := s.NodeReplicas[ownerKey]; r > 0 {
				replicas = r
			}
			if s.NodeHasHPA[ownerKey] {
				hasHPA = true
			}
			if s.NodeHasPDB[ownerKey] {
				hasPDB = true
			}
		}
	}

	// Check infrastructure status
	_, isCriticalSystem := matchCriticalComponent(target.Namespace, target.Name)
	comp, _ := matchCriticalComponent(target.Namespace, target.Name)
	isControlPlane := isCriticalSystem && comp.ImpactScope == "control-plane"

	// Has PVC?
	hasPVC := false
	if target.Kind == "StatefulSet" {
		hasPVC = true // StatefulSets typically have PVCs
	}

	hasController := target.Kind != "Pod" || hasOwner

	// --- Compute Sub-Scores ---
	resilienceDetail := computeResilience(ResilienceInput{
		Kind: target.Kind, Replicas: replicas, HasHPA: hasHPA, HasPDB: hasPDB, HasController: hasController,
	})

	// Count OTel consumers. FOLLOWUP-TOPO-2 partial mitigation: OTel edges
	// carry no namespace, so a name shared across namespaces can't be
	// safely attributed here either — same reasoning as computeConfidence.
	consumerCount := 0
	traceAvailable := s.OTelServiceMap != nil && len(s.OTelServiceMap.Edges) > 0
	targetNameAmbiguous := nameIsAmbiguousAcrossNamespaces(s, target.Name)
	if traceAvailable && !targetNameAmbiguous {
		for _, edge := range s.OTelServiceMap.Edges {
			if strings.EqualFold(edge.Target, target.Name) {
				consumerCount++
			}
		}
	}

	// Compute traffic data from OTel service map
	totalCallsToTarget := 0
	clusterTotalCalls := 0
	if traceAvailable {
		for _, edge := range s.OTelServiceMap.Edges {
			clusterTotalCalls += edge.Count
			if !targetNameAmbiguous && strings.EqualFold(edge.Target, target.Name) {
				totalCallsToTarget += edge.Count
			}
		}
	}

	// Cross-namespace count
	crossNsCount := 0
	nsSet := make(map[string]bool)
	for _, si := range cr.ServiceImpacts {
		nsSet[si.Service.Namespace] = true
	}
	crossNsCount = len(nsSet)

	// Compute dependency error rate from OTel ServiceNode data
	dependencyErrorRate := 0.0
	if traceAvailable {
		for _, node := range s.OTelServiceMap.Nodes {
			if node.Name == target.Name && node.SpanCount > 0 {
				dependencyErrorRate = float64(node.ErrorCount) / float64(node.SpanCount)
				break
			}
		}
	}

	exposureDetail := computeExposure(ExposureInput{
		IsIngressExposed:    len(ingressHosts) > 0,
		ConsumerCount:       consumerCount,
		CrossNsCount:        crossNsCount,
		K8sFanIn:            fanIn,
		Betweenness:         s.NodeBetweenness[key],
		TraceDataAvailable:  traceAvailable,
		IsCriticalSystem:    isCriticalSystem,
		TotalCallsToTarget:  totalCallsToTarget,
		ClusterTotalCalls:   clusterTotalCalls,
		DependencyErrorRate: dependencyErrorRate,
	})

	recoveryDetail := computeRecovery(RecoveryInput{
		Kind: target.Kind, Replicas: replicas, HasController: hasController,
		HasPVC: hasPVC, IsControlPlane: isControlPlane,
	})

	impactDetail := models.SubScoreDetail{
		Score: int(math.Round(cr.BlastRadiusPct)),
		Factors: []models.ScoringFactor{{
			Name: "blast_radius", Value: fmt.Sprintf("%.1f%%", cr.BlastRadiusPct),
			Effect: cr.BlastRadiusPct, Note: "Computed blast radius percentage",
		}},
	}

	subScores := models.SubScores{
		Resilience: resilienceDetail,
		Exposure:   exposureDetail,
		Recovery:   recoveryDetail,
		Impact:     impactDetail,
	}

	criticality := computeOverallCriticality(subScores)
	level := CriticalityLevel(criticality)

	// SPOF, using the canonical rule with this function's own Pod-owner-
	// resolved replicas/hasHPA/excludeKind (lines above) rather than a bare
	// Pod node's meaningless NodeReplicas/NodeHasHPA snapshot entries or
	// its own "Pod" kind (which never matches the DaemonSet exclusion even
	// when the pod's owner is a DaemonSet) — see isSPOFFromSignals' doc
	// comment in spof.go.
	// Combine both conditions, same as the canonical IsSPOF method (not
	// calling it directly since this function already has the
	// Pod-owner-resolved replicas/hasHPA/excludeKind in scope and
	// s.IsSPOF would have to re-derive them).
	isSPOF := s.NodeArticulationPoint[key] || isSPOFFromSignals(excludeKind, replicas, hasHPA, s.NodeMaxReplicas[key], fanIn)

	// --- Backward compat: waves and dependency chain for topology rendering ---
	affectedDepths := bfsWalkWithDepth(s.Reverse, key)
	forwardReachable := bfsWalk(s.Forward, key)
	// One BFS parent tree from key, shared across every affected node's
	// FailurePath reconstruction below (pathFromParents is O(path length)
	// per node) — previously each node re-ran buildFailurePath, a fresh BFS
	// per node: O(affectedNodes * (V+E)) total, the dominant cost in this
	// function at cluster scale.
	failureParents := bfsParents(s.Reverse, key)

	waveMap := make(map[int][]models.AffectedResource)
	affectedNS := make(map[string]bool)
	for aKey, depth := range affectedDepths {
		ref := s.Nodes[aKey]
		affectedNS[ref.Namespace] = true
		impact := "transitive"
		if depth == 1 {
			impact = "direct"
		}
		waveMap[depth] = append(waveMap[depth], models.AffectedResource{
			Kind: ref.Kind, Name: ref.Name, Namespace: ref.Namespace,
			Impact: impact, WaveDepth: depth,
			FailurePath: s.hopsFromPath(pathFromParents(failureParents, key, aKey)),
		})
	}
	var depths []int
	for d := range waveMap {
		depths = append(depths, d)
	}
	sort.Ints(depths)
	waves := make([]models.BlastWave, 0, len(depths))
	for _, d := range depths {
		resources := waveMap[d]
		sort.Slice(resources, func(i, j int) bool {
			return resources[i].Kind+"/"+resources[i].Namespace+"/"+resources[i].Name <
				resources[j].Kind+"/"+resources[j].Namespace+"/"+resources[j].Name
		})
		waves = append(waves, models.BlastWave{Depth: d, Resources: resources})
	}

	allRelevant := make(map[string]bool)
	allRelevant[key] = true
	for k := range affectedDepths {
		allRelevant[k] = true
	}
	for k := range forwardReachable {
		allRelevant[k] = true
	}
	var chain []models.BlastDependencyEdge
	for _, e := range s.Edges {
		sk := refKey(e.Source)
		tk := refKey(e.Target)
		if allRelevant[sk] && allRelevant[tk] {
			chain = append(chain, e)
		}
	}

	// Remediations
	isDataStore := target.Kind == "StatefulSet"
	remediations := ComputeRemediations(isSPOF, hasPDB, hasHPA, replicas, fanIn, crossNsCount, isDataStore)

	// Cascade simulation (see cascade.go) — meaningful for pod-crash and
	// workload-deletion, where "lost capacity" is a coherent concept;
	// skipped for namespace-deletion (computeNamespaceDeletion doesn't
	// call this function at all) where everything in scope is gone
	// regardless of capacity math.
	cascade := SimulateCascade(s, target, failureMode)

	result := &models.BlastRadiusResult{
		TargetResource:     target,
		FailureMode:        failureMode,
		BlastRadiusPercent: cr.BlastRadiusPct,
		CriticalityScore:   criticality,
		CriticalityLevel:   level,

		SubScores:         subScores,
		ImpactSummary:     cr.ImpactSummary,
		AffectedServices:  cr.ServiceImpacts,
		AffectedIngresses: cr.IngressImpacts,
		AffectedConsumers: cr.ConsumerImpacts,

		ScoreBreakdown: models.ScoreBreakdown{
			Resilience: resilienceDetail, Exposure: exposureDetail,
			Recovery: recoveryDetail, Impact: impactDetail,
			Overall: criticality, Level: level,
		},
		CoverageLevel: cr.CoverageLevel,
		CoverageNote:  cr.CoverageNote,

		ConfidenceScore: cr.ConfidenceScore,
		ConfidenceNote:  cr.ConfidenceNote,

		ReplicaCount:     replicas,
		IsSPOF:           isSPOF,
		HasHPA:           hasHPA,
		HasPDB:           hasPDB,
		IsIngressExposed: len(ingressHosts) > 0,
		IngressHosts:     ensureStringSlice(ingressHosts),
		Remediations:     ensureRemediationSlice(remediations),

		FanIn:              fanIn,
		FanOut:             fanOut,
		TotalAffected:      len(affectedDepths),
		AffectedNamespaces: len(affectedNS),

		Waves:           ensureSlice(waves),
		DependencyChain: ensureEdgeSlice(chain),
		RiskIndicators:  ensureRiskSlice(s.NodeRisks[key]),
		Cascade:         cascade,

		GraphNodeCount:   len(s.Nodes),
		GraphEdgeCount:   len(s.Edges),
		GraphStalenessMs: time.Now().UnixMilli() - s.BuiltAt,
	}

	result.Verdict = generateVerdict(result)

	return result, nil
}

// ensureSlice/ensureEdgeSlice/ensureRiskSlice guarantee non-nil slices in JSON output.
// Go's json.Marshal serializes nil slices as "null" (not "[]"), which crashes
// frontend JavaScript when code does array.length on the response field.
func ensureSlice(waves []models.BlastWave) []models.BlastWave {
	if waves == nil {
		return []models.BlastWave{}
	}
	return waves
}

func ensureEdgeSlice(edges []models.BlastDependencyEdge) []models.BlastDependencyEdge {
	if edges == nil {
		return []models.BlastDependencyEdge{}
	}
	return edges
}

func ensureRiskSlice(risks []models.RiskIndicator) []models.RiskIndicator {
	if risks == nil {
		return []models.RiskIndicator{}
	}
	return risks
}

func ensureStringSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func ensureRemediationSlice(r []models.Remediation) []models.Remediation {
	if r == nil {
		return []models.Remediation{}
	}
	return r
}


// reachableSubgraphSize computes the total number of nodes reachable from startKey
// via both forward and reverse edges (i.e., the connected component accessible from
// the target). This is the correct denominator for blast radius percentage:
// "X% of related resources are impacted" instead of "X% of the entire cluster."
func reachableSubgraphSize(forward, reverse map[string]map[string]bool, startKey string) int {
	visited := make(map[string]bool)
	queue := []string{startKey}
	visited[startKey] = true

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		// Walk forward edges
		for neighbor := range forward[curr] {
			if !visited[neighbor] {
				visited[neighbor] = true
				queue = append(queue, neighbor)
			}
		}

		// Walk reverse edges
		for neighbor := range reverse[curr] {
			if !visited[neighbor] {
				visited[neighbor] = true
				queue = append(queue, neighbor)
			}
		}
	}

	// Exclude the start node itself from the count
	return len(visited) - 1
}

// GetSummary returns the top N most critical resources sorted by criticality score descending.
func (s *GraphSnapshot) GetSummary(limit int) []models.BlastRadiusSummaryEntry {
	type entry struct {
		key   string
		score float64
	}

	entries := make([]entry, 0, len(s.NodeScores))
	for k, sc := range s.NodeScores {
		entries = append(entries, entry{key: k, score: sc})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].score > entries[j].score
	})

	if limit > 0 && limit < len(entries) {
		entries = entries[:limit]
	}

	result := make([]models.BlastRadiusSummaryEntry, 0, len(entries))
	for _, e := range entries {
		ref := s.Nodes[e.key]
		fanIn := len(s.Reverse[e.key])

		// Count affected namespaces via BFS
		affected := bfsWalk(s.Reverse, e.key)
		nsSet := make(map[string]bool)
		for aKey := range affected {
			nsSet[s.Nodes[aKey].Namespace] = true
		}

		// Blast radius percent: same cheap BFS-ratio approximation used for
		// NodeScores at build time — see approxBlastRadiusPercent's doc
		// comment in scoring_v2.go. Equivalent to this file's previous
		// inline version (both bfsWalk and reachableSubgraphSize already
		// exclude the start node), now shared with the per-node scoring
		// path instead of duplicated.
		blastPct := approxBlastRadiusPercent(s.Forward, s.Reverse, e.key)

		result = append(result, models.BlastRadiusSummaryEntry{
			Resource:           ref,
			CriticalityScore:   e.score,
			CriticalityLevel:   CriticalityLevel(e.score),
			BlastRadiusPercent: blastPct,
			FanIn:              fanIn,
			IsSPOF:             s.IsSPOF(e.key),
			AffectedNamespaces: len(nsSet),
		})
	}
	return result
}

// Status returns the current health information of the graph.
func (s *GraphSnapshot) Status() models.GraphStatus {
	stalenessMs := time.Now().UnixMilli() - s.BuiltAt
	return models.GraphStatus{
		Ready:          len(s.Nodes) > 0,
		NodeCount:      len(s.Nodes),
		EdgeCount:      len(s.Edges),
		NamespaceCount: len(s.Namespaces),
		LastRebuildMs:  s.BuiltAt,
		StalenessMs:    stalenessMs,
	}
}
