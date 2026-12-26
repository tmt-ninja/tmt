import { expect, test, type Page } from '@playwright/test';
import { boardPage, plainPicture } from './harness/board-page.js';
import type { Board } from '../src/board/structure.js';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

/** What is drawn lands under the pointer (#9466). The drawing component measures its place in the
 * window only when its size changes, and the board slides in and moves along with Chat. */
test.afterEach(disposeActiveWorlds);

type Point = readonly [number, number];
type Item = { id: string; kind: string; place: number[] };
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
const surface = (page: Page) => page.locator('.board-surface');
const drawn = (page: Page): Promise<Item[]> =>
  page.evaluate(() => {
    const { tmtBoard } = window as unknown as {
      tmtBoard?: { items(): Board; where(id: string): number[] };
    };
    return (tmtBoard?.items().items ?? []).map(({ id, kind }) => ({
      id,
      kind,
      place: tmtBoard!.where(id),
    }));
  });
/** The board stands still beside its conversation, and shows so many things. */
async function settled(page: Page, count: number) {
  await expect.poll(async () => (await drawn(page)).length, { timeout: 15_000 }).toBe(count);
  let last = '';
  await expect
    .poll(
      async () => {
        const now = JSON.stringify([await surface(page).boundingBox(), await drawn(page)]);
        const same = now === last;
        last = now;
        return same;
      },
      { intervals: [200] },
    )
    .toBe(true);
}
const under = (place: readonly number[], [x, y]: Point, name: string) => {
  expect(Math.abs(place[0]! - x), `${name}: across`).toBeLessThanOrEqual(3);
  expect(Math.abs(place[1]! - y), `${name}: down`).toBeLessThanOrEqual(3);
};
async function drag(page: Page, points: readonly Point[]) {
  const box = (await surface(page).boundingBox())!;
  const [first, ...rest] = points.map(([x, y]) => [box.x + x, box.y + y] as const);
  await page.mouse.move(...first!);
  await page.mouse.down();
  for (const point of rest) await page.mouse.move(...point);
  await page.mouse.up();
}
/** Draws one thing and takes it back, so that each way of opening starts from the same board. */
async function draws(page: Page, name: string, key: string, points: readonly Point[]) {
  await test.step(name, async () => {
    const before = new Set((await drawn(page)).map(({ id }) => id));
    const added = async () => (await drawn(page)).filter(({ id }) => !before.has(id));
    await page.keyboard.press(key);
    await drag(page, points);
    await expect.poll(async () => (await added()).length).toBe(1);
    const xs = points.map(([x]) => x);
    const ys = points.map(([, y]) => y);
    under((await added())[0]!.place, [Math.min(...xs), Math.min(...ys)], name);
    await page.keyboard.press('ControlOrMeta+z');
    await expect.poll(async () => (await added()).length).toBe(0);
  });
}
const BOX = [
  [420, 420],
  [470, 450],
  [520, 480],
] as const;

test('a stroke lands under the pointer after each way of opening the board', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const browser = await pairBrowser(world, 'pointer', { talk: true });
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(link);
    const mockup = page.locator('.tmt-block-mockup iframe').first();
    const drawOnThis = async () => {
      await mockup.hover();
      await button(page, 'Draw on this').click();
    };
    const close = async () => {
      await button(page, 'Close the whiteboard').click();
      await expect(surface(page)).toHaveCount(0);
    };

    await drawOnThis();
    await settled(page, 1);
    await draws(page, 'Draw on this, with Chat closed', '2', BOX);

    // A ring on the mockup, where the mockup is seen.
    const [picture] = await drawn(page);
    const [x, y, width, height] = picture!.place as [number, number, number, number];
    const ring = Array.from({ length: 40 }, (_, at): Point => {
      const turn = (at / 39) * 2 * Math.PI;
      return [x + width * (0.5 + 0.3 * Math.cos(turn)), y + height * (0.6 + 0.1 * Math.sin(turn))];
    });
    await draws(page, 'A ring on the mockup', '7', ring);

    await close();
    await drawOnThis();
    await settled(page, 2);
    await draws(page, 'Draw on this, with Chat open', '2', BOX);

    await close();
    await button(page, 'Whiteboard').click();
    await settled(page, 2);
    await draws(page, 'From Chat', '2', BOX);

    await button(page, 'Fill the page').click();
    await settled(page, 2);
    await draws(page, 'Filling the page', '2', BOX);
    await button(page, 'Show the page beside it').click();
    await settled(page, 2);
    await draws(page, 'Beside the page again', '2', BOX);

    await page.setViewportSize({ width: 1240, height: 800 });
    await settled(page, 2);
    await draws(page, 'In a smaller window', '2', BOX);
    await page.setViewportSize({ width: 1440, height: 900 });
    await settled(page, 2);

    await page.evaluate(() => scrollBy(0, 300));
    await settled(page, 2);
    await draws(page, 'With the page scrolled', '2', BOX);

    await test.step('The field for words, while they are typed', async () => {
      await page.keyboard.press('8');
      const at = (await surface(page).boundingBox())!;
      await page.mouse.click(at.x + 420, at.y + 560);
      const field = page.locator('textarea.excalidraw-wysiwyg');
      await page.keyboard.type('Here');
      const box = (await field.boundingBox())!;
      // The component puts the start of the first line at the pointer, below it.
      under([box.x - at.x, box.y - at.y], [420, 560], 'field');
      await page.keyboard.press('Escape');
      await settled(page, 3);
      const words = (await drawn(page)).find(({ kind }) => kind === 'words')!;
      under(words.place, [box.x - at.x, box.y - at.y], 'words');
      await page.keyboard.press('ControlOrMeta+z');
      await settled(page, 2);
    });

    // A picture is not laid on another one, so the board goes to where nothing lies.
    const board = (await surface(page).boundingBox())!;
    await page.mouse.move(board.x + 440, board.y + 400);
    await page.mouse.wheel(450, 0);
    await settled(page, 2);
    const bytes = plainPicture(1200, 675);
    for (const way of ['drop', 'paste'] as const)
      await test.step(`A picture by ${way}, and back`, async () => {
        const at = (await surface(page).boundingBox())!;
        const [clientX, clientY] = [at.x + 440, at.y + 400];
        await page.mouse.move(clientX, clientY);
        await page.evaluate(
          ({ bytes, way, clientX, clientY }) => {
            const data = new DataTransfer();
            const blob = Uint8Array.from(atob(bytes), (one) => one.charCodeAt(0));
            data.items.add(new File([blob], 'home.png', { type: 'image/png' }));
            const all = { bubbles: true, cancelable: true };
            document
              .elementFromPoint(clientX, clientY)!
              .dispatchEvent(
                way === 'drop'
                  ? new DragEvent('drop', { ...all, dataTransfer: data, clientX, clientY })
                  : new ClipboardEvent('paste', { ...all, clipboardData: data }),
              );
          },
          { bytes: bytes.toString('base64'), way, clientX, clientY },
        );
        await settled(page, 3);
        const [x, y, width, height] = (await drawn(page)).at(-1)!.place as number[];
        under([x! + width! / 2, y! + height! / 2], [440, 400], 'middle of the picture');
        // Also once the serve has it.
        await page.keyboard.press('ControlOrMeta+z');
        await settled(page, 2);
      });

    await page.reload();
    await expect(mockup).toBeVisible();
    await page.getByRole('button', { name: /^Chat/ }).first().click();
    await button(page, 'Whiteboard').click();
    await settled(page, 2);
    await draws(page, 'After a reload', '2', BOX);

    await close();
    await page.setViewportSize({ width: 390, height: 844 });
    await page.reload();
    await expect(mockup).toBeVisible();
    // Chat was opened by its button, so it is open again by itself.
    await button(page, 'Whiteboard').click();
    await settled(page, 2);
    await draws(page, 'At the width of a phone', '2', [
      [60, 420],
      [110, 450],
      [160, 480],
    ]);
  });
});
