import { describe, it, expect, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { ExperimentalFeatures } from './ExperimentalFeatures';
import { useFeatureFlagsStore, isFeatureEnabled } from '@/stores/featureFlagsStore';

describe('ExperimentalFeatures', () => {
  beforeEach(() => useFeatureFlagsStore.getState().resetFlags());

  it('lists every experimental feature, all off by default', () => {
    render(<ExperimentalFeatures />);
    const blast = screen.getByRole('switch', { name: /enable blast radius/i });
    const insights = screen.getByRole('switch', { name: /enable intelligence insights/i });
    expect(blast).toHaveAttribute('aria-checked', 'false');
    expect(insights).toHaveAttribute('aria-checked', 'false');
  });

  it('toggling a switch turns the feature on', () => {
    render(<ExperimentalFeatures />);
    fireEvent.click(screen.getByRole('switch', { name: /enable blast radius/i }));
    expect(isFeatureEnabled('blastRadius')).toBe(true);
    expect(isFeatureEnabled('intelligenceInsights')).toBe(false);
  });
});
