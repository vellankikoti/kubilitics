import { describe, it, expect } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import { useServerFacetState, serverFacetCard } from './useServerFacets';

describe('server facets', () => {
  it('contributes nothing when the list is not truncated', () => {
    const { result } = renderHook(() => useServerFacetState(false));
    expect(serverFacetCard(result.current, false, { pending: 4 })('pending')).toEqual({});
  });

  it('shows server counts and toggles the facet; Total clears it', () => {
    const { result } = renderHook(() => useServerFacetState(true));
    const card = () => serverFacetCard(result.current, true, { all: 100, pending: 4 });
    expect(card()('pending').value).toBe(4);
    expect(card()('all').selected).toBe(true);

    act(() => (card()('pending').onClick as () => void)());
    expect(result.current.facet).toBe('pending');
    expect(card()('pending').selected).toBe(true);
    expect(card()('all').selected).toBe(false);

    act(() => (card()('pending').onClick as () => void)()); // click again clears
    expect(result.current.facet).toBeUndefined();

    act(() => (card()('pending').onClick as () => void)());
    act(() => (card()('all').onClick as () => void)()); // Total clears
    expect(result.current.facet).toBeUndefined();
  });

  it('leaves the value alone until counts arrive, and drops the facet if the list shrinks', () => {
    const { result, rerender } = renderHook(({ t }) => useServerFacetState(t), { initialProps: { t: true } });
    expect('value' in serverFacetCard(result.current, true, undefined)('pending')).toBe(false);
    act(() => result.current.setFacet('pending'));
    rerender({ t: false });
    expect(result.current.facet).toBeUndefined();
  });
});
