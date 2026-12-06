/**
 * User-reported regression (2026-12-06): a real production Dashboard showed
 * "Cluster Health: 100, Grade A, Good State" directly beside "Cluster
 * Capacity: 0 nodes, 0 active pods" for the SAME cluster at the SAME
 * moment. Root cause: the backend's /overview response during a cluster's
 * initial informer sync is a fixed placeholder (100/Grade A/healthy,
 * all-zero counts) marked `ready: false` — nothing in useHealthScore
 * previously checked that flag, so the placeholder was trusted as a real,
 * confident score. This proves `ready: false` now surfaces as `isLoading`,
 * not as the placeholder's own fabricated 100/Grade A.
 */
import { describe, it, expect, vi } from 'vitest';
import { renderHook, waitFor } from '@testing-library/react';
import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

vi.mock('@/stores/clusterPresenceStore', () => ({
  useActiveCluster: () => ({ id: 'test-cluster-id', name: 'test-cluster', serverUrl: 'https://test', provider: '' }),
}));

vi.mock('@/stores/backendConfigStore', () => ({
  useBackendConfigStore: (selector?: (s: Record<string, unknown>) => unknown) => {
    const state: Record<string, unknown> = { backendBaseUrl: 'http://localhost:8190', isBackendConfigured: () => true };
    return selector ? selector(state) : state;
  },
  getEffectiveBackendBaseUrl: () => 'http://localhost:8190',
}));

vi.mock('@/hooks/useActiveClusterId', () => ({ useActiveClusterId: () => 'test-cluster-id' }));

// This file isolates the `ready` flag's effect specifically — reachability
// is fixed to 'connected' throughout so it can't interfere with that.
vi.mock('@/hooks/useClusterReachability', () => ({
  useClusterReachability: () => ({ status: 'connected' as const }),
}));

vi.mock('@/hooks/useClusterSummary', () => ({
  useClusterSummary: () => ({ data: undefined, isLoading: false, isError: false }),
}));

vi.mock('@/hooks/useKubernetes', () => ({
  useK8sResourceList: () => ({ data: undefined, isLoading: false, isError: false }),
}));

vi.mock('@/services/backendApiClient', () => ({
  getEvents: vi.fn(async () => ({ items: [] })),
}));

// Exactly the placeholder StartClusterCache seeds, with ready:false —
// the real backend shape during a cluster's initial informer sync.
const notReadyOverview = {
  health: {
    score: 100,
    grade: 'A',
    status: 'healthy',
    breakdown: {},
    insight: 'Cluster is operating normally.',
  },
  counts: { nodes: 0, pods: 0, namespaces: 0, deployments: 0 },
  pod_status: { running: 0, pending: 0, failed: 0, succeeded: 0 },
  alerts: { warnings: 0, critical: 0, top_3: [] },
  ready: false,
};

const readyOverview = {
  ...notReadyOverview,
  health: { ...notReadyOverview.health, score: 92 },
  counts: { nodes: 3, pods: 42, namespaces: 5, deployments: 7 },
  ready: true,
};

let overviewData: typeof notReadyOverview = notReadyOverview;

vi.mock('@/hooks/useClusterOverview', () => ({
  useClusterOverview: () => ({ data: overviewData, isLoading: false, isError: false }),
}));

function createWrapper() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  return function Wrapper({ children }: { children: React.ReactNode }) {
    return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
  };
}

describe('useHealthScore — respects the backend overview\'s ready flag', () => {
  it('reports isLoading, not the placeholder\'s 100/Grade A, while ready is false', async () => {
    overviewData = notReadyOverview;
    const { useHealthScore } = await import('./useHealthScore');
    const { result } = renderHook(() => useHealthScore(), { wrapper: createWrapper() });
    await waitFor(() => expect(result.current).toBeDefined());
    expect(result.current.isLoading).toBe(true);
  });

  it('reports the real score once ready flips to true', async () => {
    overviewData = readyOverview;
    const { useHealthScore } = await import('./useHealthScore');
    const { result } = renderHook(() => useHealthScore(), { wrapper: createWrapper() });
    await waitFor(() => expect(result.current).toBeDefined());
    expect(result.current.isLoading).toBe(false);
    expect(result.current.score).toBe(92);
  });
});
