package graph

import (
	"fmt"
	"time"

	"github.com/kubilitics/kubilitics-backend/internal/models"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	storagev1 "k8s.io/api/storage/v1"
)

// ClusterResources holds all fetched resources from informer caches.
type ClusterResources struct {
	Pods            []corev1.Pod
	Deployments     []appsv1.Deployment
	ReplicaSets     []appsv1.ReplicaSet
	StatefulSets    []appsv1.StatefulSet
	DaemonSets      []appsv1.DaemonSet
	Jobs            []batchv1.Job
	CronJobs        []batchv1.CronJob
	Services        []corev1.Service
	ConfigMaps      []corev1.ConfigMap
	Secrets         []corev1.Secret
	ServiceAccounts []corev1.ServiceAccount
	Ingresses       []networkingv1.Ingress
	NetworkPolicies []networkingv1.NetworkPolicy
	PVCs            []corev1.PersistentVolumeClaim
	PVs             []corev1.PersistentVolume
	StorageClasses  []storagev1.StorageClass
	// K8sNodes is named to avoid confusion with GraphSnapshot.Nodes in
	// this same package — that's the map of graph vertices, this is the
	// raw collected Kubernetes Node objects.
	K8sNodes  []corev1.Node
	HPAs      []autoscalingv1.HorizontalPodAutoscaler
	PDBs      []policyv1.PodDisruptionBudget
	Endpoints []corev1.Endpoints //nolint:staticcheck // TODO: migrate to EndpointSlice (same as topology/v2)
}

// BuildSnapshot constructs a complete GraphSnapshot from cluster resources.
// It runs all inference functions, registers every resource as a node,
// computes PageRank and criticality scores, and returns the immutable snapshot.
func BuildSnapshot(res *ClusterResources, hasIstio bool, virtualServices, destinationRules []map[string]interface{}) *GraphSnapshot {
	if res == nil {
		res = &ClusterResources{}
	}
	start := time.Now()

	nodes := make(map[string]models.ResourceRef)
	forward := make(map[string]map[string]bool)
	reverse := make(map[string]map[string]bool)
	var edges []models.BlastDependencyEdge

	// --- Step 1: Run all inference functions to build edges ---

	// Owner references: Pod -> Deployment/StatefulSet/DaemonSet/Job
	podOwners := inferOwnerRefDeps(nodes, forward, reverse, &edges,
		res.Pods, res.Deployments, res.StatefulSets, res.DaemonSets)

	// Service selector -> Pod/owner
	inferSelectorDeps(nodes, forward, reverse, &edges,
		res.Services, res.Pods, podOwners)

	// Ingress -> Service
	inferIngressDeps(nodes, forward, reverse, &edges, res.Ingresses)

	// Pod -> ConfigMap/Secret/PVC (volumes, projected volumes, env, envFrom, imagePullSecrets)
	inferConfigDeps(nodes, forward, reverse, &edges, res.Pods, res.ConfigMaps, res.Secrets, res.PVCs)

	// PVC -> PV, PVC/PV -> StorageClass
	inferStorageDeps(nodes, forward, reverse, &edges, res.PVCs, res.PVs)

	// NetworkPolicy -> Pod (spec.podSelector)
	inferNetworkPolicyDeps(nodes, forward, reverse, &edges, res.NetworkPolicies, res.Pods)

	// Pod -> Node (scheduling)
	inferNodeSchedulingDeps(nodes, forward, reverse, &edges, res.Pods, res.K8sNodes)

	// Build PodOwners: pod key → ultimate workload owner key
	// Resolves RS → Deployment chain via the reverse adjacency
	podOwnersMap := make(map[string]string)
	for podKey, ownerRef := range podOwners {
		ownerKey := refKey(ownerRef)
		// If owner is a ReplicaSet, check if it's owned by a Deployment
		if ownerRef.Kind == "ReplicaSet" {
			for grandOwnerKey := range reverse[ownerKey] {
				grandOwner := nodes[grandOwnerKey]
				if grandOwner.Kind == "Deployment" {
					podOwnersMap[podKey] = grandOwnerKey
					break
				}
			}
			if _, resolved := podOwnersMap[podKey]; !resolved {
				podOwnersMap[podKey] = ownerKey // RS with no Deployment parent
			}
		} else {
			podOwnersMap[podKey] = ownerKey
		}
	}

	// --- Step 2: Register ALL resources as first-class nodes (even without edges) ---

	namespaces := make(map[string]bool)

	registerNode := func(kind, namespace, name string) {
		ref := models.ResourceRef{Kind: kind, Namespace: namespace, Name: name}
		nodes[refKey(ref)] = ref
		if namespace != "" {
			namespaces[namespace] = true
		}
	}

	for _, p := range res.Pods {
		registerNode("Pod", p.Namespace, p.Name)
	}

	// Build PodNodes: podKey -> nodeName (from pod.Spec.NodeName)
	podNodes := make(map[string]string)
	for _, p := range res.Pods {
		if p.Spec.NodeName != "" {
			podKey := fmt.Sprintf("Pod/%s/%s", p.Namespace, p.Name)
			podNodes[podKey] = p.Spec.NodeName
		}
	}
	for _, d := range res.Deployments {
		registerNode("Deployment", d.Namespace, d.Name)
	}
	for _, ss := range res.StatefulSets {
		registerNode("StatefulSet", ss.Namespace, ss.Name)
	}
	for _, ds := range res.DaemonSets {
		registerNode("DaemonSet", ds.Namespace, ds.Name)
	}
	for _, j := range res.Jobs {
		registerNode("Job", j.Namespace, j.Name)
	}
	for _, cj := range res.CronJobs {
		registerNode("CronJob", cj.Namespace, cj.Name)
	}
	for _, svc := range res.Services {
		registerNode("Service", svc.Namespace, svc.Name)
	}
	for _, cm := range res.ConfigMaps {
		registerNode("ConfigMap", cm.Namespace, cm.Name)
	}
	for _, s := range res.Secrets {
		registerNode("Secret", s.Namespace, s.Name)
	}
	for _, sa := range res.ServiceAccounts {
		registerNode("ServiceAccount", sa.Namespace, sa.Name)
	}
	for _, ing := range res.Ingresses {
		registerNode("Ingress", ing.Namespace, ing.Name)
	}
	for _, np := range res.NetworkPolicies {
		registerNode("NetworkPolicy", np.Namespace, np.Name)
	}
	for _, pvc := range res.PVCs {
		registerNode("PersistentVolumeClaim", pvc.Namespace, pvc.Name)
	}
	for _, pv := range res.PVs {
		registerNode("PersistentVolume", "", pv.Name)
	}
	for _, sc := range res.StorageClasses {
		registerNode("StorageClass", "", sc.Name)
	}
	for _, n := range res.K8sNodes {
		registerNode("Node", "", n.Name)
	}

	// Also collect namespaces from nodes registered by inference
	for _, ref := range nodes {
		if ref.Namespace != "" {
			namespaces[ref.Namespace] = true
		}
	}

	// --- Step 4: Build HPA targets, PDB targets, ingress host map ---

	hpaTargets := buildHPATargets(res.HPAs)
	hpaMaxReplicas := buildHPAMaxReplicas(res.HPAs)
	pdbTargets := buildPDBTargets(res.PDBs, res.Pods, podOwners)
	ingressHostMap := buildIngressHostMap(res.Ingresses)

	// --- Step 4b: Compute betweenness centrality + articulation points
	// once for the whole graph, sharing the same undirected adjacency ---
	// Betweenness (see betweenness.go) is the structural-exposure signal
	// used below when no OTel trace data is available for a node.
	// Articulation points (see articulation.go) are the topological-SPOF
	// signal IsSPOF (spof.go) combines with the capacity-based check.
	nodeSet := make(map[string]struct{}, len(nodes))
	for key := range nodes {
		nodeSet[key] = struct{}{}
	}
	undirectedAdj := buildUndirectedAdjacency(forward, reverse)
	nodeBetweenness := computeBetweennessCentrality(nodeSet, undirectedAdj)
	nodeArticulationPoint := computeArticulationPoints(nodeSet, undirectedAdj)

	// --- Step 5: For each node, compute criticality and risks ---

	nodeScores := make(map[string]float64, len(nodes))
	nodeRisks := make(map[string][]models.RiskIndicator, len(nodes))
	nodeReplicas := make(map[string]int, len(nodes))
	nodeHasHPA := make(map[string]bool, len(nodes))
	nodeHasPDB := make(map[string]bool, len(nodes))
	nodeIngress := make(map[string][]string, len(nodes))
	nodeMaxReplicas := make(map[string]int32, len(nodes))

	for key, ref := range nodes {
		fanIn := len(reverse[key])
		hasHPA := hpaTargets[key]
		hasPDB := pdbTargets[key]
		ingressHosts := ingressHostMap[key]
		replicas := getReplicaCountFromResources(res, ref.Kind, ref.Name, ref.Namespace)

		// Resolve Pod metadata up to its owning workload — a bare Pod's
		// own replica/HPA/PDB signals are meaningless (those bind to the
		// owning Deployment/StatefulSet/DaemonSet, never to one Pod), the
		// same resolution computeSingleResourceBlast already does for the
		// single-resource detail path. Without this, every pod with any
		// dependent was scored/flagged SPOF via the canonical
		// NodeScores/IsSPOF path regardless of its owner's real replica
		// count — confirmed live against a kind cluster (coredns pods
		// flagged SPOF despite the coredns Deployment having replicas=2;
		// DaemonSet-owned pods flagged despite the DaemonSet-kind
		// exclusion correctly protecting the DaemonSet object itself).
		// Looked up from podOwnersMap/the raw resource lists rather than
		// the nodeReplicas/nodeHasHPA/nodeHasPDB maps this same loop is
		// still populating, since map iteration order is unspecified and
		// an owner's entry may not exist yet when its Pod is visited.
		// podOwnersMap is keyed by "namespace/name" (no Kind prefix),
		// unlike `key` here which is the full "Kind/Namespace/Name"
		// refKey format — this mismatch caused the lookup to silently
		// miss on every pod when first attempted (and below, for
		// hasController).
		podShortKey := ref.Namespace + "/" + ref.Name
		// excludeKind feeds ScoreNode's SPOF-exclusion check: a Pod owned
		// by a DaemonSet must exclude using the DaemonSet's kind, not
		// "Pod" (which never matches) — confirmed live against a kind
		// cluster (kindnet/kube-proxy pods still flagged SPOF without
		// this, even after the replicas/hasHPA resolution above).
		excludeKind := ref.Kind
		if ref.Kind == "Pod" {
			if ownerKey, ok := podOwnersMap[podShortKey]; ok {
				if ownerRef, ok := nodes[ownerKey]; ok {
					if r := getReplicaCountFromResources(res, ownerRef.Kind, ownerRef.Name, ownerRef.Namespace); r > 0 {
						replicas = r
					}
					excludeKind = ownerRef.Kind
				}
				if hpaTargets[ownerKey] {
					hasHPA = true
				}
				if pdbTargets[ownerKey] {
					hasPDB = true
				}
			}
		}

		// Resolve a Service's resilience from its backing workload(s) —
		// a bare Service object has no replicas/HPA/PDB of its own, those
		// bind to the workload it selects (via the Service->owner
		// "selects" edge inferSelectorDeps already adds, forward[key]).
		// Without this, every Service scored a flat 100 resilience
		// regardless of its backing Deployment's real posture — see
		// docs/ai/KNOWN-ISSUES.md. Resolved from the raw resource lists
		// and hpaTargets/pdbTargets (not nodeReplicas/nodeHasHPA, which
		// this same loop is still populating — same map-iteration-order
		// hazard the Pod-owner resolution above already documents).
		// Multiple backing workloads (unusual but legal): take the
		// WORST (lowest replica count) as representative, the same
		// worst-case-dominates principle used throughout this program —
		// a Service must not look falsely healthy by averaging across
		// one fragile and one robust backing workload.
		if ref.Kind == "Service" {
			bestReplicas := -1
			for targetKey := range forward[key] {
				targetRef, ok := nodes[targetKey]
				if !ok {
					continue
				}
				var targetReplicas int
				switch targetRef.Kind {
				case "Deployment", "StatefulSet", "DaemonSet":
					targetReplicas = getReplicaCountFromResources(res, targetRef.Kind, targetRef.Name, targetRef.Namespace)
				case "Pod":
					targetReplicas = 1 // a bare, unowned Pod the Service selects directly
				default:
					continue
				}
				if bestReplicas == -1 || targetReplicas < bestReplicas {
					bestReplicas = targetReplicas
					replicas = targetReplicas
					hasHPA = hpaTargets[targetKey]
					hasPDB = pdbTargets[targetKey]
				}
			}
		}

		// Capacity ceiling for cascade.go: the owner's (or, for
		// non-Pod kinds, this node's own) HPA MaxReplicas when one
		// exists, otherwise the current replica count — no autoscaler
		// means no headroom to redistribute load into.
		maxReplicasKey := key
		if ref.Kind == "Pod" {
			if ownerKey, ok := podOwnersMap[podShortKey]; ok {
				maxReplicasKey = ownerKey
			}
		}
		maxReplicas := int32(replicas)
		if hpaMax, ok := hpaMaxReplicas[maxReplicasKey]; ok {
			maxReplicas = hpaMax
		}

		// Determine if data store: StatefulSets or workloads with PVCs
		isDataStore := ref.Kind == "StatefulSet"
		if !isDataStore {
			for _, pvc := range res.PVCs {
				if pvc.Namespace != ref.Namespace {
					continue
				}
				for _, owner := range pvc.OwnerReferences {
					if owner.Kind == ref.Kind && owner.Name == ref.Name {
						isDataStore = true
						break
					}
				}
				if isDataStore {
					break
				}
			}
		}

		// Count cross-namespace dependents via BFS on reverse adjacency
		affected := bfsWalk(reverse, key)
		nsSet := make(map[string]bool)
		for aKey := range affected {
			if aRef, ok := nodes[aKey]; ok {
				nsSet[aRef.Namespace] = true
			}
		}
		crossNsCount := len(nsSet)

		isIngressExposed := len(ingressHosts) > 0
		hasController := ref.Kind != "Pod" || podOwnersMap[podShortKey] != ""

		// Canonical criticality score + risk indicators — see ScoreNode's
		// doc comment in scoring_v2.go for why Impact here is a cheap BFS
		// approximation rather than the full classifyImpact() computation
		// the single-resource blast-radius detail endpoint uses.
		score, risks := ScoreNode(NodeScoreInput{
			Key: key, Kind: ref.Kind, ExcludeKind: excludeKind, Replicas: replicas, HasHPA: hasHPA, HasPDB: hasPDB,
			HasController: hasController, IsIngressExposed: isIngressExposed, IngressHosts: ingressHosts,
			IsDataStore: isDataStore, CrossNsCount: crossNsCount, FanIn: fanIn, Betweenness: nodeBetweenness[key],
			MaxReplicas: maxReplicas, Forward: forward, Reverse: reverse,
		})

		nodeScores[key] = score
		nodeRisks[key] = risks
		nodeReplicas[key] = replicas
		nodeHasHPA[key] = hasHPA
		nodeHasPDB[key] = hasPDB
		nodeMaxReplicas[key] = maxReplicas
		if len(ingressHosts) > 0 {
			nodeIngress[key] = ingressHosts
		}
	}

	// --- Step 5b: Build Service -> ready endpoints map ---
	serviceEndpoints := make(map[string][]corev1.EndpointAddress)
	for _, ep := range res.Endpoints {
		svcKey := fmt.Sprintf("Service/%s/%s", ep.Namespace, ep.Name)
		for _, subset := range ep.Subsets {
			serviceEndpoints[svcKey] = append(serviceEndpoints[svcKey], subset.Addresses...)
		}
	}

	// --- Step 5c: Build Service -> representative pod labels map ---
	// Index pods by (namespace, name) once — O(pods) — instead of a linear
	// scan of res.Pods per endpoint address, which was O(endpointAddresses *
	// pods): at cluster scale this is close to O(n²) in practice, since most
	// pods sit behind exactly one service's endpoint list.
	type podKey struct{ namespace, name string }
	podByKey := make(map[podKey]*corev1.Pod, len(res.Pods))
	for i := range res.Pods {
		p := &res.Pods[i]
		podByKey[podKey{namespace: p.Namespace, name: p.Name}] = p
	}
	servicePodLabels := make(map[string]map[string]string)
	for _, ep := range res.Endpoints {
		svcKey := fmt.Sprintf("Service/%s/%s", ep.Namespace, ep.Name)
		for _, subset := range ep.Subsets {
			for _, addr := range subset.Addresses {
				if addr.TargetRef != nil && addr.TargetRef.Kind == "Pod" {
					if pod, ok := podByKey[podKey{namespace: addr.TargetRef.Namespace, name: addr.TargetRef.Name}]; ok {
						servicePodLabels[svcKey] = pod.Labels
						break
					}
				}
			}
			if servicePodLabels[svcKey] != nil {
				break
			}
		}
	}

	// --- Step 5d: Precompute the edge-type lookup index for edgeType() ---
	// First-wins on duplicate (from,to) pairs, matching the linear scan's
	// original behavior (it returned on the first matching edge found).
	edgeTypeByPair := make(map[string]string, len(edges))
	for _, e := range edges {
		key := refKey(e.Source) + "->" + refKey(e.Target)
		if _, exists := edgeTypeByPair[key]; !exists {
			edgeTypeByPair[key] = e.Type
		}
	}

	// --- Step 6: Count total workloads ---

	totalWorkloads := len(res.Deployments) + len(res.StatefulSets) + len(res.DaemonSets) +
		len(res.Services) + len(res.Jobs) + len(res.CronJobs)

	// --- Step 7: Build and return GraphSnapshot ---

	return &GraphSnapshot{
		Nodes:   nodes,
		Forward: forward,
		Reverse: reverse,
		Edges:   edges,

		NodeScores:            nodeScores,
		NodeRisks:             nodeRisks,
		NodeReplicas:          nodeReplicas,
		NodeHasHPA:            nodeHasHPA,
		NodeHasPDB:            nodeHasPDB,
		NodeIngress:           nodeIngress,
		NodeBetweenness:       nodeBetweenness,
		NodeMaxReplicas:       nodeMaxReplicas,
		NodeArticulationPoint: nodeArticulationPoint,

		PodNodes:         podNodes,
		PodOwners:        podOwnersMap,
		ServiceEndpoints: serviceEndpoints,
		ServicePodLabels: servicePodLabels,
		PDBs:             res.PDBs,

		TotalWorkloads: totalWorkloads,
		BuiltAt:        time.Now().UnixMilli(),
		BuildDuration:  time.Since(start),
		Namespaces:     namespaces,

		edgeTypeByPair: edgeTypeByPair,
	}
}

// getReplicaCountFromResources returns the desired replica count for a workload
// by inspecting the ClusterResources. Returns 0 for non-workload kinds.
func getReplicaCountFromResources(res *ClusterResources, kind, name, namespace string) int {
	switch kind {
	case "Deployment":
		for _, d := range res.Deployments {
			if d.Name == name && d.Namespace == namespace {
				if d.Spec.Replicas != nil {
					return int(*d.Spec.Replicas)
				}
				return 1 // default
			}
		}
	case "StatefulSet":
		for _, ss := range res.StatefulSets {
			if ss.Name == name && ss.Namespace == namespace {
				if ss.Spec.Replicas != nil {
					return int(*ss.Spec.Replicas)
				}
				return 1
			}
		}
	case "DaemonSet":
		for _, ds := range res.DaemonSets {
			if ds.Name == name && ds.Namespace == namespace {
				return int(ds.Status.DesiredNumberScheduled)
			}
		}
	case "ReplicaSet":
		for _, rs := range res.ReplicaSets {
			if rs.Name == name && rs.Namespace == namespace {
				if rs.Spec.Replicas != nil {
					return int(*rs.Spec.Replicas)
				}
				return 1
			}
		}
	}
	return 0
}
