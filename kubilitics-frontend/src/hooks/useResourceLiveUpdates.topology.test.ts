/**
 * Regression: the graph must refresh from live events, but throttled.
 * (After the refetch-storm fix, the throttled refresher lived in a hook that
 * nothing mounted, so the topology silently stopped live-updating.)
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { renderHook } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import React from 'react';
import type { ReactNode } from 'react';

let onMessage: ((d: Record<string, unknown>) => void) | undefined;
vi.mock('./useBackendWebSocket', () => ({
  useBackendWebSocket: (o: { onMessage?: typeof onMessage }) => { onMessage = o.onMessage; return { connected: true }; },
}));
import { useResourceLiveUpdates } from './useResourceLiveUpdates';

const wrap = (qc: QueryClient) => ({ children }: { children: ReactNode }) =>
  React.createElement(QueryClientProvider, { client: qc }, children);

const pod = (event = 'MODIFIED') => ({ type: 'resource_update', event, resource: { type: 'Pod', data: { uid: 'u' } } });

describe('useResourceLiveUpdates — topology refresh', () => {
  let qc: QueryClient;
  let spy: ReturnType<typeof vi.spyOn>;
  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient();
    spy = vi.spyOn(qc, 'invalidateQueries');
    renderHook(() => useResourceLiveUpdates({ clusterId: 'c1' }), { wrapper: wrap(qc) });
  });
  afterEach(() => vi.useRealTimers());

  const topoCalls = () =>
    spy.mock.calls.filter(([f]) => {
      const k = (f as { queryKey?: unknown[] } | undefined)?.queryKey;
      return Array.isArray(k) && k[0] === 'topology';
    }).length;

  it('refreshes the topology on a pod event', () => {
    onMessage!(pod('ADDED'));
    vi.advanceTimersByTime(300);
    expect(topoCalls()).toBeGreaterThanOrEqual(1);
  });

  it('refreshes on an explicit topology_update', () => {
    onMessage!({ type: 'topology_update' });
    vi.advanceTimersByTime(300);
    expect(topoCalls()).toBeGreaterThanOrEqual(1);
  });

  it('does not refresh for shape-neutral kinds (Event, Endpoints, Lease)', () => {
    for (const t of ['Event', 'Endpoints', 'Lease']) {
      onMessage!({ type: 'resource_update', event: 'MODIFIED', resource: { type: t, data: {} } });
    }
    vi.advanceTimersByTime(20_000);
    expect(topoCalls()).toBe(0);
  });

  it('throttles a 200-event burst to a couple of refreshes, not 200', () => {
    for (let i = 0; i < 200; i++) { onMessage!(pod()); vi.advanceTimersByTime(40); } // 8s of churn
    vi.advanceTimersByTime(10_000);
    expect(topoCalls()).toBeGreaterThanOrEqual(1);
    expect(topoCalls()).toBeLessThanOrEqual(4);
  });
});
