/**
 * Shared namespace-filter state for list pages — multi-select (`Set<string>`,
 * empty = "All Namespaces").
 *
 * Source of truth, in order:
 *   1. the URL (`?ns=a,b,c`) — shareable, and what in-page edits write to;
 *   2. the legacy singular `?namespace=<ns>` — a one-time seed used by many
 *      deep links (Namespace detail, related-resources panels, breadcrumbs);
 *   3. session storage for this cluster + list route — restores the filter
 *      when the user returns via a bare link such as "Back to Pods" from a
 *      resource detail page (which carries no query string).
 *
 * Pair with <NamespaceFilter triggerVariant="bar" />.
 */
import { useCallback, useEffect, useRef, useState } from 'react';
import { useLocation, useSearchParams } from 'react-router-dom';
import { useActiveClusterId } from '@/hooks/useActiveClusterId';
import { listFilterKey, readListFilter, writeListFilter } from '@/hooks/listFilterStorage';

function parse(value: string | null): Set<string> {
  return new Set((value ?? '').split(',').filter(Boolean));
}

export function useNamespaceFilter(): [Set<string>, (next: Set<string>) => void] {
  const [searchParams, setSearchParams] = useSearchParams();
  const { pathname } = useLocation();
  const clusterId = useActiveClusterId();
  const storageKey = listFilterKey('ns', clusterId, pathname);

  const initial = (): Set<string> => {
    const nsParam = searchParams.get('ns');
    if (nsParam) return parse(nsParam);
    const legacyNamespace = searchParams.get('namespace');
    if (legacyNamespace) return new Set([legacyNamespace]);
    return parse(readListFilter(storageKey));
  };

  const [selected, setSelectedState] = useState<Set<string>>(initial);

  // Reflect a restored (storage) selection in the URL so the view is shareable
  // and a reload lands on the same filter.
  const restoredFromStorage = useRef(!searchParams.get('ns') && !searchParams.get('namespace') && selected.size > 0);
  useEffect(() => {
    if (!restoredFromStorage.current) return;
    restoredFromStorage.current = false;
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.set('ns', Array.from(selected).join(','));
        return next;
      },
      { replace: true },
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Switching cluster (or list route) swaps in that scope's own saved filter —
  // a namespace picked on cluster A must not silently filter cluster B to nothing.
  const lastKey = useRef(storageKey);
  useEffect(() => {
    if (lastKey.current === storageKey) return;
    lastKey.current = storageKey;
    const restored = parse(readListFilter(storageKey));
    setSelectedState(restored);
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        if (restored.size > 0) next.set('ns', Array.from(restored).join(','));
        else next.delete('ns');
        return next;
      },
      { replace: true },
    );
  }, [storageKey, setSearchParams]);

  const setSelected = useCallback(
    (next: Set<string>) => {
      setSelectedState(next);
      writeListFilter(storageKey, next.size > 0 ? Array.from(next).join(',') : null);
      setSearchParams(
        (prev) => {
          const nextParams = new URLSearchParams(prev);
          if (next.size > 0) nextParams.set('ns', Array.from(next).join(','));
          else nextParams.delete('ns');
          // The legacy singular param is only a one-time seed — drop it once
          // this hook manages the filter, so the URL doesn't carry both.
          nextParams.delete('namespace');
          return nextParams;
        },
        { replace: true },
      );
    },
    [setSearchParams, storageKey],
  );

  return [selected, setSelected];
}
