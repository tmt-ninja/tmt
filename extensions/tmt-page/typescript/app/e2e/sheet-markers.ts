import type { Page } from '@playwright/test';

/** The comment markers of an HTML page with a design of its own. They stand beside its frame, in the
 * window's document (#9003); a page with Colab's column has them in the frame. */
export const sheetMarkers = (page: Page, marker = '[data-colab-thread]') =>
  page.locator(`.sheet-markers ${marker}`);
