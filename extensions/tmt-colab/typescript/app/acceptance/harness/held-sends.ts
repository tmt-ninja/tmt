import type { BrowserContext } from '@playwright/test';

/** Holds what the context's pages send to the serve, from `hold` until `release`, in its order: text
 * typed meanwhile is not on the page. Call it before the page opens. */
export async function heldSends(context: BrowserContext) {
  let holding = false;
  const held: (() => void)[] = [];
  await context.routeWebSocket(/\/sync/, (tab) => {
    const server = tab.connectToServer();
    tab.onMessage((message) => {
      if (holding) held.push(() => server.send(message));
      else server.send(message);
    });
  });
  return {
    hold: () => {
      holding = true;
    },
    release: () => {
      holding = false;
      for (const send of held.splice(0)) send();
    },
  };
}
