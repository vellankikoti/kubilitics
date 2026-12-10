import { describe, it, expect, beforeEach, vi } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import React from 'react';
import { MemoryRouter, Routes, Route, useNavigate } from 'react-router-dom';

let activeCluster: string | null = 'cluster-a';
vi.mock('@/hooks/useActiveClusterId', () => ({ useActiveClusterId: () => activeCluster }));

import { useNamespaceFilter } from './useNamespaceFilter';
import { useListSearchState } from './useListSearchState';

const wrap = (initial: string) => ({ children }: { children: React.ReactNode }) =>
  React.createElement(MemoryRouter, { initialEntries: [initial] },
    React.createElement(Routes, null, React.createElement(Route, { path: '*', element: children })));

beforeEach(() => { window.sessionStorage.clear(); activeCluster = 'cluster-a'; });

describe('useNamespaceFilter persistence', () => {
  it('restores the selection when returning to the bare list route (Back to Pods)', () => {
    // 1) user filters two namespaces on /pods
    const first = renderHook(() => useNamespaceFilter(), { wrapper: wrap('/pods') });
    act(() => first.result.current[1](new Set(['kube-system', 'monitoring'])));
    first.unmount();
    // 2) opens a pod, then clicks "Back to Pods" -> bare /pods with NO ?ns=
    const back = renderHook(() => useNamespaceFilter(), { wrapper: wrap('/pods') });
    expect(Array.from(back.result.current[0]).sort()).toEqual(['kube-system', 'monitoring']);
  });

  it('URL ?ns= wins over storage, and ?namespace= still seeds', () => {
    window.sessionStorage.setItem('kubilitics:list-filter:v1:ns:cluster-a:/pods', 'old');
    expect(Array.from(renderHook(() => useNamespaceFilter(), { wrapper: wrap('/pods?ns=a,b') }).result.current[0])).toEqual(['a', 'b']);
    expect(Array.from(renderHook(() => useNamespaceFilter(), { wrapper: wrap('/pods?namespace=solo') }).result.current[0])).toEqual(['solo']);
  });

  it('scopes per list route and per cluster', () => {
    const pods = renderHook(() => useNamespaceFilter(), { wrapper: wrap('/pods') });
    act(() => pods.result.current[1](new Set(['x'])));
    pods.unmount();
    expect(renderHook(() => useNamespaceFilter(), { wrapper: wrap('/deployments') }).result.current[0].size).toBe(0);
    activeCluster = 'cluster-b';
    expect(renderHook(() => useNamespaceFilter(), { wrapper: wrap('/pods') }).result.current[0].size).toBe(0);
  });

  it('explicit Clear forgets the selection (no zombie filter on return)', () => {
    const a = renderHook(() => useNamespaceFilter(), { wrapper: wrap('/pods') });
    act(() => a.result.current[1](new Set(['x'])));
    act(() => a.result.current[1](new Set()));
    a.unmount();
    expect(renderHook(() => useNamespaceFilter(), { wrapper: wrap('/pods') }).result.current[0].size).toBe(0);
  });
});

describe('useListSearchState persistence', () => {
  it('restores the search text on return and forgets it when cleared', () => {
    const a = renderHook(() => useListSearchState(), { wrapper: wrap('/services') });
    act(() => a.result.current[1]('calico'));
    a.unmount();
    const b = renderHook(() => useListSearchState(), { wrapper: wrap('/services') });
    expect(b.result.current[0]).toBe('calico');
    act(() => b.result.current[1](''));
    b.unmount();
    expect(renderHook(() => useListSearchState(), { wrapper: wrap('/services') }).result.current[0]).toBe('');
  });

  it('does not throw when storage is unavailable', () => {
    const spy = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('denied'); });
    expect(() => renderHook(() => useListSearchState(), { wrapper: wrap('/services') })).not.toThrow();
    spy.mockRestore();
  });
});
