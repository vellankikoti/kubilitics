import { useQuery } from '@tanstack/react-query';
import { apiUrl } from '@/lib/backendUrl';

// AIStatus mirrors kubilitics-ai's HTTP /status response, surfaced via
// kubilitics-backend /api/v1/ai/status. The supervisor-era SidecarStatus
// shape was retired in subproject 3a.
export type AIStatus = {
  state: 'ready' | 'degraded' | 'unavailable' | 'error' | 'unknown';
  version?: string;
  engines?: string[];
  disabled_reason?: string;
  last_error?: string;
};

// Back-compat alias for callsites that still import the old name.
export type SidecarStatus = AIStatus;

// Cadence: a healthy service doesn't need a heartbeat every 5s from two hooks on
// every page (status + capabilities were ~12 requests/min while idle). Poll
// quickly only while the state is in flux, slowly once it is stable.
export function intervalForState(state: AIStatus['state'] | undefined): number {
  switch (state) {
    case 'ready':
      return 30_000;
    case 'degraded':
      return 10_000;
    case 'unavailable':
    case 'error':
      return 30_000;
    default:
      return 10_000; // not yet known / unknown: retry soon, but not hammering
  }
}

export function useAIStatus() {
  return useQuery<AIStatus>({
    queryKey: ['ai', 'status'],
    queryFn: async () => {
      const res = await fetch(apiUrl('/api/v1/ai/status'));
      if (!res.ok) throw new Error(`status ${res.status}`);
      return res.json();
    },
    refetchInterval: (query) => intervalForState(query.state.data?.state),
    staleTime: 0,
  });
}
