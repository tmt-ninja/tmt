import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import type { AcceptanceWorld } from './harness/world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

/** On a failure, what a tab's connections did last and what the page reported. */
function watch(world: AcceptanceWorld, page: Page, name: string) {
  const began = Date.now();
  const seen: string[] = [];
  const note = (what: string) => seen.push(`${Date.now() - began} ${what}`);
  page.on('websocket', (socket) => {
    if (!socket.url().includes('/sync')) return;
    note('open');
    socket.on('close', () => note('closed'));
    const heard = (payload: string | Buffer, from: string) => {
      if (typeof payload !== 'string') return;
      const { type, index, count, code } = JSON.parse(payload) as Record<string, unknown>;
      if (type !== 'ack')
        note(`${from}${type} ${count ? `${Number(index) + 1}/${count}` : ''} ${code ?? ''}`);
    };
    socket.on('framesent', ({ payload }) => heard(payload, '>'));
    socket.on('framereceived', ({ payload }) => heard(payload, '<'));
  });
  page.on('pageerror', (error) => note(`error: ${error.message}`));
  page.on('console', (message) => note(`console: ${message.text().slice(0, 600)}`));
  world.onFailure(async () => console.log(`${name}:\n  ${seen.slice(-90).join('\n  ')}`));
}

/** The pasted paragraphs that the page shows or a command reads, each whole and only once. */
const whole = (texts: string[], wanted: readonly string[]) =>
  wanted.filter((text) => texts.filter((one) => one === text).length === 1).length;
const shown = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll('[data-block-id]')].map((block) => block.textContent ?? ''),
  );
const redoKey = process.platform === 'darwin' ? 'Meta+Shift+z' : 'Control+Shift+z';
const undoKey = process.platform === 'darwin' ? 'Meta+z' : 'Control+z';

// One paste of any size that a page holds (#9118) is saved whole or not at all, also when the
// connection or the page ends in the middle of it, while another person types.
for (const [kb, count] of [
  [50, 10],
  [70, 14],
  [120, 24],
  [600, 120],
  [3900, 195],
] as const)
  test(`a paste of ${kb} KB is saved whole through a cut and a reload`, async () => {
    test.setTimeout(240_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const anna = await pairBrowser(world, 'large-anna');
        const bert = await pairBrowser(world, 'large-bert');
        const json = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
        const made = json('page', 'create', '--title', 'Large', '--no-open') as {
          pageId: string;
          path: string;
        };
        const insert = (text: string) =>
          (
            json('block', 'insert', made.pageId, '--type', 'paragraph', '--text', text) as {
              blockIds: string[];
            }
          ).blockIds[0]!;
        const hers = insert('Anna');
        const his = insert('Bert');
        const size = (kb * 1000) / count;
        const wanted = Array.from({ length: count }, (_, n) =>
          `Part ${n} `.padEnd(size - 1, `some words of ${n}, `).replace(/ $/, '.'),
        );
        const stored = () => {
          const { blocks } = json('page', 'read', made.pageId) as {
            blocks: Record<string, { deleted?: number; text?: { s: string } }>;
          };
          return Object.values(blocks)
            .filter(({ deleted }) => deleted === undefined)
            .map(({ text }) => text?.s ?? '');
        };

        // What Anna's tab sends goes through here. A cut keeps the second half of a change back.
        let cut: 'end' | 'hold' | undefined;
        let reached = () => {};
        await anna.context.routeWebSocket(/\/sync/, (tab) => {
          const server = tab.connectToServer();
          let held = false;
          tab.onMessage((message) => {
            const frame = JSON.parse(String(message)) as Record<string, unknown>;
            // The paste, and not the Enter before it.
            if (cut && frame.type === 'page-change' && String(message).length > 20_000) {
              const parts = (frame.count as number | undefined) ?? 1;
              if (((frame.index as number | undefined) ?? 0) >= Math.floor(parts / 2)) {
                if (cut === 'end') void tab.close();
                held = true;
                cut = undefined;
                reached();
              }
            }
            if (!held) server.send(message);
          });
          server.onMessage((message) => tab.send(message));
        });
        const half = (how: typeof cut) => {
          cut = how;
          return new Promise<void>((resolve) => (reached = resolve));
        };

        const url = new URL(made.path, `${door.address}/`).href;
        const [page, other] = [await anna.context.newPage(), await bert.context.newPage()];
        watch(world, page, 'Anna');
        watch(world, other, 'Bert');
        await Promise.all([page.goto(url), other.goto(url)]);
        const paste = async () => {
          await page.locator(`[data-block-id="${hers}"]`).click();
          await page.keyboard.press('End');
          await page.keyboard.press('Enter');
          await page.waitForFunction(() => {
            const active = document.activeElement as HTMLElement | null;
            return active?.isContentEditable && active.innerText.trim() === '';
          });
          await page.evaluate((text) => {
            const data = new DataTransfer();
            data.setData('text/plain', text);
            document.activeElement!.dispatchEvent(
              new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
            );
          }, wanted.join('\n\n'));
        };
        const types = async (text: string) => {
          await other.locator(`[data-block-id="${his}"]`).click();
          await other.keyboard.press('End');
          await other.keyboard.type(text);
        };
        const everyone = async (parts: number, words: string) => {
          for (const [who, read] of [
            ['Anna', () => shown(page)],
            ['Bert', () => shown(other)],
            ['a command', async () => stored()],
          ] as const)
            await expect
              .poll(async () => whole(await read(), wanted), { message: who, timeout: 60_000 })
              .toBe(parts);
          await expect.poll(stored, { timeout: 20_000 }).toContain(words);
          await expect(page.locator(`[data-block-id="${his}"]`)).toHaveText(words);
        };
        await expect(page.locator(`[data-block-id="${hers}"]`)).toHaveText('Anna');
        await expect(other.locator(`[data-block-id="${his}"]`)).toHaveText('Bert');

        // The connection ends in the middle, and Bert goes on.
        const ended = half('end');
        await paste();
        await ended;
        await types(' one');
        await everyone(count, 'Bert one');
        expect(await page.getByText('This page stopped syncing').count()).toBe(0);

        // One Undo takes back the whole paste, and nothing of Bert's.
        await page.keyboard.press(undoKey);
        await everyone(0, 'Bert one');

        // Redo brings all of it again, and Undo takes it. The caret went with the pasted text, so a
        // click puts it back first.
        await page.locator(`[data-block-id="${hers}"]`).click();
        await page.keyboard.press(redoKey);
        await everyone(count, 'Bert one');
        await page.keyboard.press(undoKey);
        await everyone(0, 'Bert one');

        // The page is loaded again in the middle: nothing of the paste, never a half.
        const holds = half('hold');
        let asked = '';
        page.on('dialog', (dialog) => {
          asked = dialog.type();
          void dialog.accept();
        });
        await paste();
        await holds;
        await types(' two');
        await page.reload();
        expect(asked).toBe('beforeunload');
        await everyone(0, 'Bert one two');

        // And the same paste, with nothing in its way. What was undone counts for the page's 4 MiB,
        // so the largest has no room now: it is refused with the reason, and the page goes on.
        const again = kb * 2 < 4096;
        await paste();
        if (!again)
          await expect(page.getByText(/the page is full\. A page holds 4 MB/)).toBeVisible({
            timeout: 30_000,
          });
        await types(' three');
        await everyone(again ? count : 0, 'Bert one two three');
        await page.reload();
        await everyone(again ? count : 0, 'Bert one two three');
      },
      undefined,
      { pageStore: true },
    );
  });

// A tab that is newer than its serve, which does not say that it takes a change in parts, and a page
// that is not in the page store.
for (const [name, pageStore, most] of [
  ['a serve that takes a change only whole', true, '63 KB'],
  ['a page outside the page store', false, '64 KB'],
] as const)
  test(`${name} refuses a large paste with the reason`, async () => {
    test.setTimeout(120_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const anna = await pairBrowser(world, 'large-old-serve');
        const json = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
        const made = json('page', 'create', '--title', 'Old serve', '--no-open') as {
          pageId: string;
          path: string;
        };
        json('block', 'insert', made.pageId, '--type', 'paragraph', '--text', 'Anna');
        let older = 0;
        await anna.context.routeWebSocket(/\/sync/, (tab) => {
          const server = tab.connectToServer();
          tab.onMessage((message) => server.send(message));
          server.onMessage((message) => {
            const frame = (typeof message === 'string' ? JSON.parse(message) : {}) as {
              type?: string;
              count?: number;
              bytes?: string;
            };
            if (frame.type !== 'page-joined' || frame.count !== 1) return tab.send(message);
            const { changeBytes, ...joined } = JSON.parse(
              Buffer.from(frame.bytes!, 'base64url').toString(),
            ) as Record<string, unknown>;
            if (changeBytes) older++;
            const bytes = Buffer.from(JSON.stringify(joined)).toString('base64url');
            tab.send(JSON.stringify({ ...frame, bytes }));
          });
        });
        const page = await anna.context.newPage();
        await page.goto(new URL(made.path, `${door.address}/`).href);
        const block = page.locator('[data-block-id]').first();
        await expect(block).toHaveText('Anna');
        await block.click();
        await page.keyboard.press('End');
        await page.keyboard.type(' before');
        const paste = (text: string) =>
          page.evaluate((text) => {
            const data = new DataTransfer();
            data.setData('text/plain', text);
            document.activeElement!.dispatchEvent(
              new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
            );
          }, text);
        const large = (blocks: number) =>
          Array.from({ length: blocks }, (_, n) => `${n} `.repeat(3_000).slice(0, 5_000)).join(
            '\n\n',
          );
        const refused = page.getByText(
          new RegExp(
            `^Nothing was pasted. It takes \\d+.* KB and one change here can take ${most}`,
          ),
        );
        await paste(large(14));
        await expect(refused).toBeVisible();
        const first = (await refused.textContent())!;
        await page.keyboard.type(' after');
        await expect(block).toHaveText('Anna before after');
        await expect
          .poll(() => run(world, world.binaries.colab, ['page', 'read', made.pageId, '--json']))
          .toContain('Anna before after');
        expect(older > 0).toBe(pageStore);
        await expect(page.locator('[data-block-id]')).toHaveCount(1);

        // Over selected blocks it is the same: they stay, and a paste that fits takes their place.
        await page.keyboard.press('Enter');
        await page.keyboard.type('second');
        await page.keyboard.press('Escape');
        await page.keyboard.press('Shift+ArrowUp');
        await expect(page.locator('[data-block-id][data-chosen]')).toHaveCount(2);
        await paste(large(28));
        await expect(refused).toBeVisible();
        await expect(refused).not.toHaveText(first);
        await expect(page.locator('[data-block-id]')).toHaveText(['Anna before after', 'second']);
        await paste('small\n\nones\n\nthree');
        await expect(page.locator('[data-block-id]')).toHaveText(['small', 'ones', 'three']);
      },
      undefined,
      { pageStore },
    );
  });

// A paragraph with a mark is two operations, and a batch takes 256 (#9118): with the page store there is
// no limit to meet, and without it the paste is refused before the page changes.
for (const pageStore of [true, false])
  test(`130 and 200 paragraphs with marks, page store ${pageStore ? 'on' : 'off'}`, async () => {
    test.setTimeout(120_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const anna = await pairBrowser(world, 'large-marks');
        const json = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
        const made = json('page', 'create', '--title', 'Marks', '--no-open') as {
          pageId: string;
          path: string;
        };
        json('block', 'insert', made.pageId, '--type', 'paragraph', '--text', 'Anna');
        const page = await anna.context.newPage();
        await page.goto(new URL(made.path, `${door.address}/`).href);
        const block = page.locator('[data-block-id]').first();
        await expect(block).toHaveText('Anna');
        /** How many blocks are stored with their one bold word. */
        const stored = () => {
          const { blocks } = json('page', 'read', made.pageId) as {
            blocks: Record<string, { deleted?: number; text?: { marks: { mark: string }[] } }>;
          };
          return Object.values(blocks).filter(
            ({ deleted, text }) =>
              deleted === undefined && text?.marks.length === 1 && text.marks[0]!.mark === 'bold',
          ).length;
        };
        for (const count of [130, 200]) {
          await block.click();
          await page.keyboard.press('End');
          await page.evaluate(
            (text) => {
              const data = new DataTransfer();
              data.setData('text/plain', text);
              document.activeElement!.dispatchEvent(
                new ClipboardEvent('paste', {
                  clipboardData: data,
                  bubbles: true,
                  cancelable: true,
                }),
              );
            },
            Array.from({ length: count }, (_, n) => ` Part ${n} has a **bold** word`).join('\n\n'),
          );
          if (pageStore) {
            await expect(page.locator('[data-block-id]')).toHaveCount(count);
            await expect.poll(stored).toBe(count);
            await page.keyboard.press(undoKey);
            await expect(block).toHaveText('Anna');
          } else
            await expect(
              page.getByText(
                new RegExp(
                  `^Nothing was pasted. It has ${count * 2} blocks and formats and one change here can take 256`,
                ),
              ),
            ).toBeVisible();
          await expect(page.locator('[data-block-id]')).toHaveCount(1);
          await expect.poll(stored).toBe(0);
        }
        await block.click();
        await page.keyboard.press('End');
        await page.keyboard.type(' after');
        await expect
          .poll(() => run(world, world.binaries.colab, ['page', 'read', made.pageId, '--json']))
          .toContain('Anna after');
      },
      undefined,
      { pageStore },
    );
  });
