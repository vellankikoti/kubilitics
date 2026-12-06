package models

// ClusterOverview is the response for GET /clusters/{clusterId}/overview
type ClusterOverview struct {
	Health       OverviewHealth       `json:"health"`
	Counts       OverviewCounts       `json:"counts"`
	PodStatus    OverviewPodStatus   `json:"pod_status"`
	Alerts       OverviewAlerts      `json:"alerts"`
	Utilization  *OverviewUtilization `json:"utilization,omitempty"`
	// Ready is false for the brief window between a cluster's informers
	// starting and their first full list+watch sync completing. Before
	// this flip, Health/Counts are a fixed placeholder (100/Grade A/
	// healthy, all-zero counts) — NOT a real computed result — set purely
	// so GetOverview has something non-nil to return instantly. User-
	// reported regression (2026-12-06): on a real ~1788-pod cluster this
	// window is long enough to see, and the placeholder was served with
	// no signal telling it apart from a genuinely-computed "100% healthy,
	// 0 pods" — exactly the "Grade A" + "0 active pods" contradiction
	// shown in that report. Every consumer of this response MUST treat
	// Ready=false as "still loading," never as a confirmed score/count.
	Ready bool `json:"ready"`
}

// Clone returns a deep-enough copy of the overview — safe for a caller to
// read without holding whatever lock protects the original. OverviewCache
// mutates a ClusterOverview in place (every informer event handler updates
// the same struct under its own lock) and used to hand callers the live
// pointer directly; any caller reading its fields after the lock was
// released raced against those handlers (-race caught this directly, not
// assumed). Copies every reference-typed field (map/slice/pointer) that
// in-place mutation touches; value-typed fields (Counts, PodStatus, the
// scalar Health/Alerts fields) are already copied by the struct assignment
// itself.
func (o *ClusterOverview) Clone() *ClusterOverview {
	if o == nil {
		return nil
	}
	clone := *o
	if o.Health.Breakdown != nil {
		clone.Health.Breakdown = make(map[string]int, len(o.Health.Breakdown))
		for k, v := range o.Health.Breakdown {
			clone.Health.Breakdown[k] = v
		}
	}
	if o.Health.Findings != nil {
		clone.Health.Findings = append([]OverviewHealthFinding(nil), o.Health.Findings...)
	}
	if o.Alerts.Top3 != nil {
		clone.Alerts.Top3 = append([]OverviewAlert(nil), o.Alerts.Top3...)
	}
	if o.Utilization != nil {
		u := *o.Utilization
		clone.Utilization = &u
	}
	return &clone
}

type OverviewHealth struct {
	Score     int                     `json:"score"`
	Grade     string                  `json:"grade"`  // A, B, C, D, F
	Status    string                  `json:"status"` // healthy, good, degraded, unhealthy, critical
	Breakdown map[string]int          `json:"breakdown"`
	Findings  []OverviewHealthFinding `json:"findings,omitempty"`
	Insight   string                  `json:"insight"`
}

type OverviewHealthFinding struct {
	Category string `json:"category"`
	Severity int    `json:"severity"`
	Check    string `json:"check"`
	Message  string `json:"message"`
}

type OverviewCounts struct {
	Nodes       int `json:"nodes"`
	ReadyNodes  int `json:"ready_nodes"`
	Pods        int `json:"pods"`
	Namespaces  int `json:"namespaces"`
	Deployments int `json:"deployments"`

	DeploymentsAvailable   int `json:"deployments_available"`
	DeploymentsUnavailable int `json:"deployments_unavailable"`
	DaemonSetsTotal        int `json:"daemonsets_total"`
	DaemonSetsReady        int `json:"daemonsets_ready"`
	StatefulSetsTotal      int `json:"statefulsets_total"`
	StatefulSetsReady      int `json:"statefulsets_ready"`

	DiskPressureNodes   int `json:"disk_pressure_nodes"`
	MemoryPressureNodes int `json:"memory_pressure_nodes"`
	PIDPressureNodes    int `json:"pid_pressure_nodes"`
}

type OverviewPodStatus struct {
	Running          int `json:"running"`
	Pending          int `json:"pending"`
	Failed           int `json:"failed"`
	Succeeded        int `json:"succeeded"`
	TotalRestarts    int `json:"total_restarts"`
	CrashLoopBackOff int `json:"crashloop_backoff"`
	OOMKilled        int `json:"oom_killed"`
}

type OverviewAlerts struct {
	Warnings int              `json:"warnings"`
	Critical int              `json:"critical"`
	Top3     []OverviewAlert  `json:"top_3"`
}

type OverviewAlert struct {
	Reason    string `json:"reason"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
}

type OverviewUtilization struct {
	CPUPercent    int     `json:"cpu_percent"`
	MemoryPercent int     `json:"memory_percent"`
	CPUCores      float64 `json:"cpu_cores"`
	MemoryGiB     float64 `json:"memory_gib"`
}
