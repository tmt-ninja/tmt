import { expect, test, type Page } from '@playwright/test';
import { trialPage } from '../board-trial/page.js';
import { freePort, run } from './harness/ask.js';
import { pairBrowser, restartColab, restartRemote, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

/** What people draw on a whiteboard is with its serve, in order, whatever ends in between (#9466). */
test.afterEach(disposeActiveWorlds);

type Item = { id: string; kind: string } & Record<string, unknown>;
type Board = { items(): { items: Item[] } };
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
const items = (page: Page): Promise<Item[]> =>
  page.evaluate(() =>
    ((window as unknown as { tmtBoard?: Board }).tmtBoard?.items().items ?? []).map((item) => ({
      ...item,
    })),
  );
const kinds = async (page: Page) => (await items(page)).map(({ kind }) => kind);
/** Two boards with the same things, each in the same place and the same order. */
const same = (one: Page, other: Page) =>
  expect
    .poll(async () => JSON.stringify(await items(one)) === JSON.stringify(await items(other)))
    .toBe(true);
const waits = (page: Page) => page.getByText('Not stored yet: waiting for the connection');

/** Chat opens by itself on a page where it was open before, so a click then would close it. */
async function openBoard(page: Page, chat: 'closed' | 'opens by itself' = 'closed') {
  if (chat === 'closed') await page.getByRole('button', { name: /^Chat/ }).first().click();
  await button(page, 'Whiteboard').click();
  await expect(button(page, 'Give to agent')).toBeEnabled({ timeout: 30_000 });
  // It slides in, and a stroke lands where the board is.
  let last = '';
  await expect
    .poll(
      async () => {
        const now = JSON.stringify(await page.locator('.board-surface').boundingBox());
        const still = now === last;
        last = now;
        return still;
      },
      { intervals: [150] },
    )
    .toBe(true);
}
/** Draws with a real pointer: 2 is a box and 7 the pen. */
async function draws(page: Page, key: '2' | '7', x: number, y: number) {
  const before = (await items(page)).length;
  await page.bringToFront();
  await page.locator('.excalidraw-container').focus();
  await page.keyboard.press(key);
  const at = (await page.locator('.board-surface').boundingBox())!;
  await page.mouse.move(at.x + x, at.y + y);
  await page.mouse.down();
  for (const [dx, dy] of [
    [30, 25],
    [60, 20],
    [90, 60],
  ] as const)
    await page.mouse.move(at.x + x + dx, at.y + y + dy);
  await page.mouse.up();
  await expect.poll(async () => (await items(page)).length).toBe(before + 1);
}
async function person(world: AcceptanceWorld, name: string, link: string) {
  const { context } = await pairBrowser(world, name, { talk: true });
  const page = await context.newPage();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(link);
  await openBoard(page);
  return page;
}

test('two people draw on one board, and it survives a reload and a serve that is killed', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = trialPage(world, door.address);
    const ann = await person(world, 'ann', link);
    const bob = await person(world, 'bob', link);

    await test.step('each gets what the other draws', async () => {
      await draws(ann, '2', 200, 160);
      await expect.poll(() => kinds(bob)).toEqual(['box']);
      await draws(bob, '7', 200, 300);
      await expect.poll(() => kinds(ann)).toEqual(['box', 'mark']);
      await same(ann, bob);
    });

    await test.step('a reload shows the same board', async () => {
      const before = await items(ann);
      await ann.reload();
      await openBoard(ann, 'opens by itself');
      expect(await items(ann)).toEqual(before);
    });

    await test.step('what is drawn while the serve is dead is stored once it is back', async () => {
      await door.colab.kill();
      await draws(ann, '2', 400, 160);
      await draws(bob, '2', 400, 300);
      await expect(waits(ann)).toBeVisible({ timeout: 10_000 });
      await restartColab(world, door);
      await expect.poll(() => kinds(ann), { timeout: 60_000 }).toHaveLength(4);
      await expect.poll(() => kinds(bob), { timeout: 60_000 }).toHaveLength(4);
      await same(ann, bob);
      await expect(waits(ann)).toBeHidden();
      await expect(waits(bob)).toBeHidden();
    });

    await test.step('and a new tab gets all of it from the store', async () => {
      const late = await ann.context().newPage();
      await late.setViewportSize({ width: 1440, height: 900 });
      await late.goto(link);
      await openBoard(late);
      expect(await items(late)).toEqual(await items(bob));
    });
  });
});

test('a lost connection takes nothing off the board, and an Undo without it holds', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = trialPage(world, door.address);
    const ann = await person(world, 'ann', link);
    await draws(ann, '2', 200, 160);
    await expect(waits(ann)).toBeHidden();
    const [first] = await items(ann);

    await test.step('nothing was drawn meanwhile', async () => {
      await door.remote.kill();
      await expect(ann.locator('.status')).toContainText('Reconnecting…', { timeout: 30_000 });
      await restartRemote(world, door);
      await expect(ann.locator('.status.live')).toBeAttached({ timeout: 90_000 });
      expect(await items(ann)).toEqual([first]);
      await draws(ann, '7', 200, 300);
    });

    await test.step('a box is deleted and taken back, and another one drawn', async () => {
      await door.remote.kill();
      await draws(ann, '2', 400, 160);
      const all = await items(ann);
      // It is only in this tab, so the browser asks. The person stays.
      const asked = ann.waitForEvent('dialog');
      await ann.close({ runBeforeUnload: true });
      const question = await asked;
      expect(question.type()).toBe('beforeunload');
      await question.dismiss();
      await ann.keyboard.press('Delete');
      await expect.poll(async () => (await items(ann)).length).toBe(all.length - 1);
      await ann.keyboard.press('ControlOrMeta+z');
      await expect.poll(async () => (await items(ann)).length).toBe(all.length);
      await restartRemote(world, door);
      await expect(waits(ann)).toBeHidden({ timeout: 90_000 });
      expect((await items(ann)).map(({ id }) => id).sort()).toEqual(all.map(({ id }) => id).sort());
    });

    await test.step('a new tab has the same', async () => {
      const late = await ann.context().newPage();
      await late.setViewportSize({ width: 1440, height: 900 });
      await late.goto(link);
      await openBoard(late);
      expect(await items(late)).toEqual(await items(ann));
    });
  });
});

test('an archived page keeps its board, takes no stroke and says why', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = trialPage(world, door.address);
    const ann = await person(world, 'ann', link);
    await draws(ann, '2', 200, 160);
    await expect(waits(ann)).toBeHidden();
    const before = await items(ann);
    const pages = JSON.parse(run(world, world.binaries.colab, ['ls', '--json'])) as {
      pages: { pageId: string; title: string }[];
    };
    const { pageId } = pages.pages.find(({ title }) => title === 'Whiteboard trial')!;
    run(world, world.binaries.colab, ['archive', pageId]);

    // The tab may not know it yet. The serve decides.
    await ann.evaluate(() => {
      const { tmtBoard } = window as unknown as { tmtBoard: { edit(change: object): void } };
      tmtBoard.edit({ put: [{ id: 'late', kind: 'box', at: [600, 100, 80, 50] }] });
    });
    await expect(
      ann.getByText('This page is archived, so its boards can only be seen.'),
    ).toBeVisible({ timeout: 15_000 });
    await expect.poll(() => items(ann)).toEqual(before);
  });
});

/** How much of the board shows this red, which nothing else on it has. */
const red = (page: Page) =>
  page.evaluate(() => {
    const canvas = document.querySelector<HTMLCanvasElement>('.board-surface canvas.static')!;
    const { data } = canvas.getContext('2d')!.getImageData(0, 0, canvas.width, canvas.height);
    let count = 0;
    for (let at = 0; at < data.length; at += 4)
      if (data[at]! > 200 && data[at + 1]! < 40 && data[at + 2]! < 40) count++;
    return count;
  });

test('a picture on the board is there for the other person, and after the serve was killed', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = trialPage(world, door.address);
    const ann = await person(world, 'ann', link);
    const bob = await person(world, 'bob', link);
    await ann.bringToFront();
    await ann.evaluate(async () => {
      const canvas = document.createElement('canvas');
      [canvas.width, canvas.height] = [400, 300];
      const pen = canvas.getContext('2d')!;
      pen.fillStyle = '#ff0000';
      pen.fillRect(0, 0, 400, 300);
      const blob = await new Promise<Blob>((done) =>
        canvas.toBlob((made) => done(made!), 'image/png'),
      );
      const dataTransfer = new DataTransfer();
      dataTransfer.items.add(new File([blob], 'red.png', { type: 'image/png' }));
      const at = document.querySelector('.board-surface')!.getBoundingClientRect();
      const [clientX, clientY] = [at.left + 300, at.top + 300];
      document
        .elementFromPoint(clientX, clientY)!
        .dispatchEvent(
          new DragEvent('drop', {
            bubbles: true,
            cancelable: true,
            dataTransfer,
            clientX,
            clientY,
          }),
        );
    });
    await expect.poll(() => red(ann)).toBeGreaterThan(5_000);
    await bob.bringToFront();
    await expect.poll(() => kinds(bob)).toEqual(['picture']);
    await expect.poll(() => red(bob)).toBeGreaterThan(5_000);
    await expect(waits(ann)).toBeHidden();

    await door.colab.kill();
    await restartColab(world, door);
    const late = await bob.context().newPage();
    await late.setViewportSize({ width: 1440, height: 900 });
    await late.goto(link);
    await openBoard(late);
    expect(await kinds(late)).toEqual(['picture']);
    await expect.poll(() => red(late)).toBeGreaterThan(5_000);
  });
});
