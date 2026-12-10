/**
 * User report (2026-12-10): on a 32-node / 1,496-pod cluster the Cluster Health
 * card stayed on "Loading cluster health…" for minutes while the Capacity card
 * beside it had already rendered live data. The overview's `ready:false`
 * placeholder gated the whole card even though pod and node lists were loaded.
 * With live lists available the hook must return a real, flagged estimate.
 */
import { describe, it, expect, vi } from 'vitest';
import { renderHook } from '@testing-library/react';
import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

vi.mock('@/stores/clusterPresenceStore', () => ({
  useActiveCluster: () => ({ id: 'c', name: 'c', serverUrl: 'https://x', provider: '' }),
}));
vi.mock('@/stores/backendConfigStore', () => ({
  useBackendConfigStore: (selector?: (s: Record<string, unknown>) => unknown) => {
    const state: Record<string, unknown> = { backendBaseUrl: 'http://localhost:8190', isBackendConfigured: () => true };
    return selector ? selector(state) : state;
  },
  getEffectiveBackendBaseUrl: () => 'http://localhost:8190',
}));
vi.mock('@/hooks/useActiveClusterId', () => ({ useActiveClusterId: () => 'c' }));
vi.mock('@/hooks/useClusterReachability', () => ({ useClusterReachability: () => ({ status: 'connected' as const }) }));
vi.mock('@/hooks/useClusterSummary', () => ({ useClusterSummary: () => ({ data: undefined, isLoading: false, isError: false }) }));
vi.mock('@/services/backendApiClient', () => ({ getEvents: vi.fn(async () => []) }));

const mkPod = (phase: string) => ({ status: { phase, containerStatuses: [{ restartCount: 0 }] } });
const mkNode = () => ({ status: { conditions: [{ type: 'Ready', status: 'True' }] } });

vi.mock('@/hooks/useKubernetes', () => ({
  useK8sResourceList: (kind: string) =>
    kind === 'pods'
      ? { data: { items: [mkPod('Running'), mkPod('Running'), mkPod('Running'), mkPod('Failed')] }, isLoading: false, isError: false }
      : { data: { items: [mkNode(), mkNode()] }, isLoading: false, isError: false },
}));

vi.mock('@/hooks/useClusterOverview', () => ({
  useClusterOverview: () => ({
    isLoading: false,
    data: {
      ready: false,
      health: { score: 100, grade: 'A', status: 'healthy', breakdown: {}, insight: 'placeholder' },
      counts: { nodes: 0, pods: 0, namespaces: 0, deployments: 0 },
    },
  }),
}));

import { useHealthScore } from './useHealthScore';

const wrapper = ({ children }: { children: React.ReactNode }) =>
  React.createElement(QueryClientProvider, { client: new QueryClient() }, children);

describe('useHealthScore while the backend overview is still a not-ready placeholder', () => {
  it('returns a real estimate from live pod/node data instead of loading forever', () => {
    const { result } = renderHook(() => useHealthScore(), { wrapper });
    expect(result.current.isLoading).toBe(false);
    expect(result.current.isEstimate).toBe(true);
    // Computed from the data (1 of 4 pods Failed), NOT the placeholder's fabricated 100/Grade A.
    expect(result.current.insight).not.toBe('placeholder');
    expect(result.current.breakdown.podHealth).toBeLessThan(100);
  });
});
