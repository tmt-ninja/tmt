import { expect, test } from '@playwright/test';
import { text } from '../src/strings.js';
import { createPage } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

for (const [name, ahead, told] of [
  ['slow', -180_000, '3 minutes behind'],
  ['fast', 180_000, '3 minutes ahead of'],
] as const)
  test(`a device whose clock is three minutes ${name} is told so, and opens once it is right (#9382)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world);
      const created = createPage(world, 'A page behind a clock', '<p>Reached.</p>');
      const browser = await pairBrowser(world, 'wrong-clock');
      await browser.context.addInitScript((ahead) => {
        const real = Date.now.bind(Date);
        let by: number = ahead;
        Date.now = () => real() + by;
        Object.assign(window, { setClockRight: () => (by = 0) });
      }, ahead);
      const page = await browser.context.newPage();
      await page.goto(new URL(created.path, `${door.address}/`).href);
      const card = page.getByRole('alert');
      await expect(card).toContainText(text.clockTitle);
      await expect(card).toContainText(told);
      await page.evaluate(() => (window as unknown as { setClockRight(): void }).setClockRight());
      await expect(page.getByText('A page behind a clock').first()).toBeVisible();
      await expect(card).toHaveCount(0);
    });
  });
