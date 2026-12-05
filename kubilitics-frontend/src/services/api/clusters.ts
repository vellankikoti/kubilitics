/**
 * Cluster CRUD, summary, overview, reconnect, kubeconfig, capabilities, workloads.
 */
import { isTauri } from '@/lib/tauri';
import { useKubeconfigStore } from '@/stores/kubeconfigSourceStore';
import {
  backendRequest,
  BackendApiError,
  API_PREFIX,
  isBackendCircuitOpen,
  isNetworkError,
  isCORSError,
  isBackendEverReady,
  markBackendUnavailable,
  resetBackendCircuit,
} from './client';
import type {
  BackendCluster,
  BackendClusterSummary,
  BackendFleetOverview,
  ClusterOverview,
  WorkloadsOverview,
  BackendCapabilities,
} from './types';

/**
 * GET /api/v1/capabilities — backend capabilities (e.g. resource_topology_kinds).
 */
export async function getCapabilities(baseUrl: string): Promise<BackendCapabilities> {
  return backendRequest<BackendCapabilities>(baseUrl, 'capabilities');
}

/**
 * GET /api/v1/clusters — list all clusters.
 */
export async function getClusters(baseUrl: string): Promise<BackendCluster[]> {
  return backendRequest<BackendCluster[]>(baseUrl, 'clusters');
}

/**
 * GET /api/v1/fleet/overview — FLEET-N1 (docs/FLEET-N1-IMPLEMENTATION.md):
 * one request for the whole fleet's cluster list + per-cluster health
 * summaries + aggregate totals, server-side. Replaces useFleetOverview.ts's
 * previous pattern of GET /clusters followed by N parallel
 * GET /clusters/{id}/summary calls, one per cluster.
 */
export async function getFleetOverview(baseUrl: string): Promise<BackendFleetOverview> {
  return backendRequest<BackendFleetOverview>(baseUrl, 'fleet/overview');
}

/**
 * GET /api/v1/clusters/discover — scan kubeconfig for new clusters.
 */
export async function discoverClusters(baseUrl: string): Promise<BackendCluster[]> {
  return backendRequest<BackendCluster[]>(baseUrl, 'clusters/discover');
}

/**
 * GET /api/v1/clusters/{clusterId}/features/metallb — returns { installed: boolean }.
 */
export async function getClusterFeatureMetallb(
  baseUrl: string,
  clusterId: string
): Promise<{ installed: boolean }> {
  const path = `clusters/${encodeURIComponent(clusterId)}/features/metallb`;
  return backendRequest<{ installed: boolean }>(baseUrl, path);
}

/**
 * GET /api/v1/clusters/{clusterId}/summary — cluster statistics (node_count, namespace_count, pod_count, etc.).
 * Optional projectId: when set, counts are restricted to that project's namespaces in the cluster.
 *
 * Backend wire shape after onboarding-v2 Phase 4 is the resilient envelope:
 *   {data:{...summaryFields}, reachable, stale, stale_as_of, error_message, health_status}
 * This client unwraps `.data` and merges the envelope status fields into the
 * flat `BackendClusterSummary` so existing consumers (Sidebar, Dashboard,
 * FleetOverview) don't need to change their per-field reads.
 */
export async function getClusterSummary(
  baseUrl: string,
  clusterId: string,
  projectId?: string
): Promise<BackendClusterSummary> {
  const search = projectId ? `?projectId=${encodeURIComponent(projectId)}` : '';
  const path = `clusters/${encodeURIComponent(clusterId)}/summary${search}`;
  const envelope = await backendRequest<{
    data?: BackendClusterSummary;
    reachable?: boolean;
    stale?: boolean;
    stale_as_of?: string;
    error_message?: string;
    health_status?: string;
  }>(baseUrl, path);

  // Backward-compat: if the backend ever returns the pre-envelope flat shape
  // (e.g. during rollback or for an older backend build), treat it as-is.
  const looksFlat = envelope && 'node_count' in (envelope as unknown as BackendClusterSummary);
  if (looksFlat) {
    return envelope as unknown as BackendClusterSummary;
  }

  const base = envelope.data ?? ({} as BackendClusterSummary);
  // Merge envelope status fields onto the flat shape consumers already read.
  // Explicit fallbacks preserve pre-envelope semantics — Reachable was optional
  // before; it's still optional here.
  return {
    ...base,
    reachable: envelope.reachable ?? base.reachable,
    stale: envelope.stale ?? base.stale,
    stale_as_of: envelope.stale_as_of ?? base.stale_as_of,
    error_message: envelope.error_message ?? base.error_message,
    health_status: envelope.health_status ?? base.health_status,
  };
}

export async function getClusterOverview(
  baseUrl: string,
  clusterId: string
): Promise<ClusterOverview> {
  const path = `clusters/${encodeURIComponent(clusterId)}/overview`;
  return backendRequest<ClusterOverview>(baseUrl, path);
}

export async function getWorkloadsOverview(
  baseUrl: string,
  clusterId: string
): Promise<WorkloadsOverview> {
  const path = `clusters/${encodeURIComponent(clusterId)}/workloads`;
  return backendRequest<WorkloadsOverview>(baseUrl, path);
}

/**
 * POST /api/v1/clusters — add a cluster (kubeconfig path + context).
 * Backend creates K8s client and registers the cluster; use default kubeconfig path for Docker Desktop (e.g. ~/.kube/config).
 */
export async function addCluster(
  baseUrl: string,
  kubeconfigPath: string,
  context: string
): Promise<BackendCluster> {
  return backendRequest<BackendCluster>(baseUrl, 'clusters', {
    method: 'POST',
    body: JSON.stringify({
      kubeconfig_path: kubeconfigPath,
      context: context || undefined,
    }),
  });
}

/**
 * POST /api/v1/clusters — add a cluster by uploading kubeconfig content (base64).
 * Use when user uploads a file from the browser; backend writes to temp and registers the cluster.
 */
export async function addClusterWithUpload(
  baseUrl: string,
  kubeconfigBase64: string,
  context: string
): Promise<BackendCluster> {
  return backendRequest<BackendCluster>(baseUrl, 'clusters', {
    method: 'POST',
    body: JSON.stringify({
      kubeconfig_base64: kubeconfigBase64,
      context: context || undefined,
    }),
  });
}

/**
 * DELETE /api/v1/presence/kubeconfig-context — permanently remove one
 * context from a real kubeconfig file (desktop/personal mode only; the
 * backend rejects this in in-cluster/Team Server mode and for any path it
 * wasn't itself configured to read — see
 * docs/ai/KNOWN-ISSUES.md's "stale/duplicate cluster entries" entry).
 * Use this to let a user permanently dismiss a dead/duplicate
 * discovered-but-never-registered cluster from the picker — there is no
 * softer "hide" option for these, since they don't have a backend row to
 * flag, only the kubeconfig context itself.
 */
export async function removeKubeconfigContext(
  baseUrl: string,
  kubeconfigPath: string,
  contextName: string
): Promise<void> {
  await backendRequest<void>(baseUrl, 'presence/kubeconfig-context', {
    method: 'DELETE',
    body: JSON.stringify({
      kubeconfig_path: kubeconfigPath,
      context_name: contextName,
    }),
  });
}

/**
 * POST /api/v1/clusters/{clusterId}/reconnect — reset circuit breaker and rebuild K8s client.
 * Returns updated cluster (status "connected" on success).
 * Call this when a cluster shows status "error" to recover without restarting the backend.
 */
export async function reconnectCluster(
  baseUrl: string,
  clusterId: string
): Promise<BackendCluster> {
  // Clear per-cluster circuit so the reconnect attempt is not blocked
  resetBackendCircuit(clusterId);
  return backendRequest<BackendCluster>(
    baseUrl,
    `clusters/${encodeURIComponent(clusterId)}/reconnect`,
    { method: 'POST' }
  );
}

/**
 * DELETE /api/v1/clusters/{clusterId} — unregister a cluster from the backend.
 * Removes the cluster from the DB and in-memory clients. Does not modify kubeconfig.
 */
export async function deleteCluster(
  baseUrl: string,
  clusterId: string
): Promise<void> {
  await backendRequest(
    baseUrl,
    `clusters/${encodeURIComponent(clusterId)}`,
    { method: 'DELETE' }
  );
}

/**
 * Parse Content-Disposition header for filename (e.g. attachment; filename="kubeconfig-cluster.yaml").
 */
function parseContentDispositionFilename(contentDisposition: string | null): string | null {
  if (!contentDisposition) return null;
  const match = contentDisposition.match(/filename\*?=(?:UTF-8'')?"?([^";\n]+)"?/i) ||
    contentDisposition.match(/filename="?([^";\n]+)"?/i);
  return match ? match[1].trim() : null;
}

/**
 * GET /api/v1/clusters/{clusterId}/kubeconfig — returns kubeconfig YAML for the cluster (context-specific).
 * Returns blob and filename (from Content-Disposition when present) for download.
 * P1-12: Uses same auth headers as backendRequest (X-Kubeconfig in Tauri) so backend can authorize.
 */
export async function getClusterKubeconfig(
  baseUrl: string,
  clusterId: string
): Promise<{ blob: Blob; filename: string }> {
  if (isBackendCircuitOpen(clusterId)) {
    throw new BackendApiError(
      `Cluster ${clusterId} temporarily unavailable. Try again in a moment.`,
      0,
      undefined
    );
  }
  const normalizedBase = baseUrl.replace(/\/+$/, '');
  const path = `clusters/${encodeURIComponent(clusterId)}/kubeconfig`;
  const url = `${normalizedBase}${API_PREFIX}/${path}`;

  const headers: Record<string, string> = {};
  if (isTauri()) {
    const { kubeconfigContent } = useKubeconfigStore.getState();
    if (kubeconfigContent) {
      headers['X-Kubeconfig'] = btoa(kubeconfigContent);
    }
  }

  let response: Response;
  try {
    response = await fetch(url, { headers });
  } catch (e) {
    if (isNetworkError(e) && !isCORSError(e) && isBackendEverReady()) markBackendUnavailable();
    throw e;
  }
  if (!response.ok) {
    const body = await response.text();
    throw new BackendApiError(
      `Failed to get kubeconfig: ${response.status}${body ? ` - ${body}` : ''}`,
      response.status,
      body
    );
  }
  const blob = await response.blob();
  const disposition = response.headers.get('Content-Disposition');
  const filename = parseContentDispositionFilename(disposition) || `kubeconfig-${clusterId}.yaml`;
  return { blob, filename };
}
