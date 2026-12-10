/**
 * Shared types/interfaces for the Kubilitics backend API.
 * All domain modules import from here.
 */

import type { TopologyGraph } from '@/topology/graph';

// Re-export TopologyGraph so domain modules can reference it without importing topology-engine directly
export type { TopologyGraph };

/** Cluster shape returned by GET /api/v1/clusters (matches backend models.Cluster) */
export interface BackendCluster {
  id: string;
  name: string;
  context: string;
  kubeconfig_path?: string;
  server_url?: string;
  server?: string;
  version?: string;
  status?: string;
  provider?: string; // EKS, GKE, AKS, OpenShift, Rancher, k3s, Kind, Minikube, Docker Desktop, on-prem
  last_connected?: string;
  created_at?: string;
  updated_at?: string;
  node_count?: number;
  namespace_count?: number;
  is_current?: boolean;
}

/**
 * FLEET-N1: shape returned by GET /api/v1/fleet/overview (matches backend
 * FleetClusterInfo/FleetOverviewResponse, internal/api/rest/fleet.go).
 * One request for the whole fleet instead of 1 + N (useFleetOverview.ts).
 */
export interface BackendFleetClusterInfo {
  id: string;
  name: string;
  context?: string;
  status?: string;
  provider?: string;
  version?: string;
  last_connected?: string;
  nodes: number;
  pods: number;
  deployments: number;
  services: number;
  namespaces: number;
  healthStatus: string;
  healthReason?: string;
  reachable: boolean;
  stale?: boolean;
  stale_as_of?: string;
  error_message?: string;
  summary_unavailable?: boolean;
  /** cluster-connection-state plan, Task 2/7: same freshness fields
   * presence.RegisteredCluster already exposes, so Fleet and Picker rows
   * can render identical "last seen" copy. */
  last_checked_at?: string;
  last_success_at?: string;
  last_error?: string;
}

export interface BackendFleetOverview {
  clusters: BackendFleetClusterInfo[];
  totals: {
    nodes: number;
    pods: number;
    deployments: number;
    namespaces: number;
    healthy: number;
    degraded: number;
    unhealthy: number;
  };
}

/** Cluster summary shape from GET /api/v1/clusters/{clusterId}/summary (matches backend ClusterSummary). */
export interface BackendClusterSummary {
  id: string;
  name: string;
  node_count: number;
  namespace_count: number;
  pod_count: number;
  pod_status?: {
    running: number;
    pending: number;
    failed: number;
    succeeded: number;
    total_restarts: number;
  };
  deployment_count: number;
  service_count: number;
  statefulset_count?: number;
  replicaset_count?: number;
  daemonset_count?: number;
  job_count?: number;
  cronjob_count?: number;
  health_status: string;
  health_reason?: string;
  /** True when the live cluster fetch succeeded. False → apiserver/network unreachable. */
  reachable?: boolean;
  /** When reachable=false, the underlying cause surfaced by the backend. */
  error_message?: string;
  /** True when counts come from the backend's last-known-good cache (live fetch failed). */
  stale?: boolean;
  /** ISO timestamp of the cached snapshot; set only when stale=true. */
  stale_as_of?: string;
  /** How many of this cluster's resource-kind caches have finished their
   *  initial sync right now, out of how many are registered — lets the UI
   *  show real warm-up progress ("18/26 resource caches ready") instead of
   *  an undifferentiated spinner during a brand-new connection. Both
   *  omitted/0 when no informer cache exists yet for this cluster. */
  informer_caches_synced?: number;
  informer_caches_total?: number;
  /** Resource kinds (lowercase, e.g. "pods", "replicasets") whose count in
   *  THIS response is not confirmed current — the kind's cache hadn't
   *  finished its first sync yet, or its live-API fallback failed/timed
   *  out. `reachable` can still be true while specific kinds are
   *  incomplete. Every consumer of a per-kind count (sidebar badges,
   *  health score, capacity card) must treat a kind listed here as
   *  "unknown right now," never as a confirmed zero. */
  incomplete_kinds?: string[];
}

/** Cluster overview shape from GET /api/v1/clusters/{clusterId}/overview (dashboard snapshot). */
export interface ClusterOverview {
  health: {
    score: number;
    grade: string;
    status: string;
  };
  counts: {
    nodes: number;
    pods: number;
    namespaces: number;
    deployments: number;
  };
  pod_status: {
    running: number;
    pending: number;
    failed: number;
    succeeded: number;
  };
  alerts: {
    warnings: number;
    critical: number;
    top_3: Array<{ reason: string; resource: string; namespace: string }>;
  };
  utilization?: {
    cpu_percent: number;
    memory_percent: number;
    cpu_cores: number;
    memory_gib: number;
  };
  /** False for the brief window between a cluster's informers starting and
   *  their first full sync completing — during that window `health`/
   *  `counts` are a fixed placeholder (100/Grade A/healthy, all zeros),
   *  not a real computed result. User-reported regression (2026-12-06):
   *  a Dashboard showed "100, Grade A, Good State" directly beside "0
   *  nodes, 0 active pods" for the same cluster because nothing told the
   *  placeholder apart from a genuine result. The backend always sends
   *  this field now, but it's typed optional here so an older cached
   *  response or a test fixture missing it is ALSO correctly treated as
   *  not-confirmed — consumers must check `=== true`, never `!== false`,
   *  so `undefined` doesn't get silently trusted as ready. */
  ready?: boolean;
}

/** Workloads overview from GET /api/v1/clusters/{clusterId}/workloads */
export interface WorkloadsOverview {
  pulse: {
    total: number;
    healthy: number;
    warning: number;
    critical: number;
    optimal_percent: number;
  };
  workloads: Array<{
    kind: string;
    name: string;
    namespace: string;
    status: string;
    ready: number;
    desired: number;
    pressure: string;
  }>;
  alerts: {
    warnings: number;
    critical: number;
    top_3: Array<{ reason: string; resource: string; namespace: string }>;
  };
  /** True when one or more resource lists (deployments, pods, etc.) failed to
   *  load and were omitted from this response — the pulse/workload counts
   *  below are an undercount, not a genuinely empty cluster. */
  data_partial?: boolean;
}

/** GET /api/v1/capabilities */
export interface BackendCapabilities {
  resource_topology_kinds?: string[];
}

/** List response shape from GET /api/v1/clusters/{clusterId}/resources/{kind} (matches backend). */
export interface BackendResourceListResponse {
  kind?: string;
  apiVersion?: string;
  metadata?: { resourceVersion?: string; continue?: string; remainingItemCount?: number; total?: number; facets?: Record<string, number> };
  items: Record<string, unknown>[];
}

/** Rollout history entry from GET .../deployments/{namespace}/{name}/rollout-history */
export interface RolloutHistoryRevision {
  revision: number;
  creationTimestamp: string;
  changeCause: string;
  podTemplateHash: string;
  ready: number;
  desired: number;
  available: number;
  name: string;
  /** Container images from ReplicaSet pod template (order preserved). */
  images?: string[];
  /** Seconds from this revision's creation until the next revision (rollout duration); 0 for current. */
  durationSeconds?: number;
}

/** Search result item from GET /api/v1/clusters/{clusterId}/search */
export interface SearchResultItem {
  kind: string;
  name: string;
  namespace?: string;
  path: string;
}

export interface SearchResponse {
  results: SearchResultItem[];
}

/** Ref shape for consumers API (namespace/name). */
export interface ConsumersRef {
  namespace: string;
  name: string;
}

/** Response from GET .../configmaps|secrets/{namespace}/{name}/consumers */
export interface ConsumersResponse {
  pods: ConsumersRef[];
  deployments: ConsumersRef[];
  statefulSets: ConsumersRef[];
  daemonSets: ConsumersRef[];
  jobs: ConsumersRef[];
  cronJobs: ConsumersRef[];
}

/** TLS cert info from GET .../secrets/{namespace}/{name}/tls-info */
export interface TLSSecretInfo {
  issuer?: string;
  subject?: string;
  validFrom?: string;
  validTo?: string;
  daysRemaining: number;
  hasValidCert: boolean;
  error?: string;
}

/** Result type for node drain. */
export interface NodeDrainResult {
  evicted: string[];
  skipped: string[];
  errors: string[];
}

/** Event shape from GET /api/v1/clusters/{clusterId}/events (matches backend models.Event). */
export interface BackendEvent {
  id: string;
  name: string;
  event_namespace: string;
  type: string;
  reason: string;
  message: string;
  resource_kind: string;
  resource_name: string;
  namespace: string;
  first_timestamp: string;
  last_timestamp: string;
  count: number;
  source_component?: string;
  historical?: boolean;
}

/** Per-container metrics from pod metrics API. */
export interface BackendContainerMetrics {
  name: string;
  cpu: string;
  memory: string;
}

/** Pod metrics shape from GET /api/v1/clusters/{clusterId}/metrics/{namespace}/{pod}. */
export interface BackendPodMetrics {
  name: string;
  namespace: string;
  CPU: string;
  Memory: string;
  containers?: BackendContainerMetrics[];
}

/** Node metrics shape from GET /api/v1/clusters/{clusterId}/metrics/nodes/{nodeName}. */
export interface BackendNodeMetrics {
  name: string;
  CPU: string;
  Memory: string;
}

/** Deployment metrics: aggregated + per-pod from GET .../metrics/{namespace}/deployment/{name}. */
export interface BackendDeploymentMetrics {
  deploymentName: string;
  namespace: string;
  podCount: number;
  totalCPU: string;
  totalMemory: string;
  pods: BackendPodMetrics[];
}

/** Per-pod entry in unified metrics summary (backend sends lowercase cpu/memory). */
export interface BackendMetricsSummaryPod {
  name: string;
  namespace?: string;
  cpu: string;
  memory: string;
  containers?: BackendContainerMetrics[];
  network_rx_bytes?: number;
  network_tx_bytes?: number;
}

/** Unified metrics summary: one API for pod, node, deployment, replicaset, statefulset, daemonset, job, cronjob. */
export interface BackendMetricsSummary {
  cluster_id: string;
  namespace: string;
  resource_type: string;
  resource_name: string;
  total_cpu: string;
  total_memory: string;
  total_network_rx?: number;
  total_network_tx?: number;
  pod_count: number;
  pods?: BackendMetricsSummaryPod[];
  source?: string;
  warning?: string;
}

/** Response from GET .../metrics/summary. Always 200; use error_code for "no data" reasons (no silent failures). */
export interface BackendMetricsQueryResult {
  summary?: BackendMetricsSummary;
  error?: string;
  error_code?: string;
  query_ms?: number;
  cache_hit?: boolean;
}

export interface MetricsHistoryPoint {
  ts: number;
  cpu_milli: number;
  memory_mib: number;
  network_rx?: number;
  network_tx?: number;
}

export interface MetricsHistoryResponse {
  points: MetricsHistoryPoint[];
  interval_sec: number;
}

/** Response from POST /clusters/{clusterId}/shell */
export interface ShellCommandResult {
  stdout: string;
  stderr: string;
  exitCode: number;
}

/** Response from POST /clusters/{clusterId}/kcli/exec */
export interface KCLIExecResult {
  stdout: string;
  stderr: string;
  exitCode: number;
}

/** Response from GET /api/v1/clusters/{clusterId}/shell/complete?line=... */
export interface ShellCompleteResult {
  completions: string[];
}

/** Response from GET /api/v1/clusters/{clusterId}/shell/status */
export interface ShellStatusResult {
  clusterId: string;
  clusterName: string;
  context: string;
  namespace: string;
  kcliAvailable: boolean;
  aiEnabled: boolean;
}

/** Response from GET /api/v1/clusters/{clusterId}/kcli/tui/state */
// eslint-disable-next-line @typescript-eslint/no-empty-object-type
export interface KCLITUIStateResult extends ShellStatusResult { }

/** Project shape from GET /api/v1/projects (list includes cluster_count, namespace_count) */
export interface BackendProject {
  id: string;
  name: string;
  description: string;
  created_at?: string;
  updated_at?: string;
  cluster_count?: number;
  namespace_count?: number;
}

/** Project with clusters and namespaces from GET /api/v1/projects/{projectId} */
export interface BackendProjectWithDetails extends BackendProject {
  clusters: Array<{
    project_id: string;
    cluster_id: string;
    cluster_name: string;
    cluster_status: string;
    cluster_provider: string;
  }>;
  namespaces: Array<{
    project_id: string;
    cluster_id: string;
    namespace_name: string;
    team: string;
    cluster_name: string;
  }>;
}

// ── Port Forward ──────────────────────────────────────────────────────────────

export interface PortForwardStartRequest {
  resourceType: 'pod' | 'service';
  name: string;
  namespace: string;
  localPort: number;
  remotePort: number;
}

export interface PortForwardStartResponse {
  sessionId: string;
  localPort: number;
  status: string;
}

// ── File Transfer ────────────────────────────────────────────────────────

/** A single file/directory entry from the container filesystem. */
export interface ContainerFileEntry {
  name: string;
  type: 'file' | 'dir' | 'link' | 'other';
  size: number;
  modified: string;
}

/** Response from listing a container directory. Bounded server-side
 * (file_transfer.go's maxLsEntries) — truncated/totalCount tell the
 * frontend when a directory has more entries than were returned, instead
 * of silently showing an incomplete listing as if it were complete. */
export interface ListContainerFilesResult {
  entries: ContainerFileEntry[];
  truncated: boolean;
  totalCount: number;
}

// ---- Blast Radius Types (v2 — camelCase) ----

export interface ResourceRef {
  kind: string;
  name: string;
  namespace: string;
}

export interface ScoringFactor {
  name: string;
  value: string;
  effect: number;
  note: string;
}

export interface SubScoreDetail {
  score: number;
  factors: ScoringFactor[];
  source?: string;
  confidence?: string;
}

export interface SubScores {
  resilience: SubScoreDetail;
  exposure: SubScoreDetail;
  recovery: SubScoreDetail;
  impact: SubScoreDetail;
}

export interface ScoreBreakdown {
  resilience: SubScoreDetail;
  exposure: SubScoreDetail;
  recovery: SubScoreDetail;
  impact: SubScoreDetail;
  overall: number;
  level: string;
}

export interface ImpactSummary {
  brokenCount: number;
  degradedCount: number;
  selfHealingCount: number;
  totalWorkloads: number;
  capacityNotes: string[];
}

export interface ServiceImpact {
  service: ResourceRef;
  classification: 'broken' | 'degraded' | 'self-healing';
  totalEndpoints: number;
  remainingEndpoints: number;
  threshold: number;
  thresholdSource: string;
  note: string;
}

export interface IngressImpact {
  ingress: ResourceRef;
  classification: string;
  host: string;
  backendService: string;
  note: string;
}

export interface ConsumerImpact {
  workload: ResourceRef;
  classification: string;
  dependsOn: string;
  note: string;
}

export interface ServiceImpactAudit {
  service: string;
  totalEndpoints: number;
  lostEndpoints: number;
  remainingPercent: number;
  threshold: number;
  thresholdSource: string;
  classification: string;
}

export interface AuditTrail {
  timestamp: string;
  targetResource: ResourceRef;
  failureMode: string;
  graphStalenessMs: number;
  traceDataAgeMs?: number;
  lostPods: ResourceRef[];
  serviceImpacts: ServiceImpactAudit[];
  ingressImpacts: IngressImpact[];
  consumerImpacts?: ConsumerImpact[];
  scoreBreakdown: ScoreBreakdown;
  clusterWorkloadCount: number;
  coverageLevel: string;
}

export interface Remediation {
  type: string;
  description: string;
  priority: 'critical' | 'high' | 'medium' | 'low';
  impact: string;
}

export interface BlastRadiusResult {
  targetResource: ResourceRef;
  failureMode: string;
  blastRadiusPercent: number;
  criticalityScore: number;
  criticalityLevel: 'critical' | 'high' | 'medium' | 'low';
  subScores: SubScores;
  impactSummary: ImpactSummary;
  affectedServices: ServiceImpact[];
  affectedIngresses?: IngressImpact[];
  affectedConsumers?: ConsumerImpact[];
  scoreBreakdown: ScoreBreakdown;
  verdict: string;
  auditTrail?: AuditTrail;
  coverageLevel: string;
  coverageNote?: string;
  replicaCount: number;
  isSPOF: boolean;
  hasHPA: boolean;
  hasPDB: boolean;
  isIngressExposed: boolean;
  ingressHosts: string[];
  remediations: Remediation[];
  fanIn: number;
  fanOut: number;
  totalAffected: number;
  affectedNamespaces: number;
  waves: BlastWave[];
  dependencyChain: BlastDependencyEdge[];
  riskIndicators: RiskIndicator[];
  graphNodeCount: number;
  graphEdgeCount: number;
  graphStalenessMs: number;
}

export interface BlastWave {
  depth: number;
  resources: AffectedResource[];
}

export interface AffectedResource {
  kind: string;
  name: string;
  namespace: string;
  impact: 'direct' | 'transitive';
  waveDepth: number;
  failurePath: PathHop[];
}

export interface PathHop {
  from: ResourceRef;
  to: ResourceRef;
  edgeType: string;
  detail: string;
}

export interface RiskIndicator {
  severity: 'critical' | 'warning' | 'info';
  title: string;
  detail: string;
}

export interface BlastDependencyEdge {
  source: ResourceRef;
  target: ResourceRef;
  type: string;
  detail?: string;
}

export interface GraphStatus {
  ready: boolean;
  nodeCount: number;
  edgeCount: number;
  namespaceCount: number;
  lastRebuildMs: number;
  stalenessMs: number;
  rebuildCount: number;
  error?: string;
}

export interface BlastRadiusSummaryEntry {
  resource: ResourceRef;
  criticalityScore: number;
  criticalityLevel: string;
  blastRadiusPercent: number;
  fanIn: number;
  isSPOF: boolean;
  affectedNamespaces: number;
}
