package models

import "time"

// Cluster represents a Kubernetes cluster configuration
type Cluster struct {
	ID             string    `json:"id" db:"id"`
	Name           string    `json:"name" db:"name"`
	Context        string    `json:"context" db:"context"`
	KubeconfigPath string    `json:"kubeconfig_path" db:"kubeconfig_path"`
	ServerURL      string    `json:"server_url" db:"server_url"`
	Version        string    `json:"version" db:"version"`
	Status         string    `json:"status" db:"status"`     // connected, disconnected, error
	Provider       string    `json:"provider" db:"provider"` // EKS, GKE, AKS, OpenShift, Rancher, k3s, Kind, Minikube, Docker Desktop, on-prem
	Source         string    `json:"source" db:"source"`     // "kubeconfig" (watched) | "upload" (Kubilitics-managed) | "manual" (future)
	IsCurrent      bool      `json:"is_current" db:"is_current"`
	NodeCount      int       `json:"node_count" db:"-"`
	NamespaceCount int       `json:"namespace_count" db:"-"`
	LastConnected  time.Time `json:"last_connected" db:"last_connected"`
	CreatedAt      time.Time `json:"created_at" db:"created_at"`
	UpdatedAt      time.Time `json:"updated_at" db:"updated_at"`
}

// ClusterSummary provides cluster statistics
type ClusterSummary struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	NodeCount          int    `json:"node_count"`
	NamespaceCount     int    `json:"namespace_count"`
	PodCount           int    `json:"pod_count"`
	PodStatus          OverviewPodStatus `json:"pod_status"`
	DeploymentCount    int    `json:"deployment_count"`
	ServiceCount       int    `json:"service_count"`
	StatefulSetCount   int    `json:"statefulset_count"`
	ReplicaSetCount    int    `json:"replicaset_count"`
	DaemonSetCount     int    `json:"daemonset_count"`
	JobCount           int    `json:"job_count"`
	CronJobCount       int    `json:"cronjob_count"`
	HealthStatus       string `json:"health_status"`
	HealthReason       string `json:"health_reason,omitempty"`

	// Networking
	IngressCount       int `json:"ingress_count"`
	IngressClassCount  int `json:"ingressclass_count"`
	EndpointCount      int `json:"endpoint_count"`
	EndpointSliceCount int `json:"endpointslice_count"`
	NetworkPolicyCount int `json:"networkpolicy_count"`

	// Config
	ConfigMapCount int `json:"configmap_count"`
	SecretCount    int `json:"secret_count"`

	// Storage
	PersistentVolumeCount      int `json:"persistentvolume_count"`
	PersistentVolumeClaimCount int `json:"persistentvolumeclaim_count"`
	StorageClassCount          int `json:"storageclass_count"`

	// RBAC
	ServiceAccountCount     int `json:"serviceaccount_count"`
	RoleCount               int `json:"role_count"`
	ClusterRoleCount        int `json:"clusterrole_count"`
	RoleBindingCount        int `json:"rolebinding_count"`
	ClusterRoleBindingCount int `json:"clusterrolebinding_count"`

	// Autoscaling & Policy
	HPACount                 int `json:"hpa_count"`
	LimitRangeCount          int `json:"limitrange_count"`
	ResourceQuotaCount       int `json:"resourcequota_count"`
	PodDisruptionBudgetCount int `json:"poddisruptionbudget_count"`

	// Scheduling
	PriorityClassCount int `json:"priorityclass_count"`

	// Extensions
	CustomResourceDefinitionCount int `json:"customresourcedefinition_count"`
	MutatingWebhookConfigCount    int `json:"mutatingwebhookconfiguration_count"`
	ValidatingWebhookConfigCount  int `json:"validatingwebhookconfiguration_count"`

	// InformerCachesSynced/InformerCachesTotal: how many of this cluster's
	// resource-kind caches have finished their initial sync right now, out
	// of how many are registered (InformerManager.SyncProgress) — e.g. 18
	// of 26 partway through a brand-new, high-latency connection's warm-up.
	// Lets the UI show real progress instead of an undifferentiated
	// "Connecting…" spinner that looks identical whether the connection is
	// slow-but-working or genuinely stuck (docs/ai/KNOWN-ISSUES.md's
	// slow-connect entry). Both 0 when no informer manager exists yet for
	// this cluster (e.g. tests, or a cluster this process didn't start the
	// cache for) — omit the UI element rather than show "0/0".
	InformerCachesSynced int `json:"informer_caches_synced,omitempty"`
	InformerCachesTotal  int `json:"informer_caches_total,omitempty"`

	// InformerResyncing is true when at least one of this cluster's cached
	// resource kinds has had a watch-drop (connection blip, API server
	// restart) within the last ~30s and is plausibly mid-relist right now
	// (InformerManager.IsResyncing). HasSynced()/SyncProgress() cannot show
	// this — client-go's informers only ever flip sync-state false→true and
	// stay true forever once synced, even across a later watch drop — so
	// without this field, a cluster silently relisting after a connection
	// blip looks identical to one that's been rock-solid the whole time.
	// Omitted (false, default zero value) is the common case; frontend
	// wiring for a "resyncing" badge is a follow-up, not part of this field.
	InformerResyncing bool `json:"informer_resyncing,omitempty"`

	// IncompleteKinds lists the resource kinds (by the same lowercase name
	// used in the frontend's count map, e.g. "pods", "replicasets") whose
	// count in THIS summary is not a confirmed, current value — either the
	// informer cache for that kind hadn't finished its first sync yet, or
	// its live-API fallback call failed/timed out. Overall Reachable can
	// still be true while specific kinds are incomplete (the cluster is
	// reachable, individual kinds just aren't ready yet) — this is the
	// distinction HealthReason's human-readable note could not give
	// machine-readable consumers: every frontend widget that reads a
	// per-kind count (sidebar badges, health score, capacity card) must
	// treat a kind listed here as "unknown right now," never as a
	// confirmed zero, and should prefer its own last-known-good value for
	// that kind instead of overwriting it with this response's zero.
	IncompleteKinds []string `json:"incomplete_kinds,omitempty"`

	// Reachable is true when the live cluster fetch succeeded. False when the
	// apiserver is down, kubeconfig rotated, or the network is unreachable —
	// counts may still be non-zero if they come from the last-known-good cache
	// (see Stale). Frontend uses this to render a "cluster unreachable" badge
	// instead of interpreting zero counts as "empty but healthy".
	Reachable bool `json:"reachable"`
	// ErrorMessage, when non-empty, explains why Reachable is false.
	ErrorMessage string `json:"error_message,omitempty"`
	// Stale is true when the payload is served from the last-known-good cache
	// because the live fetch failed. Counts reflect the most recent successful
	// fetch; frontend should annotate them as stale but still display the values.
	Stale bool `json:"stale,omitempty"`
	// StaleAsOf is the wall-clock time of the cached snapshot, set only when
	// Stale is true. Lets the UI show "last updated N minutes ago".
	StaleAsOf *time.Time `json:"stale_as_of,omitempty"`
	// LastCheckedAt is when this cluster's reachability was last checked
	// (success or failure), nil if never checked. Mirrors
	// presence.RegisteredCluster.LastCheckedAt — same underlying
	// Client.LastCheckedAt() cache, so Fleet and Picker agree.
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	// LastSuccessAt is when the last successful check happened, nil if
	// never successful.
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	// LastError is the error message from the most recent failed check,
	// empty if the last check succeeded or none has run yet.
	LastError string `json:"last_error,omitempty"`
}
