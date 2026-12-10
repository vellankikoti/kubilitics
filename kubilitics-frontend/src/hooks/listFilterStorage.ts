/**
 * Session-scoped persistence for list-page filters (namespace selection and
 * the search box), keyed per cluster AND per list route.
 *
 * Why: filters lived only in React state / the `?ns=` URL param. Opening a
 * resource's detail page and pressing "Back to Pods" navigates to the bare
 * list route, so the filter vanished and the user had to re-pick namespaces
 * out of hundreds each time. sessionStorage survives that navigation (and
 * reloads of the window) without leaking yesterday's filter into tomorrow's
 * session.
 */
const PREFIX = 'kubilitics:list-filter:v1';

export type ListFilterKind = 'ns' | 'search';

export function listFilterKey(kind: ListFilterKind, clusterId: string | null | undefined, pathname: string): string {
  return `${PREFIX}:${kind}:${clusterId ?? 'no-cluster'}:${pathname}`;
}

export function readListFilter(key: string): string | null {
  try {
    return window.sessionStorage.getItem(key);
  } catch {
    return null; // storage disabled / quota — degrade to non-persistent, never throw
  }
}

export function writeListFilter(key: string, value: string | null): void {
  try {
    if (value == null || value === '') window.sessionStorage.removeItem(key);
    else window.sessionStorage.setItem(key, value);
  } catch {
    /* ignore — persistence is best-effort */
  }
}
