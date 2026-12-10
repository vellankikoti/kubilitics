/**
 * Preflight store — the latest per-cluster verdicts from /api/v1/preflight.
 *
 * Rules that keep the landing page honest:
 *  - a cluster with no verdict yet is "checking", never "unreachable";
 *  - a failed refresh keeps the previous verdicts (and records the error)
 *    instead of blanking the list.
 */
import { create } from 'zustand';
import {
  fetchPreflight,
  recheckPreflight,
  type PreflightResult,
} from '@/services/api/preflight';

interface PreflightStoreState {
  results: Record<string, PreflightResult>;
  inFlight: number;
  lastError: string | null;
  /** True after the first successful load; before that every row is "checking". */
  loadedOnce: boolean;
  load: (baseUrl: string) => Promise<void>;
  recheck: (baseUrl: string, identityKeys?: string[]) => Promise<void>;
}

export const usePreflightStore = create<PreflightStoreState>((set, get) => ({
  results: {},
  inFlight: 0,
  lastError: null,
  loadedOnce: false,

  async load(baseUrl) {
    try {
      const res = await fetchPreflight(baseUrl);
      const results = res && typeof res.results === 'object' && res.results !== null ? res.results : {};
      set({
        results,
        inFlight: typeof res?.in_flight === 'number' ? res.in_flight : 0,
        lastError: null,
        loadedOnce: true,
      });
    } catch (e) {
      set({ lastError: e instanceof Error ? e.message : String(e) });
    }
  },

  async recheck(baseUrl, identityKeys) {
    try {
      await recheckPreflight(baseUrl, identityKeys);
    } catch (e) {
      set({ lastError: e instanceof Error ? e.message : String(e) });
      return;
    }
    await get().load(baseUrl);
  },
}));

/** The verdict for a cluster, or "checking" when the backend has none yet. */
export function verdictFor(results: Record<string, PreflightResult>, key: string): PreflightResult {
  return results[key] ?? { state: 'checking', checked_at: '' };
}

export interface PreflightSummary {
  ready: number;
  needsLogin: number;
  unreachable: number;
  other: number;
  checking: number;
}

/** Counts for the header line: "3 ready · 4 need login · 2 unreachable". */
export function summarize(results: Record<string, PreflightResult>): PreflightSummary {
  const out: PreflightSummary = { ready: 0, needsLogin: 0, unreachable: 0, other: 0, checking: 0 };
  for (const r of Object.values(results)) {
    switch (r.state) {
      case 'ready': out.ready++; break;
      case 'login_required':
      case 'plugin_missing':
      case 'plugin_failed': out.needsLogin++; break;
      case 'unreachable': out.unreachable++; break;
      case 'invalid_config': out.other++; break;
      default: out.checking++;
    }
  }
  return out;
}
