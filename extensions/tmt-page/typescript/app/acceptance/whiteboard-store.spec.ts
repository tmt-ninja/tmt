import { sidePanelAtRest } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { boardPage, openChat } from './harness/board-page.js';
import { freePort, run } from './harness/ask.js';
import { pairBrowser, restartColab, restartRemote, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';
import { text } from '../src/strings.js';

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
  if (chat === 'closed') await openChat(page);
  await button(page, 'Whiteboard').click();
  const hands = page.getByRole('button', { name: /^(Give to agent|Add to comment)$/ });
  // CI keeps no picture of a failure, so this names what the page shows in place of the board (#9547).
  await expect
    .poll(
      async () => {
        if (await hands.and(page.locator(':enabled')).count()) return 'open';
        const said = page.locator('.board-dock, .board-opening, [role="alert"], main h1');
        return (await said.allInnerTexts()).join(' | ').slice(0, 400) || 'nothing';
      },
      { timeout: 30_000 },
    )
    .toBe('open');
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
const pageOf = (world: AcceptanceWorld) => {
  const { pages } = JSON.parse(run(world, world.binaries.colab, ['ls', '--json'])) as {
    pages: { pageId: string; title: string }[];
  };
  return pages.find(({ title }) => title === 'Two screens')!.pageId;
};
const commentsOn = (world: AcceptanceWorld) => {
  const pageId = pageOf(world);
  const { threads } = JSON.parse(
    run(world, world.binaries.colab, ['threads', pageId, '--json']),
  ) as { threads: { id: string }[] };
  return { pageId, threads };
};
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
    const link = boardPage(world, door.address);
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

test('words that one writes in a box leave the color that the other gives it meanwhile', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const ann = await person(world, 'ann', link);
    const bob = await person(world, 'bob', link);
    await draws(ann, '2', 200, 160);
    await expect.poll(() => kinds(bob)).toEqual(['box']);
    const looks = async (page: Page) => {
      const [{ text: words, color }] = (await items(page)) as unknown as [
        { text?: string; color?: string },
      ];
      return { words, color };
    };

    // The box that Ann drew is still selected.
    await ann.bringToFront();
    await ann.locator('.excalidraw-container').focus();
    await ann.keyboard.press('Enter');
    const writing = ann.locator('.excalidraw-textEditorContainer textarea');
    await writing.pressSequentially('Log in');

    await bob.bringToFront();
    const at = (await bob.locator('.board-surface').boundingBox())!;
    await bob.keyboard.press('Escape');
    await bob.locator('.excalidraw-container').focus();
    await bob.keyboard.press('1');
    await bob.mouse.click(at.x + 200, at.y + 190);
    await button(bob, 'red').click();
    await expect.poll(() => looks(bob)).toMatchObject({ color: 'red' });
    await expect(waits(bob)).toBeHidden();
    // A second mark tells when Ann's tab has the color, too.
    await draws(bob, '7', 200, 320);
    await expect.poll(() => kinds(ann)).toContain('mark');

    await ann.bringToFront();
    await expect(writing).toHaveValue('Log in');
    await writing.press('Escape');
    const both = { words: 'Log in', color: 'red' };
    await expect.poll(() => looks(ann)).toEqual(both);
    await expect.poll(() => looks(bob)).toEqual(both);
    await same(ann, bob);
    await ann.reload();
    await openBoard(ann, 'opens by itself');
    expect(await looks(ann)).toEqual(both);
  });
});

test('a lost connection takes nothing off the board, and an Undo without it holds', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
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
    const link = boardPage(world, door.address);
    const ann = await person(world, 'ann', link);
    await draws(ann, '2', 200, 160);
    await expect(waits(ann)).toBeHidden();
    const before = await items(ann);
    run(world, world.binaries.colab, ['archive', pageOf(world)]);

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

test('a stroke that is refused after the board was closed is told on the page', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const ann = await person(world, 'ann', link);
    await draws(ann, '2', 200, 160);
    await expect(waits(ann)).toBeHidden();
    await door.remote.kill();
    await draws(ann, '2', 400, 160);
    await button(ann, 'Close the whiteboard').click();
    run(world, world.binaries.colab, ['archive', pageOf(world)]);
    await restartRemote(world, door);
    const told = ann.getByRole('alert').filter({ hasText: 'On the board that you closed' });
    await expect(told).toContainText('What you drew last is not on it. This page is archived', {
      timeout: 90_000,
    });
    await told.getByRole('button', { name: 'OK' }).click();
    await expect(told).toBeHidden();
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

/** Drops a picture of one color with its middle at `x`. It can be made up to a size with bytes after its
 * end, which are different each time and which a browser passes over. */
async function drops(page: Page, color: string, x: number, size = 0) {
  const before = (await items(page)).length;
  await page.bringToFront();
  await page.evaluate(
    async ({ color, x, size }) => {
      const canvas = document.createElement('canvas');
      [canvas.width, canvas.height] = [400, 300];
      const pen = canvas.getContext('2d')!;
      pen.fillStyle = color;
      pen.fillRect(0, 0, 400, 300);
      const blob = await new Promise<Blob>((done) =>
        canvas.toBlob((made) => done(made!), 'image/png'),
      );
      const more = new Uint8Array(Math.max(0, size - blob.size));
      for (let at = 0; at < more.length; at += 65_536)
        crypto.getRandomValues(more.subarray(at, at + 65_536));
      const dataTransfer = new DataTransfer();
      dataTransfer.items.add(new File([blob, more], 'one.png', { type: 'image/png' }));
      const board = document.querySelector('.board-surface')!.getBoundingClientRect();
      const [clientX, clientY] = [board.left + x, board.top + 300];
      document.elementFromPoint(clientX, clientY)!.dispatchEvent(
        new DragEvent('drop', {
          bubbles: true,
          cancelable: true,
          dataTransfer,
          clientX,
          clientY,
        }),
      );
    },
    { color, x, size },
  );
  await expect.poll(async () => (await items(page)).length).toBe(before + 1);
}
/** Looks at the place `x` to the right of where the board begins. Pictures are not laid on each other,
 * so many of them need a place of their own. */
const looks = (page: Page, x: number) =>
  page.evaluate((x) => {
    const { tmtBoard } = window as unknown as {
      tmtBoard: { look(view: { x: number; y: number; zoom: number }): void };
    };
    tmtBoard.look({ x: -x, y: 0, zoom: 1 });
  }, x);
/** Deletes what lies on top at `x`. */
async function deletes(page: Page, x: number) {
  const before = (await items(page)).length;
  await page.bringToFront();
  await page.locator('.excalidraw-container').focus();
  await page.keyboard.press('Escape');
  await page.keyboard.press('1');
  const at = (await page.locator('.board-surface').boundingBox())!;
  await page.mouse.click(at.x + x, at.y + 300);
  await page.keyboard.press('Delete');
  await expect.poll(async () => (await items(page)).length).toBe(before - 1);
}

test('a picture on the board is there for the other person, and after the serve was killed', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const ann = await person(world, 'ann', link);
    const bob = await person(world, 'bob', link);
    await ann.bringToFront();
    await drops(ann, '#ff0000', 300);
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

test('a full board shows no empty picture: an Undo brings it back whole, or says why not', async () => {
  test.setTimeout(300_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const ann = await person(world, 'ann', link);
    const MiB = 1024 * 1024;
    await looks(ann, 3000);
    for (let n = 0; n < 19; n++) await drops(ann, '#0000ff', 500, MiB);
    await looks(ann, 0);
    await drops(ann, '#ff0000', 260, MiB);
    await expect(waits(ann)).toBeHidden();
    const bob = await person(world, 'bob', link);
    await looks(bob, 0);
    await expect.poll(() => red(bob), { timeout: 30_000 }).toBeGreaterThan(5_000);
    const all = (await items(ann)).map(({ id }) => id).sort();

    await test.step('its room went to another picture, which has gone since', async () => {
      await deletes(ann, 260);
      await expect.poll(async () => (await items(bob)).length).toBe(19);
      await drops(bob, '#00ff00', 260, MiB);
      await deletes(bob, 260);
      await expect.poll(async () => (await items(ann)).length).toBe(19);
      await ann.bringToFront();
      await ann.keyboard.press('ControlOrMeta+z');
      await expect
        .poll(async () => (await items(bob)).map(({ id }) => id).sort(), { timeout: 30_000 })
        .toEqual(all);
      // Not from what Bob's tab still had: a new one asks the serve.
      const late = await bob.context().newPage();
      await late.setViewportSize({ width: 1440, height: 900 });
      await late.goto(link);
      await openBoard(late);
      await looks(late, 0);
      await expect.poll(() => red(late), { timeout: 30_000 }).toBeGreaterThan(5_000);
      await late.close();
    });

    await test.step('the other picture is still there', async () => {
      await deletes(ann, 260);
      await expect.poll(async () => (await items(bob)).length).toBe(19);
      await drops(bob, '#00ff00', 260, MiB);
      await expect.poll(async () => (await items(ann)).length).toBe(20);
      await ann.bringToFront();
      await ann.keyboard.press('ControlOrMeta+z');
      await expect(ann.getByText(/pictures would be larger than 20 MiB/)).toBeVisible({
        timeout: 30_000,
      });
      await same(ann, bob);
      expect(await red(ann)).toBe(0);
      expect(await items(ann)).toHaveLength(20);
    });
  });
});

test('the board of a resolved comment is seen and not drawn on, until it is reopened', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const { context } = await pairBrowser(world, 'ann', { talk: true });
    const ann = await context.newPage();
    await ann.setViewportSize({ width: 1440, height: 900 });
    await ann.goto(link);
    const heading = ann.locator('[data-block-id]', { hasText: 'Log in on a phone' }).first();
    await heading.hover();
    await heading.getByRole('button', { name: 'Comment on block', exact: true }).click();
    const compose = ann.getByRole('dialog', { name: 'Annotate selection' });
    await compose.getByRole('combobox', { name: 'Message', exact: true }).fill('Too close.');
    await sidePanelAtRest(ann);
    await compose.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/ }).click();
    await openBoard(ann, 'opens by itself');
    await draws(ann, '2', 200, 300);
    await expect(waits(ann)).toBeHidden();
    const before = await items(ann);

    // Somebody else does it, while the board is open here.
    const { pageId, threads } = commentsOn(world);
    run(world, world.binaries.colab, ['threads', 'resolve', pageId, threads[0]!.id]);
    const edit = (id: string) =>
      ann.evaluate((id) => {
        const { tmtBoard } = window as unknown as { tmtBoard: { edit(change: object): void } };
        tmtBoard.edit({ put: [{ id, kind: 'box', at: [600, 100, 80, 50] }] });
      }, id);
    await edit('late');
    await expect(
      ann.getByText('This comment is resolved. Reopen it to draw on its board.'),
    ).toBeVisible({ timeout: 15_000 });
    await expect.poll(() => items(ann)).toEqual(before);
    // The page hears of both a moment after the serve, and has the tools away in between.
    const pen = button(ann, 'Pen');
    await expect(pen).toHaveCount(0);

    run(world, world.binaries.colab, ['threads', 'reopen', pageId, threads[0]!.id]);
    await expect(pen).toBeVisible();
    await draws(ann, '2', 200, 420);
    await expect(waits(ann)).toBeHidden();
    await expect.poll(async () => (await items(ann)).length).toBe(before.length + 1);
  });
});

test('a comment’s board goes into that comment, also when it is not on the screen', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const { context } = await pairBrowser(world, 'ann', { talk: true });
    const ann = await context.newPage();
    await ann.setViewportSize({ width: 1440, height: 900 });
    await ann.goto(link);
    const heading = ann.locator('[data-block-id]', { hasText: 'Log in on a phone' }).first();
    await heading.hover();
    await heading.getByRole('button', { name: 'Comment on block', exact: true }).click();
    const compose = ann.getByRole('dialog', { name: 'Annotate selection' });
    await compose.getByRole('combobox', { name: 'Message', exact: true }).fill('Too close.');
    await sidePanelAtRest(ann);
    await compose.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/ }).click();
    await openBoard(ann, 'opens by itself');

    const chips = ann.getByTestId('attachment-chip').filter({ visible: true });
    const goesIn = async (from: string) =>
      test.step(from, async () => {
        await button(ann, 'Add to comment').click();
        await button(ann, 'Whole board').click();
        await expect(chips).toHaveCount(1);
        await expect(button(ann, text.threadResolve)).toBeVisible();
        await ann.getByRole('button', { name: /^Remove whiteboard-/ }).click();
        await expect(chips).toHaveCount(0);
      });
    await draws(ann, '2', 200, 300);
    await goesIn('After a stroke, beside the comment');
    await button(ann, 'Back to comments').click();
    await expect(button(ann, text.threadResolve)).toBeHidden();
    await goesIn('From the list of comments');
    await button(ann, 'Close (Esc)').click();
    await expect(button(ann, text.threadResolve)).toBeHidden();
    await goesIn('With the panel closed');
  });
});
