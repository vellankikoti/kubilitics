import { describe, it, expect } from 'vitest';
import { normalizeResponse, asArray } from './normalizeResponse';

describe('normalizeResponse', () => {
  it('turns null collection keys into [] and {} at any depth', () => {
    const out = normalizeResponse({
      pods: null,
      statefulSets: null,
      nested: { items: null, metadata: { labels: null, annotations: null, finalizers: null } },
      list: [{ containers: null }],
    });
    expect(out).toEqual({
      pods: [],
      statefulSets: [],
      nested: { items: [], metadata: { labels: {}, annotations: {}, finalizers: [] } },
      list: [{ containers: [] }],
    });
  });

  it('leaves legitimately nullable fields alone', () => {
    const out = normalizeResponse({ deletionTimestamp: null, nodeName: null, items: [1] });
    expect(out).toEqual({ deletionTimestamp: null, nodeName: null, items: [1] });
  });

  it('passes through top-level null and primitives', () => {
    expect(normalizeResponse(null)).toBeNull();
    expect(normalizeResponse(5)).toBe(5);
    expect(normalizeResponse([null])).toEqual([null]);
  });

  it('survives cyclic-depth abuse without recursing forever', () => {
    let deep: Record<string, unknown> = { items: null };
    for (let i = 0; i < 200; i++) deep = { child: deep };
    expect(() => normalizeResponse(deep)).not.toThrow();
  });

  it('asArray guards null/undefined/non-arrays', () => {
    expect(asArray(null)).toEqual([]);
    expect(asArray(undefined)).toEqual([]);
    expect(asArray([1, 2])).toEqual([1, 2]);
    expect(asArray('x' as unknown as string[])).toEqual([]);
  });
});
