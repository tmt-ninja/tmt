import type { Page, WebSocketRoute } from '@playwright/test';

/** Every message of the page needs `ms` to its server and `ms` back, in order. `cut` ends the
 * connection, and none is made until `back`. */
export async function slowLine(page: Page, sockets: RegExp, ms: number) {
  const open = new Set<WebSocketRoute>();
  let away = false;
  await page.routeWebSocket(sockets, (tab) => {
    if (away) return void tab.close({ code: 1011 });
    const server = tab.connectToServer();
    open.add(tab);
    tab.onMessage((message) => setTimeout(() => open.has(tab) && server.send(message), ms));
    server.onMessage((message) => setTimeout(() => open.has(tab) && tab.send(message), ms));
    const end = (other: WebSocketRoute) => (code?: number, reason?: string) => {
      open.delete(tab);
      void other.close({ code, reason });
    };
    tab.onClose(end(server));
    server.onClose(end(tab));
  });
  return {
    async cut() {
      away = true;
      const ended = [...open];
      open.clear();
      await Promise.all(ended.map((tab) => tab.close({ code: 1011 })));
    },
    back() {
      away = false;
    },
  };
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
