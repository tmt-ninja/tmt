import type { Page } from '@playwright/test';

/** Every look at the clock costs the page's frame this many milliseconds, as on a busy machine. */
export const slowFrame = (page: Page, cost: number) =>
  page.addInitScript((cost) => {
    if (window === top) return;
    const now = performance.now.bind(performance);
    let spent = 0;
    performance.now = () => now() + (spent += cost);
  }, cost);
