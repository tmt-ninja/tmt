import { expect, test, type Page } from '@playwright/test';
import type { BoardHandle } from '../src/board/canvas.js';
import { fixturePage, runAsk } from './ask-fixture.js';
import { capturePath } from './captures.js';

/** A paste is fully in the view, and beside what lies on the board already (#9530). */
const SIZES = [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
] as const;
type Spot = readonly [number, number];
type Placed = { id: string; kind: string; at: readonly [number, number, number, number] };

async function openBoard(page: Page, size: { width: number; height: number }) {
  await page.setViewportSize(size);
  await page.goto(fixturePage);
  await runAsk(page, 'mount', { attachments: true, pageTitle: 'Log in on a phone' });
  await page.getByRole('button', { name: /^Chat/ }).first().click();
  await page.getByRole('button', { name: 'Whiteboard', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Give to agent' })).toBeEnabled();
  await page.getByRole('button', { name: 'Select', exact: true }).click();
}
const room = async (page: Page) => (await page.locator('.board-surface').boundingBox())!;
/** Each thing with its place on the surface, in pixels. */
const placed = (page: Page) =>
  page.evaluate(() => {
    const { tmtBoard } = window as unknown as { tmtBoard: BoardHandle };
    return tmtBoard
      .items()
      .items.map(({ id, kind }) => ({ id, kind, at: tmtBoard.where(id)! })) as Placed[];
  });
async function point(page: Page, [x, y]: Spot) {
  const box = await room(page);
  await page.mouse.move(box.x + x, box.y + y);
}
const paste = (page: Page, what: { text?: string; picture?: Spot }) =>
  page.evaluate(async ({ text, picture }) => {
    const clipboardData = new DataTransfer();
    if (text) clipboardData.setData('text/plain', text);
    if (picture) {
      const canvas = new OffscreenCanvas(...(picture as [number, number]));
      const ink = canvas.getContext('2d')!;
      ink.fillStyle = '#7aa';
      ink.fillRect(0, 0, ...(picture as [number, number]));
      clipboardData.items.add(
        new File([await canvas.convertToBlob()], 'made-up.png', { type: 'image/png' }),
      );
    }
    document
      .querySelector('.board-surface .excalidraw')!
      .dispatchEvent(
        new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }),
      );
  }, what);
const count = (page: Page, wanted: number) =>
  expect.poll(async () => (await placed(page)).length).toBe(wanted);
async function inView(page: Page, things: readonly Placed[]) {
  const { width, height } = await room(page);
  for (const { at } of things) {
    expect(at[0]).toBeGreaterThanOrEqual(0);
    expect(at[1]).toBeGreaterThanOrEqual(0);
    expect(at[0] + at[2]).toBeLessThanOrEqual(width);
    // The tools lie on the foot of the board.
    expect(at[1] + at[3]).toBeLessThanOrEqual(height - 64);
  }
}
function apart(things: readonly Placed[]) {
  for (const [n, a] of things.entries())
    for (const b of things.slice(n + 1))
      expect(
        a.at[0] + a.at[2] <= b.at[0] ||
          b.at[0] + b.at[2] <= a.at[0] ||
          a.at[1] + a.at[3] <= b.at[1] ||
          b.at[1] + b.at[3] <= a.at[1],
        `${JSON.stringify(a)} covers ${JSON.stringify(b)}`,
      ).toBe(true);
}
const middle = ({ at }: Placed): Spot => [at[0] + at[2] / 2, at[1] + at[3] / 2];
const WORDS = 'Move the button up';
const TABLE = 'Month\tSold\nMay\t3\nJune\t5';

for (const size of SIZES)
  test.describe(`at ${size.width}`, () => {
    test.beforeEach(({ page }) => openBoard(page, size));

    test('pastes at one place do not cover each other', async ({ page }) => {
      await point(page, [190, 300]);
      await paste(page, { text: WORDS });
      await count(page, 1);
      const [first] = await placed(page);
      expect(Math.hypot(middle(first!)[0] - 190, middle(first!)[1] - 300)).toBeLessThan(3);
      for (const [n, what] of [
        { text: WORDS },
        { text: TABLE },
        { picture: [160, 90] as const },
        { picture: [160, 90] as const },
      ].entries()) {
        await paste(page, what);
        await count(page, n + 2);
        const all = await placed(page);
        apart(all);
        await inView(page, all);
        expect(all.find(({ id }) => id === first!.id)!.at).toEqual(first!.at);
      }
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`whiteboard-pastes-${size.width}.png`) });
    });

    test('a paste at an edge is fully in the view', async ({ page }) => {
      const { width, height } = await room(page);
      let n = 0;
      for (const at of [
        [3, 200],
        [width - 3, 260],
        [width / 2, 3],
        [width / 2, height - 3],
      ] as const)
        for (const what of [
          { text: WORDS },
          { text: 'A\tB\n1\t2' },
          { picture: [150, 60] as const },
        ]) {
          await point(page, at);
          await paste(page, what);
          n += 1;
          await count(page, n);
          const all = await placed(page);
          await inView(page, all);
          apart(all);
        }
    });

    test('a picture larger than the view fits into it', async ({ page }) => {
      await point(page, [190, 300]);
      await paste(page, { picture: [1400, 900] });
      await count(page, 1);
      await inView(page, await placed(page));
    });

    test('words pasted into a picture stay in it', async ({ page }) => {
      await point(page, [190, 300]);
      await paste(page, { picture: [340, 260] });
      await count(page, 1);
      await point(page, [190, 340]);
      await paste(page, { text: WORDS });
      await count(page, 2);
      const words = (await placed(page)).find(({ kind }) => kind !== 'picture')!;
      expect(Math.hypot(middle(words)[0] - 190, middle(words)[1] - 340)).toBeLessThan(3);
    });

    test('a smaller picture does not hide the one before it', async ({ page }) => {
      await point(page, [190, 300]);
      await paste(page, { picture: [340, 260] });
      await count(page, 1);
      await paste(page, { picture: [160, 90] });
      await count(page, 2);
      const all = await placed(page);
      apart(all);
      await inView(page, all);
    });

    test('a turned copy is in the view with all its corners', async ({ page }) => {
      const { width, height } = await room(page);
      await page.evaluate(() => {
        const { tmtBoard } = window as unknown as { tmtBoard: BoardHandle };
        tmtBoard.edit({
          put: [{ id: 'turned', kind: 'box', at: [100, 260, 200, 40], angle: 90 }] as never,
        });
      });
      await count(page, 1);
      await page.locator('.board-surface').hover({ position: { x: 20, y: 20 } });
      await page.keyboard.press('ControlOrMeta+a');
      await page.keyboard.press('ControlOrMeta+c');
      let n = 1;
      for (const at of [
        [width / 2, 3],
        [3, height / 2],
        [width - 3, height / 2],
        [width / 2, height - 78],
      ] as const) {
        await point(page, at);
        await page.keyboard.press('ControlOrMeta+v');
        n += 1;
        await count(page, n);
      }
      // Worked out here from what is kept, and not by the board's own measure.
      const corners = await page.evaluate(async () => {
        const { tmtBoard } = window as unknown as { tmtBoard: BoardHandle };
        const { view } = await tmtBoard.give();
        return tmtBoard.items().items.map(({ at, angle }) => {
          const [x, y, wide, tall] = at as unknown as [number, number, number, number];
          const turn = (((angle as number | undefined) ?? 0) * Math.PI) / 180;
          return [-1, 1].flatMap((a) =>
            [-1, 1].map((b) => {
              const [dx, dy] = [(a * wide) / 2, (b * tall) / 2];
              return [
                (x + wide / 2 + dx * Math.cos(turn) - dy * Math.sin(turn) + view.x) * view.zoom,
                (y + tall / 2 + dx * Math.sin(turn) + dy * Math.cos(turn) + view.y) * view.zoom,
              ] as const;
            }),
          );
        });
      });
      expect(corners).toHaveLength(5);
      const boxes = corners.map((all) => {
        const [xs, ys] = [all.map(([x]) => x), all.map(([, y]) => y)];
        return {
          id: '',
          kind: 'box',
          at: [
            Math.min(...xs),
            Math.min(...ys),
            Math.max(...xs) - Math.min(...xs),
            Math.max(...ys) - Math.min(...ys),
          ] as const,
        };
      });
      expect(Math.round(boxes[1]!.at[3])).toBe(200);
      await inView(page, boxes);
      apart(boxes);
    });

    test('a paste on a full view goes beside it, and the view follows', async ({ page }) => {
      const { height } = await room(page);
      const long = Array.from({ length: 80 }, (_, n) => `Line ${n + 1}`).join('\n');
      await point(page, [190, height / 2]);
      await paste(page, { text: `a\t1\n${long.replaceAll('\n', '\t1\n')}\t1` });
      await count(page, 1);
      for (const [n, what] of [
        { picture: [330, 500] as const },
        { picture: [330, 500] as const },
        { picture: [330, 500] as const },
        { picture: [330, 500] as const },
      ].entries()) {
        await paste(page, what);
        await count(page, n + 2);
        const all = await placed(page);
        apart(all);
        await inView(page, all.slice(-1));
      }
    });

    test('a copied box with its arrow comes beside itself, whole', async ({ page }) => {
      const box = await room(page);
      const drag = async (tool: string, from: Spot, to: Spot) => {
        await page.keyboard.press(tool);
        await page.mouse.move(box.x + from[0], box.y + from[1]);
        await page.mouse.down();
        await page.mouse.move(box.x + to[0] - 5, box.y + to[1] - 5);
        await page.mouse.move(box.x + to[0], box.y + to[1]);
        await page.mouse.up();
      };
      await drag('2', [60, 200], [150, 250]);
      await drag('5', [170, 225], [260, 225]);
      await count(page, 2);
      await page.keyboard.press('ControlOrMeta+a');
      await page.keyboard.press('ControlOrMeta+c');
      await point(page, [160, 225]);
      for (const n of [4, 6]) {
        await page.keyboard.press('ControlOrMeta+v');
        await count(page, n);
      }
      const all = await placed(page);
      await inView(page, all);
      apart(all.filter(({ kind }) => kind !== 'arrow'));
      // Both parts of each copy moved as one.
      const gaps = [0, 2, 4].map((n) => all[n + 1]!.at[0] - all[n]!.at[0]);
      for (const gap of gaps) expect(Math.abs(gap - gaps[0]!)).toBeLessThan(1);
    });

    test('one Undo takes a paste back, and Redo brings it to the same place', async ({ page }) => {
      await point(page, [3, 200]);
      await paste(page, { text: WORDS });
      await count(page, 1);
      await paste(page, { text: WORDS });
      await count(page, 2);
      const all = await placed(page);
      await page.keyboard.press('ControlOrMeta+z');
      await count(page, 1);
      expect(await placed(page)).toEqual(all.slice(0, 1));
      await page.keyboard.press('ControlOrMeta+Shift+z');
      await count(page, 2);
      expect(await placed(page)).toEqual(all);
    });

    test('a picture pasted while the pointer is on a tool comes to the middle', async ({
      page,
    }) => {
      await page.getByRole('button', { name: 'Select', exact: true }).hover();
      await paste(page, { picture: [120, 60] });
      await count(page, 1);
      const { width, height } = await room(page);
      const [x, y] = middle((await placed(page))[0]!);
      expect(Math.hypot(x - width / 2, y - height / 2)).toBeLessThan(3);
    });

    test('a paste while the pointer is not on the board comes to the middle', async ({ page }) => {
      await page.getByRole('button', { name: 'Give to agent' }).hover();
      await paste(page, { text: WORDS });
      await count(page, 1);
      await page.getByRole('button', { name: 'Select', exact: true }).hover();
      await paste(page, { text: WORDS });
      await count(page, 2);
      const all = await placed(page);
      apart(all);
      await inView(page, all);
      // What is drawn next stays where it is drawn.
      await page.getByRole('button', { name: 'Pen', exact: true }).click();
      const box = await room(page);
      await page.mouse.move(box.x + 60, box.y + 60);
      await page.mouse.down();
      await page.mouse.move(box.x + 120, box.y + 90);
      await page.mouse.move(box.x + 160, box.y + 60);
      await page.mouse.up();
      await count(page, 3);
      const mark = (await placed(page)).find(({ kind }) => kind === 'mark')!;
      expect(Math.abs(mark.at[0] - 60)).toBeLessThan(4);
      expect(Math.abs(mark.at[1] - 60)).toBeLessThan(4);
    });
  });
