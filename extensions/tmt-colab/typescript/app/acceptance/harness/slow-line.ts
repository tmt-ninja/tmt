import type { Page } from '@playwright/test';

/** Every message of the page needs `ms` to its server and `ms` back, in order. */
export async function slowLine(page: Page, sockets: RegExp, ms: number): Promise<void> {
  await page.routeWebSocket(sockets, (tab) => {
    const server = tab.connectToServer();
    tab.onMessage((message) => setTimeout(() => server.send(message), ms));
    server.onMessage((message) => setTimeout(() => tab.send(message), ms));
  });
}

/** What `typeLines` leaves behind the text that it starts at the end of. */
export const typedLines = [' four five', '', 'delta', 'epsilon six', 'zeta'];

/** Lines typed without a look at the page: the first is on its way when the first Enter comes, and
 * each next key comes before an answer over a slow line can (#9280). */
export async function typeLines(page: Page): Promise<void> {
  const [first, ...rest] = typedLines;
  await page.keyboard.type(first!, { delay: 20 });
  // Longer than typing rests before it is sent, and shorter than its answer takes from then.
  await page.waitForTimeout(330);
  for (const line of rest) {
    await page.keyboard.press('Enter');
    await page.keyboard.type(line, { delay: 20 });
  }
}
