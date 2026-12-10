import { beforeEach, describe, expect, it } from 'vitest';
import { useClusterPrefsStore } from './clusterPrefsStore';

beforeEach(() => {
  localStorage.clear();
  useClusterPrefsStore.setState({ favorites: [], hidden: [] });
});

describe('clusterPrefsStore', () => {
  it('toggles a favorite on and off by identity key', () => {
    const { toggleFavorite } = useClusterPrefsStore.getState();
    toggleFavorite('a|https://x');
    expect(useClusterPrefsStore.getState().favorites).toEqual(['a|https://x']);
    toggleFavorite('a|https://x');
    expect(useClusterPrefsStore.getState().favorites).toEqual([]);
  });

  it('hides and unhides a cluster; hiding also drops it from favorites', () => {
    const s = useClusterPrefsStore.getState();
    s.toggleFavorite('a|https://x');
    s.hide('a|https://x');
    expect(useClusterPrefsStore.getState().hidden).toEqual(['a|https://x']);
    expect(useClusterPrefsStore.getState().favorites).toEqual([]);
    s.unhide('a|https://x');
    expect(useClusterPrefsStore.getState().hidden).toEqual([]);
  });

  it('hiding twice does not duplicate', () => {
    const s = useClusterPrefsStore.getState();
    s.hide('k'); s.hide('k');
    expect(useClusterPrefsStore.getState().hidden).toEqual(['k']);
  });

  it('persists under the documented localStorage key', () => {
    useClusterPrefsStore.getState().toggleFavorite('k');
    expect(localStorage.getItem('kubilitics-cluster-prefs')).toContain('"favorites":["k"]');
  });
});
