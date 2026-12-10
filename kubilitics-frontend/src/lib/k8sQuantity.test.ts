import { describe, it, expect } from 'vitest';
import { parseK8sQuantityToBytes, parseK8sCpuToMillicores } from './k8sQuantity';

describe('parseK8sQuantityToBytes', () => {
  it('returns null for null/undefined/empty/missing', () => {
    expect(parseK8sQuantityToBytes(null)).toBeNull();
    expect(parseK8sQuantityToBytes(undefined)).toBeNull();
    expect(parseK8sQuantityToBytes('')).toBeNull();
    expect(parseK8sQuantityToBytes('-')).toBeNull();
    expect(parseK8sQuantityToBytes('  ')).toBeNull();
  });

  it('parses zero correctly (distinct from unknown)', () => {
    expect(parseK8sQuantityToBytes('0')).toBe(0);
    expect(parseK8sQuantityToBytes('0Mi')).toBe(0);
  });

  it('parses small, normal, and large binary values', () => {
    expect(parseK8sQuantityToBytes('512Ki')).toBe(512 * 1024);
    expect(parseK8sQuantityToBytes('256Mi')).toBe(256 * 1024 * 1024);
    expect(parseK8sQuantityToBytes('4Gi')).toBe(4 * 1024 ** 3);
    expect(parseK8sQuantityToBytes('2Ti')).toBe(2 * 1024 ** 4);
  });

  it('parses decimal (non-binary) units', () => {
    expect(parseK8sQuantityToBytes('100M')).toBe(100 * 1000 ** 2);
    expect(parseK8sQuantityToBytes('1G')).toBe(1000 ** 3);
  });

  it('parses bare numbers as raw bytes', () => {
    expect(parseK8sQuantityToBytes('1073741824')).toBe(1073741824);
  });

  it('parses a numeric input directly', () => {
    expect(parseK8sQuantityToBytes(2048)).toBe(2048);
  });

  it('parses maximum realistic values without overflow/precision loss', () => {
    // A very large but realistic cluster-wide total (e.g. 10 PiB).
    expect(parseK8sQuantityToBytes('10Pi')).toBe(10 * 1024 ** 5);
  });

  it('returns null for invalid/garbage input', () => {
    expect(parseK8sQuantityToBytes('not-a-number')).toBeNull();
    expect(parseK8sQuantityToBytes('32Zz')).toBeNull();
    expect(parseK8sQuantityToBytes('Mi256')).toBeNull();
  });

  // Kubernetes allows exponent and fractional-SI quantities; the apimachinery
  // docs list "128974848, 129e6, 129M, 123Mi" as members of one family. This
  // parser previously returned null for the first two forms, which callers
  // coerced to 0 — silently under-counting cluster memory.
  it('parses exponent quantities per the Kubernetes grammar', () => {
    expect(parseK8sQuantityToBytes('129e6')).toBe(129_000_000);
    expect(parseK8sQuantityToBytes('1.5e9')).toBe(1_500_000_000);
    expect(parseK8sQuantityToBytes('1E9')).toBe(1_000_000_000);
    expect(parseK8sQuantityToBytes('2E3')).toBe(2000);
  });

  it('distinguishes the exa suffix from an exponent', () => {
    expect(parseK8sQuantityToBytes('1E')).toBe(1e18);
    expect(parseK8sQuantityToBytes('1E3')).toBe(1000);
  });

  it('parses lowercase decimal kilo and fractional (milli/micro/nano) suffixes', () => {
    expect(parseK8sQuantityToBytes('64k')).toBe(64_000);
    expect(parseK8sQuantityToBytes('128974848000m')).toBeCloseTo(128_974_848, 3);
  });

  it('accepts a leading plus sign and a bare leading/trailing dot', () => {
    expect(parseK8sQuantityToBytes('+5Gi')).toBe(5 * 1024 ** 3);
    expect(parseK8sQuantityToBytes('.5Gi')).toBe(0.5 * 1024 ** 3);
  });

  it('the docs\' equivalent forms all agree on the order of magnitude', () => {
    const forms = ['128974848', '129e6', '129M', '123Mi'].map((q) => parseK8sQuantityToBytes(q)!);
    for (const f of forms) expect(f).toBeGreaterThan(1.2e8);
    for (const f of forms) expect(f).toBeLessThan(1.3e8);
  });

  it('rejects garbage that merely resembles an exponent', () => {
    expect(parseK8sQuantityToBytes('e9')).toBeNull();
    expect(parseK8sQuantityToBytes('1e')).toBeNull();
    expect(parseK8sQuantityToBytes('1e9Mi')).toBeNull();
  });

  it('returns null for negative values (memory cannot be negative)', () => {
    expect(parseK8sQuantityToBytes('-256Mi')).toBeNull();
    expect(parseK8sQuantityToBytes(-100)).toBeNull();
  });

  it('returns null for NaN and non-finite numeric input', () => {
    expect(parseK8sQuantityToBytes(NaN)).toBeNull();
    expect(parseK8sQuantityToBytes(Infinity)).toBeNull();
    expect(parseK8sQuantityToBytes(-Infinity)).toBeNull();
  });
});

describe('parseK8sCpuToMillicores', () => {
  it('returns null for null/undefined/empty/missing', () => {
    expect(parseK8sCpuToMillicores(null)).toBeNull();
    expect(parseK8sCpuToMillicores(undefined)).toBeNull();
    expect(parseK8sCpuToMillicores('')).toBeNull();
    expect(parseK8sCpuToMillicores('-')).toBeNull();
  });

  it('parses zero correctly', () => {
    expect(parseK8sCpuToMillicores('0')).toBe(0);
    expect(parseK8sCpuToMillicores('0m')).toBe(0);
  });

  it('parses millicores, whole cores, and fractional cores', () => {
    expect(parseK8sCpuToMillicores('250m')).toBe(250);
    expect(parseK8sCpuToMillicores('1')).toBe(1000);
    expect(parseK8sCpuToMillicores('1.5')).toBe(1500);
  });

  it('parses microcores and nanocores', () => {
    expect(parseK8sCpuToMillicores('1500u')).toBeCloseTo(1.5, 5);
    expect(parseK8sCpuToMillicores('500000000n')).toBeCloseTo(500, 5);
  });

  it('parses large realistic values (64-core node)', () => {
    expect(parseK8sCpuToMillicores('64')).toBe(64000);
  });

  it('returns null for invalid/garbage input', () => {
    expect(parseK8sCpuToMillicores('not-a-number')).toBeNull();
    expect(parseK8sCpuToMillicores('500x')).toBeNull();
  });

  it('parses exponent CPU quantities per the Kubernetes grammar', () => {
    expect(parseK8sCpuToMillicores('1.5e3')).toBe(1_500_000);
    expect(parseK8sCpuToMillicores('2e-1')).toBeCloseTo(200, 6);
  });

  it('returns null for negative values', () => {
    expect(parseK8sCpuToMillicores('-250m')).toBeNull();
    expect(parseK8sCpuToMillicores(-1)).toBeNull();
  });

  it('returns null for NaN and non-finite numeric input', () => {
    expect(parseK8sCpuToMillicores(NaN)).toBeNull();
    expect(parseK8sCpuToMillicores(Infinity)).toBeNull();
  });
});
