import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import { useClusterReachability, UNREACHABLE_GRACE_MS } from './useClusterReachability';
import { useClusterPresenceStore } from '@/stores/clusterPresenceStore';
import type { RegisteredCluster } from '@/types/resilient';

const reg = (o: Partial<RegisteredCluster>): RegisteredCluster => ({
  identity: { name: 't', serverUrl: 'https://127.0.0.1:1' },
  source: 'manual',
  registered_at: '2026-10-12T00:00:00Z',
  reachable: true,
  session_id: 'c1',
  last_checked_at: '2026-10-12T00:00:01Z',
  last_success_at: '2026-10-12T00:00:01Z',
  ...o,
});
const setReg = (o: Partial<RegisteredCluster>) =>
  act(() => useClusterPresenceStore.setState({ registered: [reg(o)] }));

describe('useClusterReachability grace period', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    useClusterPresenceStore.setState({ discovered: [], registered: [], connected: [], activeLogicalIdentity: null, isReady: true });
  });
  afterEach(() => vi.useRealTimers());

  it('a blip of unreachable on a connected cluster does not flip the UI', () => {
    setReg({ reachable: true });
    const { result } = renderHook(() => useClusterReachability('c1'));
    expect(result.current.status).toBe('connected');
    setReg({ reachable: false, last_error: 'context canceled' });
    expect(result.current.status).toBe('connected');
    setReg({ reachable: true });
    act(() => { vi.advanceTimersByTime(UNREACHABLE_GRACE_MS + 1000); });
    expect(result.current.status).toBe('connected');
  });

  it('sustained unreachable flips after the grace period', () => {
    setReg({ reachable: true });
    const { result } = renderHook(() => useClusterReachability('c1'));
    setReg({ reachable: false, last_error: 'connection refused' });
    expect(result.current.status).toBe('connected');
    act(() => { vi.advanceTimersByTime(UNREACHABLE_GRACE_MS + 1000); });
    expect(result.current.status).toBe('unreachable');
  });

  it('a cluster that never connected is reported immediately', () => {
    setReg({ reachable: false, last_success_at: undefined, last_error: 'x' });
    const { result } = renderHook(() => useClusterReachability('c1'));
    expect(result.current.status).toBe('error');
  });
});
