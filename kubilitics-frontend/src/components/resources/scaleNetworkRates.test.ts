import { describe, it, expect } from 'vitest';
import { scaleNetworkRates } from './MetricsDashboard';

const pt = (inB: number, outB: number) => ({ time: 't', ts: 0, in: inB, out: outB });

describe('scaleNetworkRates', () => {
  it('keeps small rates in B/s', () => {
    const r = scaleNetworkRates([pt(10, 20)]);
    expect(r.unit).toBe('B/s');
    expect(r.points[0].in).toBe(10);
  });
  it('picks one unit for the whole series from the peak', () => {
    const r = scaleNetworkRates([pt(2048, 100), pt(50 * 1024 * 1024, 1024)]);
    expect(r.unit).toBe('MB/s');
    expect(r.points[1].in).toBeCloseTo(50, 5);
    expect(r.points[0].in).toBeCloseTo(2048 / (1024 * 1024), 8);
  });
  it('scales to GB/s and never beyond', () => {
    const r = scaleNetworkRates([pt(5 * 1024 ** 3, 0)]);
    expect(r.unit).toBe('GB/s');
    expect(r.points[0].in).toBeCloseTo(5, 5);
  });
  it('handles an empty series', () => {
    expect(scaleNetworkRates([]).unit).toBe('B/s');
  });
});
