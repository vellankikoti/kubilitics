package rest

import (
	"context"
	"net/http"

	"github.com/gorilla/mux"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/logger"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/validate"
)

// This file adds cluster-wide aggregate endpoints that were previously only
// derivable on the frontend by fetching the full, unbounded resource list
// (e.g. all 5000 pods just to count them per node). Each handler here does
// exactly one pass over the informer cache (falling back to a single,
// liveListTimeout-bounded live List call when the cache isn't warm yet —
// same convention buildClusterSummary already uses) instead of shipping the
// full object list to the browser for the frontend to reduce itself.

// podsForStats returns every pod in the cluster, cache-first.
func (h *Handler) podsForStats(r *http.Request, clusterID string) ([]corev1.Pod, error) {
	im := h.clusterService.GetInformerManager(clusterID)
	if pods, ok := k8s.ListTypedFromCache[corev1.Pod](im, "pods", "", metav1.ListOptions{}); ok {
		return pods, nil
	}
	client, err := h.getClientFromRequest(r.Context(), r, clusterID, h.cfg)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(r.Context(), liveListTimeout)
	defer cancel()
	list, err := client.Clientset.CoreV1().Pods("").List(cctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// GetPodCountsByNode handles GET /clusters/{clusterId}/resources/pods/counts-by-node
// Returns { "<nodeName>": <podCount> } for every node with at least one pod
// scheduled on it. Replaces the frontend's previous pattern of fetching
// every pod (unbounded at scale) just to group-count by spec.nodeName.
func (h *Handler) GetPodCountsByNode(w http.ResponseWriter, r *http.Request) {
	clusterID := mux.Vars(r)["clusterId"]
	if !validate.ClusterID(clusterID) {
		requestID := logger.FromContext(r.Context())
		respondErrorWithCode(w, http.StatusBadRequest, ErrCodeInvalidRequest, "Invalid clusterId", requestID)
		return
	}
	pods, err := h.podsForStats(r, clusterID)
	if err != nil {
		requestID := logger.FromContext(r.Context())
		respondErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, err.Error(), requestID)
		return
	}
	counts := make(map[string]int)
	for i := range pods {
		node := pods[i].Spec.NodeName
		if node == "" {
			continue
		}
		counts[node]++
	}
	respondJSON(w, http.StatusOK, counts)
}

// ConfigMapStats is the response for GET .../resources/configmaps/stats.
type ConfigMapStats struct {
	Total      int `json:"total"`
	Large      int `json:"large"`
	WithBinary int `json:"withBinary"`
	Immutable  int `json:"immutable"`
	InUse      int `json:"inUse"`
	Unused     int `json:"unused"`
	// UsedBy maps "namespace/name" -> number of pods referencing that
	// ConfigMap (volume, envFrom or env valueFrom). Only ConfigMaps that
	// exist and are referenced appear. It replaces one /consumers request
	// per row on the list page.
	UsedBy map[string]int `json:"usedBy"`
}

const largeConfigMapOrSecretBytes = 1024 * 1024 // 1MB, matches the frontend's existing "Large" threshold

func configMapByteSize(cm *corev1.ConfigMap) int {
	total := 0
	for _, v := range cm.Data {
		total += len(v)
	}
	for _, v := range cm.BinaryData {
		total += len(v)
	}
	return total
}

// referencedConfigMapKeys returns "namespace/name" for every ConfigMap this
// pod references via a volume, envFrom, or env valueFrom — the same three
// reference shapes podReferencesConfigMap (consumers.go) checks for a single
// name, generalized here to collect every name a pod references in one pass
// so an aggregate can be built in O(pods), not O(pods * configmaps).
func referencedConfigMapKeys(pod *corev1.Pod) []string {
	var keys []string
	for _, vol := range pod.Spec.Volumes {
		if vol.ConfigMap != nil {
			keys = append(keys, pod.Namespace+"/"+vol.ConfigMap.Name)
		}
	}
	for _, c := range pod.Spec.Containers {
		for _, ef := range c.EnvFrom {
			if ef.ConfigMapRef != nil {
				keys = append(keys, pod.Namespace+"/"+ef.ConfigMapRef.Name)
			}
		}
		for _, env := range c.Env {
			if env.ValueFrom != nil && env.ValueFrom.ConfigMapKeyRef != nil {
				keys = append(keys, pod.Namespace+"/"+env.ValueFrom.ConfigMapKeyRef.Name)
			}
		}
	}
	return keys
}

// configMapReferenceCounts returns "namespace/name" -> number of pods that
// reference the ConfigMap (volume, envFrom or env valueFrom), one pass over pods.
func (h *Handler) configMapReferenceCounts(r *http.Request, clusterID string) (map[string]int, error) {
	pods, err := h.podsForStats(r, clusterID)
	if err != nil {
		return nil, err
	}
	referenced := make(map[string]int)
	for i := range pods {
		seen := make(map[string]bool)
		for _, key := range referencedConfigMapKeys(&pods[i]) {
			if !seen[key] { // one pod counts once however many ways it references the map
				seen[key] = true
				referenced[key]++
			}
		}
	}
	return referenced, nil
}

// GetConfigMapStats handles GET /clusters/{clusterId}/resources/configmaps/stats
// Replaces the frontend's previous pattern of (a) fetching every ConfigMap
// client-side just to compute large/withBinary/immutable counts, and (b)
// firing one consumers HTTP call per ConfigMap (capped at the first 100,
// silently wrong beyond that) to compute inUse/unused. This does both in a
// single cache pass: one over all ConfigMaps, one over all pods.
func (h *Handler) GetConfigMapStats(w http.ResponseWriter, r *http.Request) {
	clusterID := mux.Vars(r)["clusterId"]
	if !validate.ClusterID(clusterID) {
		requestID := logger.FromContext(r.Context())
		respondErrorWithCode(w, http.StatusBadRequest, ErrCodeInvalidRequest, "Invalid clusterId", requestID)
		return
	}
	im := h.clusterService.GetInformerManager(clusterID)
	configMaps, ok := k8s.ListTypedFromCache[corev1.ConfigMap](im, "configmaps", "", metav1.ListOptions{})
	if !ok {
		client, err := h.getClientFromRequest(r.Context(), r, clusterID, h.cfg)
		if err != nil {
			requestID := logger.FromContext(r.Context())
			respondErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, err.Error(), requestID)
			return
		}
		cctx, cancel := context.WithTimeout(r.Context(), liveListTimeout)
		defer cancel()
		list, err := client.Clientset.CoreV1().ConfigMaps("").List(cctx, metav1.ListOptions{})
		if err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		configMaps = list.Items
	}
	referenced, err := h.configMapReferenceCounts(r, clusterID)
	if err != nil {
		requestID := logger.FromContext(r.Context())
		respondErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, err.Error(), requestID)
		return
	}

	stats := ConfigMapStats{Total: len(configMaps), UsedBy: map[string]int{}}
	for i := range configMaps {
		cm := &configMaps[i]
		if configMapByteSize(cm) > largeConfigMapOrSecretBytes {
			stats.Large++
		}
		if len(cm.BinaryData) > 0 {
			stats.WithBinary++
		}
		if cm.Immutable != nil && *cm.Immutable {
			stats.Immutable++
		}
		if n := referenced[cm.Namespace+"/"+cm.Name]; n > 0 {
			stats.InUse++
			stats.UsedBy[cm.Namespace+"/"+cm.Name] = n
		}
	}
	stats.Unused = stats.Total - stats.InUse
	respondJSON(w, http.StatusOK, stats)
}

// SecretStats is the response for GET .../resources/secrets/stats.
type SecretStats struct {
	Total  int `json:"total"`
	Opaque int `json:"opaque"`
	TLS    int `json:"tls"`
	Docker int `json:"docker"`
	SA     int `json:"sa"`
}

// GetSecretStats handles GET /clusters/{clusterId}/resources/secrets/stats
// Secrets.tsx's stats tile only ever needed by-type counts (no inUse/unused
// tile exists there, unlike ConfigMaps) — this replaces its full-list fetch
// with a single cache pass, no consumer/reference cross-referencing needed.
func (h *Handler) GetSecretStats(w http.ResponseWriter, r *http.Request) {
	clusterID := mux.Vars(r)["clusterId"]
	if !validate.ClusterID(clusterID) {
		requestID := logger.FromContext(r.Context())
		respondErrorWithCode(w, http.StatusBadRequest, ErrCodeInvalidRequest, "Invalid clusterId", requestID)
		return
	}
	im := h.clusterService.GetInformerManager(clusterID)
	secrets, ok := k8s.ListTypedFromCache[corev1.Secret](im, "secrets", "", metav1.ListOptions{})
	if !ok {
		client, err := h.getClientFromRequest(r.Context(), r, clusterID, h.cfg)
		if err != nil {
			requestID := logger.FromContext(r.Context())
			respondErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, err.Error(), requestID)
			return
		}
		cctx, cancel := context.WithTimeout(r.Context(), liveListTimeout)
		defer cancel()
		list, err := client.Clientset.CoreV1().Secrets("").List(cctx, metav1.ListOptions{})
		if err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		secrets = list.Items
	}

	stats := SecretStats{Total: len(secrets)}
	for i := range secrets {
		switch secrets[i].Type {
		case corev1.SecretTypeTLS:
			stats.TLS++
		case corev1.SecretTypeDockerConfigJson, corev1.SecretTypeDockercfg:
			stats.Docker++
		case corev1.SecretTypeServiceAccountToken:
			stats.SA++
		case "", corev1.SecretTypeOpaque:
			stats.Opaque++
		}
	}
	respondJSON(w, http.StatusOK, stats)
}

// PVCStats is the response for GET .../resources/persistentvolumeclaims/stats.
type PVCStats struct {
	Total     int `json:"total"`
	Bound     int `json:"bound"`
	Pending   int `json:"pending"`
	Lost      int `json:"lost"`
	Expanding int `json:"expanding"`
}

// GetPVCStats handles GET /clusters/{clusterId}/resources/persistentvolumeclaims/stats
func (h *Handler) GetPVCStats(w http.ResponseWriter, r *http.Request) {
	clusterID := mux.Vars(r)["clusterId"]
	if !validate.ClusterID(clusterID) {
		requestID := logger.FromContext(r.Context())
		respondErrorWithCode(w, http.StatusBadRequest, ErrCodeInvalidRequest, "Invalid clusterId", requestID)
		return
	}
	im := h.clusterService.GetInformerManager(clusterID)
	pvcs, ok := k8s.ListTypedFromCache[corev1.PersistentVolumeClaim](im, "persistentvolumeclaims", "", metav1.ListOptions{})
	if !ok {
		client, err := h.getClientFromRequest(r.Context(), r, clusterID, h.cfg)
		if err != nil {
			requestID := logger.FromContext(r.Context())
			respondErrorWithCode(w, http.StatusNotFound, ErrCodeNotFound, err.Error(), requestID)
			return
		}
		cctx, cancel := context.WithTimeout(r.Context(), liveListTimeout)
		defer cancel()
		list, err := client.Clientset.CoreV1().PersistentVolumeClaims("").List(cctx, metav1.ListOptions{})
		if err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		pvcs = list.Items
	}

	stats := PVCStats{Total: len(pvcs)}
	for i := range pvcs {
		switch string(pvcs[i].Status.Phase) {
		case "Bound":
			stats.Bound++
		case "Pending":
			stats.Pending++
		case "Lost":
			stats.Lost++
		case "Expanding":
			stats.Expanding++
		}
	}
	respondJSON(w, http.StatusOK, stats)
}

// ServiceEndpointStat is one service's ready/total endpoint addresses.
type ServiceEndpointStat struct {
	Ready int `json:"ready"`
	Total int `json:"total"`
}

// ServiceStats is the response for GET .../resources/services/stats.
type ServiceStats struct {
	// Endpoints maps "namespace/name" -> ready/total addresses, for every
	// service that has an Endpoints object. Replaces one /endpoints request
	// per row on the Services list.
	Endpoints map[string]ServiceEndpointStat `json:"endpoints"`
	// Unhealthy lists "namespace/name" of services that should be backed by
	// pods (they have a selector, are not ExternalName) but have no ready
	// address, or have at least one not-ready address.
	Unhealthy []string `json:"unhealthy"`
}

// serviceStatsFor builds ServiceStats from the cache (or one live list when the
// cache is cold). The error is a user-facing message plus whether the cluster
// client itself was unavailable.
func (h *Handler) serviceStatsFor(r *http.Request, clusterID string) (ServiceStats, int, error) {
	im := h.clusterService.GetInformerManager(clusterID)
	services, okS := k8s.ListTypedFromCache[corev1.Service](im, "services", "", metav1.ListOptions{})
	eps, okE := k8s.ListTypedFromCache[discoveryv1.EndpointSlice](im, "endpointslices", "", metav1.ListOptions{})
	if !okS || !okE {
		client, err := h.getClientFromRequest(r.Context(), r, clusterID, h.cfg)
		if err != nil {
			return ServiceStats{}, http.StatusNotFound, err
		}
		cctx, cancel := context.WithTimeout(r.Context(), liveListTimeout)
		defer cancel()
		if !okS {
			list, err := client.Clientset.CoreV1().Services("").List(cctx, metav1.ListOptions{})
			if err != nil {
				return ServiceStats{}, http.StatusInternalServerError, err
			}
			services = list.Items
		}
		if !okE {
			list, err := client.Clientset.DiscoveryV1().EndpointSlices("").List(cctx, metav1.ListOptions{})
			if err != nil {
				return ServiceStats{}, http.StatusInternalServerError, err
			}
			eps = list.Items
		}
	}
	return buildServiceStats(services, eps), http.StatusOK, nil
}

// GetServiceStats handles GET /clusters/{clusterId}/resources/services/stats
// in a single cache pass over Services and Endpoints.
func (h *Handler) GetServiceStats(w http.ResponseWriter, r *http.Request) {
	clusterID := mux.Vars(r)["clusterId"]
	if !validate.ClusterID(clusterID) {
		requestID := logger.FromContext(r.Context())
		respondErrorWithCode(w, http.StatusBadRequest, ErrCodeInvalidRequest, "Invalid clusterId", requestID)
		return
	}
	stats, code, err := h.serviceStatsFor(r, clusterID)
	if err != nil {
		if code == http.StatusNotFound {
			requestID := logger.FromContext(r.Context())
			respondErrorWithCode(w, code, ErrCodeNotFound, err.Error(), requestID)
		} else {
			respondError(w, code, err.Error())
		}
		return
	}
	respondJSON(w, http.StatusOK, stats)
}

// serviceNameLabel ties an EndpointSlice to its Service.
const serviceNameLabel = "kubernetes.io/service-name"

// buildServiceStats derives per-service ready/total endpoint counts from
// EndpointSlices (the supported API; core/v1 Endpoints is deprecated since
// 1.33). An endpoint is ready unless conditions.ready is explicitly false
// (nil means "unknown", which the API defines as ready).
func buildServiceStats(services []corev1.Service, slices []discoveryv1.EndpointSlice) ServiceStats {
	out := ServiceStats{Endpoints: make(map[string]ServiceEndpointStat), Unhealthy: []string{}}
	for i := range slices {
		svcName := slices[i].Labels[serviceNameLabel]
		if svcName == "" {
			continue
		}
		key := slices[i].Namespace + "/" + svcName
		st := out.Endpoints[key]
		for _, ep := range slices[i].Endpoints {
			st.Total++
			if ep.Conditions.Ready == nil || *ep.Conditions.Ready {
				st.Ready++
			}
		}
		out.Endpoints[key] = st
	}
	for i := range services {
		svc := &services[i]
		if svc.Spec.Type == corev1.ServiceTypeExternalName || len(svc.Spec.Selector) == 0 {
			continue // not pod-backed: no endpoints are expected
		}
		key := svc.Namespace + "/" + svc.Name
		st := out.Endpoints[key] // zero value when no Endpoints object exists
		if st.Ready == 0 || st.Total > st.Ready {
			out.Unhealthy = append(out.Unhealthy, key)
		}
	}
	return out
}
