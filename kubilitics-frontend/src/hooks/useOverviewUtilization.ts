/**
 * Cluster-wide CPU/memory usage from the single /overview response.
 *
 * The backend aggregates metrics-server for the whole cluster in ONE call
 * (Go, real Quantity parsing). The older useClusterUtilization instead listed
 * nodes and then requested metrics per node every 30s — N+1 requests, i.e. 33
 * calls per refresh on a 32-node cluster — only to re-derive what /overview
 * already carries. Dashboard widgets use this instead.
 */
import { useMemo } from 'react';
import { useClusterOverview } from '@/hooks/useClusterOverview';

export interface OverviewUtilization {
  metricsAvailable: boolean;
  cpuPercent: number;
  memoryPercent: number;
  cpuUsedMillicores: number;
  memoryUsedBytes: number;
}

export function useOverviewUtilization(clusterId: string | undefined): { utilization: OverviewUtilization } {
  const overview = useClusterOverview(clusterId);
  const u = overview.data?.utilization;
  return useMemo(
    () => ({
      utilization: {
        metricsAvailable: !!u,
        cpuPercent: u?.cpu_percent ?? 0,
        memoryPercent: u?.memory_percent ?? 0,
        cpuUsedMillicores: Math.round((u?.cpu_cores ?? 0) * 1000),
        memoryUsedBytes: Math.round((u?.memory_gib ?? 0) * 1024 ** 3),
      },
    }),
    [u],
  );
}
