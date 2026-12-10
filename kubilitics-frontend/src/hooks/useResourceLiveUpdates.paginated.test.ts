/**
 * Regression: server-paginated list pages (Pods, Deployments, …) use query keys
 * ['backend','resources-paginated', clusterId, project, kind, ...]. The live
 * update hook only matched 'resources', so those tables never refetched on a
 * WebSocket event or after a reconnect and stayed stale until the 5-minute poll.
 */
import { describe, it, expect, vi } from 'vitest';
import { renderHook } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import React from 'react';
import type { ReactNode } from 'react';

let onMessage: ((d: Record<string, unknown>) => void) | undefined;
let onReconnect: (() => void) | undefined;

vi.mock('./useBackendWebSocket', () => ({
  useBackendWebSocket: (o: { onMessage?: typeof onMessage; onReconnect?: typeof onReconnect }) => {
    onMessage = o.onMessage;
    onReconnect = o.onReconnect;
    return { connected: true };
  },
}));

import { useResourceLiveUpdates } from './useResourceLiveUpdates';

const wrap = (qc: QueryClient) => ({ children }: { children: ReactNode }) =>
  React.createElement(QueryClientProvider, { client: qc }, children);

function setup() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 60_000 } } });
  qc.setQueryData(['backend', 'resources', 'c1', 'no-project', 'pods', null, '', 100], { items: [] });
  qc.setQueryData(['backend', 'resources-paginated', 'c1', 'no-project', 'pods', '', 10, 0], { items: [] });
  qc.setQueryData(['backend', 'resources-paginated', 'c1', 'no-project', 'services', '', 10, 0], { items: [] });
  qc.setQueryData(['backend', 'resources-paginated', 'c2', 'no-project', 'pods', '', 10, 0], { items: [] });
  return { qc };
}

describe('useResourceLiveUpdates — paginated list queries', () => {
  it('marks resources-paginated queries of the event kind + cluster invalidated', () => {
    vi.useFakeTimers();
    const { qc } = setup();
    renderHook(() => useResourceLiveUpdates({ clusterId: 'c1' }), { wrapper: wrap(qc) });
    onMessage!({ type: 'resource_update', event: 'ADDED', resource: { type: 'Pod', data: { uid: 'u1' } } });
    vi.advanceTimersByTime(300);
    const inv = (k: unknown[]) => qc.getQueryCache().find({ queryKey: k })!.state.isInvalidated;
    expect(inv(['backend', 'resources', 'c1', 'no-project', 'pods', null, '', 100])).toBe(true);
    expect(inv(['backend', 'resources-paginated', 'c1', 'no-project', 'pods', '', 10, 0])).toBe(true);
    // unrelated kind / other cluster stay fresh
    expect(inv(['backend', 'resources-paginated', 'c1', 'no-project', 'services', '', 10, 0])).toBe(false);
    expect(inv(['backend', 'resources-paginated', 'c2', 'no-project', 'pods', '', 10, 0])).toBe(false);
    vi.useRealTimers();
  });

  it('invalidates every paginated list of the cluster after a reconnect', () => {
    const { qc } = setup();
    renderHook(() => useResourceLiveUpdates({ clusterId: 'c1' }), { wrapper: wrap(qc) });
    onReconnect!();
    const inv = (k: unknown[]) => qc.getQueryCache().find({ queryKey: k })!.state.isInvalidated;
    expect(inv(['backend', 'resources-paginated', 'c1', 'no-project', 'pods', '', 10, 0])).toBe(true);
    expect(inv(['backend', 'resources-paginated', 'c1', 'no-project', 'services', '', 10, 0])).toBe(true);
    expect(inv(['backend', 'resources-paginated', 'c2', 'no-project', 'pods', '', 10, 0])).toBe(false);
  });
});
