import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/services/api/preflight', () => ({
  fetchPreflight: vi.fn(),
  recheckPreflight: vi.fn(),
}));

import { fetchPreflight, recheckPreflight } from '@/services/api/preflight';
import { logicalIdentityKey } from '@/types/resilient';
import { usePreflightStore, verdictFor } from './preflightStore';

const BASE = 'http://localhost:8190';
const ready = { state: 'ready' as const, server_version: 'v1.34.9', checked_at: '2026-12-09T12:00:00Z' };

beforeEach(() => {
  vi.mocked(fetchPreflight).mockReset();
  vi.mocked(recheckPreflight).mockReset();
  usePreflightStore.setState({ results: {}, inFlight: 0, lastError: null, loadedOnce: false });
});

describe('verdictFor', () => {
  it('reports "checking" — never unreachable — when the backend has no verdict yet', () => {
    expect(verdictFor({}, 'a|https://x').state).toBe('checking');
  });
  it('returns the stored verdict when present', () => {
    expect(verdictFor({ 'a|https://x': ready }, 'a|https://x').state).toBe('ready');
  });
});

describe('identity key parity with the Go backend', () => {
  it('normalizes scheme/host case, trailing slash and keeps the port, like identity.LogicalIdentity.Key()', () => {
    expect(logicalIdentityKey({ name: 'staging', serverUrl: 'https://API.Example.com:7202/' })).toBe('staging|https://api.example.com:7202');
  });
});

describe('usePreflightStore.load', () => {
  it('stores results and in-flight count', async () => {
    vi.mocked(fetchPreflight).mockResolvedValue({ results: { k: ready }, in_flight: 2 });
    await usePreflightStore.getState().load(BASE);
    const s = usePreflightStore.getState();
    expect(s.results.k.state).toBe('ready');
    expect(s.inFlight).toBe(2);
    expect(s.loadedOnce).toBe(true);
    expect(s.lastError).toBeNull();
  });

  it('keeps the previous verdicts when a refresh fails, and records the error', async () => {
    vi.mocked(fetchPreflight).mockResolvedValueOnce({ results: { k: ready }, in_flight: 0 });
    await usePreflightStore.getState().load(BASE);
    vi.mocked(fetchPreflight).mockRejectedValueOnce(new Error('backend down'));
    await usePreflightStore.getState().load(BASE);
    const s = usePreflightStore.getState();
    expect(s.results.k.state).toBe('ready');
    expect(s.lastError).toBe('backend down');
  });

  it('clears the error after the next success', async () => {
    vi.mocked(fetchPreflight).mockRejectedValueOnce(new Error('boom'));
    await usePreflightStore.getState().load(BASE);
    vi.mocked(fetchPreflight).mockResolvedValueOnce({ results: {}, in_flight: 0 });
    await usePreflightStore.getState().load(BASE);
    expect(usePreflightStore.getState().lastError).toBeNull();
  });

  it('tolerates a malformed payload (null results) without crashing the page', async () => {
    vi.mocked(fetchPreflight).mockResolvedValue({ results: null, in_flight: 0 } as never);
    await usePreflightStore.getState().load(BASE);
    expect(usePreflightStore.getState().results).toEqual({});
  });
});

describe('usePreflightStore.recheck', () => {
  it('asks the backend to recheck (optionally specific keys) and then reloads', async () => {
    vi.mocked(recheckPreflight).mockResolvedValue(undefined);
    vi.mocked(fetchPreflight).mockResolvedValue({ results: {}, in_flight: 1 });
    await usePreflightStore.getState().recheck(BASE, ['a|https://x']);
    expect(recheckPreflight).toHaveBeenCalledWith(BASE, ['a|https://x']);
    expect(fetchPreflight).toHaveBeenCalledTimes(1);
  });
});

describe('summarize', () => {
  it('counts verdicts for the header line', async () => {
    const { summarize } = await import('./preflightStore');
    const results = {
      a: ready, b: ready,
      c: { state: 'login_required' as const, checked_at: '' },
      d: { state: 'plugin_failed' as const, checked_at: '' },
      e: { state: 'unreachable' as const, checked_at: '' },
      f: { state: 'checking' as const, checked_at: '' },
    };
    expect(summarize(results)).toEqual({ ready: 2, needsLogin: 2, unreachable: 1, other: 0, checking: 1 });
  });
});
