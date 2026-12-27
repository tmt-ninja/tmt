import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { createPage, freePort } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

// The remote door tears down a mounted tunnel that moves no bytes for 120 s, and a browser cannot
// send WebSocket pings. Colab pings its peer, so an idle tab keeps one sync connection. Without
// it every idle tab drops every two minutes and each drop costs one journaled Remote read; Remote
// keeps 1000 per device per day, after which "Agents are unavailable." (#2170).
test.describe('idle tab keeps its sync tunnel (#2170)', () => {
  test.afterEach(disposeActiveWorlds);

  test('a live tab idle past the door tunnel limit never reconnects', async () => {
    test.setTimeout(300_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, 'idle-browser');
      const created = createPage(world, 'Idle tab', '<h1>Idle tab</h1>');
      const page = await browser.context.newPage();
      const sockets: { closed: boolean }[] = [];
      page.on('websocket', (socket) => {
        if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
        const observed = { closed: false };
        sockets.push(observed);
        socket.on('close', () => (observed.closed = true));
      });
      // Install observation before the first navigation: a reload can otherwise mix late
      // sockets from the previous document with the connection whose keepalive we test.
      await page.goto(new URL(created.path, `${door.address}/`).href);
      await expect(page.locator('.status.live .status-label')).toHaveText('Live');
      // Admission has a bounded /sync membership read as well as the page connection.
      await expect.poll(() => sockets.filter((socket) => !socket.closed).length).toBe(1);
      const live = sockets.find((socket) => !socket.closed)!;
      await page.waitForTimeout(150_000);
      await expect(page.locator('.status.live .status-label')).toHaveText('Live');
      expect(live.closed).toBe(false);
    });
  });
});
