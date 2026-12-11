import { describe, it, expect, beforeEach } from 'vitest';
import { useFeatureFlagsStore, resolveFlag, isFeatureEnabled, FEATURE_FLAG_DEFAULTS } from './featureFlagsStore';

describe('featureFlagsStore', () => {
  beforeEach(() => useFeatureFlagsStore.getState().resetFlags());

  it('experimental features are OFF by default', () => {
    expect(FEATURE_FLAG_DEFAULTS.blastRadius).toBe(false);
    expect(FEATURE_FLAG_DEFAULTS.intelligenceInsights).toBe(false);
    expect(isFeatureEnabled('blastRadius')).toBe(false);
    expect(isFeatureEnabled('intelligenceInsights')).toBe(false);
  });

  it('a user override wins and can be reset', () => {
    useFeatureFlagsStore.getState().setFlag('blastRadius', true);
    expect(isFeatureEnabled('blastRadius')).toBe(true);
    expect(isFeatureEnabled('intelligenceInsights')).toBe(false);
    useFeatureFlagsStore.getState().resetFlags();
    expect(isFeatureEnabled('blastRadius')).toBe(false);
  });

  it('resolveFlag prefers overrides over defaults', () => {
    expect(resolveFlag('intelligenceInsights', { intelligenceInsights: true })).toBe(true);
    expect(resolveFlag('intelligenceInsights', {})).toBe(false);
  });
});
