/**
 * Feature flags for EXPERIMENTAL functionality.
 *
 * Kubilitics ships only what is tested end-to-end at scale. Anything that is
 * not yet at that bar stays OFF by default and is switched on per user in
 * Settings → Experimental features (or at build time with
 * VITE_FLAG_<NAME>=true). Features graduate by flipping the default here once
 * they are proven; nothing else in the app needs to change.
 */
import { create } from 'zustand';
import { persist } from 'zustand/middleware';

export type FeatureFlag =
  /** Blast Radius tab, "Analyze Impact", criticality badges, impact workspace. */
  | 'blastRadius'
  /** Insights section: Health Scores, Risk Ranking, SPOF Inventory, Events Intelligence, Traces, Simulation, Auto-Pilot, Reports. */
  | 'intelligenceInsights';

export const FEATURE_FLAG_META: Record<FeatureFlag, { label: string; description: string }> = {
  blastRadius: {
    label: 'Blast Radius',
    description: 'Dependency impact analysis: Blast Radius tab, Analyze Impact, criticality badges in resource lists.',
  },
  intelligenceInsights: {
    label: 'Intelligence Insights',
    description: 'Health Scores, Risk Ranking, SPOF Inventory, Events Intelligence, Traces, Simulation, Auto-Pilot and Reports.',
  },
};

export const FEATURE_FLAG_DEFAULTS: Record<FeatureFlag, boolean> = {
  blastRadius: false,
  intelligenceInsights: false,
};

function envOverride(flag: FeatureFlag): boolean | undefined {
  const key = `VITE_FLAG_${flag.replace(/[A-Z]/g, (c) => `_${c}`).toUpperCase()}`;
  const v = (import.meta.env as Record<string, string | undefined>)[key];
  if (v === 'true') return true;
  if (v === 'false') return false;
  return undefined;
}

interface FeatureFlagsState {
  overrides: Partial<Record<FeatureFlag, boolean>>;
  setFlag: (flag: FeatureFlag, enabled: boolean) => void;
  resetFlags: () => void;
}

export const useFeatureFlagsStore = create<FeatureFlagsState>()(
  persist(
    (set) => ({
      overrides: {},
      setFlag: (flag, enabled) => set((s) => ({ overrides: { ...s.overrides, [flag]: enabled } })),
      resetFlags: () => set({ overrides: {} }),
    }),
    { name: 'kubilitics-feature-flags' },
  ),
);

/** Resolution order: user override (Settings) → build-time env → default (off). */
export function resolveFlag(flag: FeatureFlag, overrides: Partial<Record<FeatureFlag, boolean>>): boolean {
  return overrides[flag] ?? envOverride(flag) ?? FEATURE_FLAG_DEFAULTS[flag];
}

export function useFeatureFlag(flag: FeatureFlag): boolean {
  return useFeatureFlagsStore((s) => resolveFlag(flag, s.overrides));
}

export function isFeatureEnabled(flag: FeatureFlag): boolean {
  return resolveFlag(flag, useFeatureFlagsStore.getState().overrides);
}
