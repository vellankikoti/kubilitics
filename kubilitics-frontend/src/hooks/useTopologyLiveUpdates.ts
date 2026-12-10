/**
 * Task 8.4: Real-time topology updates via WebSocket
 * When backend broadcasts resource_update or topology_update, invalidate topology query
 * so useClusterTopology refetches and the graph updates without full page refresh.
 *
 * NOTE: Resource changes are silently applied — no toast per event. Showing a toast
 * for every pod/deployment change would flood the UI in any real cluster.
 */
import { useCallback, useEffect, useMemo } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useBackendWebSocket } from './useBackendWebSocket';
import { throttleLeadingTrailing } from '@/lib/throttle';

export interface UseTopologyLiveUpdatesOptions {
  clusterId: string | null | undefined;
  enabled?: boolean;
}

/**
 * Minimum gap between topology refetches. A topology build is expensive (up to
 * 35s on large clusters), and every refetch can trigger a full graph relayout,
 * so live updates are throttled hard rather than debounced (FE-1).
 */
const TOPOLOGY_REFRESH_INTERVAL_MS = 8000;

/** Kinds whose churn never changes the graph shape on its own. */
const TOPOLOGY_NEUTRAL_KINDS = new Set(['Event', 'Endpoints', 'Lease']);

/**
 * Subscribes to backend WebSocket; on resource_update or topology_update
 * invalidates ['topology', clusterId, ...] so topology refetches.
 */
export function useTopologyLiveUpdates({
  clusterId,
  enabled = true,
}: UseTopologyLiveUpdatesOptions) {
  const queryClient = useQueryClient();
  const refresh = useMemo(
    () =>
      throttleLeadingTrailing(() => {
        if (clusterId) queryClient.invalidateQueries({ queryKey: ['topology', clusterId] });
      }, TOPOLOGY_REFRESH_INTERVAL_MS),
    [clusterId, queryClient]
  );
  useEffect(() => () => refresh.cancel(), [refresh]);

  const onMessage = useCallback(
    (data: { type?: string; event?: string; resource?: Record<string, unknown> }) => {
      if (!clusterId) return;
      const type = data.type;

      if (type === 'resource_update' || type === 'topology_update') {
        const kind = type === 'resource_update' ? (data.resource?.type as string | undefined) : undefined;
        if (kind && TOPOLOGY_NEUTRAL_KINDS.has(kind)) return;
        refresh();
      }
    },
    [clusterId, refresh]
  );

  useBackendWebSocket({
    clusterId: clusterId ?? null,
    onMessage,
    enabled: enabled && !!clusterId,
  });
}
