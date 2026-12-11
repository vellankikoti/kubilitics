import { describe, it, expect } from 'vitest';
import { sumNodeCapacity, sumActivePodRequests } from './clusterCapacity';

const node = (cpu: string, memory: string) => ({ status: { allocatable: { cpu, memory } } });

describe('sumNodeCapacity', () => {
  it('sums a homogeneous cluster', () => {
    const t = sumNodeCapacity([node('4', '8Gi'), node('4', '8Gi')]);
    expect(t.cpuMillis).toBe(8000);
    expect(t.memBytes).toBe(16 * 1024 ** 3);
    expect(t.nodesMissingMem).toBe(0);
  });

  it('counts exponent/decimal-form memory instead of dropping the node (the 32-node under-count)', () => {
    // Mixed spellings of ~100 GB per node, all valid Kubernetes quantities.
    const t = sumNodeCapacity([
      node('26', '131647932Ki'),
      node('26', '129e9'),
      node('26', '128974848000k'),
      node('26', '120000000000'),
    ]);
    expect(t.nodesMissingMem).toBe(0);
    expect(t.memBytes).toBeGreaterThan(4 * 100e9);
  });

  it('reports unreadable nodes rather than silently counting them as 0', () => {
    const t = sumNodeCapacity([node('4', '8Gi'), node('4', 'garbage'), { status: {} }]);
    expect(t.nodesMissingMem).toBe(2);
    expect(t.badMemSamples).toContain('garbage');
    expect(t.memBytes).toBe(8 * 1024 ** 3);
  });

  it('falls back to capacity when allocatable is absent', () => {
    const t = sumNodeCapacity([{ status: { capacity: { cpu: '2', memory: '4Gi' } } }]);
    expect(t.cpuMillis).toBe(2000);
    expect(t.memBytes).toBe(4 * 1024 ** 3);
  });
});

describe('sumActivePodRequests', () => {
  const pod = (phase: string, mem?: string, cpu?: string) => ({
    status: { phase },
    spec: { containers: [{ resources: { requests: { ...(mem ? { memory: mem } : {}), ...(cpu ? { cpu } : {}) } } }] },
  });

  it('excludes terminal pods (completed Job pods hold no scheduler reservation)', () => {
    const t = sumActivePodRequests([pod('Running', '1Gi', '500m'), pod('Succeeded', '8Gi', '4'), pod('Failed', '8Gi', '4')]);
    expect(t.activePods).toBe(1);
    expect(t.memBytes).toBe(1024 ** 3);
    expect(t.cpuMillis).toBe(500);
  });

  it('counts exponent-form requests and flags unparseable ones', () => {
    const t = sumActivePodRequests([pod('Running', '129e6'), pod('Running', 'nope')]);
    expect(t.memBytes).toBe(129_000_000);
    expect(t.unparseableRequests).toBe(1);
  });
});

describe('sumNodeCapacity memCapacityBytes', () => {
  it('reports raw node capacity separately from allocatable', () => {
    const t = sumNodeCapacity([
      { status: { capacity: { memory: '100Gi', cpu: '8' }, allocatable: { memory: '92Gi', cpu: '7' } } },
      { status: { capacity: { memory: '100Gi', cpu: '8' }, allocatable: { memory: '92Gi', cpu: '7' } } },
    ]);
    expect(t.memBytes).toBe(184 * 1024 ** 3);
    expect(t.memCapacityBytes).toBe(200 * 1024 ** 3);
  });
});
