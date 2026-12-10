import { useCallback, useEffect, useState } from 'react';
import { cn } from '@/lib/utils';

/**
 * Stat cards for lists too large to load whole (>= FULL_LIST_LIMIT rows).
 *
 * Below the limit a page counts and filters rows it holds. Above it the browser
 * only holds one page, so the backend counts every card over the whole scoped
 * set (`facets=1`) and filters by `facet=<id>` before paging. This hook holds
 * the active facet and turns a card into "server count + server filter".
 *
 *   const sf = useServerFacetState(listTruncated);
 *   ... useServerPaginatedResourceList(..., { facet: sf.facet, facets: listTruncated })
 *   const fc = serverFacetCard(sf, listTruncated, facetCounts);
 *   <ListPageStatCard ... {...fc('pending')} />      // {} unless truncated
 *
 * Facet ids are the backend's (kubilitics-backend/internal/api/rest/list_facets.go);
 * 'all' is the unfiltered total and clears the facet.
 */
export interface ServerFacetState {
  facet: string | undefined;
  setFacet: (id: string | undefined) => void;
}

export function useServerFacetState(truncated: boolean): ServerFacetState {
  const [facet, setFacetRaw] = useState<string | undefined>(undefined);
  // A facet only exists in truncated mode; drop it if the list shrinks below the limit.
  useEffect(() => {
    if (!truncated) setFacetRaw(undefined);
  }, [truncated]);
  const setFacet = useCallback((id: string | undefined) => setFacetRaw(id === 'all' ? undefined : id), []);
  return { facet, setFacet };
}

export function serverFacetCard(
  state: ServerFacetState,
  truncated: boolean,
  counts: Record<string, number> | undefined,
) {
  return (id: string): Record<string, unknown> => {
    if (!truncated) return {};
    const active = id === 'all' ? state.facet === undefined : state.facet === id;
    const props: Record<string, unknown> = {
      selected: active,
      onClick: () => state.setFacet(active && id !== 'all' ? undefined : id),
      className: cn(active && 'ring-2 ring-primary'),
    };
    if (counts) props.value = counts[id] ?? 0;
    return props;
  };
}
