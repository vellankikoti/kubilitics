/**
 * Shared kubeconfig parsing utilities.
 *
 * Used by ContextPicker, ClusterConnect, and WelcomeAddCluster
 * to avoid duplicating YAML parsing and base64 encoding logic.
 */
import yaml from 'js-yaml';

/**
 * Extract the best context name from a kubeconfig YAML string.
 * Prefers `current-context`; falls back to the first `contexts[].name`.
 */
export function extractContextFromKubeconfig(text: string): string {
  try {
    const doc = yaml.load(text) as Record<string, unknown> | null;
    if (!doc || typeof doc !== 'object') return '';
    if (typeof doc['current-context'] === 'string' && doc['current-context']) {
      return doc['current-context'];
    }
    const contextsRaw = doc['contexts'];
    if (Array.isArray(contextsRaw) && contextsRaw.length > 0) {
      const first = contextsRaw[0] as Record<string, unknown>;
      if (typeof first['name'] === 'string' && first['name']) return first['name'];
    }
    return '';
  } catch {
    return '';
  }
}

/**
 * Parse all context names from a kubeconfig YAML string.
 * Returns deduplicated context names and the current-context value.
 */
export function parseKubeconfigContexts(text: string): { contexts: string[]; currentContext: string } {
  try {
    const doc = yaml.load(text) as Record<string, unknown> | null;
    if (!doc || typeof doc !== 'object') return { contexts: [], currentContext: '' };

    const currentContext = typeof doc['current-context'] === 'string' ? doc['current-context'] : '';

    const contextsRaw = doc['contexts'];
    const contexts: string[] = [];
    if (Array.isArray(contextsRaw)) {
      for (const entry of contextsRaw) {
        if (entry && typeof entry === 'object' && typeof (entry as Record<string, unknown>)['name'] === 'string') {
          const name = ((entry as Record<string, unknown>)['name'] as string).trim();
          if (name && !contexts.includes(name)) contexts.push(name);
        }
      }
    }
    return { contexts, currentContext };
  } catch {
    return { contexts: [], currentContext: '' };
  }
}

/**
 * Derive a human-friendly cluster name from a raw kubeconfig context name,
 * for DISPLAY ONLY.
 *
 * IMPORTANT: never feed `display` into anything that keys/dedupes clusters.
 * The backend's LogicalIdentity.Key() (kubilitics-backend/internal/cluster/
 * identity/logical.go) is `Name + "|" + ServerURL` with Name being this exact
 * raw context string — rewriting it anywhere identity flows through would
 * reintroduce the split-identity class of bug documented in
 * docs/ai/KNOWN-ISSUES.md ("P0 — unreachable-cluster identity collision").
 * `full` is always the untouched input, so callers can still key off it.
 *
 * Some providers (observed: IBM Cloud / OpenShift clusters reached through a
 * private API gateway) generate context names shaped like
 * `<pag-endpoint-host>--<cluster-name>--<opaque-cluster-id>`, e.g.
 * "1457a9b2-d5ff-...-us-south.pag.appdomain.cloud--prod-au-syd-ocp--cvcjjoos0en7jeeark50".
 * Rendered verbatim, the part a human actually wants (the cluster name) is
 * buried in the middle behind a long noisy hostname, and gets truncated away
 * in any fixed-width UI. When the shape matches, surface the cluster name
 * first and the id last instead; otherwise fall back to the raw name as-is.
 */
export function getFriendlyClusterName(rawName: string): { display: string; full: string } {
  const full = rawName ?? '';
  if (!full) return { display: full, full };

  const parts = full.split('--');
  if (parts.length === 3) {
    const [endpoint, name, id] = parts;
    const looksLikeEndpointHost = endpoint.split('.').length >= 3;
    const looksLikeClusterName = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/i.test(name);
    const looksLikeOpaqueId = /^[a-z0-9]{10,}$/i.test(id);
    if (looksLikeEndpointHost && looksLikeClusterName && looksLikeOpaqueId) {
      return { display: `${name} · ${id}`, full };
    }
  }

  // IBM Cloud endpoint contexts, in every separator style seen in the wild:
  //   --<host>--IAM#user · default--<host>--IAM#user · /<host>/IAM#user
  if (/containers-cloud-ibm-com/i.test(full)) {
    const segs = full.split(/--|\//).filter(Boolean);
    const hostIdx = segs.findIndex((p) => /containers-cloud-ibm-com/i.test(p));
    const user = hostIdx >= 0 ? segs.slice(hostIdx + 1).join(' · ') : '';
    if (user) return { display: `IBM Cloud · ${user}`, full };
  }

  // OpenShift-on-IBM style: <cluster-name>--<opaque-cluster-id>--<user>
  if (parts.length === 3) {
    const [name, id, user] = parts;
    if (name && user && !name.includes('.') && /^[a-z0-9]{10,}$/i.test(id)) {
      return { display: `${name} · ${user}`, full };
    }
  }

  // <api-host>/<cluster-label>[/…]: the label is what a human wants, the host is noise.
  if (full.includes('/')) {
    const [first, ...rest] = full.split('/');
    const label = rest.filter(Boolean).join(' · ');
    if (first.includes('.') && /^[a-z0-9.-]+(:\d+)?$/i.test(first) && label) {
      return { display: label, full };
    }
  }
  return { display: full, full };
}

/**
 * Encode a Uint8Array to standard base64 (with padding).
 * Compatible with Go's base64.StdEncoding.
 */
export function bytesToBase64(bytes: Uint8Array): string {
  let binary = '';
  const chunkSize = 8192;
  for (let i = 0; i < bytes.length; i += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunkSize));
  }
  return btoa(binary);
}

/**
 * Encode a UTF-8 string to standard base64.
 */
export function stringToBase64(text: string): string {
  return bytesToBase64(new TextEncoder().encode(text));
}
