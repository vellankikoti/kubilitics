/**
 * useDashboardResourceHealth — per-resource-type health breakdowns for dashboard tiles.
 *
 * Derives health segments from:
 *   - Backend overview (pod_status) when available
 *   - Direct K8s list queries (status/spec fields) for all 9 tile types
 *
 * Returns segmented data for health bars + status labels.
 */
import { useMemo } from 'react';
import { useK8sResourceList, type KubernetesResource, type ResourceList } from './useKubernetes';
import { useClusterOverview } from './useClusterOverview';
import { useClusterSummaryWithProject } from './useClusterSummary';
import { useBackendConfigStore } from '@/stores/backendConfigStore';
import { useConnectionStatus } from './useConnectionStatus';

import { useActiveClusterId } from '@/hooks/useActiveClusterId';
export interface HealthSegment {
  label: string;
  count: number;
  color: string;    // tailwind bg class for the status dot
  barColor: string;  // hex color for the health bar segment
}

export interface ResourceHealthSummary {
  total: number;
  segments: HealthSegment[];
}

const QUERY_OPTS = {
  refetchInterval: false as const,
  staleTime: 30_000,
  placeholderData: (prev: ResourceList<KubernetesResource> | undefined) => prev,
  // Same limit the list pages and capacity/health widgets use, so every consumer
  // shares ONE cached request per kind (React Query keys include the limit) — and
  // 500 silently truncated any kind larger than that (e.g. 1,496 pods).
  limit: 5000,
};

export function useDashboardResourceHealth() {
  const { isConnected } = useConnectionStatus();
  const clusterId = useActiveClusterId();
  const overview = useClusterOverview(clusterId ?? undefined);

  const enabled = isConnected;
  const nodes = useK8sResourceList<KubernetesResource>('nodes', undefined, { ...QUERY_OPTS, enabled });
  // The overview already carries pod status counts; the full pod list is only a fallback.
  const pods = useK8sResourceList<KubernetesResource>('pods', undefined, { ...QUERY_OPTS, enabled: enabled && !overview.data?.pod_status });
  const deployments = useK8sResourceList<KubernetesResource>('deployments', undefined, { ...QUERY_OPTS, enabled });
  const services = useK8sResourceList<KubernetesResource>('services', undefined, { ...QUERY_OPTS, enabled });
  const daemonsets = useK8sResourceList<KubernetesResource>('daemonsets', undefined, { ...QUERY_OPTS, enabled });
  const namespaces = useK8sResourceList<KubernetesResource>('namespaces', undefined, { ...QUERY_OPTS, enabled });
  // ConfigMaps, Secrets and CronJobs tiles show their count (from /summary) only. They used to
  // fetch each WHOLE list just to draw a decorative distribution bar — the heaviest and least
  // useful requests on the dashboard (Secrets lists especially).

  const health = useMemo(() => {
    const result: Record<string, ResourceHealthSummary> = {};

    // Helper to build segments, filtering out zero counts
    const seg = (label: string, count: number, color: string, barColor: string): HealthSegment | null =>
      count > 0 ? { label, count, color, barColor } : null;
    const compact = (segs: (HealthSegment | null)[]): HealthSegment[] =>
      segs.filter(Boolean) as HealthSegment[];

    // ── Nodes ────────────────────────────────────────
    if (nodes.data?.items) {
      const items = nodes.data.items;
      const ready = items.filter((n) => {
        const conditions = n.status?.conditions as Array<{ type: string; status: string }> | undefined;
        return conditions?.some((c) => c.type === 'Ready' && c.status === 'True');
      }).length;
      result.nodes = {
        total: items.length,
        segments: compact([
          seg('Ready', ready, 'bg-emerald-500', '#22c55e'),
          seg('NotReady', items.length - ready, 'bg-red-500', '#ef4444'),
        ]),
      };
    }

    // ── Pods — prefer backend overview, fall back to direct K8s ──
    const ps = overview.data?.pod_status;
    if (ps) {
      result.pods = {
        total: ps.running + ps.pending + ps.failed + ps.succeeded,
        segments: compact([
          seg('Running', ps.running, 'bg-emerald-500', '#22c55e'),
          seg('Succeeded', ps.succeeded, 'bg-blue-500', '#3b82f6'),
          seg('Pending', ps.pending, 'bg-amber-500', '#f59e0b'),
          seg('Failed', ps.failed, 'bg-red-500', '#ef4444'),
        ]),
      };
    } else if (pods.data?.items) {
      const items = pods.data.items;
      const phase = (p: string) => items.filter((i) => i.status?.phase === p).length;
      const running = phase('Running'), succeeded = phase('Succeeded'), pending = phase('Pending');
      result.pods = {
        total: items.length,
        segments: compact([
          seg('Running', running, 'bg-emerald-500', '#22c55e'),
          seg('Succeeded', succeeded, 'bg-blue-500', '#3b82f6'),
          seg('Pending', pending, 'bg-amber-500', '#f59e0b'),
          seg('Failed', items.length - running - succeeded - pending, 'bg-red-500', '#ef4444'),
        ]),
      };
    }

    // ── Deployments ──────────────────────────────────
    if (deployments.data?.items) {
      const items = deployments.data.items;
      const available = items.filter((d) => {
        const s = d.status;
        return (s?.availableReplicas as number) > 0 && (s?.availableReplicas as number) >= ((s?.replicas as number) ?? 0);
      }).length;
      const progressing = items.filter((d) => {
        const s = d.status;
        return (s?.availableReplicas as number) > 0 && (s?.availableReplicas as number) < ((s?.replicas as number) ?? 0);
      }).length;
      result.deployments = {
        total: items.length,
        segments: compact([
          seg('Available', available, 'bg-emerald-500', '#22c55e'),
          seg('Progressing', progressing, 'bg-amber-500', '#f59e0b'),
          seg('Unavailable', items.length - available - progressing, 'bg-red-500', '#ef4444'),
        ]),
      };
    }

    // ── Services ─────────────────────────────────────
    if (services.data?.items) {
      const items = services.data.items;
      const byType = (t: string) => items.filter((s) => s.spec?.type === t).length;
      const cip = byType('ClusterIP'), np = byType('NodePort'), lb = byType('LoadBalancer');
      result.services = {
        total: items.length,
        segments: compact([
          seg('ClusterIP', cip, 'bg-blue-500', '#3b82f6'),
          seg('NodePort', np, 'bg-violet-500', '#8b5cf6'),
          seg('LoadBalancer', lb, 'bg-amber-500', '#f59e0b'),
          seg('ExternalName', items.length - cip - np - lb, 'bg-slate-400', '#94a3b8'),
        ]),
      };
    }

    // ── DaemonSets ───────────────────────────────────
    if (daemonsets.data?.items) {
      const items = daemonsets.data.items;
      const ready = items.filter((d) => {
        const s = d.status;
        return ((s?.numberReady as number) ?? 0) >= ((s?.desiredNumberScheduled as number) ?? 0) && ((s?.desiredNumberScheduled as number) ?? 0) > 0;
      }).length;
      result.daemonsets = {
        total: items.length,
        segments: compact([
          seg('Ready', ready, 'bg-emerald-500', '#22c55e'),
          seg('Partial', items.length - ready, 'bg-amber-500', '#f59e0b'),
        ]),
      };
    }

    // ── Namespaces ───────────────────────────────────
    if (namespaces.data?.items) {
      const items = namespaces.data.items;
      const active = items.filter((n) => n.status?.phase === 'Active').length;
      result.namespaces = {
        total: items.length,
        segments: compact([
          seg('Active', active, 'bg-emerald-500', '#22c55e'),
          seg('Terminating', items.length - active, 'bg-slate-400', '#94a3b8'),
        ]),
      };
    }

    return result;
  }, [
    overview.data, nodes.data, pods.data, deployments.data, services.data,
    daemonsets.data, namespaces.data,
  ]);

  const isError = [overview, nodes, pods, deployments, services, daemonsets, namespaces]
    .some((q) => q.isError);

  return { health, isLoading: nodes.isLoading || pods.isLoading, isError };
}
