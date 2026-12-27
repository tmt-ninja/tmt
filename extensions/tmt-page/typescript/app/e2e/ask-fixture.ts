import type { Page } from '@playwright/test';

// Match the app's CSS cascade without starting a second router behind the fixture.
export const fixturePage = '/test/ask-page-browser.html';
export const askFixture = '/test/ask-page-browser.tsx';

export async function runAsk(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture: askFixture, method, argument },
  );
}

/** Only for independent steps within one test. The next mount replaces the React root,
 * router and Remote double. Reload and persistence scenarios navigate explicitly. */
export async function resetAskPage(page: Page) {
  if (page.url() === 'about:blank') {
    await page.goto(fixturePage);
    return;
  }
  await page.mouse.move(0, 0);
  await runAsk(page, 'unmount');
  await page.evaluate(async () => {
    localStorage.clear();
    sessionStorage.clear();
    await new Promise<void>((resolve, reject) => {
      const request = indexedDB.deleteDatabase('tmt-colab');
      request.onsuccess = () => resolve();
      request.onerror = () => reject(request.error);
    });
    getSelection()?.removeAllRanges();
    window.scrollTo(0, 0);
    delete document.documentElement.dataset.theme;
  });
}
