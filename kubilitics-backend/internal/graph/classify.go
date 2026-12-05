package graph

import (
	"fmt"
	"strings"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/models"
	"github.com/kubilitics/kubilitics-backend/internal/otel"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// ClassificationResult holds the output of the full impact classification engine.
type ClassificationResult struct {
	LostPods        map[string]bool
	ServiceImpacts  []models.ServiceImpact
	IngressImpacts  []models.IngressImpact
	ConsumerImpacts []models.ConsumerImpact
	BlastRadiusPct  float64
	ImpactSummary   models.ImpactSummary
	CoverageLevel   string
	CoverageNote    string
	ConfidenceScore int
	ConfidenceNote  string
}

// classifyImpact is the top-level entry point for the impact classification engine.
// It runs Steps 1-7 in sequence: lost pods -> service impact -> ingress impact ->
// consumer impact -> infrastructure overrides -> control-plane override -> summary.
func classifyImpact(snap *GraphSnapshot, target models.ResourceRef, failureMode string) *ClassificationResult {
	// Step 1: Compute lost pods
	lostPods := computeLostPods(snap, target, failureMode)

	// Step 2: Classify service impact
	svcImpacts := classifyServiceImpact(snap.ServiceEndpoints, lostPods, snap.PDBs, snap.ServicePodLabels)

	// Step 3: Classify ingress impact
	ingImpacts := classifyIngressImpact(snap, svcImpacts)

	// Step 4: Classify consumer impact (OTel trace-based)
	consumerImpacts := classifyConsumerImpact(snap, svcImpacts, snap.OTelServiceMap)

	// Step 5: Apply infrastructure overrides
	applyInfrastructureOverrides(snap, svcImpacts)

	// Step 6: Compute blast radius percentage
	blastPct := computeBlastRadiusPercent(svcImpacts, ingImpacts, consumerImpacts, snap.TotalWorkloads, snap)

	// Step 7: Control-plane override
	blastPct = applyControlPlaneOverride(snap, target, lostPods, svcImpacts, blastPct)

	// Build summary
	summary := buildImpactSummary(svcImpacts, ingImpacts, consumerImpacts, snap.TotalWorkloads)

	// Determine coverage level
	coverageLevel, coverageNote := determineCoverage(snap)

	// Compute confidence score based on data sources
	confidenceScore, confidenceNote := computeConfidence(snap, &target)

	return &ClassificationResult{
		LostPods:        lostPods,
		ServiceImpacts:  svcImpacts,
		IngressImpacts:  ingImpacts,
		ConsumerImpacts: consumerImpacts,
		BlastRadiusPct:  blastPct,
		ImpactSummary:   summary,
		CoverageLevel:   coverageLevel,
		CoverageNote:    coverageNote,
		ConfidenceScore: confidenceScore,
		ConfidenceNote:  confidenceNote,
	}
}

// computeLostPods returns the set of pod keys that would be lost under the given failure mode.
func computeLostPods(snap *GraphSnapshot, target models.ResourceRef, failureMode string) map[string]bool {
	lost := make(map[string]bool)
	targetKey := refKey(target)

	switch failureMode {
	case FailureModePodCrash:
		// Only the target pod itself is lost
		if target.Kind == "Pod" {
			lost[targetKey] = true
		}

	case FailureModeWorkloadDeletion:
		// All pods owned by the target workload. snap.PodOwners is keyed
		// by "namespace/name" (no Kind prefix) — every other branch here
		// stores refKey ("Kind/Namespace/Name") format into `lost`, which
		// downstream consumers (service/consumer impact classification)
		// expect, so this converts rather than storing PodOwners' raw key
		// format directly — a real, pre-existing mismatch, not something
		// introduced by this fix.
		for podKey, ownerKey := range snap.PodOwners {
			if ownerKey == targetKey {
				lost["Pod/"+podKey] = true
			}
		}

	case FailureModeNamespaceDeletion:
		// All pods in the target's namespace
		ns := target.Namespace
		if target.Kind == "Namespace" {
			ns = target.Name
		}
		for key, ref := range snap.Nodes {
			if ref.Kind == "Pod" && ref.Namespace == ns {
				lost[key] = true
			}
		}

	case FailureModeNodeDrain:
		// All pods scheduled on the target node are evicted
		nodeName := target.Name
		for podKey, podNode := range snap.PodNodes {
			if podNode == nodeName {
				lost[podKey] = true
			}
		}
	}

	return lost
}

// classifyServiceImpact classifies each Service's impact based on endpoint loss.
// For each service, it counts how many endpoints are lost, applies a threshold
// (from PDB or 50% default), and classifies as broken/degraded/self-healing.
func classifyServiceImpact(
	endpoints map[string][]corev1.EndpointAddress,
	lostPods map[string]bool,
	pdbs []policyv1.PodDisruptionBudget,
	servicePodLabels map[string]map[string]string,
) []models.ServiceImpact {
	var impacts []models.ServiceImpact

	for svcKey, addrs := range endpoints {
		total := len(addrs)
		if total == 0 {
			continue
		}

		// Count lost endpoints
		lostCount := 0
		for _, addr := range addrs {
			if addr.TargetRef != nil {
				podKey := fmt.Sprintf("Pod/%s/%s", addr.TargetRef.Namespace, addr.TargetRef.Name)
				if lostPods[podKey] {
					lostCount++
				}
			}
		}

		if lostCount == 0 {
			continue
		}

		remaining := total - lostCount
		svcRef := parseRefKey(svcKey)

		// Determine threshold from PDB or default 50%
		threshold := 0.5
		thresholdSource := "default:50%"

		podLabels := servicePodLabels[svcKey]
		if pdb, found := findMatchingPDBByLabels(pdbs, svcRef, podLabels, total); found {
			threshold = resolveIntOrPercent(*pdb.Spec.MinAvailable, total)
			thresholdSource = fmt.Sprintf("pdb:%s", pdb.Name)
		}

		// Classify
		remainingRatio := float64(remaining) / float64(total)
		var classification string
		switch {
		case remaining == 0:
			classification = "broken"
		case remainingRatio < threshold:
			classification = "degraded"
		default:
			classification = "self-healing"
		}

		impacts = append(impacts, models.ServiceImpact{
			Service:            svcRef,
			Classification:     classification,
			TotalEndpoints:     total,
			RemainingEndpoints: remaining,
			Threshold:          threshold,
			ThresholdSource:    thresholdSource,
			Note:               fmt.Sprintf("%d/%d endpoints lost", lostCount, total),
		})
	}

	return impacts
}

// classifyIngressImpact propagates worst-case backend service classification to ingresses.
func classifyIngressImpact(snap *GraphSnapshot, svcImpacts []models.ServiceImpact) []models.IngressImpact {
	if snap == nil {
		return nil
	}

	// Build a lookup of service key -> worst classification
	svcClassification := make(map[string]string)
	for _, si := range svcImpacts {
		key := refKey(si.Service)
		svcClassification[key] = si.Classification
	}

	var impacts []models.IngressImpact

	for nodeKey, ref := range snap.Nodes {
		if ref.Kind != "Ingress" {
			continue
		}

		hosts := snap.NodeIngress[nodeKey]
		worstCls := ""

		// Check forward edges: what services does this ingress depend on?
		for depKey := range snap.Forward[nodeKey] {
			depRef := snap.Nodes[depKey]
			if depRef.Kind == "Service" {
				if cls, ok := svcClassification[depKey]; ok {
					if worstCls == "" || classificationWorse(cls, worstCls) {
						worstCls = cls
					}
				}
			}
		}

		if worstCls == "" {
			continue
		}

		host := ""
		if len(hosts) > 0 {
			host = hosts[0]
		}

		impacts = append(impacts, models.IngressImpact{
			Ingress:        ref,
			Classification: worstCls,
			Host:           host,
			BackendService: "", // Could be enriched later
			Note:           fmt.Sprintf("worst backend: %s", worstCls),
		})
	}

	return impacts
}

// classifyConsumerImpact identifies consumer workloads via OTel trace data that
// depend on impacted services.
func classifyConsumerImpact(
	snap *GraphSnapshot,
	svcImpacts []models.ServiceImpact,
	serviceMap *otel.ServiceMap,
) []models.ConsumerImpact {
	if serviceMap == nil || len(svcImpacts) == 0 {
		return nil
	}

	// Build lookup: otel service name -> worst classification of impacted K8s services
	impactedWorkloads := make(map[string]string) // workload key -> classification
	for _, si := range svcImpacts {
		// Map K8s service to potential OTel service name
		// Convention: OTel service_name often matches the K8s service or deployment name
		impactedWorkloads[si.Service.Name] = si.Classification
	}

	var impacts []models.ConsumerImpact

	// For each edge in the OTel service map, if the target is impacted,
	// the source is a consumer
	for _, edge := range serviceMap.Edges {
		targetCls, ok := impactedWorkloads[edge.Target]
		if !ok {
			continue
		}

		// Resolve OTel source service to a K8s workload
		workloadRef := resolveOTelServiceToWorkload(snap, edge.Source)
		if workloadRef == nil {
			continue
		}

		impacts = append(impacts, models.ConsumerImpact{
			Workload:       *workloadRef,
			Classification: targetCls,
			DependsOn:      edge.Target,
			Note:           fmt.Sprintf("calls %s (%s) via traces", edge.Target, targetCls),
		})
	}

	return impacts
}

// resolveOTelServiceToWorkload matches an OTel service_name to a K8s Deployment/StatefulSet/DaemonSet.
func resolveOTelServiceToWorkload(snap *GraphSnapshot, otelServiceName string) *models.ResourceRef {
	if snap == nil {
		return nil
	}

	lower := strings.ToLower(otelServiceName)

	// Try to match against Deployment, StatefulSet, DaemonSet nodes
	for _, ref := range snap.Nodes {
		switch ref.Kind {
		case "Deployment", "StatefulSet", "DaemonSet":
			if strings.ToLower(ref.Name) == lower {
				r := ref
				return &r
			}
		}
	}

	return nil
}

// applyInfrastructureOverrides adds notes for critical system components.
func applyInfrastructureOverrides(snap *GraphSnapshot, svcImpacts []models.ServiceImpact) {
	if snap == nil {
		return
	}

	for i := range svcImpacts {
		si := &svcImpacts[i]
		comp, isCritical := matchCriticalComponent(si.Service.Namespace, si.Service.Name)
		if isCritical {
			si.Note = fmt.Sprintf("%s [CRITICAL: %s — %s]", si.Note, comp.ImpactScope, comp.Description)
		}
	}
}

// applyControlPlaneOverride returns 100% blast radius if the target is a broken control-plane component.
func applyControlPlaneOverride(
	snap *GraphSnapshot,
	target models.ResourceRef,
	lostPods map[string]bool,
	svcImpacts []models.ServiceImpact,
	blastPct float64,
) float64 {
	comp, isCritical := matchCriticalComponent(target.Namespace, target.Name)
	if !isCritical {
		return blastPct
	}

	if comp.ImpactScope == "control-plane" {
		// Control-plane failure is cluster-wide
		return 100.0
	}

	return blastPct
}

// computeBlastRadiusPercent computes a weighted blast radius percentage.
// Each impacted service contributes its classification weight (broken=1.0, degraded=0.5, self-healing=0.0).
// Broken/degraded services with upstream callers get cascading amplification
// (retry storms, blocking call cascades). Non-critical kube-system resources get a 1.5x multiplier.
func computeBlastRadiusPercent(
	svcImpacts []models.ServiceImpact,
	ingImpacts []models.IngressImpact,
	consumerImpacts []models.ConsumerImpact,
	totalWorkloads int,
	snap *GraphSnapshot,
) float64 {
	if totalWorkloads == 0 {
		return 0
	}

	// FOLLOWUP-TOPO-1 fix: one real failure often surfaces through all three
	// taxonomies at once (its own Service, the Ingress that routes to that
	// Service, OTel consumers calling it) — summing each taxonomy's weight
	// independently counted the SAME underlying failure up to 3x. Instead,
	// accumulate weight per distinct entity key and take the max weight any
	// taxonomy assigned to that entity, so overlapping paths never inflate
	// the distinct affected-workload percentage.
	weightByKey := make(map[string]float64)

	for _, si := range svcImpacts {
		weight := classificationWeight(si.Classification)
		if weight == 0 {
			continue
		}

		// Cascading amplification: broken/degraded services with upstream callers
		// experience retry storms and blocking call cascades.
		if si.Classification == "broken" || si.Classification == "degraded" {
			svcKey := refKey(si.Service)
			amplification := 1.0

			// Count upstream callers (services that depend on this one)
			if snap != nil {
				upstreamCount := 0
				for depKey := range snap.Reverse[svcKey] {
					if depRef, ok := snap.Nodes[depKey]; ok {
						if depRef.Kind == "Service" || depRef.Kind == "Deployment" || depRef.Kind == "StatefulSet" {
							upstreamCount++
						}
					}
				}
				if upstreamCount >= 3 {
					amplification += 0.3
				} else if upstreamCount >= 1 {
					amplification += 0.15
				}
			}

			// Traffic hotspot amplification from OTel data. FOLLOWUP-TOPO-2
			// partial mitigation: skip attributing calls to this service if
			// its name is ambiguous across namespaces (no namespace on
			// OTel edges — same reasoning as computeConfidence).
			if snap != nil && snap.OTelServiceMap != nil && len(snap.OTelServiceMap.Edges) > 0 && !nameIsAmbiguousAcrossNamespaces(snap, si.Service.Name) {
				totalCalls := 0
				serviceCalls := 0
				for _, edge := range snap.OTelServiceMap.Edges {
					totalCalls += edge.Count
					if edge.Target == si.Service.Name {
						serviceCalls += edge.Count
					}
				}
				if totalCalls > 0 {
					avgCalls := totalCalls / len(snap.OTelServiceMap.Edges)
					if serviceCalls > avgCalls*2 {
						amplification += 0.2
					}
				}
			}

			weight *= amplification
		}

		// Existing kube-system multiplier
		if isKubeSystemResource(si.Service.Namespace) {
			if _, isCritical := matchCriticalComponent(si.Service.Namespace, si.Service.Name); !isCritical {
				weight *= 1.5
			}
		}

		key := refKey(si.Service)
		if weight > weightByKey[key] {
			weightByKey[key] = weight
		}
	}

	for _, ii := range ingImpacts {
		weight := classificationWeight(ii.Classification)
		if weight == 0 {
			continue
		}

		// An Ingress is not itself a counted workload/service unit — it's a
		// routing front for the Service(s) it forwards to. Fold its weight
		// onto the backing Service's entry (already present from svcImpacts
		// in the normal case) instead of adding a brand-new distinct unit;
		// that fold is exactly what closes the double-count.
		key := backingServiceKey(snap, ii.Ingress)
		if key == "" {
			key = refKey(ii.Ingress)
		}
		if weight > weightByKey[key] {
			weightByKey[key] = weight
		}
	}

	for _, ci := range consumerImpacts {
		weight := classificationWeight(ci.Classification)
		if weight == 0 {
			continue
		}
		key := refKey(ci.Workload)
		if weight > weightByKey[key] {
			weightByKey[key] = weight
		}
	}

	var totalWeight float64
	for _, w := range weightByKey {
		totalWeight += w
	}

	pct := (totalWeight / float64(totalWorkloads)) * 100.0
	if pct > 100.0 {
		pct = 100.0
	}
	return pct
}

// backingServiceKey resolves an Ingress's backing Service via forward edges
// — mirrors classifyIngressImpact's own traversal — so an Ingress's weight
// folds onto the Service it routes to rather than contributing as a
// separate distinct unit in computeBlastRadiusPercent (FOLLOWUP-TOPO-1).
func backingServiceKey(snap *GraphSnapshot, ingress models.ResourceRef) string {
	if snap == nil {
		return ""
	}
	ingKey := refKey(ingress)
	for depKey := range snap.Forward[ingKey] {
		if depRef, ok := snap.Nodes[depKey]; ok && depRef.Kind == "Service" {
			return depKey
		}
	}
	return ""
}

// buildImpactSummary builds the summary counts and capacity notes.
func buildImpactSummary(
	svcImpacts []models.ServiceImpact,
	ingImpacts []models.IngressImpact,
	consumerImpacts []models.ConsumerImpact,
	totalWorkloads int,
) models.ImpactSummary {
	var broken, degraded, selfHealing int
	var notes []string

	for _, si := range svcImpacts {
		switch si.Classification {
		case "broken":
			broken++
		case "degraded":
			degraded++
		case "self-healing":
			selfHealing++
		}
	}

	for _, ii := range ingImpacts {
		switch ii.Classification {
		case "broken":
			broken++
		case "degraded":
			degraded++
		}
	}

	for _, ci := range consumerImpacts {
		switch ci.Classification {
		case "broken":
			broken++
			notes = append(notes, fmt.Sprintf("consumer %s/%s depends on broken service %s", ci.Workload.Namespace, ci.Workload.Name, ci.DependsOn))
		case "degraded":
			degraded++
		}
	}

	if notes == nil {
		notes = []string{}
	}

	return models.ImpactSummary{
		BrokenCount:      broken,
		DegradedCount:    degraded,
		SelfHealingCount: selfHealing,
		TotalWorkloads:   totalWorkloads,
		CapacityNotes:    notes,
	}
}

// determineCoverage returns the coverage level based on available data sources.
func determineCoverage(snap *GraphSnapshot) (string, string) {
	hasEndpoints := len(snap.ServiceEndpoints) > 0
	hasTraces := snap.OTelServiceMap != nil && len(snap.OTelServiceMap.Edges) > 0

	switch {
	case hasEndpoints && hasTraces:
		return "full", "endpoint + trace data available"
	case hasEndpoints:
		return "partial", "endpoint data only, no trace data"
	case hasTraces:
		return "partial", "trace data only, no endpoint data"
	default:
		return "graph-only", "no endpoint or trace data — classification based on graph topology only"
	}
}

// --- Helper functions ---

// classificationWeight returns the numeric weight for a classification string.
func classificationWeight(cls string) float64 {
	switch cls {
	case "broken":
		return 1.0
	case "degraded":
		return 0.5
	case "self-healing":
		return 0.0
	default:
		return 0.0
	}
}

// classificationWorse returns true if a is worse than b.
func classificationWorse(a, b string) bool {
	return classificationRank(a) > classificationRank(b)
}

// classificationRank returns a numeric rank for comparison. Higher = worse.
func classificationRank(cls string) int {
	switch cls {
	case "broken":
		return 3
	case "degraded":
		return 2
	case "self-healing":
		return 1
	default:
		return 0
	}
}

// parseRefKey parses a "Kind/Namespace/Name" key into a ResourceRef.
func parseRefKey(key string) models.ResourceRef {
	parts := strings.SplitN(key, "/", 3)
	if len(parts) == 3 {
		return models.ResourceRef{Kind: parts[0], Namespace: parts[1], Name: parts[2]}
	}
	return models.ResourceRef{Name: key}
}

// resolveIntOrPercent converts an IntOrString value to a ratio (0.0 to 1.0) relative to total.
func resolveIntOrPercent(val intstr.IntOrString, total int) float64 {
	if total == 0 {
		return 0
	}
	switch val.Type {
	case intstr.Int:
		return float64(val.IntVal) / float64(total)
	case intstr.String:
		// Parse percentage string like "50%"
		s := strings.TrimSuffix(val.StrVal, "%")
		var pct float64
		_, _ = fmt.Sscanf(s, "%f", &pct)
		return pct / 100.0
	default:
		return 0.5
	}
}

// findMatchingPDBByLabels finds a PDB whose selector matches the actual pod labels
// backing a service. Falls back to a name-contains heuristic if pod labels are unavailable.
func findMatchingPDBByLabels(
	pdbs []policyv1.PodDisruptionBudget,
	svcRef models.ResourceRef,
	podLabels map[string]string,
	totalEndpoints int,
) (*policyv1.PodDisruptionBudget, bool) {
	for i := range pdbs {
		pdb := &pdbs[i]
		if pdb.Namespace != svcRef.Namespace {
			continue
		}
		if pdb.Spec.MinAvailable == nil {
			continue
		}
		if pdb.Spec.Selector == nil {
			continue
		}
		// Primary: match PDB selector against actual pod labels
		if podLabels != nil && len(pdb.Spec.Selector.MatchLabels) > 0 {
			allMatch := true
			for k, v := range pdb.Spec.Selector.MatchLabels {
				if podLabels[k] != v {
					allMatch = false
					break
				}
			}
			if allMatch {
				return pdb, true
			}
		}
		// Fallback: name heuristic
		for _, v := range pdb.Spec.Selector.MatchLabels {
			if strings.Contains(svcRef.Name, v) {
				return pdb, true
			}
		}
	}
	return nil, false
}

// nameIsAmbiguousAcrossNamespaces reports whether more than one namespace in
// this snapshot has a resource with the given bare name — the condition
// under which a name-only OTel service-map edge (no namespace component)
// cannot be safely attributed to one specific resource. Part of the
// FOLLOWUP-TOPO-2 partial mitigation.
func nameIsAmbiguousAcrossNamespaces(snap *GraphSnapshot, name string) bool {
	if snap == nil {
		return false
	}
	namespaces := make(map[string]bool)
	for _, ref := range snap.Nodes {
		if strings.EqualFold(ref.Name, name) {
			namespaces[ref.Namespace] = true
		}
	}
	return len(namespaces) > 1
}

// computeConfidence scores how much to trust the blast-radius result based on
// which data sources were available during classification. target scopes the
// PDB/HPA/trace signals to the specific resource being analyzed — without it,
// two different targets in the same cluster snapshot would get an identical
// score merely because SOME resource somewhere has a PDB/HPA/trace, even if
// this target has none of them. endpoints-availability and "large cluster"
// remain cluster-wide: they describe whether the informer/endpoints data
// source is wired up at all, not a claim about this target's own coverage.
// target may be nil (e.g. namespace-deletion mode, which has no single
// resource to scope to) — callers then get the prior cluster-global scoring.
func computeConfidence(snap *GraphSnapshot, target *models.ResourceRef) (int, string) {
	score := 0
	var sources []string

	hasEndpoints := len(snap.ServiceEndpoints) > 0

	var hasTraces, hasPDBs, hasHPAs bool
	if target != nil {
		key := refKey(*target)
		hasPDBs = snap.NodeHasPDB[key]
		hasHPAs = snap.NodeHasHPA[key]
		if snap.OTelServiceMap != nil {
			// FOLLOWUP-TOPO-2 partial mitigation: OTel service-map edges
			// carry no namespace (otel.ServiceEdge is name-only), so a
			// trace edge named "checkout" can't be distinguished between
			// a traced staging/checkout and an untraced prod/checkout. If
			// this target's name is ambiguous — some OTHER namespace in
			// this snapshot also has a resource with the same name — we
			// cannot safely attribute the trace to this target, so no
			// target sharing that name gets credit. This closes the
			// false-positive direction (an untraced resource no longer
			// inherits a same-named peer's coverage); it does NOT fully
			// resolve the issue, since the genuinely-traced peer also
			// loses credit when ambiguous. Full resolution requires the
			// OTel ingestion layer (internal/otel) to carry/resolve a
			// namespace on service-map edges — out of this fix's scope.
			if !nameIsAmbiguousAcrossNamespaces(snap, target.Name) {
				for _, edge := range snap.OTelServiceMap.Edges {
					if strings.EqualFold(edge.Source, target.Name) || strings.EqualFold(edge.Target, target.Name) {
						hasTraces = true
						break
					}
				}
			}
		}
	} else {
		hasTraces = snap.OTelServiceMap != nil && len(snap.OTelServiceMap.Edges) > 0
		hasPDBs = len(snap.PDBs) > 0
		for _, v := range snap.NodeHasHPA {
			if v {
				hasHPAs = true
				break
			}
		}
	}

	if hasEndpoints {
		score += 30
		sources = append(sources, "endpoints")
	}
	if hasTraces && snap.BuiltAt > 0 {
		// Freshness: full credit if data < 10 min, decays to half credit at 1 hour, minimal at 3+ hours
		stalenessMs := time.Now().UnixMilli() - snap.BuiltAt
		stalenessMin := float64(stalenessMs) / 60000.0

		traceCredit := 30.0
		if stalenessMin > 180 { // > 3 hours
			traceCredit = 5.0
		} else if stalenessMin > 60 { // > 1 hour
			traceCredit = 15.0
		} else if stalenessMin > 10 { // > 10 minutes
			traceCredit = 25.0
		}
		score += int(traceCredit)

		if stalenessMin > 60 {
			sources = append(sources, fmt.Sprintf("traces (%.0fm old, reduced weight)", stalenessMin))
		} else {
			sources = append(sources, "traces")
		}
	} else if hasTraces {
		// Traces exist but no BuiltAt timestamp — half credit
		score += 15
		sources = append(sources, "traces (unknown age)")
	}
	if hasPDBs {
		score += 15
		sources = append(sources, "PDBs")
	}
	if hasHPAs {
		score += 10
		sources = append(sources, "HPAs")
	}
	if snap.TotalWorkloads > 10 {
		score += 15
		sources = append(sources, "large cluster")
	}

	if score > 100 {
		score = 100
	}

	note := ""
	if len(sources) == 0 {
		note = "Graph topology only — no runtime data available"
	} else {
		note = fmt.Sprintf("Based on: %s", strings.Join(sources, ", "))
	}

	return score, note
}
