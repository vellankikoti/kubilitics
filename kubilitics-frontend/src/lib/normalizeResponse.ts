/**
 * Response normalisation for the backend API (API-2).
 *
 * Go serialises nil slices and maps as `null`. Components then call `.map`,
 * `.slice` or `.length` on them and crash ("null is not an object (evaluating
 * 't.slice')"). The backend now normalises on its side (jsonx), but the UI
 * must not trust that: older sidecars, Helm-deployed hubs on a different
 * version and third-party endpoints can still send `null`.
 *
 * Only well-known collection keys are rewritten. A generic null -> [] would
 * corrupt legitimately nullable scalars/objects (`deletionTimestamp: null`).
 */

const ARRAY_KEYS = new Set([
  'items', 'pods', 'deployments', 'statefulSets', 'daemonSets', 'replicaSets',
  'jobs', 'cronJobs', 'services', 'ingresses', 'nodes', 'edges', 'events',
  'containers', 'initContainers', 'ephemeralContainers', 'ports', 'conditions',
  'namespaces', 'clusters', 'resources', 'findings', 'recommendations',
  'warnings', 'errors', 'issues', 'entries', 'rows', 'results', 'owners',
  'ownerReferences', 'finalizers', 'volumes', 'volumeMounts', 'addresses',
  'subsets', 'rules', 'subjects', 'tolerations', 'imagePullSecrets',
]);

const OBJECT_KEYS = new Set(['labels', 'annotations', 'data', 'stringData', 'selector', 'nodeSelector']);

const MAX_DEPTH = 40;

function walk(node: unknown, depth: number): void {
  if (depth > MAX_DEPTH || node === null || typeof node !== 'object') return;
  if (Array.isArray(node)) {
    for (let i = 0; i < node.length; i++) walk(node[i], depth + 1);
    return;
  }
  const obj = node as Record<string, unknown>;
  for (const key of Object.keys(obj)) {
    const val = obj[key];
    if (val === null) {
      if (ARRAY_KEYS.has(key)) obj[key] = [];
      else if (OBJECT_KEYS.has(key)) obj[key] = {};
    } else if (typeof val === 'object') {
      walk(val, depth + 1);
    }
  }
}

/**
 * Normalises a parsed backend payload in place and returns it.
 * A top-level `null` is returned unchanged: callers distinguish "no body".
 */
export function normalizeResponse<T>(parsed: T): T {
  walk(parsed, 0);
  return parsed;
}

/** Returns `v` if it is an array, otherwise `[]`. Use on any API-derived collection. */
export function asArray<T>(v: readonly T[] | T[] | null | undefined): T[] {
  return Array.isArray(v) ? (v as T[]) : [];
}
