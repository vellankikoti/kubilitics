/**
 * Preflight verdicts — GET/POST /api/v1/preflight.
 *
 * The backend checks every kubeconfig context in the background and answers
 * "can I use this cluster right now, and if not, why?". Observe-only: nothing
 * here logs in or touches credentials.
 */
import { backendRequest } from './client';

export type PreflightState =
  | 'ready'
  | 'login_required'
  | 'unreachable'
  | 'plugin_missing'
  | 'plugin_failed'
  | 'invalid_config'
  | 'checking';

export interface PreflightResult {
  state: PreflightState;
  /** Human-readable cause. Never contains credentials. */
  reason?: string;
  /** Copyable fix suggestion, e.g. `oc login https://…`. Text only. */
  hint?: string;
  server_version?: string;
  latency_ms?: number;
  user?: string;
  checked_at: string;
}

export interface PreflightResponse {
  /** Keyed by logical identity key (`name|normalizedServerUrl`). */
  results: Record<string, PreflightResult>;
  /** Number of clusters still being checked. */
  in_flight: number;
}

export async function fetchPreflight(baseUrl: string): Promise<PreflightResponse> {
  return backendRequest<PreflightResponse>(baseUrl, 'preflight');
}

/** Re-check the given identity keys, or every cluster when omitted. */
export async function recheckPreflight(baseUrl: string, identityKeys?: string[]): Promise<void> {
  await backendRequest<void>(baseUrl, 'preflight/recheck', {
    method: 'POST',
    body: JSON.stringify(identityKeys && identityKeys.length > 0 ? { identity_keys: identityKeys } : {}),
  });
}
