/**
 * Fetches cluster list from Kubilitics backend (GET /api/v1/clusters).
 * 
 * Performance optimization: Removed gateOnHealth - use circuit breaker instead.
 * This allows clusters query to run in parallel with health check, reducing startup time.
 * Circuit breaker prevents request storms when backend is down.
 */
import { useQuery } from '@tanstack/react-query';
import { useBackendConfigStore, getEffectiveBackendBaseUrl } from '@/stores/backendConfigStore';
import { getClusters } from '@/services/backendApiClient';
import { useBackendCircuitOpen } from '@/hooks/useBackendCircuitOpen';

// Matches useFleetOverview's FLEET_POLL_INTERVAL. These two hooks read from
// different backend endpoints (/clusters vs /fleet/overview) with no shared
// cache, so without matching polling cadence this one — previously
// focus/mount-only, no refetchInterval — could stay stale indefinitely
// relative to Fleet's self-healing 30s poll after any backend blip or
// external cluster change, making the sidebar/header cluster list disagree
// with the Fleet page for however long the user leaves the tab/window alone.
const CLUSTER_LIST_POLL_INTERVAL = 30_000;

export interface UseClustersFromBackendOptions {
  /** @deprecated Use circuit breaker instead - removed health gating for parallel execution */
  gateOnHealth?: boolean;
}

export function useClustersFromBackend(options?: UseClustersFromBackendOptions) {
  const stored = useBackendConfigStore((s) => s.backendBaseUrl);
  const backendBaseUrl = getEffectiveBackendBaseUrl(stored);
  const isConfigured = useBackendConfigStore((s) => s.isBackendConfigured());
  const circuitOpen = useBackendCircuitOpen();

  // Removed gateOnHealth - circuit breaker handles backend down scenarios
  // This allows clusters query to run in parallel with health check
  const enabled = isConfigured && !circuitOpen;

  return useQuery({
    queryKey: ['backend', 'clusters', backendBaseUrl],
    queryFn: () => getClusters(backendBaseUrl),
    enabled,
    staleTime: 60_000, // Allow showing stale data immediately
    // Self-heal on the same cadence as Fleet's overview poll — see
    // CLUSTER_LIST_POLL_INTERVAL's comment above. Only fires while `enabled`
    // is true, so this doesn't add traffic when the circuit breaker is open.
    refetchInterval: CLUSTER_LIST_POLL_INTERVAL,
    // Use placeholderData to show cached clusters immediately while fresh data loads
    placeholderData: (previousData) => previousData,
    // Retry with exponential backoff - circuit breaker will prevent storms
    retry: 2,
    retryDelay: (attemptIndex) => Math.min(1000 * 2 ** attemptIndex, 5000),
  });
}
