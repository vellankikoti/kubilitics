package graph

import (
	"fmt"
	"testing"

	"github.com/kubilitics/kubilitics-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// --- Pod -> ConfigMap/Secret/PVC (inferConfigDeps) ---

func TestInferConfigDeps_VolumeConfigMap(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "cfg", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}},
			}}},
		},
	}
	cm := corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app-config", Namespace: "default"}}

	inferConfigDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, []corev1.ConfigMap{cm}, nil, nil)

	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "api"})
	cmKey := refKey(models.ResourceRef{Kind: "ConfigMap", Namespace: "default", Name: "app-config"})
	assert.True(t, forward[podKey][cmKey], "expected Pod->ConfigMap edge from volume mount")
	assert.True(t, reverse[cmKey][podKey])
}

func TestInferConfigDeps_ProjectedVolumeSecret(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "proj", VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
					{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "tls-secret"}}},
				}},
			}}},
		},
	}
	secret := corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "tls-secret", Namespace: "default"}}

	inferConfigDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, nil, []corev1.Secret{secret}, nil)

	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "api"})
	secretKey := refKey(models.ResourceRef{Kind: "Secret", Namespace: "default", Name: "tls-secret"})
	assert.True(t, forward[podKey][secretKey], "expected Pod->Secret edge from projected volume")
}

func TestInferConfigDeps_EnvValueFromAndEnvFrom(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name: "app",
				Env: []corev1.EnvVar{{
					Name:      "DB_HOST",
					ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "db-config"}, Key: "host"}},
				}},
				EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "db-creds"}}}},
			}},
		},
	}
	cm := corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "db-config", Namespace: "default"}}
	secret := corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db-creds", Namespace: "default"}}

	inferConfigDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, []corev1.ConfigMap{cm}, []corev1.Secret{secret}, nil)

	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "api"})
	cmKey := refKey(models.ResourceRef{Kind: "ConfigMap", Namespace: "default", Name: "db-config"})
	secretKey := refKey(models.ResourceRef{Kind: "Secret", Namespace: "default", Name: "db-creds"})
	assert.True(t, forward[podKey][cmKey], "expected Pod->ConfigMap edge from env.valueFrom.configMapKeyRef")
	assert.True(t, forward[podKey][secretKey], "expected Pod->Secret edge from envFrom.secretRef")
}

func TestInferConfigDeps_ImagePullSecret(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec: corev1.PodSpec{
			ImagePullSecrets: []corev1.LocalObjectReference{{Name: "regcred"}},
		},
	}
	secret := corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "regcred", Namespace: "default"}}

	inferConfigDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, nil, []corev1.Secret{secret}, nil)

	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "api"})
	secretKey := refKey(models.ResourceRef{Kind: "Secret", Namespace: "default", Name: "regcred"})
	require.True(t, forward[podKey][secretKey], "expected Pod->Secret edge from imagePullSecrets")

	var found bool
	for _, e := range *edges {
		if e.Type == "image-pull-secret" {
			found = true
		}
	}
	assert.True(t, found, "imagePullSecrets edge should use the distinct image-pull-secret type")
}

func TestInferConfigDeps_MissingTargetCreatesNoPhantomNode(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "cfg", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "does-not-exist"}},
			}}},
		},
	}
	// No ConfigMaps passed at all — target doesn't exist.
	inferConfigDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, nil, nil, nil)

	assert.Empty(t, *edges, "no edge should be created for a missing ConfigMap target")
	missingKey := refKey(models.ResourceRef{Kind: "ConfigMap", Namespace: "default", Name: "does-not-exist"})
	assert.NotContains(t, nodes, missingKey, "a missing target must not become a phantom node")
}

func TestInferConfigDeps_CrossNamespaceDoesNotMatch(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "cfg", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "shared-name"}},
			}}},
		},
	}
	// Same name, different namespace — must not match.
	cm := corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "shared-name", Namespace: "other-ns"}}

	inferConfigDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, []corev1.ConfigMap{cm}, nil, nil)

	assert.Empty(t, *edges, "a same-named ConfigMap in a different namespace must not match")
}

func TestInferConfigDeps_MultiplePodsShareOneConfigMap(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	cm := corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "default"}}
	var pods []corev1.Pod
	for i := 0; i < 5; i++ {
		pods = append(pods, corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("pod-%d", i), Namespace: "default"},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: "cfg", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "shared"}},
				}}},
			},
		})
	}

	inferConfigDeps(nodes, forward, reverse, edges, pods, []corev1.ConfigMap{cm}, nil, nil)

	cmKey := refKey(models.ResourceRef{Kind: "ConfigMap", Namespace: "default", Name: "shared"})
	assert.Len(t, reverse[cmKey], 5, "fan-in on the shared ConfigMap should reflect all 5 referencing pods")
	assert.Len(t, *edges, 5)
}

// TestInferConfigDeps_FiftyPodBlastRadiusReproduction reproduces the
// original defect report exactly: 50 Pods behind one Deployment mounting
// a single ConfigMap via volume. Before this fix, deleting that ConfigMap
// showed zero affected resources — this proves the real affected set now
// includes the Deployment (and, transitively, anything depending on it).
func TestInferConfigDeps_FiftyPodBlastRadiusReproduction(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()

	dep := appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
	}
	var pods []corev1.Pod
	for i := 0; i < 50; i++ {
		pods = append(pods, corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("web-%d", i), Namespace: "default", Labels: map[string]string{"app": "web"},
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-abc123"}}},
			Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: "cfg", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "web-config"}},
				}}},
			},
		})
	}
	cm := corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "web-config", Namespace: "default"}}

	podOwners := inferOwnerRefDeps(nodes, forward, reverse, edges, pods, []appsv1.Deployment{dep}, nil, nil)
	require.Len(t, podOwners, 50, "all 50 pods should resolve to the web Deployment via selector fallback")

	inferConfigDeps(nodes, forward, reverse, edges, pods, []corev1.ConfigMap{cm}, nil, nil)

	cmKey := refKey(models.ResourceRef{Kind: "ConfigMap", Namespace: "default", Name: "web-config"})
	affected := bfsWalk(reverse, cmKey)

	for i := 0; i < 50; i++ {
		podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: fmt.Sprintf("web-%d", i)})
		assert.Contains(t, affected, podKey, "pod %d should be affected by the ConfigMap it mounts", i)
	}
	depKey := refKey(models.ResourceRef{Kind: "Deployment", Namespace: "default", Name: "web"})
	assert.Contains(t, affected, depKey, "the owning Deployment should be transitively affected")
}

// --- PVC -> PV -> StorageClass (inferStorageDeps) ---

func TestInferStorageDeps_FullChain(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	scName := "fast-ssd"
	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "default"},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-001", StorageClassName: &scName},
	}
	pv := corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "pv-001"},
		Spec:       corev1.PersistentVolumeSpec{StorageClassName: scName},
	}

	inferStorageDeps(nodes, forward, reverse, edges, []corev1.PersistentVolumeClaim{pvc}, []corev1.PersistentVolume{pv})

	pvcKey := refKey(models.ResourceRef{Kind: "PersistentVolumeClaim", Namespace: "default", Name: "data"})
	pvKey := refKey(models.ResourceRef{Kind: "PersistentVolume", Namespace: "", Name: "pv-001"})
	scKey := refKey(models.ResourceRef{Kind: "StorageClass", Namespace: "", Name: "fast-ssd"})

	assert.True(t, forward[pvcKey][pvKey], "expected PVC->PV edge")
	assert.True(t, forward[pvcKey][scKey], "expected PVC->StorageClass edge")
	assert.True(t, forward[pvKey][scKey], "expected PV->StorageClass edge")
}

func TestInferStorageDeps_PendingPVCNoBoundPV(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	scName := "fast-ssd"
	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "default"},
		Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &scName}, // no VolumeName — Pending
	}

	inferStorageDeps(nodes, forward, reverse, edges, []corev1.PersistentVolumeClaim{pvc}, nil)

	pvcKey := refKey(models.ResourceRef{Kind: "PersistentVolumeClaim", Namespace: "default", Name: "data"})
	scKey := refKey(models.ResourceRef{Kind: "StorageClass", Namespace: "", Name: "fast-ssd"})
	assert.True(t, forward[pvcKey][scKey], "a Pending PVC should still connect to its declared StorageClass")
	assert.Len(t, forward[pvcKey], 1, "a Pending PVC must not get a phantom PVC->PV edge")
}

func TestInferStorageDeps_PVWithNoStorageClassNameGetsNoEdge(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "default"},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-static"},
	}
	pv := corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-static"}} // no StorageClassName — static provisioning

	inferStorageDeps(nodes, forward, reverse, edges, []corev1.PersistentVolumeClaim{pvc}, []corev1.PersistentVolume{pv})

	pvKey := refKey(models.ResourceRef{Kind: "PersistentVolume", Namespace: "", Name: "pv-static"})
	assert.Empty(t, forward[pvKey], "a statically-provisioned PV with no StorageClassName must get no PV->StorageClass edge")
}

func TestInferStorageDeps_MultiplePVCsShareNoPhantomPV(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "default"},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "pv-missing"},
	}
	// PV referenced by VolumeName does not actually exist in the collected PVs.
	inferStorageDeps(nodes, forward, reverse, edges, []corev1.PersistentVolumeClaim{pvc}, nil)

	missingKey := refKey(models.ResourceRef{Kind: "PersistentVolume", Namespace: "", Name: "pv-missing"})
	assert.NotContains(t, nodes, missingKey, "an unresolved PV reference must not become a phantom node")
}

// --- NetworkPolicy -> Pod (inferNetworkPolicyDeps) ---

func TestInferNetworkPolicyDeps_EmptySelectorMatchesAllPodsInNamespace(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	np := networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "deny-all", Namespace: "default"},
		Spec:       networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{}}, // empty = all pods
	}
	pods := []corev1.Pod{
		{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "default"}},
	}

	inferNetworkPolicyDeps(nodes, forward, reverse, edges, []networkingv1.NetworkPolicy{np}, pods)

	npKey := refKey(models.ResourceRef{Kind: "NetworkPolicy", Namespace: "default", Name: "deny-all"})
	assert.Len(t, forward[npKey], 2, "empty podSelector should select every pod in the namespace")
}

func TestInferNetworkPolicyDeps_SpecificSelectorMatchesOnlyLabeledPods(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	np := networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "web-policy", Namespace: "default"},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
		},
	}
	pods := []corev1.Pod{
		{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default", Labels: map[string]string{"app": "web"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "other-1", Namespace: "default", Labels: map[string]string{"app": "other"}}},
	}

	inferNetworkPolicyDeps(nodes, forward, reverse, edges, []networkingv1.NetworkPolicy{np}, pods)

	npKey := refKey(models.ResourceRef{Kind: "NetworkPolicy", Namespace: "default", Name: "web-policy"})
	webKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "web-1"})
	otherKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "other-1"})
	assert.True(t, forward[npKey][webKey])
	assert.False(t, forward[npKey][otherKey])
}

func TestInferNetworkPolicyDeps_NoMatchProducesNoEdge(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	np := networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "web-policy", Namespace: "default"},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "nonexistent"}},
		},
	}
	pods := []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default", Labels: map[string]string{"app": "web"}}}}

	inferNetworkPolicyDeps(nodes, forward, reverse, edges, []networkingv1.NetworkPolicy{np}, pods)

	assert.Empty(t, *edges)
}

func TestInferNetworkPolicyDeps_MultiplePoliciesSelectingSamePodBothProduceEdges(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default", Labels: map[string]string{"app": "web"}}}
	np1 := networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "policy-1", Namespace: "default"},
		Spec:       networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
	}
	np2 := networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "policy-2", Namespace: "default"},
		Spec:       networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{}},
	}

	inferNetworkPolicyDeps(nodes, forward, reverse, edges, []networkingv1.NetworkPolicy{np1, np2}, []corev1.Pod{pod})

	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "web-1"})
	assert.Len(t, reverse[podKey], 2, "both policies should independently produce an edge to the same pod")
}

// --- Pod -> Node (inferNodeSchedulingDeps) ---

func TestInferNodeSchedulingDeps_ScheduledPodProducesEdge(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec:       corev1.PodSpec{NodeName: "worker-1"},
	}
	n := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-1"}}

	inferNodeSchedulingDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, []corev1.Node{n})

	podKey := refKey(models.ResourceRef{Kind: "Pod", Namespace: "default", Name: "api"})
	nodeKey := refKey(models.ResourceRef{Kind: "Node", Namespace: "", Name: "worker-1"})
	assert.True(t, forward[podKey][nodeKey], "expected Pod->Node edge for a scheduled pod")
}

func TestInferNodeSchedulingDeps_UnscheduledPodProducesNoEdge(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pending", Namespace: "default"}} // no NodeName

	inferNodeSchedulingDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, nil)

	assert.Empty(t, *edges, "a Pending pod with no NodeName must produce no scheduling edge")
}

func TestInferNodeSchedulingDeps_UnknownNodeCreatesNoPhantomNode(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default"},
		Spec:       corev1.PodSpec{NodeName: "ghost-node"},
	}
	// No Nodes collected at all — the named Node doesn't exist in our data.
	inferNodeSchedulingDeps(nodes, forward, reverse, edges, []corev1.Pod{pod}, nil)

	assert.Empty(t, *edges, "no edge should be created when the Node isn't among the collected Nodes")
	ghostKey := refKey(models.ResourceRef{Kind: "Node", Namespace: "", Name: "ghost-node"})
	assert.NotContains(t, nodes, ghostKey, "an unresolved Node reference must not become a phantom node")
}

func TestInferNodeSchedulingDeps_MultiplePodsOnOneNode(t *testing.T) {
	nodes, forward, reverse, edges := newGraphState()
	n := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-1"}}
	var pods []corev1.Pod
	for i := 0; i < 4; i++ {
		pods = append(pods, corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("pod-%d", i), Namespace: "default"},
			Spec:       corev1.PodSpec{NodeName: "worker-1"},
		})
	}

	inferNodeSchedulingDeps(nodes, forward, reverse, edges, pods, []corev1.Node{n})

	nodeKey := refKey(models.ResourceRef{Kind: "Node", Namespace: "", Name: "worker-1"})
	assert.Len(t, reverse[nodeKey], 4, "fan-in on the Node should reflect all 4 scheduled pods")
}

// --- isSPOFFromSignals allowlist fix ---

func TestIsSPOFFromSignals_NonWorkloadKindNeverCapacitySPOF(t *testing.T) {
	// A ConfigMap has no "replicas" concept at all; before the
	// capacityScoredKinds allowlist, replicas=0 + fanIn>0 unconditionally
	// hit the surviving<=0 branch and flagged every referenced
	// ConfigMap/Secret/PVC/NetworkPolicy as a capacity SPOF with a
	// meaningless "0 replicas" reason.
	got := isSPOFFromSignals("ConfigMap", 0, false, 0, 3)
	assert.False(t, got, "a ConfigMap must never be flagged a capacity SPOF — it has no replica concept")
}

func TestIsSPOFFromSignals_ServiceFrontedByIngressNoLongerFalsePositive(t *testing.T) {
	// The pre-existing latent bug this fix also resolves: a Service with
	// an Ingress pointing at it (fanIn=1) and replicas=0 (Services don't
	// have a replica count) used to unconditionally flag as a capacity
	// SPOF via the same surviving<=0 branch.
	got := isSPOFFromSignals("Service", 0, false, 0, 1)
	assert.False(t, got, "a Service must never be flagged a capacity SPOF via a nonsensical 0-replica read")
}

func TestIsSPOFFromSignals_WorkloadKindsStillDetected(t *testing.T) {
	// Regression-proof: the allowlist must not have weakened detection
	// for the kinds that genuinely have a replica concept.
	assert.True(t, isSPOFFromSignals("Deployment", 1, false, 1, 1), "single-replica Deployment with a dependent must still be a capacity SPOF")
	assert.True(t, isSPOFFromSignals("StatefulSet", 1, false, 1, 1), "single-replica StatefulSet with a dependent must still be a capacity SPOF")
	assert.False(t, isSPOFFromSignals("DaemonSet", 1, false, 1, 5), "DaemonSet must still be excluded from the capacity check")
}
