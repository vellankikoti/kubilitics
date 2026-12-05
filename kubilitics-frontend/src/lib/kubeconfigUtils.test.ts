import { describe, expect, it } from 'vitest';
import { getFriendlyClusterName } from './kubeconfigUtils';

describe('getFriendlyClusterName', () => {
  it('extracts cluster name + id from an IBM Cloud/OpenShift PAG-endpoint context name', () => {
    const raw =
      '1457a9b2-d5ff-4df2-8643-b1976d4fe80e-1.us-south.pag.appdomain.cloud--prod-au-syd-ocp--cvcjjoos0en7jeeark50';
    const { display, full } = getFriendlyClusterName(raw);
    expect(display).toBe('prod-au-syd-ocp · cvcjjoos0en7jeeark50');
    expect(full).toBe(raw);
  });

  it('falls back to the raw name for an ordinary context name', () => {
    const raw = 'kind-kind-cluster';
    expect(getFriendlyClusterName(raw)).toEqual({ display: raw, full: raw });
  });

  it('falls back to the raw name when a "--"-shaped name does not match the pattern', () => {
    // Middle segment isn't a plausible cluster name (contains invalid chars).
    const raw = 'a.b.c--not_a_cluster_name--abcdefghijklmnop';
    expect(getFriendlyClusterName(raw).display).toBe(raw);
  });

  it('falls back to the raw name when the id segment is too short to be opaque', () => {
    const raw = 'a.b.c--prod-au-syd-ocp--short';
    expect(getFriendlyClusterName(raw).display).toBe(raw);
  });

  it('handles empty input without throwing', () => {
    expect(getFriendlyClusterName('')).toEqual({ display: '', full: '' });
  });

  it('never mutates or drops information needed for identity — full always equals the input', () => {
    const raw = 'arn:aws:eks:us-east-1:123456789012:cluster/prod';
    const { full } = getFriendlyClusterName(raw);
    expect(full).toBe(raw);
  });
});
