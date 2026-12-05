package graph

import (
	"fmt"

	"github.com/kubilitics/kubilitics-backend/internal/models"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// addEdge adds a directed dependency edge with deduplication.
// It registers both source and target in the nodes map, maintains forward/reverse
// adjacency maps, and appends to the edges slice.
func addEdge(
	nodes map[string]models.ResourceRef,
	forward map[string]map[string]bool,
	reverse map[string]map[string]bool,
	edges *[]models.BlastDependencyEdge,
	source, target models.ResourceRef,
	edgeType, detail string,
) {
	srcKey := refKey(source)
	tgtKey := refKey(target)

	// Register nodes
	nodes[srcKey] = source
	nodes[tgtKey] = target

	// Initialise adjacency sets if needed
	if forward[srcKey] == nil {
		forward[srcKey] = make(map[string]bool)
	}
	if reverse[tgtKey] == nil {
		reverse[tgtKey] = make(map[string]bool)
	}

	// Deduplicate: skip if edge already recorded
	if forward[srcKey][tgtKey] {
		return
	}

	forward[srcKey][tgtKey] = true
	reverse[tgtKey][srcKey] = true

	*edges = append(*edges, models.BlastDependencyEdge{
		Source: source,
		Target: target,
		Type:   edgeType,
		Detail: detail,
	})
}

// inferOwnerRefDeps maps Pods to their owning workloads (Deployment via ReplicaSet,
// StatefulSet, DaemonSet, Job). Returns podOwners: "namespace/podName" -> owner ResourceRef.
func inferOwnerRefDeps(
	nodes map[string]models.ResourceRef,
	forward map[string]map[string]bool,
	reverse map[string]map[string]bool,
	edges *[]models.BlastDependencyEdge,
	pods []corev1.Pod,
	deployments []appsv1.Deployment,
	statefulsets []appsv1.StatefulSet,
	daemonsets []appsv1.DaemonSet,
) map[string]models.ResourceRef {
	podOwners := make(map[string]models.ResourceRef)

	// Build a map of ReplicaSet names -> owning Deployment for indirect ownership.
	// We detect this by matching Deployment selector to Pod labels, then checking
	// if the Pod's ownerRef is a ReplicaSet whose name starts with the Deployment name.
	// A simpler approach: build deploy selector -> deploy ref, then match pods.

	// Index deployments by namespace/selector for matching
	type deployInfo struct {
		ref      models.ResourceRef
		selector labels.Selector
	}
	deploysByNS := make(map[string][]deployInfo)
	for _, d := range deployments {
		if d.Spec.Selector == nil {
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
		if err != nil {
			continue
		}
		ref := models.ResourceRef{Kind: "Deployment", Namespace: d.Namespace, Name: d.Name}
		deploysByNS[d.Namespace] = append(deploysByNS[d.Namespace], deployInfo{ref: ref, selector: sel})
	}

	// Index StatefulSets by namespace
	type ssInfo struct {
		ref      models.ResourceRef
		selector labels.Selector
	}
	ssByNS := make(map[string][]ssInfo)
	for _, ss := range statefulsets {
		if ss.Spec.Selector == nil {
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(ss.Spec.Selector)
		if err != nil {
			continue
		}
		ref := models.ResourceRef{Kind: "StatefulSet", Namespace: ss.Namespace, Name: ss.Name}
		ssByNS[ss.Namespace] = append(ssByNS[ss.Namespace], ssInfo{ref: ref, selector: sel})
	}

	// Index DaemonSets by namespace
	type dsInfo struct {
		ref      models.ResourceRef
		selector labels.Selector
	}
	dsByNS := make(map[string][]dsInfo)
	for _, ds := range daemonsets {
		if ds.Spec.Selector == nil {
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(ds.Spec.Selector)
		if err != nil {
			continue
		}
		ref := models.ResourceRef{Kind: "DaemonSet", Namespace: ds.Namespace, Name: ds.Name}
		dsByNS[ds.Namespace] = append(dsByNS[ds.Namespace], dsInfo{ref: ref, selector: sel})
	}

	for i := range pods {
		pod := &pods[i]
		podRef := models.ResourceRef{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name}
		podLabels := labels.Set(pod.Labels)
		podKey := pod.Namespace + "/" + pod.Name

		var owner *models.ResourceRef

		// Check ownerReferences first
		for _, ownerRef := range pod.OwnerReferences {
			switch ownerRef.Kind {
			case "ReplicaSet":
				// Find the Deployment that owns this ReplicaSet by matching selectors
				for _, di := range deploysByNS[pod.Namespace] {
					if di.selector.Matches(podLabels) {
						ref := di.ref
						owner = &ref
						break
					}
				}
			case "StatefulSet":
				ref := models.ResourceRef{Kind: "StatefulSet", Namespace: pod.Namespace, Name: ownerRef.Name}
				owner = &ref
			case "DaemonSet":
				ref := models.ResourceRef{Kind: "DaemonSet", Namespace: pod.Namespace, Name: ownerRef.Name}
				owner = &ref
			case "Job":
				ref := models.ResourceRef{Kind: "Job", Namespace: pod.Namespace, Name: ownerRef.Name}
				owner = &ref
			}
			if owner != nil {
				break
			}
		}

		// Fallback: if no ownerRef matched, try selector matching
		if owner == nil {
			for _, di := range deploysByNS[pod.Namespace] {
				if di.selector.Matches(podLabels) {
					ref := di.ref
					owner = &ref
					break
				}
			}
		}
		if owner == nil {
			for _, si := range ssByNS[pod.Namespace] {
				if si.selector.Matches(podLabels) {
					ref := si.ref
					owner = &ref
					break
				}
			}
		}
		if owner == nil {
			for _, di := range dsByNS[pod.Namespace] {
				if di.selector.Matches(podLabels) {
					ref := di.ref
					owner = &ref
					break
				}
			}
		}

		if owner != nil {
			addEdge(nodes, forward, reverse, edges, *owner, podRef, "owns", fmt.Sprintf("%s/%s owns Pod/%s", owner.Kind, owner.Name, pod.Name))
			podOwners[podKey] = *owner
		}
	}

	return podOwners
}

// inferSelectorDeps links Services to Pods (and their owners) via label selectors.
func inferSelectorDeps(
	nodes map[string]models.ResourceRef,
	forward map[string]map[string]bool,
	reverse map[string]map[string]bool,
	edges *[]models.BlastDependencyEdge,
	services []corev1.Service,
	pods []corev1.Pod,
	podOwners map[string]models.ResourceRef,
) {
	for i := range services {
		svc := &services[i]
		if len(svc.Spec.Selector) == 0 {
			continue
		}
		svcRef := models.ResourceRef{Kind: "Service", Namespace: svc.Namespace, Name: svc.Name}
		sel := labels.SelectorFromSet(labels.Set(svc.Spec.Selector))

		linkedOwners := make(map[string]bool)
		for j := range pods {
			pod := &pods[j]
			if pod.Namespace != svc.Namespace {
				continue
			}
			if !sel.Matches(labels.Set(pod.Labels)) {
				continue
			}

			// Link to owner workload if known, otherwise to the pod
			podKey := pod.Namespace + "/" + pod.Name
			if owner, ok := podOwners[podKey]; ok {
				ownerKey := refKey(owner)
				if !linkedOwners[ownerKey] {
					linkedOwners[ownerKey] = true
					addEdge(nodes, forward, reverse, edges, svcRef, owner, "selects",
						fmt.Sprintf("Service/%s selects %s/%s", svc.Name, owner.Kind, owner.Name))
				}
			} else {
				podRef := models.ResourceRef{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name}
				addEdge(nodes, forward, reverse, edges, svcRef, podRef, "selects",
					fmt.Sprintf("Service/%s selects Pod/%s", svc.Name, pod.Name))
			}
		}
	}
}

// inferIngressDeps links Ingress rules to backend Services.
func inferIngressDeps(
	nodes map[string]models.ResourceRef,
	forward map[string]map[string]bool,
	reverse map[string]map[string]bool,
	edges *[]models.BlastDependencyEdge,
	ingresses []networkingv1.Ingress,
) {
	for i := range ingresses {
		ing := &ingresses[i]
		ingRef := models.ResourceRef{Kind: "Ingress", Namespace: ing.Namespace, Name: ing.Name}

		// Default backend
		if ing.Spec.DefaultBackend != nil && ing.Spec.DefaultBackend.Service != nil {
			svcRef := models.ResourceRef{Kind: "Service", Namespace: ing.Namespace, Name: ing.Spec.DefaultBackend.Service.Name}
			addEdge(nodes, forward, reverse, edges, ingRef, svcRef, "routes",
				fmt.Sprintf("Ingress/%s default backend -> Service/%s", ing.Name, svcRef.Name))
		}

		for _, rule := range ing.Spec.Rules {
			if rule.HTTP == nil {
				continue
			}
			for _, path := range rule.HTTP.Paths {
				if path.Backend.Service == nil {
					continue
				}
				svcRef := models.ResourceRef{Kind: "Service", Namespace: ing.Namespace, Name: path.Backend.Service.Name}
				detail := fmt.Sprintf("Ingress/%s %s%s -> Service/%s", ing.Name, rule.Host, path.Path, svcRef.Name)
				addEdge(nodes, forward, reverse, edges, ingRef, svcRef, "routes", detail)
			}
		}
	}
}

// inferConfigDeps links Pods to the ConfigMaps/Secrets they actually
// reference (volumes, projected volumes, env, envFrom, imagePullSecrets),
// and Pods to the PVCs they mount. Edges are only emitted when the target
// genuinely exists in the collected resources — a reference to a missing
// ConfigMap/Secret/PVC creates no phantom node, per the Intelligence
// Phase 2 design (see docs/ai/KNOWN-ISSUES.md). This mirrors the
// already-correct field-level logic in
// internal/topology/v2/relationships/{volume_mount,projected_volume,
// env_ref}.go — written for a different consumer (incompatible node/edge
// types), so the Pod-spec parsing is intentionally duplicated here rather
// than imported, not reinvented from scratch.
func inferConfigDeps(
	nodes map[string]models.ResourceRef,
	forward map[string]map[string]bool,
	reverse map[string]map[string]bool,
	edges *[]models.BlastDependencyEdge,
	pods []corev1.Pod,
	configMaps []corev1.ConfigMap,
	secrets []corev1.Secret,
	pvcs []corev1.PersistentVolumeClaim,
) {
	type nsName struct{ namespace, name string }
	cmExists := make(map[nsName]bool, len(configMaps))
	for _, cm := range configMaps {
		cmExists[nsName{cm.Namespace, cm.Name}] = true
	}
	secretExists := make(map[nsName]bool, len(secrets))
	for _, s := range secrets {
		secretExists[nsName{s.Namespace, s.Name}] = true
	}
	pvcExists := make(map[nsName]bool, len(pvcs))
	for _, p := range pvcs {
		pvcExists[nsName{p.Namespace, p.Name}] = true
	}

	for i := range pods {
		pod := &pods[i]
		podRef := models.ResourceRef{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name}

		addConfigMap := func(name, detail string) {
			if name == "" || !cmExists[nsName{pod.Namespace, name}] {
				return
			}
			tgt := models.ResourceRef{Kind: "ConfigMap", Namespace: pod.Namespace, Name: name}
			addEdge(nodes, forward, reverse, edges, podRef, tgt, "mounts", detail)
		}
		addSecret := func(name, edgeType, detail string) {
			if name == "" || !secretExists[nsName{pod.Namespace, name}] {
				return
			}
			tgt := models.ResourceRef{Kind: "Secret", Namespace: pod.Namespace, Name: name}
			addEdge(nodes, forward, reverse, edges, podRef, tgt, edgeType, detail)
		}
		addPVC := func(name string) {
			if name == "" || !pvcExists[nsName{pod.Namespace, name}] {
				return
			}
			tgt := models.ResourceRef{Kind: "PersistentVolumeClaim", Namespace: pod.Namespace, Name: name}
			addEdge(nodes, forward, reverse, edges, podRef, tgt, "mounts",
				fmt.Sprintf("Pod/%s mounts PVC/%s", pod.Name, name))
		}

		// spec.volumes[] — ConfigMap, Secret, PVC, and projected sources.
		for _, vol := range pod.Spec.Volumes {
			if vol.ConfigMap != nil {
				addConfigMap(vol.ConfigMap.Name, fmt.Sprintf("Pod/%s volume mounts ConfigMap/%s", pod.Name, vol.ConfigMap.Name))
			}
			if vol.Secret != nil {
				addSecret(vol.Secret.SecretName, "mounts", fmt.Sprintf("Pod/%s volume mounts Secret/%s", pod.Name, vol.Secret.SecretName))
			}
			if vol.PersistentVolumeClaim != nil {
				addPVC(vol.PersistentVolumeClaim.ClaimName)
			}
			if vol.Projected != nil {
				for _, src := range vol.Projected.Sources {
					if src.ConfigMap != nil {
						addConfigMap(src.ConfigMap.Name, fmt.Sprintf("Pod/%s projected volume mounts ConfigMap/%s", pod.Name, src.ConfigMap.Name))
					}
					if src.Secret != nil {
						addSecret(src.Secret.Name, "mounts", fmt.Sprintf("Pod/%s projected volume mounts Secret/%s", pod.Name, src.Secret.Name))
					}
				}
			}
		}

		// Container/init-container env and envFrom references.
		allContainers := make([]corev1.Container, 0, len(pod.Spec.Containers)+len(pod.Spec.InitContainers))
		allContainers = append(allContainers, pod.Spec.Containers...)
		allContainers = append(allContainers, pod.Spec.InitContainers...)
		for c := range allContainers {
			for _, e := range allContainers[c].EnvFrom {
				if e.ConfigMapRef != nil {
					addConfigMap(e.ConfigMapRef.Name, fmt.Sprintf("Pod/%s envFrom ConfigMap/%s", pod.Name, e.ConfigMapRef.Name))
				}
				if e.SecretRef != nil {
					addSecret(e.SecretRef.Name, "env-ref", fmt.Sprintf("Pod/%s envFrom Secret/%s", pod.Name, e.SecretRef.Name))
				}
			}
			for _, env := range allContainers[c].Env {
				if env.ValueFrom == nil {
					continue
				}
				if env.ValueFrom.ConfigMapKeyRef != nil {
					addConfigMap(env.ValueFrom.ConfigMapKeyRef.Name, fmt.Sprintf("Pod/%s env:%s references ConfigMap/%s", pod.Name, env.Name, env.ValueFrom.ConfigMapKeyRef.Name))
				}
				if env.ValueFrom.SecretKeyRef != nil {
					addSecret(env.ValueFrom.SecretKeyRef.Name, "env-ref", fmt.Sprintf("Pod/%s env:%s references Secret/%s", pod.Name, env.Name, env.ValueFrom.SecretKeyRef.Name))
				}
			}
		}

		// imagePullSecrets — a distinct reason from runtime env/volume
		// references: this affects image retrieval/rescheduling, not a
		// running container's immediate behavior.
		for _, ips := range pod.Spec.ImagePullSecrets {
			addSecret(ips.Name, "image-pull-secret", fmt.Sprintf("Pod/%s imagePullSecrets Secret/%s", pod.Name, ips.Name))
		}
	}
}

// inferStorageDeps links PVCs to their bound PVs and both PVCs and PVs to
// their declared StorageClass. A Pending PVC with no bound PV gets no
// PVC->PV edge (not a phantom one); a PV with no StorageClassName gets no
// PV->StorageClass edge. Mirrors
// internal/topology/v2/relationships/storage.go's StorageMatcher.
func inferStorageDeps(
	nodes map[string]models.ResourceRef,
	forward map[string]map[string]bool,
	reverse map[string]map[string]bool,
	edges *[]models.BlastDependencyEdge,
	pvcs []corev1.PersistentVolumeClaim,
	pvs []corev1.PersistentVolume,
) {
	pvByName := make(map[string]*corev1.PersistentVolume, len(pvs))
	for i := range pvs {
		pvByName[pvs[i].Name] = &pvs[i]
	}

	for i := range pvcs {
		pvc := &pvcs[i]
		pvcRef := models.ResourceRef{Kind: "PersistentVolumeClaim", Namespace: pvc.Namespace, Name: pvc.Name}

		// PVC -> PV: primary resolution via the PVC's own VolumeName (set
		// once bound); fallback scan via the PV's ClaimRef in case only
		// one side has been populated.
		boundPVName := pvc.Spec.VolumeName
		if boundPVName == "" {
			for j := range pvs {
				if pvs[j].Spec.ClaimRef != nil && pvs[j].Spec.ClaimRef.Namespace == pvc.Namespace && pvs[j].Spec.ClaimRef.Name == pvc.Name {
					boundPVName = pvs[j].Name
					break
				}
			}
		}
		if boundPVName != "" && pvByName[boundPVName] != nil {
			pvRef := models.ResourceRef{Kind: "PersistentVolume", Namespace: "", Name: boundPVName}
			addEdge(nodes, forward, reverse, edges, pvcRef, pvRef, "binds",
				fmt.Sprintf("PVC/%s binds to PV/%s", pvc.Name, boundPVName))
		}

		if pvc.Spec.StorageClassName != nil && *pvc.Spec.StorageClassName != "" {
			scRef := models.ResourceRef{Kind: "StorageClass", Namespace: "", Name: *pvc.Spec.StorageClassName}
			addEdge(nodes, forward, reverse, edges, pvcRef, scRef, "storage-class",
				fmt.Sprintf("PVC/%s uses StorageClass/%s", pvc.Name, *pvc.Spec.StorageClassName))
		}
	}

	for i := range pvs {
		pv := &pvs[i]
		if pv.Spec.StorageClassName == "" {
			continue
		}
		pvRef := models.ResourceRef{Kind: "PersistentVolume", Namespace: "", Name: pv.Name}
		scRef := models.ResourceRef{Kind: "StorageClass", Namespace: "", Name: pv.Spec.StorageClassName}
		addEdge(nodes, forward, reverse, edges, pvRef, scRef, "storage-class",
			fmt.Sprintf("PV/%s uses StorageClass/%s", pv.Name, pv.Spec.StorageClassName))
	}
}

// inferNetworkPolicyDeps links each NetworkPolicy to the Pods its
// spec.podSelector applies to — selection only, same K8s semantics
// Service/PDB selectors already use (an empty-but-non-nil selector
// matches every Pod in the namespace). This intentionally does NOT model
// ingress[].from/egress[].to peer rules (effective traffic analysis) —
// see docs/ai/KNOWN-ISSUES.md for why that's a separate, larger scope.
// Mirrors the podSelector half of
// internal/topology/v2/relationships/selector.go's SelectorMatcher.
func inferNetworkPolicyDeps(
	nodes map[string]models.ResourceRef,
	forward map[string]map[string]bool,
	reverse map[string]map[string]bool,
	edges *[]models.BlastDependencyEdge,
	networkPolicies []networkingv1.NetworkPolicy,
	pods []corev1.Pod,
) {
	for i := range networkPolicies {
		np := &networkPolicies[i]
		sel, err := metav1.LabelSelectorAsSelector(&np.Spec.PodSelector)
		if err != nil {
			continue
		}
		npRef := models.ResourceRef{Kind: "NetworkPolicy", Namespace: np.Namespace, Name: np.Name}
		for j := range pods {
			pod := &pods[j]
			if pod.Namespace != np.Namespace {
				continue
			}
			if !sel.Matches(labels.Set(pod.Labels)) {
				continue
			}
			podRef := models.ResourceRef{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name}
			addEdge(nodes, forward, reverse, edges, npRef, podRef, "selects",
				fmt.Sprintf("NetworkPolicy/%s selects Pod/%s", np.Name, pod.Name))
		}
	}
}

// inferNodeSchedulingDeps links each Pod to the Node it's actually
// scheduled on (pod.Spec.NodeName), only when that Node is among the
// actually-collected Nodes — a NodeName with no matching collected Node
// (an informer-visibility gap, not a real inconsistency) creates no
// phantom Node, same discipline as every other Phase 2 inference
// function. This gives the existing, UNMODIFIED Tarjan/Brandes
// implementations a physical-placement signal they previously couldn't
// see at all (pod.Spec.NodeName was only ever captured into the
// PodNodes side-map, consumed solely by computeNodeDrain's own direct
// scan — see docs/ai/KNOWN-ISSUES.md). PodNodes/computeNodeDrain are
// untouched by this; this is purely additive.
func inferNodeSchedulingDeps(
	nodes map[string]models.ResourceRef,
	forward map[string]map[string]bool,
	reverse map[string]map[string]bool,
	edges *[]models.BlastDependencyEdge,
	pods []corev1.Pod,
	k8sNodes []corev1.Node,
) {
	nodeExists := make(map[string]bool, len(k8sNodes))
	for _, n := range k8sNodes {
		nodeExists[n.Name] = true
	}

	for i := range pods {
		pod := &pods[i]
		if pod.Spec.NodeName == "" || !nodeExists[pod.Spec.NodeName] {
			continue
		}
		podRef := models.ResourceRef{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name}
		nodeRef := models.ResourceRef{Kind: "Node", Namespace: "", Name: pod.Spec.NodeName}
		addEdge(nodes, forward, reverse, edges, podRef, nodeRef, "scheduled-on",
			fmt.Sprintf("Pod/%s scheduled on Node/%s", pod.Name, pod.Spec.NodeName))
	}
}

// buildHPATargets returns the set of refKeys for workloads targeted by HPAs.
func buildHPATargets(hpas []autoscalingv1.HorizontalPodAutoscaler) map[string]bool {
	result := make(map[string]bool)
	for _, hpa := range hpas {
		ref := models.ResourceRef{
			Kind:      hpa.Spec.ScaleTargetRef.Kind,
			Namespace: hpa.Namespace,
			Name:      hpa.Spec.ScaleTargetRef.Name,
		}
		result[refKey(ref)] = true
	}
	return result
}

// buildHPAMaxReplicas returns, for each HPA-targeted workload, the maximum
// replica count its autoscaler could ever scale out to — the real capacity
// ceiling used by the cascade simulation (cascade.go) to decide whether a
// surviving replica set can actually absorb redistributed load, instead of
// just knowing an HPA exists at all (which buildHPATargets' boolean alone
// can't answer). A target covered by more than one HPA (misconfigured, but
// not impossible) takes the highest of their MaxReplicas values.
func buildHPAMaxReplicas(hpas []autoscalingv1.HorizontalPodAutoscaler) map[string]int32 {
	result := make(map[string]int32)
	for _, hpa := range hpas {
		ref := models.ResourceRef{
			Kind:      hpa.Spec.ScaleTargetRef.Kind,
			Namespace: hpa.Namespace,
			Name:      hpa.Spec.ScaleTargetRef.Name,
		}
		key := refKey(ref)
		if existing, ok := result[key]; !ok || hpa.Spec.MaxReplicas > existing {
			result[key] = hpa.Spec.MaxReplicas
		}
	}
	return result
}

// buildPDBTargets returns the set of refKeys for workloads covered by PDBs.
// It matches PDB selectors against pods and resolves to their owners.
func buildPDBTargets(
	pdbs []policyv1.PodDisruptionBudget,
	pods []corev1.Pod,
	podOwners map[string]models.ResourceRef,
) map[string]bool {
	result := make(map[string]bool)
	for _, pdb := range pdbs {
		if pdb.Spec.Selector == nil {
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(pdb.Spec.Selector)
		if err != nil {
			continue
		}
		for j := range pods {
			pod := &pods[j]
			if pod.Namespace != pdb.Namespace {
				continue
			}
			if !sel.Matches(labels.Set(pod.Labels)) {
				continue
			}
			podKey := pod.Namespace + "/" + pod.Name
			if owner, ok := podOwners[podKey]; ok {
				result[refKey(owner)] = true
			}
		}
	}
	return result
}

// buildIngressHostMap maps service refKeys to lists of host+path strings
// from Ingress resources.
func buildIngressHostMap(ingresses []networkingv1.Ingress) map[string][]string {
	result := make(map[string][]string)
	for i := range ingresses {
		ing := &ingresses[i]
		for _, rule := range ing.Spec.Rules {
			if rule.HTTP == nil {
				continue
			}
			for _, path := range rule.HTTP.Paths {
				if path.Backend.Service == nil {
					continue
				}
				svcRef := models.ResourceRef{Kind: "Service", Namespace: ing.Namespace, Name: path.Backend.Service.Name}
				key := refKey(svcRef)
				hostPath := rule.Host + path.Path
				result[key] = append(result[key], hostPath)
			}
		}
	}
	return result
}
