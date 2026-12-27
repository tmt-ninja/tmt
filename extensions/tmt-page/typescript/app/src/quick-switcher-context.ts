import { createContext, useContext, type RefObject } from 'react';

/** A search opened to add a tab (#8814): it says so, and recent pages come first. */
export interface TabPick {
  /** Shows the page in a tab of its own; undefined when the window holds no more tabs. */
  add(pageId: string): Promise<unknown> | undefined;
}

/** One shell-owned presentation, shared by the header and the cosmetic frame key request. */
export const QuickSwitcherContext = createContext<{
  open: boolean;
  activate(tab?: TabPick): boolean;
  control: RefObject<HTMLButtonElement | null>;
} | null>(null);

export const useQuickSwitcher = () => useContext(QuickSwitcherContext);
