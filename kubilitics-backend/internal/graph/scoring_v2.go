package graph

import (
	"fmt"
	"math"

	"github.com/kubilitics/kubilitics-backend/internal/models"
)

// --- Input types ---

type ResilienceInput struct {
	Kind          string
	Replicas      int
	HasHPA        bool
	HasPDB        bool
	HasController bool
}

type ExposureInput struct {
	IsIngressExposed    bool
	ConsumerCount       int
	CrossNsCount        int
	K8sFanIn            int
	TraceDataAvailable  bool
	IsCriticalSystem    bool
	TotalCallsToTarget  int     // total OTel calls TO this service (sum of inbound edge counts)
	ClusterTotalCalls   int     // total calls across the entire cluster (for normalization)
	DependencyErrorRate float64 // 0.0-1.0: error rate of THIS service's outbound calls (from OTel)
	// Betweenness is this node's normalized [0,1] betweenness centrality
	// (see betweenness.go) — how many shortest paths between OTHER node
	// pairs run through it. Used alongside K8sFanIn (not instead of it):
	// fan-in measures local exposure (how many things directly depend on
	// this node), betweenness measures global bridging importance (does
	// removing this node disconnect OTHER pairs' communication, even ones
	// that don't depend on it directly). A leaf with real direct
	// dependents but low global centrality should still score real
	// exposure, so these are blended within the same point budget rather
	// than one replacing the other.
	Betweenness float64
}

type RecoveryInput struct {
	Kind           string
	Replicas       int
	HasController  bool
	HasPVC         bool
	IsControlPlane bool
}

func computeResilience(in ResilienceInput) models.SubScoreDetail {
	score := 100.0
	var factors []models.ScoringFactor

	switch in.Kind {
	case "Deployment", "StatefulSet":
		penalty := 40.0 * (1.0 / math.Max(float64(in.Replicas)+1.0, 1.0))
		score -= penalty
		factors = append(factors, models.ScoringFactor{
			Name: "replica_count", Value: fmt.Sprintf("%d", in.Replicas),
			Effect: -penalty, Note: fmt.Sprintf("%d replica(s)", in.Replicas),
		})
		if !in.HasHPA {
			score -= 15
			factors = append(factors, models.ScoringFactor{
				Name: "hpa", Value: "absent", Effect: -15, Note: "No autoscaler configured",
			})
		} else {
			factors = append(factors, models.ScoringFactor{
				Name: "hpa", Value: "present", Effect: 0, Note: "Autoscaler configured",
			})
		}
		if !in.HasPDB && in.Replicas > 1 {
			score -= 15
			factors = append(factors, models.ScoringFactor{
				Name: "pdb", Value: "absent", Effect: -15, Note: "No disruption budget",
			})
		} else if in.HasPDB {
			factors = append(factors, models.ScoringFactor{
				Name: "pdb", Value: "present", Effect: 0, Note: "Disruption budget configured",
			})
		}
	case "DaemonSet":
		score = math.Max(score, 70)
		factors = append(factors, models.ScoringFactor{
			Name: "kind", Value: "DaemonSet", Effect: 0,
			Note: fmt.Sprintf("Inherently distributed across %d nodes", in.Replicas),
		})
	case "Pod":
		if !in.HasController {
			score -= 20
			factors = append(factors, models.ScoringFactor{
				Name: "controller", Value: "none", Effect: -20, Note: "Standalone pod — no self-healing",
			})
			break
		}
		// A controlled Pod's Replicas/HasHPA/HasPDB are already resolved
		// up to its owning workload by the caller (see
		// computeSingleResourceBlast's "Resolve Pod metadata up to owning
		// workload" step) — so they're meaningful here, and this used to
		// ignore them entirely, leaving every well-controlled Pod at a
		// flat 100 regardless of its owner's real replica/HPA/PDB
		// posture. That was survivable under the old additive
		// combination (resilience capped at a 25% weight); it became a
		// real bug under RPN's multiplicative combination, confirmed
		// live: a coredns Pod scored criticality 0 ("low") despite the
		// cascade engine correctly showing it takes down the kube-dns
		// Service, because resilience=100 zeroed the whole product via
		// Occurrence=0. Apply the identical Deployment/StatefulSet
		// scoring now that the inputs mean the same thing.
		penalty := 40.0 * (1.0 / math.Max(float64(in.Replicas)+1.0, 1.0))
		score -= penalty
		factors = append(factors, models.ScoringFactor{
			Name: "replica_count", Value: fmt.Sprintf("%d", in.Replicas),
			Effect: -penalty, Note: fmt.Sprintf("owning workload has %d replica(s)", in.Replicas),
		})
		if !in.HasHPA {
			score -= 15
			factors = append(factors, models.ScoringFactor{
				Name: "hpa", Value: "absent", Effect: -15, Note: "No autoscaler configured",
			})
		}
		if !in.HasPDB && in.Replicas > 1 {
			score -= 15
			factors = append(factors, models.ScoringFactor{
				Name: "pdb", Value: "absent", Effect: -15, Note: "No disruption budget",
			})
		}
	case "Service":
		// A Service's own Replicas/HasHPA/HasPDB are resolved to its
		// backing workload's real posture by the caller (builder.go's
		// per-node loop, via the existing Service->owner "selects" edge)
		// — previously ignored entirely here, leaving every Service at a
		// flat 100 regardless of how fragile its backing Deployment was.
		// Replicas==0 means no backing workload could be resolved (no
		// selector match, or an external/manually-managed Service) —
		// there's no real signal to read in that case, so keep the old
		// flat-100 behavior rather than inventing a penalty from nothing.
		if in.Replicas <= 0 {
			factors = append(factors, models.ScoringFactor{
				Name: "kind", Value: "Service", Effect: 0, Note: "No backing workload resolved",
			})
			break
		}
		penalty := 40.0 * (1.0 / math.Max(float64(in.Replicas)+1.0, 1.0))
		score -= penalty
		factors = append(factors, models.ScoringFactor{
			Name: "replica_count", Value: fmt.Sprintf("%d", in.Replicas),
			Effect: -penalty, Note: fmt.Sprintf("resilience from backing workload: %d replica(s)", in.Replicas),
		})
		if !in.HasHPA {
			score -= 15
			factors = append(factors, models.ScoringFactor{
				Name: "hpa", Value: "absent", Effect: -15, Note: "Backing workload has no autoscaler configured",
			})
		}
		if !in.HasPDB && in.Replicas > 1 {
			score -= 15
			factors = append(factors, models.ScoringFactor{
				Name: "pdb", Value: "absent", Effect: -15, Note: "Backing workload has no disruption budget",
			})
		}
	case "Job", "CronJob":
		factors = append(factors, models.ScoringFactor{
			Name: "kind", Value: in.Kind, Effect: 0, Note: "Transient workload",
		})
	}

	score = math.Max(math.Min(score, 100), 0)
	return models.SubScoreDetail{Score: int(math.Round(score)), Factors: factors}
}

func computeExposure(in ExposureInput) models.SubScoreDetail {
	score := 0.0
	var factors []models.ScoringFactor
	source := "k8s-native"
	confidence := "low"

	if in.IsIngressExposed {
		score += 35
		factors = append(factors, models.ScoringFactor{
			Name: "ingress", Value: "exposed", Effect: 35, Note: "Internet-facing via Ingress",
		})
	}
	if in.TraceDataAvailable {
		if in.TotalCallsToTarget > 0 && in.ClusterTotalCalls > 0 {
			// Traffic-weighted: what fraction of cluster traffic flows through this service?
			trafficRatio := float64(in.TotalCallsToTarget) / float64(in.ClusterTotalCalls)
			// Scale: 0% traffic = 0 score, 100% traffic = 60 score
			// A service handling 10% of cluster traffic scores 6, 50% scores 30
			trafficScore := math.Min(trafficRatio*60.0, 40)
			// Blend: traffic weight (70%) + consumer count weight (30%)
			consumerScore := math.Min(float64(in.ConsumerCount)*8, 30)
			blended := trafficScore*0.7 + consumerScore*0.3
			score += blended
			factors = append(factors, models.ScoringFactor{
				Name:   "traffic_weighted_consumers",
				Value:  fmt.Sprintf("%d calls from %d consumers", in.TotalCallsToTarget, in.ConsumerCount),
				Effect: blended,
				Note:   fmt.Sprintf("%.1f%% of cluster traffic, %d consumer(s)", trafficRatio*100, in.ConsumerCount),
			})
		} else {
			// Have trace data but no call counts — fall back to consumer count
			consumerScore := math.Min(float64(in.ConsumerCount)*8, 30)
			score += consumerScore
			factors = append(factors, models.ScoringFactor{
				Name: "consumers", Value: fmt.Sprintf("%d", in.ConsumerCount),
				Effect: consumerScore, Note: fmt.Sprintf("%d service(s) call this (from traces)", in.ConsumerCount),
			})
		}
		source = "otel"
		confidence = "high"
	} else {
		// Same 20-point ceiling as before, now split between local
		// exposure (direct dependents, 12 pts) and global bridging
		// importance (betweenness centrality, 8 pts) — see Betweenness'
		// doc comment on ExposureInput for why these aren't a straight
		// replacement of one for the other.
		fanInScore := math.Min(float64(in.K8sFanIn)*3, 12)
		betweennessScore := math.Min(in.Betweenness*8, 8)
		score += fanInScore + betweennessScore
		factors = append(factors, models.ScoringFactor{
			Name: "fan_in", Value: fmt.Sprintf("%d", in.K8sFanIn),
			Effect: fanInScore, Note: fmt.Sprintf("%d K8s-level dependent(s)", in.K8sFanIn),
		})
		factors = append(factors, models.ScoringFactor{
			Name: "betweenness", Value: fmt.Sprintf("%.3f", in.Betweenness),
			Effect: betweennessScore, Note: "Normalized betweenness centrality — bridges other resources' dependency paths",
		})
	}
	if in.DependencyErrorRate > 0 {
		// A service already experiencing errors has elevated blast radius
		// 10% error rate = +5 exposure, 50% = +25, 100% = +50
		errorPenalty := math.Min(in.DependencyErrorRate*50, 50)
		score += errorPenalty
		factors = append(factors, models.ScoringFactor{
			Name:   "dependency_error_rate",
			Value:  fmt.Sprintf("%.1f%%", in.DependencyErrorRate*100),
			Effect: errorPenalty,
			Note:   fmt.Sprintf("%.1f%% error rate on outbound calls", in.DependencyErrorRate*100),
		})
	}

	if in.CrossNsCount > 1 {
		crossNsScore := math.Min(float64(in.CrossNsCount)*5, 15)
		score += crossNsScore
		factors = append(factors, models.ScoringFactor{
			Name: "cross_namespace", Value: fmt.Sprintf("%d", in.CrossNsCount),
			Effect: crossNsScore, Note: fmt.Sprintf("%d namespace(s) depend on this", in.CrossNsCount),
		})
	}
	if in.IsCriticalSystem {
		score = math.Max(score, 80)
		factors = append(factors, models.ScoringFactor{
			Name: "critical_system", Value: "true", Effect: 0, Note: "Critical system component — floor applied",
		})
	}

	score = math.Max(math.Min(score, 100), 0)
	return models.SubScoreDetail{Score: int(math.Round(score)), Factors: factors, Source: source, Confidence: confidence}
}

func computeRecovery(in RecoveryInput) models.SubScoreDetail {
	score := 100.0
	var factors []models.ScoringFactor

	if in.Kind == "Pod" && !in.HasController {
		score -= 50
		factors = append(factors, models.ScoringFactor{
			Name: "controller", Value: "none", Effect: -50, Note: "Manual intervention required",
		})
	}
	if in.Kind == "StatefulSet" {
		score -= 20
		factors = append(factors, models.ScoringFactor{
			Name: "kind", Value: "StatefulSet", Effect: -20, Note: "Ordered restart, data reattachment",
		})
	}
	if in.Kind == "DaemonSet" {
		score -= 5
		factors = append(factors, models.ScoringFactor{
			Name: "kind", Value: "DaemonSet", Effect: -5, Note: "Node-scoped recovery",
		})
	}
	headroomPenalty := 20.0 * (1.0 / math.Max(float64(in.Replicas)+1.0, 1.0))
	score -= headroomPenalty
	factors = append(factors, models.ScoringFactor{
		Name: "headroom", Value: fmt.Sprintf("%d replicas", in.Replicas),
		Effect: -headroomPenalty, Note: fmt.Sprintf("Recovery headroom with %d replica(s)", in.Replicas),
	})
	if in.HasPVC {
		score -= 10
		factors = append(factors, models.ScoringFactor{
			Name: "pvc", Value: "attached", Effect: -10, Note: "Data volume reattachment delay",
		})
	}
	if in.IsControlPlane {
		score -= 30
		factors = append(factors, models.ScoringFactor{
			Name: "control_plane", Value: "true", Effect: -30, Note: "Control plane — may require manual recovery",
		})
	}

	score = math.Max(math.Min(score, 100), 0)
	return models.SubScoreDetail{Score: int(math.Round(score)), Factors: factors}
}

// computeOverallCriticality combines the four sub-scores using an FMEA-style
// Risk Priority Number (RPN) — the standard reliability-engineering method
// for combining severity/probability/detectability into one risk score
// (IEC 60812; SAE J1739; the AIAG-VDA FMEA handbook). This replaced a
// hand-picked weighted-additive blend with a max() between two terms: that
// combination let a catastrophic score in one dimension get diluted by
// decent scores in others (e.g. terrible resilience could still land
// "medium" if exposure/impact were moderate), and its weights were never
// derived from anything.
//
// Mapping onto RPN's three factors, each normalized to [0,1]:
//   - Occurrence (probability of failure):        (100-Resilience)/100
//   - Detection  (how hard to notice/recover):     (100-Recovery)/100
//   - Severity   (how bad if it happens): a blend of Impact (blast-radius
//     reach — the primary severity signal) and Exposure (consumer/traffic
//     weight — a secondary modifier), weighted 60/40.
//
// Aggregated via geometric mean, not the raw product: a raw product
// compresses extremely fast (three middling 0.5 scores multiply to
// 0.125/100, making almost everything look "low"), which doesn't match how
// architects actually perceive compounding risk. The geometric mean is
// itself a recognized composite-index technique — the same reasoning
// behind the UN Human Development Index's methodology, chosen specifically
// to penalize imbalance between dimensions more than an arithmetic mean
// while avoiding a raw product's extreme compression — and keeps the
// multiplicative "any bad dimension drags the whole score down" property
// RPN is for, on a scale comparable to the 0-100 scores callers already
// expect.
//
// CriticalityLevel's thresholds (20/45/70) are intentionally left
// unchanged — verified against this new formula with representative
// inputs before shipping (see scoring_v2_test.go), not assumed to still
// fit.
func computeOverallCriticality(scores models.SubScores) float64 {
	resilience := float64(scores.Resilience.Score)
	exposure := float64(scores.Exposure.Score)
	recovery := float64(scores.Recovery.Score)
	impact := float64(scores.Impact.Score)

	occurrence := (100 - resilience) / 100
	detection := (100 - recovery) / 100
	severity := (impact*0.6 + exposure*0.4) / 100

	criticality := math.Cbrt(severity*occurrence*detection) * 100
	return math.Round(math.Min(math.Max(criticality, 0), 100)*100) / 100
}

// CriticalityLevel maps a 0-100 criticality score to a human-readable level.
// This is the one canonical threshold function for the whole backend —
// every caller that used to inline its own copy (topology/v2's criticality
// scorer, intelligence/spof/inventory.go, compliance_bridge.go,
// spof_handler.go's criticalityLevelFromScore) must call this instead. See
// docs/ai/KNOWN-ISSUES.md for the drifted boundary values this replaces.
func CriticalityLevel(score float64) string {
	switch {
	case score > 70:
		return "critical"
	case score >= 45:
		return "high"
	case score >= 20:
		return "medium"
	default:
		return "low"
	}
}

// approxBlastRadiusPercent is the cheap, exact-BFS approximation of blast
// radius used for per-node scoring at snapshot-build time (and by
// simulation/preview re-scoring of a mutated snapshot), where running the
// full classifyImpact() OTel/service-aware computation for every node would
// multiply snapshot-build cost by node count. It matches the ratio
// GetSummary used to compute inline: affected nodes reachable via reverse
// edges, over the size of the whole reachable subgraph — bfsWalk and
// reachableSubgraphSize both already exclude the start node themselves
// (bfsWalk via its own delete(visited, startKey)), so no further
// adjustment is needed here.
//
// The single-resource blast-radius detail endpoint
// (computeSingleResourceBlast) intentionally keeps using the more precise
// classifyImpact()-based percentage instead, since it already pays that
// cost once to answer the one query being asked — this is a deliberate,
// documented precision/cost tradeoff between the list-style views (health,
// risk-ranking, SPOF inventory, topology criticality — all cheap) and the
// one-resource detail view (expensive, exact), not an inconsistency.
func approxBlastRadiusPercent(forward, reverse map[string]map[string]bool, key string) float64 {
	affected := bfsWalk(reverse, key)
	subgraphSize := reachableSubgraphSize(forward, reverse, key)
	if subgraphSize == 0 {
		return 0
	}
	return float64(len(affected)) / float64(subgraphSize) * 100.0
}

// NodeScoreInput carries the already-resolved per-node signals ScoreNode
// needs. Callers that are mid-construction of a GraphSnapshot (builder.go)
// or hold a fully-built one (simulation/preview re-scoring a mutated clone)
// both already compute these fields for their own purposes; ScoreNode just
// gives them one shared place to turn those signals into a criticality
// score and risk indicators instead of re-deriving the formula themselves.
type NodeScoreInput struct {
	Key           string
	Kind          string
	Replicas      int
	HasHPA        bool
	HasPDB        bool
	HasController bool
	// ExcludeKind is the kind the DaemonSet SPOF exclusion checks against
	// (see isSPOFFromSignals). Leave empty to use Kind — only set this
	// explicitly for a Pod whose owner is a DaemonSet, since "Pod" itself
	// never matches the exclusion but the pod still shouldn't be flagged.
	ExcludeKind      string
	IsIngressExposed bool
	IngressHosts     []string
	IsDataStore      bool
	CrossNsCount     int
	FanIn            int
	Betweenness      float64
	// MaxReplicas is the capacity ceiling (see cascade.go's
	// cascadeOverloadThreshold and spof.go's isSPOFFromSignals) used by
	// the SPOF risk indicator below.
	MaxReplicas      int32
	Forward, Reverse map[string]map[string]bool
}

// ScoreNode computes the canonical criticality score and risk indicators
// for one node from already-resolved dependency-graph signals. See
// approxBlastRadiusPercent's doc comment for why Impact is a cheap
// approximation here rather than the full classifyImpact() computation.
func ScoreNode(in NodeScoreInput) (float64, []models.RiskIndicator) {
	resilienceDetail := computeResilience(ResilienceInput{
		Kind: in.Kind, Replicas: in.Replicas, HasHPA: in.HasHPA, HasPDB: in.HasPDB, HasController: in.HasController,
	})
	exposureDetail := computeExposure(ExposureInput{
		IsIngressExposed: in.IsIngressExposed,
		CrossNsCount:     in.CrossNsCount,
		K8sFanIn:         in.FanIn,
		Betweenness:      in.Betweenness,
		// No OTel data at this cheap per-node scoring granularity —
		// computeExposure falls back to K8s fan-in + betweenness, which is
		// the correct behavior here (not a gap): OTel-weighted exposure is
		// only available/affordable for the one-resource detail endpoint.
		TraceDataAvailable: false,
	})
	recoveryDetail := computeRecovery(RecoveryInput{
		Kind: in.Kind, Replicas: in.Replicas, HasController: in.HasController, HasPVC: in.IsDataStore,
	})
	blastPct := approxBlastRadiusPercent(in.Forward, in.Reverse, in.Key)
	impactDetail := models.SubScoreDetail{
		Score: int(math.Round(blastPct)),
		Factors: []models.ScoringFactor{{
			Name: "blast_radius", Value: fmt.Sprintf("%.1f%%", blastPct),
			Effect: blastPct, Note: "Approximate blast radius percentage (reachable-subgraph BFS)",
		}},
	}

	score := computeOverallCriticality(models.SubScores{
		Resilience: resilienceDetail, Exposure: exposureDetail,
		Recovery: recoveryDetail, Impact: impactDetail,
	})

	excludeKind := in.ExcludeKind
	if excludeKind == "" {
		excludeKind = in.Kind
	}
	risks := detectRisks(in.Key, excludeKind, in.Replicas, in.FanIn, in.HasHPA, in.HasPDB, in.IsIngressExposed, in.IngressHosts, in.IsDataStore, in.CrossNsCount, in.MaxReplicas)

	return score, risks
}

// ScoreNode re-scores one node of an already-built (and possibly mutated,
// e.g. by simulation) snapshot, deriving the NodeScoreInput fields from the
// snapshot's own maps instead of requiring the caller to track them
// separately. Used by simulation/preview re-scoring; BuildSnapshot itself
// calls the free ScoreNode function directly since its own per-node loop
// already has these signals as local variables before the snapshot struct
// exists.
func (s *GraphSnapshot) ScoreNode(key string) (float64, []models.RiskIndicator) {
	ref, ok := s.Nodes[key]
	if !ok {
		return 0, nil
	}

	// Cross-namespace dependent count via reverse-edge BFS, same approach
	// GetSummary/builder.go already use.
	affected := bfsWalk(s.Reverse, key)
	nsSet := make(map[string]bool, len(affected))
	for aKey := range affected {
		if aRef, ok := s.Nodes[aKey]; ok {
			nsSet[aRef.Namespace] = true
		}
	}

	// ownerKey/hasController/excludeKind: s.PodOwners is keyed by
	// "namespace/name", not the refKey format `key` is — resolvePodOwnerKey
	// handles that conversion (a direct s.PodOwners[key] lookup here used
	// to silently miss on every pod).
	ownerKey, hasOwner := s.resolvePodOwnerKey(key)
	hasController := ref.Kind != "Pod" || hasOwner
	excludeKind := ref.Kind
	if ref.Kind == "Pod" && hasOwner {
		if owner, ok := s.Nodes[ownerKey]; ok {
			excludeKind = owner.Kind
		}
	}
	// isDataStore approximation matches computeSingleResourceBlast's own
	// hasPVC shortcut (target.Kind == "StatefulSet") — a full PVC-ownership
	// scan needs the raw resource lists BuildSnapshot had, which a
	// post-build snapshot clone doesn't retain.
	isDataStore := ref.Kind == "StatefulSet"

	return ScoreNode(NodeScoreInput{
		Key:              key,
		Kind:             ref.Kind,
		ExcludeKind:      excludeKind,
		Replicas:         s.NodeReplicas[key],
		HasHPA:           s.NodeHasHPA[key],
		HasPDB:           s.NodeHasPDB[key],
		HasController:    hasController,
		IsIngressExposed: len(s.NodeIngress[key]) > 0,
		IngressHosts:     s.NodeIngress[key],
		IsDataStore:      isDataStore,
		CrossNsCount:     len(nsSet),
		FanIn:            len(s.Reverse[key]),
		Betweenness:      s.NodeBetweenness[key],
		MaxReplicas:      s.NodeMaxReplicas[key],
		Forward:          s.Forward,
		Reverse:          s.Reverse,
	})
}
