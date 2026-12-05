package autopilot

import (
	"fmt"

	"github.com/kubilitics/kubilitics-backend/internal/graph"
)

// SPOFRule detects single-replica critical services that have no HPA
// and a significant fan-in (dependents relying on them).
type SPOFRule struct{}

func (r *SPOFRule) ID() string          { return "spof-single-replica" }
func (r *SPOFRule) Name() string        { return "Single-Replica Critical Services" }
func (r *SPOFRule) Description() string { return "Detects workloads with <= 1 replica, no HPA, and high fan-in that are single points of failure" }
func (r *SPOFRule) Severity() string    { return "high" }

func (r *SPOFRule) Detect(snapshot *graph.GraphSnapshot) []Finding {
	var findings []Finding

	for key, ref := range snapshot.Nodes {
		// Canonical SPOF gate (see internal/graph/spof.go): replicas<=1, no
		// HPA, has dependents, never a DaemonSet. This rule used to also
		// allow DaemonSets through its own kind switch — a single-replica
		// DaemonSet isn't a real SPOF (every node runs its own pod), so
		// that was a false positive the canonical rule now prevents.
		if !snapshot.IsSPOF(key) {
			continue
		}
		// Only Deployment/StatefulSet/DaemonSet are workload types this
		// rule proposes a replica-count patch for (Service/Job/CronJob
		// etc. can also satisfy IsSPOF but don't take a `replicas` patch
		// the same way).
		switch ref.Kind {
		case "Deployment", "StatefulSet":
			// eligible
		default:
			continue
		}

		replicas := snapshot.NodeReplicas[key]

		// fan-in is a severity *gate* on top of the canonical SPOF
		// definition, not part of the SPOF definition itself — this rule
		// intentionally only nags about SPOFs with meaningful fan-in.
		fanIn := len(snapshot.Reverse[key])
		if fanIn <= 2 {
			continue
		}

		severity := "medium"
		if fanIn > 5 {
			severity = "high"
		}

		findings = append(findings, Finding{
			RuleID:          r.ID(),
			Severity:        severity,
			TargetKind:      ref.Kind,
			TargetNamespace: ref.Namespace,
			TargetName:      ref.Name,
			Description:     fmt.Sprintf("%s/%s has %d replica(s), no HPA, and %d dependents — single point of failure", ref.Kind, ref.Name, replicas, fanIn),
			ActionType:      "scale",
			ProposedPatch: map[string]interface{}{
				"apiVersion": "apps/v1",
				"kind":       ref.Kind,
				"metadata": map[string]interface{}{
					"name":      ref.Name,
					"namespace": ref.Namespace,
				},
				"spec": map[string]interface{}{
					"replicas": 2,
				},
			},
		})
	}

	return findings
}
