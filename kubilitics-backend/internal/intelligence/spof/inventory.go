package spof

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/graph"
)

// Detector builds a SPOF inventory from graph snapshot data.
type Detector struct{}

// NewDetector creates a new SPOF Detector.
func NewDetector() *Detector {
	return &Detector{}
}

// DetectInput contains the graph data needed for SPOF detection.
type DetectInput struct {
	ClusterID         string
	Nodes             []NodeInfo
	Edges             []EdgeInfo
	CriticalityScores map[string]ScoreInfo
}

// NodeInfo carries the per-resource properties extracted from a GraphSnapshot.
type NodeInfo struct {
	ID        string
	Name      string
	Kind      string
	Namespace string
	Replicas  int
	HasPDB    bool
	HasHPA    bool
	// IsArticulationPoint mirrors GraphSnapshot.NodeArticulationPoint —
	// the topological half of IsSPOF (no alternate path in the
	// dependency graph, independent of replica count). Without this,
	// determineSPOFReason/generateRemediations had no way to tell a
	// genuine structural bridge apart from a capacity SPOF, and fell
	// back to replica-based text that's nonsensical for non-workload
	// kinds (ConfigMap/Secret/PVC/NetworkPolicy/Node always have
	// Replicas=0, so 0<=1 always looked like "single replica").
	IsArticulationPoint bool
}

// EdgeInfo represents a directed dependency edge.
type EdgeInfo struct {
	Source string
	Target string
	Type   string
}

// ScoreInfo carries pre-computed criticality data for a single resource.
type ScoreInfo struct {
	Score       float64
	Level       string
	FanIn       int
	FanOut      int
	IsSPOF      bool
	BlastRadius int
}

// Detect iterates graph data, enriches each SPOF with a reason and remediations,
// sorts by blast radius descending, and returns the full inventory.
func (d *Detector) Detect(input DetectInput) *SPOFInventory {
	var items []SPOFItem

	for _, node := range input.Nodes {
		scoreInfo, ok := input.CriticalityScores[node.ID]
		if !ok || !scoreInfo.IsSPOF {
			continue
		}

		reason, reasonCode := determineSPOFReason(node, scoreInfo)
		level := graph.CriticalityLevel(scoreInfo.Score)
		remediations := generateRemediations(node, scoreInfo)

		items = append(items, SPOFItem{
			Name:             node.Name,
			Kind:             node.Kind,
			Namespace:        node.Namespace,
			Reason:           reason,
			ReasonCode:       reasonCode,
			BlastRadiusScore: math.Round(scoreInfo.Score*100) / 100,
			BlastRadiusLevel: level,
			DependentCount:   scoreInfo.FanIn,
			Remediations:     remediations,
		})
	}

	// Sort by blast radius score descending (highest risk first).
	sort.Slice(items, func(i, j int) bool {
		return items[i].BlastRadiusScore > items[j].BlastRadiusScore
	})

	// Count by severity level.
	var critical, high, medium, low int
	for _, item := range items {
		switch item.BlastRadiusLevel {
		case "critical":
			critical++
		case "high":
			high++
		case "medium":
			medium++
		case "low":
			low++
		}
	}

	// Ensure non-nil slice for JSON serialization.
	if items == nil {
		items = []SPOFItem{}
	}

	return &SPOFInventory{
		ClusterID:   input.ClusterID,
		TotalSPOFs:  len(items),
		Critical:    critical,
		High:        high,
		Medium:      medium,
		Low:         low,
		Items:       items,
		GeneratedAt: time.Now(),
	}
}

// determineSPOFReason returns a human-readable reason and a machine-parseable
// reason code explaining why a resource is classified as a SPOF.
func determineSPOFReason(node NodeInfo, score ScoreInfo) (string, string) {
	// Topological cause first: a genuine articulation point (no
	// alternate path at all) is an independently severe, often more
	// fundamental finding than low replica count — more replicas of
	// the sole bridge still doesn't create an alternate path. This is
	// also the ONLY correct reason for non-workload kinds
	// (ConfigMap/Secret/PVC/NetworkPolicy/Node), which always have
	// Replicas=0 and would otherwise fall into the replica-based
	// branches below with a nonsensical "single replica" message.
	if node.IsArticulationPoint {
		return "No alternate path in the dependency graph — this resource structurally bridges otherwise-disconnected resources",
			"topological-bridge"
	}

	// Most specific first: critical dependency hub.
	if score.FanIn > 5 && node.Replicas <= 1 {
		return fmt.Sprintf("Critical dependency hub with single replica \u2014 %d workloads depend on this", score.FanIn),
			"critical-hub"
	}

	// Single replica without redundancy.
	if node.Replicas <= 1 {
		return "Single replica \u2014 no redundancy if this pod fails",
			"single-replica"
	}

	// No PDB (fallback: single replica case above is more common).
	if !node.HasPDB {
		return "No PodDisruptionBudget \u2014 vulnerable to voluntary disruptions",
			"no-pdb"
	}

	// Generic fallback.
	return "Single point of failure detected", "spof"
}

// generateRemediations returns ordered remediation steps for a SPOF resource.
func generateRemediations(node NodeInfo, score ScoreInfo) []Remediation {
	var rems []Remediation

	priority := "high"
	if score.FanIn > 5 {
		priority = "critical"
	}

	// 0. Topological bridge: scale/HPA/PDB/topology-spread don't fix (or
	// even apply to) a resource with no alternate graph path — more
	// replicas of the sole bridge still doesn't create one.
	if node.IsArticulationPoint {
		rems = append(rems, Remediation{
			Type:        "redundant-path",
			Description: "Add an alternate path or redundant copy of this dependency so removing it doesn't disconnect dependent resources",
			Priority:    priority,
		})
	}

	// The remaining remediations assume a replica/scheduling concept
	// that only workload kinds have (Deployment/StatefulSet/DaemonSet/
	// ReplicaSet — anything getReplicaCountFromResources resolves).
	// ConfigMap/Secret/PVC/NetworkPolicy/Node always have Replicas=0
	// here and would otherwise get nonsensical "scale this ConfigMap"
	// advice.
	if node.Replicas > 0 {
		// 1. Scale up replicas.
		if node.Replicas <= 1 {
			rems = append(rems, Remediation{
				Type:        "scale",
				Description: "Increase replica count to at least 2 for redundancy",
				Priority:    priority,
			})
		}

		// 2. Add HPA.
		if !node.HasHPA {
			rems = append(rems, Remediation{
				Type:        "hpa",
				Description: "Add a HorizontalPodAutoscaler to scale automatically under load",
				Priority:    "high",
			})
		}

		// 3. Add PDB.
		if !node.HasPDB {
			rems = append(rems, Remediation{
				Type:        "pdb",
				Description: "Add a PodDisruptionBudget to protect against voluntary disruptions (node drains, upgrades)",
				Priority:    "high",
			})
		}

		// 4. Topology spread (recommended for workload SPOFs).
		rems = append(rems, Remediation{
			Type:        "topology-spread",
			Description: "Configure topology spread constraints to distribute pods across failure domains",
			Priority:    "medium",
		})
	}

	return rems
}
