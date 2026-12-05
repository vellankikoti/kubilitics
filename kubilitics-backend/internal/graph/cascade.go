package graph

import (
	"fmt"
	"math"

	"github.com/kubilitics/kubilitics-backend/internal/models"
)

// cascadeOverloadThreshold is the load-increase factor (originalReplicas /
// survivingReplicas) above which a workload is considered genuinely
// overloaded rather than just running warm. 1.2 (20% headroom) is a stated
// assumption, not derived from telemetry we don't have: real deployments
// typically run with some burst capacity below their configured replica
// count's exact limit, so losing a small fraction of replicas (e.g. 1 of
// 10) shouldn't itself be reported as a cascading failure. This number is
// the one place that assumption lives — change it here, not by re-deriving
// the formula at each call site.
const cascadeOverloadThreshold = 1.2

// SimulateCascade implements a load-redistribution cascading-failure model
// (the Motter–Lai model, standard in critical-infrastructure/power-grid
// cascading-failure research) on top of the existing deterministic BFS
// reachability: it distinguishes resources that are merely reachable from a
// failure from ones that will actually fail too, because the load
// redistributed onto their surviving capacity exceeds what they (or their
// autoscaler, up to its configured ceiling) can absorb.
//
// Model (see docs/ai/KNOWN-ISSUES.md and the plan this shipped from for the
// full write-up):
//  1. Wave 0: the resources the failure mode directly removes (reused from
//     computeLostPods — one definition of "what's initially lost," not two).
//  2. Wave 1: for each workload that lost SOME but not all of its own
//     replicas this wave, compute the post-redistribution load factor and
//     check it against capacity (current HPA ceiling, or the current
//     replica count when there's no autoscoder — no headroom to add
//     capacity). Only workloads that exceed cascadeOverloadThreshold AND
//     have no more autoscaling room are marked cascade-failed; a workload
//     that survives its own capacity check stops the cascade right there —
//     the precise difference from plain BFS, which would mark everything
//     downstream of it as "affected" regardless.
//  3. Waves 2+: a cascade-failed resource's own dependents are treated as
//     losing their only path to that dependency entirely (we don't model
//     redundant/alternate providers), so they cascade-fail too and
//     propagate further — the same reachability semantics the pre-existing
//     BFS already uses, now scoped to only resources that actually failed.
//
// snap must be fully built (BuildSnapshot) with NodeReplicas/NodeHasHPA/
// NodeMaxReplicas populated. Returns nil if snap or target data is missing
// essential fields (defensive — callers should always have a built
// snapshot, but this must never panic on a partially-constructed one).
func SimulateCascade(snap *GraphSnapshot, target models.ResourceRef, failureMode string) *models.CascadeAnalysis {
	if snap == nil {
		return nil
	}

	lostPods := computeLostPods(snap, target, failureMode)
	cascadeFailed := make(map[string]bool, len(lostPods)+1)
	var waves []models.CascadeWave

	// --- Wave 0: directly lost resources ---
	wave0 := make([]models.CascadeResource, 0, len(lostPods)+1)
	for podKey := range lostPods {
		cascadeFailed[podKey] = true
		wave0 = append(wave0, models.CascadeResource{Resource: snap.Nodes[podKey], LoadFactor: 1, CapacityExceeded: false})
	}
	targetKey := refKey(target)
	if _, ok := snap.Nodes[targetKey]; ok && !cascadeFailed[targetKey] {
		cascadeFailed[targetKey] = true
		wave0 = append(wave0, models.CascadeResource{Resource: target, LoadFactor: 1, CapacityExceeded: false})
	}
	waves = append(waves, models.CascadeWave{Depth: 0, Trigger: "initial-failure", Resources: wave0})

	// --- Wave 1: per-workload capacity check ---
	// Group lost pods by owning workload to find how many replicas each
	// workload loses this wave (partial loss — the whole-workload-gone
	// case, e.g. workload-deletion's own target, is already captured in
	// wave 0 above and skipped here via the cascadeFailed guard).
	workloadPodLoss := make(map[string]int)
	for podKey := range lostPods {
		if ownerKey, ok := snap.resolvePodOwnerKey(podKey); ok {
			workloadPodLoss[ownerKey]++
		}
	}
	var wave1 []models.CascadeResource
	for ownerKey, lost := range workloadPodLoss {
		if cascadeFailed[ownerKey] {
			continue // already fully gone (e.g. it's the direct target)
		}
		originalReplicas := snap.NodeReplicas[ownerKey]
		if originalReplicas <= 0 {
			continue // not a replica-bearing workload (or no data) — nothing to redistribute
		}
		survivingReplicas := originalReplicas - lost

		var loadFactor float64
		if survivingReplicas > 0 {
			loadFactor = float64(originalReplicas) / float64(survivingReplicas)
		} else {
			loadFactor = math.Inf(1)
		}

		hasHPA := snap.NodeHasHPA[ownerKey]
		maxReplicas := int(snap.NodeMaxReplicas[ownerKey])
		// Capacity exceeded if: all replicas gone, OR load increased
		// meaningfully AND there's no more autoscaling room (no HPA, or
		// already at/above its configured ceiling).
		capacityExceeded := survivingReplicas <= 0 ||
			(loadFactor > cascadeOverloadThreshold && (!hasHPA || survivingReplicas >= maxReplicas))

		if capacityExceeded {
			cascadeFailed[ownerKey] = true
		}
		wave1 = append(wave1, models.CascadeResource{
			Resource: snap.Nodes[ownerKey], LoadFactor: loadFactor, CapacityExceeded: capacityExceeded,
		})
	}
	if len(wave1) > 0 {
		waves = append(waves, models.CascadeWave{Depth: 1, Trigger: "capacity-exceeded", Resources: wave1})
	}

	// --- Waves 2+: propagate from cascade-failed resources to their
	// dependents, scoped only to resources that actually failed (not
	// everything merely reachable). ---
	frontier := make(map[string]bool, len(cascadeFailed))
	for k := range cascadeFailed {
		frontier[k] = true
	}
	depth := 2
	maxIterations := len(snap.Nodes) + 1 // cycle/safety guard
	for iter := 0; iter < maxIterations && len(frontier) > 0; iter++ {
		nextFrontier := make(map[string]bool)
		var nextWave []models.CascadeResource
		for failedKey := range frontier {
			for depKey := range snap.Reverse[failedKey] {
				if cascadeFailed[depKey] {
					continue
				}
				cascadeFailed[depKey] = true
				nextFrontier[depKey] = true
				nextWave = append(nextWave, models.CascadeResource{
					Resource: snap.Nodes[depKey], LoadFactor: 0, CapacityExceeded: true,
				})
			}
		}
		if len(nextFrontier) == 0 {
			break
		}
		waves = append(waves, models.CascadeWave{Depth: depth, Trigger: "capacity-exceeded", Resources: nextWave})
		frontier = nextFrontier
		depth++
	}

	initialCount := len(lostPods)
	if _, ok := snap.Nodes[targetKey]; ok {
		initialCount++
	}
	triggered := len(cascadeFailed) > initialCount
	maxDepth := waves[len(waves)-1].Depth

	return &models.CascadeAnalysis{
		Triggered:   triggered,
		MaxDepth:    maxDepth,
		Waves:       waves,
		Explanation: buildCascadeExplanation(triggered, len(cascadeFailed), initialCount),
	}
}

func buildCascadeExplanation(triggered bool, totalFailed, initialCount int) string {
	if !triggered {
		return fmt.Sprintf("Contained: %d resource(s) directly affected; no secondary failures from capacity exhaustion.", initialCount)
	}
	secondary := totalFailed - initialCount
	return fmt.Sprintf(
		"Cascading: %d resource(s) directly affected, triggering %d additional failure(s) from redistributed load exceeding capacity.",
		initialCount, secondary,
	)
}
