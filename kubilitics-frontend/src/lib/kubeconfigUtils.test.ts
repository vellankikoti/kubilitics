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

describe('getFriendlyClusterName — real-world OpenShift / IBM Cloud context shapes', () => {
  it('name--opaqueId--user shape surfaces the cluster name and user', () => {
    expect(getFriendlyClusterName('staging-us-south-ocp--cukt7q6d05nsiqkh5qn0--admin').display).toBe('staging-us-south-ocp · admin');
    expect(getFriendlyClusterName('dev-jp-osa-oc--ct41f4ao0h6k8f1sgung--admin').display).toBe('dev-jp-osa-oc · admin');
  });

  it('IBM Cloud endpoint contexts collapse to "IBM Cloud · user" in every separator style', () => {
    const user = 'IAM#someone@example.com';
    const host = 'c107-e-us-south-containers-cloud-ibm-com:32337';
    for (const raw of [`--${host}--${user}`, `default--${host}--${user}`, `/${host}/${user}`]) {
      expect(getFriendlyClusterName(raw).display).toBe(`IBM Cloud · ${user}`);
    }
  });

  it('host/cluster-label contexts show the label, not the hostname', () => {
    const raw = 'ac668e0d-64fd-4369-a913-4000d2057b67-1.us-south.pag.appdomain.cloud/staging-us-south-ocp';
    expect(getFriendlyClusterName(raw).display).toBe('staging-us-south-ocp');
  });

  it('plain local names pass through untouched, and full is always the raw input', () => {
    for (const raw of ['kind-test', 'rancher-desktop', 'docker-desktop', 'prod-au-syd-ocp']) {
      expect(getFriendlyClusterName(raw)).toEqual({ display: raw, full: raw });
    }
    const raw = 'staging-us-south-ocp--cukt7q6d05nsiqkh5qn0--admin';
    expect(getFriendlyClusterName(raw).full).toBe(raw);
  });
});
