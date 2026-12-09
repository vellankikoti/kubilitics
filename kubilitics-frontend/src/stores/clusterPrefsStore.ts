/**
 * Per-user cluster list preferences: pinned favorites and hidden (stale)
 * clusters. Keyed by logical identity key (`name|normalizedServerUrl`) — the
 * same key the backend uses — because session UUIDs change when a cluster is
 * re-registered, which would silently drop the user's pins.
 *
 * Hiding is purely local presentation: it never edits the user's kubeconfig.
 */
import { create } from 'zustand';
import { persist } from 'zustand/middleware';

interface ClusterPrefsState {
  favorites: string[];
  hidden: string[];
  toggleFavorite: (key: string) => void;
  hide: (key: string) => void;
  unhide: (key: string) => void;
}

export const useClusterPrefsStore = create<ClusterPrefsState>()(
  persist(
    (set) => ({
      favorites: [],
      hidden: [],
      toggleFavorite: (key) =>
        set((s) => ({
          favorites: s.favorites.includes(key) ? s.favorites.filter((k) => k !== key) : [...s.favorites, key],
        })),
      hide: (key) =>
        set((s) => ({
          hidden: s.hidden.includes(key) ? s.hidden : [...s.hidden, key],
          favorites: s.favorites.filter((k) => k !== key),
        })),
      unhide: (key) => set((s) => ({ hidden: s.hidden.filter((k) => k !== key) })),
    }),
    { name: 'kubilitics-cluster-prefs' },
  ),
);
