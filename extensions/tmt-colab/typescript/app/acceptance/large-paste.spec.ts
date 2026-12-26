import { type BrowserContext, expect, test, type Page } from '@playwright/test';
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

/** What a browser's tabs send goes through here. The next large change is broken in its middle: `end`
 * ends the connection, and `hold` keeps the second half back. It resolves once that has happened. */
async function breaks(context: BrowserContext) {
  let cut: 'end' | 'hold' | undefined;
  let reached = () => {};
  await context.routeWebSocket(/\/sync/, (tab) => {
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
  return (how: 'end' | 'hold') => {
    cut = how;
    return new Promise<void>((resolve) => (reached = resolve));
  };
}

// One paste of any size (#9118) and number of paragraphs (#9122) that a page holds is saved whole or not at all, also when the
// connection or the page ends in the middle of it, while another person types.
for (const [kb, count] of [
  [50, 10],
  [70, 14],
  [120, 24],
  [600, 120],
  [3900, 195],
  [400, 400],
  [60, 257],
  [200, 1000],
  [400, 2000],
] as const)
  test(`a paste of ${kb} KB in ${count} paragraphs is saved whole through a cut and a reload`, async () => {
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

        const half = await breaks(anna.context);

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

        // What was undone counts for the page's 2,048 blocks. The test of many paragraphs below loads
        // the page again in the middle of 2,000.
        const blocks = count * 2 < 2048;
        let said = 'Bert one';
        if (blocks) {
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
          said = 'Bert one two';
        }

        // And the same paste, with nothing in its way. What was undone counts for the page's 4 MiB
        // and its 2,048 blocks, so the largest has no room now: it is refused with the reason, and
        // the page goes on.
        const again = kb * 2 < 4096 && blocks;
        await paste();
        if (!again)
          await expect(
            page.getByText(
              blocks
                ? /the page is full\. A page holds 4 MiB/
                : /Nothing was pasted\. It makes 2,000 blocks and the page has room for \d+\./,
            ),
          ).toBeVisible({ timeout: 30_000 });
        await types(' three');
        await everyone(again ? count : 0, `${said} three`);
        await page.reload();
        await everyone(again ? count : 0, `${said} three`);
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
        // Stored, so the tab knows what one change can take here.
        await expect
          .poll(() => run(world, world.binaries.colab, ['page', 'read', made.pageId, '--json']))
          .toContain('Anna before');
        const paste = (text: string) =>
          page.evaluate((text) => {
            const data = new DataTransfer();
            data.setData('text/plain', text);
            document.activeElement!.dispatchEvent(
              new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
            );
          }, text);
        const large = (blocks: number, size = 5_000) =>
          Array.from({ length: blocks }, (_, n) => `${n} `.repeat(3_000).slice(0, size)).join(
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
        // Many short paragraphs: the reason is all of them together, not the size of one block.
        await paste(large(400, 1_000));
        await expect(
          page.getByText(
            pageStore
              ? /^Nothing was pasted\. It takes [4-9]\d\d.* KB and one change here can take 63 KB/
              : /^Nothing was pasted\. It has 40\d blocks and formats and one change here can take 256/,
          ),
        ).toBeVisible();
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

// #9478: the page is there and takes keys before the serve told where it is stored, and so how much one
// change can take.
for (const inParts of [true, false])
  test(`a large paste right after the page opened ${
    inParts
      ? 'is saved whole'
      : 'says why it cannot be, with a serve that takes a change only whole'
  }`, async () => {
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const anna = await pairBrowser(world, 'large-early');
        const json = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
        const made = json('page', 'create', '--title', 'Early', '--no-open') as {
          pageId: string;
          path: string;
        };
        json('block', 'insert', made.pageId, '--type', 'paragraph', '--text', 'Anna');
        const answers: (() => void)[] = [];
        let holds = true;
        await anna.context.routeWebSocket(/\/sync/, (tab) => {
          const server = tab.connectToServer();
          tab.onMessage((message) => server.send(message));
          server.onMessage((message) => {
            const frame = (typeof message === 'string' ? JSON.parse(message) : {}) as {
              type?: string;
              bytes?: string;
            };
            if (!holds || frame.type !== 'page-joined') return tab.send(message);
            const { changeBytes, ...joined } = JSON.parse(
              Buffer.from(frame.bytes!, 'base64url').toString(),
            ) as Record<string, unknown>;
            const answer = { ...joined, ...(inParts && { changeBytes }) };
            const bytes = Buffer.from(JSON.stringify(answer)).toString('base64url');
            answers.push(() => tab.send(JSON.stringify({ ...frame, bytes })));
          });
        });
        const page = await anna.context.newPage();
        watch(world, page, 'Anna');
        await page.goto(new URL(made.path, `${door.address}/`).href);
        const blocks = page.locator('[data-block-id]');
        await expect(blocks).toHaveText(['Anna']);
        await expect.poll(() => answers.length).toBeGreaterThan(0);
        await blocks.first().click();
        await page.keyboard.press('End');
        await page.keyboard.press('Enter');
        await expect(blocks).toHaveCount(2);
        const wanted = Array.from({ length: 14 }, (_, n) =>
          `Part ${n} `.padEnd(5_000, `word ${n}, `),
        );
        await page.evaluate(
          (text) => {
            const data = new DataTransfer();
            data.setData('text/plain', text);
            document.activeElement!.dispatchEvent(
              new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
            );
          },
          wanted.map((part) => part.trimEnd()).join('\n\n'),
        );
        await expect(page.getByText(/^Nothing was pasted/)).toHaveCount(0);
        await expect(blocks).toHaveCount(15);
        holds = false;
        for (const answer of answers) answer();
        const stored = () => {
          const { blocks } = json('page', 'read', made.pageId) as {
            blocks: Record<string, { deleted?: number; text?: { s: string } }>;
          };
          return Object.values(blocks)
            .filter(({ deleted }) => deleted === undefined)
            .map(({ text }) => text?.s ?? '');
        };
        if (inParts) {
          await expect
            .poll(
              () =>
                whole(
                  stored(),
                  wanted.map((part) => part.trimEnd()),
                ),
              { timeout: 20_000 },
            )
            .toBe(14);
        } else {
          await expect(
            page.getByText(/It takes 7\d.* KB and one change here can take 63 KB/),
          ).toBeVisible();
          await expect(blocks).toHaveCount(2);
          await page.keyboard.type('goes on');
          await expect.poll(stored).toContain('goes on');
        }
      },
      undefined,
      { pageStore: true },
    );
  });

// A paragraph with a mark is two operations, and a batch takes 256 (#9118): with the page store there is
// no limit to meet, and without it the paste goes in as plain text in one block, if one holds it.
for (const pageStore of [true, false])
  test(`130, 200 and 300 paragraphs with marks, page store ${pageStore ? 'on' : 'off'}`, async () => {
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
        for (const count of [130, 200, 300]) {
          await block.click();
          await page.keyboard.press('End');
          const parts = Array.from({ length: count }, (_, n) => ` Part ${n} has a **bold** word`);
          await page.evaluate((text) => {
            const data = new DataTransfer();
            data.setData('text/plain', text);
            document.activeElement!.dispatchEvent(
              new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
            );
          }, parts.join('\n\n'));
          if (pageStore) {
            await expect(page.locator('[data-block-id]')).toHaveCount(count);
            await expect.poll(stored).toBe(count);
          } else {
            await expect(
              page.getByText(
                `That paste went in as plain text in one block. This page cannot make ${count} blocks`,
              ),
            ).toBeVisible();
            const all = `Anna${parts.join('\n\n')}`;
            await expect
              .poll(() => {
                const { blocks } = json('page', 'read', made.pageId) as {
                  blocks: Record<string, { text?: { s: string } }>;
                };
                return Object.values(blocks).some(({ text }) => text?.s === all);
              })
              .toBe(true);
          }
          await page.keyboard.press(undoKey);
          await expect(block).toHaveText('Anna');
          await expect(page.locator('[data-block-id]')).toHaveCount(1);
          await expect.poll(stored).toBe(0);
        }
        await block.click();
        await page.keyboard.press('End');
        await page.keyboard.type(' after');
        await expect
          .poll(() => run(world, world.binaries.colab, ['page', 'read', made.pageId, '--json']))
          .toContain('Anna after');
        if (pageStore) return;
        // Over selected blocks what the clipboard cannot hold stays, also for one plain block.
        json('block', 'insert', made.pageId, '--type', 'divider');
        json('block', 'insert', made.pageId, '--type', 'paragraph', '--text', 'last');
        const kinds = () =>
          page
            .locator('[data-block-id]')
            .evaluateAll((all) => all.map((node) => node.getAttribute('data-kind')));
        await expect.poll(kinds).toEqual(['text', 'divider', 'text']);
        await page.locator('[data-block-id]').last().click();
        await page.keyboard.press('Escape');
        await page.keyboard.press('Shift+ArrowUp');
        await page.keyboard.press('Shift+ArrowUp');
        await expect(page.locator('[data-block-id][data-chosen]')).toHaveCount(3);
        const plain = Array.from({ length: 200 }, (_, n) => `Row ${n} has a **bold** word`);
        await page.evaluate((text) => {
          const data = new DataTransfer();
          data.setData('text/plain', text);
          document.activeElement!.dispatchEvent(
            new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
          );
        }, plain.join('\n\n'));
        await expect(
          page.getByText(/That paste went in as plain text in one block\..* 1 block stays:/),
        ).toBeVisible();
        await expect.poll(async () => (await kinds()).toSorted()).toEqual(['divider', 'text']);
        await expect(page.locator('[data-block-id][data-kind="text"]')).toContainText(
          'Row 199 has a **bold** word',
        );
      },
      undefined,
      { pageStore },
    );
  });

// Many paragraphs in one paste (#9122), between two others, as plain text and as a web page's HTML.
for (const kind of ['plain text', 'HTML'] as const)
  test(`201, 257, 1,000 and 2,000 paragraphs of ${kind} become blocks in order`, async () => {
    test.setTimeout(240_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const anna = await pairBrowser(world, 'many-anna');
        const json = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
        const page = await anna.context.newPage();
        watch(world, page, 'Anna');
        const half = await breaks(anna.context);
        page.on('dialog', (dialog) => void dialog.accept());
        for (const count of [201, 257, 1000, 2000]) {
          const made = json('page', 'create', '--title', `Many ${count}`, '--no-open') as {
            pageId: string;
            path: string;
          };
          for (const text of ['First', 'Last'])
            json('block', 'insert', made.pageId, '--type', 'paragraph', '--text', text);
          await page.goto(new URL(made.path, `${door.address}/`).href);
          const blocks = page.locator('[data-block-id]');
          await expect(blocks).toHaveText(['First', 'Last']);
          const parts = Array.from({ length: count }, (_, n) => `Part ${n} of the text.`);
          const paste = async (texts: string[]) => {
            await blocks.first().click();
            await page.keyboard.press('End');
            await page.evaluate(
              ([plain, html]) => {
                const data = new DataTransfer();
                data.setData('text/plain', plain!);
                if (html) data.setData('text/html', html);
                document.activeElement!.dispatchEvent(
                  new ClipboardEvent('paste', {
                    clipboardData: data,
                    bubbles: true,
                    cancelable: true,
                  }),
                );
              },
              [
                texts.join('\n\n'),
                kind === 'HTML' ? texts.map((text) => `<p>${text}</p>`).join('') : '',
              ],
            );
          };
          const stored = () =>
            (
              json('block', 'ls', made.pageId) as { blocks: { text?: { s?: string } }[] }
            ).blocks.map(({ text }) => text?.s ?? '');
          // What the page has no room for changes nothing, and says the numbers.
          await paste(Array.from({ length: 2100 }, (_, n) => `Too many ${n}`));
          await expect(
            page.getByText(
              /^Nothing was pasted\. It makes 2,100 blocks and the page has room for 2,047\./,
            ),
          ).toBeVisible();
          await expect(blocks).toHaveText(['First', 'Last']);

          // The page is loaded again in the middle: nothing of the paste, never a part.
          const holds = half('hold');
          await paste(parts);
          await holds;
          await page.reload();
          await expect(blocks).toHaveText(['First', 'Last']);
          expect(stored()).toEqual(['First', 'Last']);

          await paste(parts);
          const all = [`First${parts[0]}`, ...parts.slice(1), 'Last'];
          await expect.poll(() => shown(page), { timeout: 60_000 }).toEqual(all);
          await expect.poll(stored, { timeout: 60_000 }).toEqual(all);
          // The caret is at the end of the paste, and one Undo each takes the word and the paste.
          await page.keyboard.type(' More');
          all[count - 1] += ' More';
          await expect.poll(stored, { timeout: 20_000 }).toEqual(all);
          await page.keyboard.press(undoKey);
          await page.keyboard.press(undoKey);
          await expect(blocks).toHaveText(['First', 'Last'], { timeout: 60_000 });
          await expect.poll(stored, { timeout: 60_000 }).toEqual(['First', 'Last']);
        }
      },
      undefined,
      { pageStore: true },
    );
  });

// Text without a line break that is longer than a block holds (#9122).
test('one paragraph of 200 KB goes on in the next ones, and one Undo takes it back', async () => {
  test.setTimeout(120_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      const anna = await pairBrowser(world, 'long-paragraph');
      const json = (...args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const made = json('page', 'create', '--title', 'Long', '--no-open') as {
        pageId: string;
        path: string;
      };
      json('block', 'insert', made.pageId, '--type', 'paragraph', '--text', 'Anna');
      const page = await anna.context.newPage();
      await page.goto(new URL(made.path, `${door.address}/`).href);
      const block = page.locator('[data-block-id]').first();
      await expect(block).toHaveText('Anna');
      const stored = () => {
        const { blocks } = json('page', 'read', made.pageId) as {
          blocks: Record<string, { pos: string; deleted?: number; text?: { s: string } }>;
        };
        return Object.values(blocks)
          .filter(({ deleted }) => deleted === undefined)
          .sort((a, b) => (a.pos < b.pos ? -1 : 1))
          .map(({ text }) => text!.s);
      };
      const text = Array.from({ length: 9000 }, (_, n) => ` Sentence ${n} is here.`).join('');
      await block.click();
      await page.keyboard.press('End');
      await page.evaluate((text) => {
        const data = new DataTransfer();
        data.setData('text/plain', text);
        document.activeElement!.dispatchEvent(
          new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
        );
      }, text);
      await expect.poll(() => stored().join('')).toBe(`Anna${text}`);
      expect(stored().length).toBe(4);
      for (const part of stored().slice(0, -1)) expect(part).toMatch(/ is here\. $/);

      await page.keyboard.press(undoKey);
      await expect.poll(stored).toEqual(['Anna']);
      await page.keyboard.press(process.platform === 'darwin' ? 'Meta+Shift+z' : 'Control+Shift+z');
      await expect.poll(() => stored().join('')).toBe(`Anna${text}`);
      await page.reload();
      await expect(page.locator('[data-block-id]')).toHaveCount(4);
    },
    undefined,
    { pageStore: true },
  );
});
