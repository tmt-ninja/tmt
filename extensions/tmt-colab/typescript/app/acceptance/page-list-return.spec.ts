import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { homeList, openMountedList, showAllPages } from '../test/home-list.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const listRows = (page: Page) => homeList(page).locator('[role="row"][aria-rowindex]');

/** The first row below the middle of the window, and where it stands. Its address names it: titles arrive
 * later, row by row. */
const place = (page: Page) =>
  listRows(page).evaluateAll((rows) => {
    const row = rows.find((node) => node.getBoundingClientRect().top > innerHeight / 2);
    return {
      row: row?.querySelector('a')?.getAttribute('href') ?? '',
      top: row?.getBoundingClientRect().top ?? -1,
    };
  });

/** The list's place once two reads a few frames apart agree. */
async function settled(page: Page) {
  let last = await place(page);
  await expect
    .poll(async () => {
      const now = await place(page);
      const same = now.row !== '' && now.row === last.row && now.top === last.top;
      last = now;
      return same;
    })
    .toBe(true);
  return last;
}

// #8655: the rows above the view are not drawn again on the way back, so their height has to be the
// one they had. Cards differ in height on a phone: a page in a project has a taller one.
test('Back to a long page list puts every row where it was', async ({ browserName }) => {
  expect(browserName).toBe('chromium');
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    for (let n = 0; n < 60; n++)
      await promisify(execFile)(
        world.binaries.colab,
        ['page', 'create', '--structured', '--title', `Listed ${n}`, '--no-open', '--json'].concat(
          n % 3 ? [] : ['--project', 'Atlas'],
        ),
        { env: world.env() },
      );
    const browser = await pairBrowser(world, 'list-return');
    for (const [width, height] of [
      [1440, 900],
      [390, 844],
    ] as const)
      // Small steps draw every row on the way; one jump leaves rows that were never drawn.
      for (const steps of [15, 1]) {
        const name = `${width}, ${steps} scroll step(s)`;
        const page = await browser.context.newPage();
        await page.setViewportSize({ width, height });
        await openMountedList(page, `${door.address}/x/colab/`, '/colab/work/list');
        await showAllPages(page);
        await expect(listRows(page).nth(5)).toBeVisible();
        const box = (await listRows(page).nth(3).boundingBox())!;
        await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
        for (let step = 0; step < steps; step++) {
          await page.mouse.wheel(0, 1500 / steps);
          await page.evaluate(
            () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
          );
        }
        for (const visit of ['first', 'second']) {
          const before = await settled(page);
          const address = page.url();
          await listRows(page).locator(`a[href="${before.row}"]`).first().click();
          await expect(page.locator('.structured-page-stage')).toBeVisible();
          await page.goBack();
          await expect(page).toHaveURL(address);
          await expect(listRows(page).nth(5)).toBeVisible();
          const after = await settled(page);
          expect.soft(after, `${name}, ${visit} Back`).toEqual(before);
        }
        await page.close();
      }
  });
});
