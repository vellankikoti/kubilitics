/**
 * Search-box state for a list page that survives opening a resource and
 * coming back (session storage, per cluster + list route). Drop-in for
 * `useState('')`.
 */
import { useCallback, useEffect, useRef, useState } from 'react';
import { useLocation } from 'react-router-dom';
import { useActiveClusterId } from '@/hooks/useActiveClusterId';
import { listFilterKey, readListFilter, writeListFilter } from '@/hooks/listFilterStorage';

export function useListSearchState(): [string, (next: string) => void] {
  const { pathname } = useLocation();
  const clusterId = useActiveClusterId();
  const storageKey = listFilterKey('search', clusterId, pathname);

  const [value, setValue] = useState<string>(() => readListFilter(storageKey) ?? '');

  const lastKey = useRef(storageKey);
  useEffect(() => {
    if (lastKey.current === storageKey) return;
    lastKey.current = storageKey;
    setValue(readListFilter(storageKey) ?? '');
  }, [storageKey]);

  const set = useCallback(
    (next: string) => {
      setValue(next);
      writeListFilter(storageKey, next);
    },
    [storageKey],
  );

  return [value, set];
}
