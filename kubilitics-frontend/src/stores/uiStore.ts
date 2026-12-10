import { create } from 'zustand';
import { persist } from 'zustand/middleware';
import { useEffect, useRef } from 'react';

interface UIState {
    isSidebarCollapsed: boolean;
    /** Whether the sidebar was auto-collapsed by viewport resize (vs user choice) */
    isAutoCollapsed: boolean;
    /** Which resource sub-categories are expanded in the sidebar */
    expandedResourceCategories: string[];
    /** Whether the top-level Resources section is expanded */
    isResourcesSectionOpen: boolean;
    /** Whether the Intelligence section is expanded */
    isIntelligenceSectionOpen: boolean;
    /** Whether the bottom shell panel is open */
    isShellOpen: boolean;
    /** Height of the shell panel in pixels */
    shellHeightPx: number;
    setSidebarCollapsed: (collapsed: boolean) => void;
    toggleSidebar: () => void;
    setAutoCollapsed: (auto: boolean) => void;
    toggleResourceCategory: (categoryId: string) => void;
    setResourcesSectionOpen: (open: boolean) => void;
    setIntelligenceSectionOpen: (open: boolean) => void;
    setShellOpen: (open: boolean) => void;
    setShellHeightPx: (height: number) => void;
}

const SIDEBAR_COLLAPSED_KEY = 'kubilitics-sidebar-collapsed';

/** P0-005-T02: Breakpoint at which sidebar auto-collapses */
export const AUTO_COLLAPSE_BREAKPOINT = 1280;

export const useUIStore = create<UIState>()(
    persist(
        (set) => ({
            isSidebarCollapsed: false,
            isAutoCollapsed: false,
            expandedResourceCategories: ['workloads'],
            isResourcesSectionOpen: true,
            isIntelligenceSectionOpen: true,
            isShellOpen: false,
            shellHeightPx: 320,
            setSidebarCollapsed: (collapsed) => set({ isSidebarCollapsed: collapsed, isAutoCollapsed: false }),
            toggleSidebar: () => set((state) => ({ isSidebarCollapsed: !state.isSidebarCollapsed, isAutoCollapsed: false })),
            setAutoCollapsed: (auto) => set({ isAutoCollapsed: auto }),
            toggleResourceCategory: (categoryId) =>
                set((state) => ({
                    expandedResourceCategories: state.expandedResourceCategories.includes(categoryId)
                        ? state.expandedResourceCategories.filter((id) => id !== categoryId)
                        : [categoryId], // Single-open: only one sub-category at a time
                })),
            setResourcesSectionOpen: (open) => set({ isResourcesSectionOpen: open }),
            setIntelligenceSectionOpen: (open) => set({ isIntelligenceSectionOpen: open }),
            setShellOpen: (open) => set({ isShellOpen: open }),
            setShellHeightPx: (height) => set({ shellHeightPx: height }),
        }),
        {
            name: SIDEBAR_COLLAPSED_KEY,
            partialize: (state) => ({
                isSidebarCollapsed: state.isSidebarCollapsed,
                expandedResourceCategories: state.expandedResourceCategories,
                isResourcesSectionOpen: state.isResourcesSectionOpen,
                isIntelligenceSectionOpen: state.isIntelligenceSectionOpen,
            }),
        }
    )
);

/**
 * P0-005-T02: Auto-collapse sidebar at < 1280px.
 * Re-expand when viewport grows back, unless user manually collapsed.
 * Call this once in the layout component.
 */
export function useSidebarAutoCollapse() {
    const { isSidebarCollapsed, isAutoCollapsed, setSidebarCollapsed, setAutoCollapsed } = useUIStore();
    const wasManuallyCollapsed = useRef(false);

    useEffect(() => {
        const mq = window.matchMedia(`(max-width: ${AUTO_COLLAPSE_BREAKPOINT - 1}px)`);

        const handleChange = (e: MediaQueryListEvent | MediaQueryList) => {
            const isNarrow = 'matches' in e ? e.matches : false;

            if (isNarrow && !isSidebarCollapsed) {
                // Auto-collapse
                setSidebarCollapsed(true);
                setAutoCollapsed(true);
            } else if (!isNarrow && isSidebarCollapsed && isAutoCollapsed && !wasManuallyCollapsed.current) {
                // Auto-expand (only if it was auto-collapsed, not user choice)
                setSidebarCollapsed(false);
                setAutoCollapsed(false);
            }
        };

        handleChange(mq);
        mq.addEventListener('change', handleChange as (e: MediaQueryListEvent) => void);
        return () => mq.removeEventListener('change', handleChange as (e: MediaQueryListEvent) => void);
    }, [isSidebarCollapsed, isAutoCollapsed, setSidebarCollapsed, setAutoCollapsed]);
}

/**
 * Expand the sidebar when navigating to a section route (Pods, Secrets, …).
 *
 * Must use the SAME breakpoint as useSidebarAutoCollapse. With a smaller
 * cutoff (it used to be 1024px) the two rules fight in a 1024–1279px window:
 * auto-collapse collapses, this expands, forever → "Maximum update depth
 * exceeded" and a blank page on every list page.
 */
export function useExpandSidebarOnSectionRoute(pathname: string, sectionRoutes: readonly string[]) {
    const collapsed = useUIStore((s) => s.isSidebarCollapsed);
    const setCollapsed = useUIStore((s) => s.setSidebarCollapsed);
    useEffect(() => {
        const isNarrow = window.matchMedia(`(max-width: ${AUTO_COLLAPSE_BREAKPOINT - 1}px)`).matches;
        const isSectionRoute = sectionRoutes.some((p) => pathname === p || pathname.startsWith(`${p}/`));
        if (isSectionRoute && collapsed && !isNarrow) {
            setCollapsed(false);
        }
    }, [pathname, collapsed, setCollapsed, sectionRoutes]);
}
