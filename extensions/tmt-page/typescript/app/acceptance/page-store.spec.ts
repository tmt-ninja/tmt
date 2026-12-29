import { expect, test, type Page } from '@playwright/test';
import { openReaderLink, pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { expectReconnecting, freePort, run } from './harness/ask.js';
import type { AcceptanceWorld } from './harness/world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { slowLine, typedLines, typeLines } from './harness/slow-line.js';
import { selectBlockByFocus, textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);

/** The messages that this tab sent, by type, and on a failure the kinds of all its messages. */
function sent(world: AcceptanceWorld, page: Page, name: string) {
  const frames: Record<string, unknown>[] = [];
  const kinds: string[] = [];
  page.on('websocket', (socket) => {
    kinds.push('open');
    socket.on('close', () => kinds.push('closed'));
    const heard = (payload: string | Buffer, from: string) => {
      if (typeof payload !== 'string') return;
      const frame = JSON.parse(payload) as Record<string, unknown>;
      if (typeof frame.type !== 'string' || frame.type === 'ack') return;
      kinds.push(`${from}${frame.type}${typeof frame.code === 'string' ? ` ${frame.code}` : ''}`);
      if (from === '>') frames.push(frame);
    };
    socket.on('framesent', ({ payload }) => heard(payload, '>'));
    socket.on('framereceived', ({ payload }) => heard(payload, '<'));
  });
  page.on('pageerror', (error) => kinds.push(`error: ${error.message}`));
  world.onFailure(async () => console.log(`${name}: ${kinds.slice(-80).join(' ')}`));
  return (type: string) => frames.filter((frame) => frame.type === type);
}

/** What a tab's editor saw: each letter, where the focus was, and when the editor came or went. With
 * it, a lost letter tells whether it never reached the editor or left it again. */
async function watchTyping(page: Page) {
  await page.addInitScript(() => {
    const seen: string[] = [];
    Object.assign(window, { typingSeen: seen });
    const note = (what: string) => seen.push(`${Math.round(performance.now())} ${what}`);
    const at = (node: EventTarget | null) =>
      node instanceof Element
        ? (node.closest('[data-block-id]')?.getAttribute('data-block-id')?.slice(0, 4) ??
          node.tagName)
        : 'nothing';
    for (const type of ['beforeinput', 'input'] as const)
      document.addEventListener(
        type,
        (event) => {
          const { data, inputType } = event as InputEvent;
          const text = (event.target as Element).textContent ?? '';
          note(`${type} ${data ?? inputType} in ${at(event.target)}: ${text.slice(-60)}`);
        },
        true,
      );
    for (const type of ['focusin', 'focusout'] as const)
      document.addEventListener(type, (event) => note(`${type} ${at(event.target)}`), true);
    const editors = (nodes: NodeList, what: string) => {
      for (const node of nodes)
        if (
          node instanceof Element &&
          (node.matches('[contenteditable=true]') || node.querySelector('[contenteditable=true]'))
        )
          note(`editor ${what}, focus in ${at(document.activeElement)}`);
    };
    new MutationObserver((list) => {
      for (const { addedNodes, removedNodes } of list) {
        editors(removedNodes, 'left');
        editors(addedNodes, 'came');
      }
    }).observe(document, { childList: true, subtree: true });
  });
  return async (lost: string, before: string) => {
    const seen = await page.evaluate(
      () => (window as unknown as { typingSeen: string[] }).typingSeen,
    );
    const find = (letter: string) => seen.findIndex((line) => line.includes(`input ${letter} in`));
    const from = find(lost) >= 0 ? find(lost) : find(before);
    console.log(`Lost ${lost}, typed after ${before}:`);
    for (const line of seen.slice(Math.max(0, from - 12), from + 24)) console.log(`  ${line}`);
  };
}

/** The executable ends when anything goes wrong in the page store, and says what. */
function tellPageStoreFailures(door: Awaited<ReturnType<typeof startDoor>>) {
  door.colab.child.stderr.on('data', (chunk: Buffer) => {
    const line = /FAIL: page store: .*/.exec(chunk.toString());
    if (line) console.log(line[0]);
  });
}

// The page store (#8101): tabs type into one paragraph at once and see each other's letters, a
// command reads what is not written back yet, nothing is lost or doubled over a serve restart, and
// undo takes back only this tab's typing.
test('two browsers type into one paragraph of the page store', async () => {
  test.setTimeout(240_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const first = await pairBrowser(world, 'pages-first');
      const second = await pairBrowser(world, 'pages-second');
      const colab = world.binaries.colab;
      const json = (args: string[]) => JSON.parse(run(world, colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['create', '--title', 'Together', '--no-open']) as {
        pageId: string;
        path: string;
      };
      const { blockIds } = json([
        'block',
        'insert',
        pageId,
        '--type',
        'paragraph',
        '--text',
        'middle',
      ]) as { blockIds: string[] };
      const id = blockIds[0]!;
      const stored = () =>
        (json(['block', 'get', pageId, id]) as { block: { base: string } }).block.base;

      json(['share', 'mode', pageId, 'link', '--yes']);
      const { readerPath } = json(['share', 'link', 'add', pageId, '--yes']) as {
        readerPath: string;
      };

      const open = async (browser: typeof first) => {
        const page = await browser.context.newPage();
        const frames = sent(world, page, browser.name);
        await page.goto(new URL(path, `${door.address}/`).href);
        const block = page.locator(`[data-block-id="${id}"]`);
        await expect(block).toContainText('middle');
        await expect.poll(() => frames('page-join').length).toBeGreaterThan(0);
        return { page, frames, block, text: block.locator('[contenteditable="true"]') };
      };
      const [a, b] = [await open(first), await open(second)];
      const reader = await openReaderLink(world, door, readerPath, 'pages-reader');
      const read = reader.page.frameLocator('main iframe');
      await expect(read.getByText('middle', { exact: true })).toBeVisible({ timeout: 30_000 });
      await a.block.click();
      await b.block.click();
      await a.text.press('Home');
      await b.text.press(textEnd);
      const [before, after] = ['typed in front of ', ' and typed behind it'];
      await Promise.all([
        a.text.pressSequentially(before, { delay: 30 }),
        b.text.pressSequentially(after, { delay: 30 }),
      ]);
      const both = `${before}middle${after}`;
      for (const tab of [a, b]) await expect(tab.text).toHaveText(both);
      await expect(read.getByText(both, { exact: true })).toBeVisible();
      // A command reads it at once, and every letter went out as one ordered change.
      expect(stored()).toBe(both);
      for (const tab of [a, b]) {
        expect(tab.frames('page-change').length).toBeGreaterThan(0);
        expect(tab.frames('blocks')).toHaveLength(0);
      }

      // Chinese letters that are being composed stay whole while the other tab types.
      await a.text.press('Home');
      const ime = await a.page.context().newCDPSession(a.page);
      const compose = (text: string) =>
        ime.send('Input.imeSetComposition', { text, selectionStart: 2, selectionEnd: 2 });
      await compose('ㄓㄨ');
      await b.text.press(textEnd);
      await b.text.pressSequentially('.', { delay: 30 });
      // The other tab shows the letter of this one once the change went around.
      await expect(read.getByText(`${both}.`, { exact: false })).toBeVisible();
      await compose('ㄓㄨㄥ');
      await ime.send('Input.insertText', { text: '中' });
      const composed = `中${both}.`;
      for (const tab of [a, b]) await expect(tab.text).toHaveText(composed);
      expect(stored()).toBe(composed);

      // What a command writes goes between the letters of the open tabs.
      json(['block', 'text', pageId, id, '--find', 'middle', '--replace', 'centre']);
      const edited = composed.replace('middle', 'centre');
      for (const tab of [a, b]) await expect(tab.text).toHaveText(edited);

      // The serve restarts while one tab types on.
      await restartColab(world, door, async () => {
        await expectReconnecting(b.page);
        await b.text.press(textEnd);
        await b.text.pressSequentially(', also away');
      });
      const away = `${edited}, also away`;
      for (const tab of [a, b]) await expect(tab.text).toHaveText(away, { timeout: 30_000 });
      await expect.poll(stored, { timeout: 30_000 }).toBe(away);

      // Enter, and undo of it, reach the other tab too.
      await b.text.press(textEnd);
      await b.page.keyboard.press('Enter');
      await b.page.keyboard.type('next');
      await expect(a.page.locator('[data-block-id]').filter({ hasText: /^next$/ })).toBeVisible();
      const undo = process.platform === 'darwin' ? 'Meta+z' : 'Control+z';
      await b.page.keyboard.press(undo);
      await b.page.keyboard.press(undo);
      await expect(a.page.locator('[data-block-id]').filter({ hasText: /^next$/ })).toHaveCount(0);
      await expect(a.text).toHaveText(away);
      expect(stored()).toBe(away);
    },
    undefined,
    { pageStore: true },
  );
});

// Enter takes the half after the caret out of the paragraph. Someone else's letter in that half, which
// this tab did not hear of yet, must not keep it there too (#9260).
test('Enter moves the rest of a paragraph once while another person types in it', async () => {
  test.setTimeout(120_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['create', '--title', 'Enter', '--no-open']) as {
        pageId: string;
        path: string;
      };
      json(['block', 'insert', pageId, '--type', 'paragraph', '--text', 'first|SECOND']);
      const stored = () =>
        (json(['block', 'ls', pageId]) as { blocks: { text?: { s: string } }[] }).blocks.map(
          (block) => block.text?.s,
        );
      // While `held` is a list, what the serve tells the first tab waits in it.
      let held: (() => void)[] | undefined;
      const open = async (name: string) => {
        const page = await (await pairBrowser(world, name)).context.newPage();
        if (name === 'enter-a')
          await page.routeWebSocket(/\/sync/, (ws) => {
            const server = ws.connectToServer();
            ws.onMessage((message) => server.send(message));
            server.onMessage((message) => {
              if (held) held.push(() => ws.send(message));
              else ws.send(message);
            });
          });
        const frames = sent(world, page, name);
        await page.goto(new URL(path, `${door.address}/`).href);
        const block = page.locator('[data-block-id]').filter({ hasText: 'first' });
        await expect(block).toBeVisible();
        await expect.poll(() => frames('page-join').length).toBeGreaterThan(0);
        await block.click();
        await page.keyboard.press(textEnd);
        return { page, frames, texts: page.locator('[data-block-id]') };
      };
      const [a, b] = [await open('enter-a'), await open('enter-b')];
      for (let left = 6; left > 0; left--) await a.page.keyboard.press('ArrowLeft');
      for (let left = 3; left > 0; left--) await b.page.keyboard.press('ArrowLeft');
      held = [];
      await b.page.keyboard.type('x');
      await expect.poll(stored).toEqual(['first|SECxOND']);
      await a.page.keyboard.press('Enter');
      await expect.poll(() => a.frames('page-change').length).toBe(1);
      await expect.poll(() => stored().length).toBe(2);
      const tell = held;
      held = undefined;
      for (const message of tell) message();
      const both = ['first|x', 'SECOND'];
      expect(stored()).toEqual(both);
      for (const { texts } of [a, b]) await expect(texts).toHaveText(both);
    },
    undefined,
    { pageStore: true },
  );
});

// Somebody else's change reaches a caret that only moved since the last letter (#9285).
test('the caret stays where it was moved to while an agent writes in the same text', async () => {
  test.setTimeout(120_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['create', '--title', 'Caret', '--no-open']) as {
        pageId: string;
        path: string;
      };
      const { blockIds } = json([
        'block',
        'insert',
        pageId,
        '--type',
        'paragraph',
        '--text',
        'The last words',
      ]) as { blockIds: string[] };
      const id = blockIds[0]!;
      const stored = () =>
        (json(['block', 'get', pageId, id]) as { block: { base: string } }).block.base;
      const { context } = await pairBrowser(world, 'caret');
      const page = await context.newPage();
      await page.goto(new URL(path, `${door.address}/`).href);
      const block = page.locator(`[data-block-id="${id}"]`);
      await block.getByText('The last words').click();
      const agent = async (find: string, replace: string, shown: string) => {
        json(['block', 'text', pageId, id, '--find', find, '--replace', replace]);
        await expect(block.locator('[contenteditable="true"]')).toHaveText(shown);
      };
      await page.keyboard.press(textEnd);
      await page.keyboard.type('123');
      await expect.poll(stored).toBe('The last words123');
      for (let left = 6; left > 0; left--) await page.keyboard.press('ArrowLeft');
      await agent('The', 'These', 'These last words123');
      await page.keyboard.type('X');
      await expect.poll(stored).toBe('These last woXrds123');
      await block.locator('[contenteditable="true"]').click({ position: { x: 1, y: 8 } });
      await agent('123', '45', 'These last woXrds45');
      await page.keyboard.type('Y');
      await expect.poll(stored).toBe('YThese last woXrds45');
    },
    undefined,
    { pageStore: true },
  );
});

test('each Enter splits where it was pressed over a slow line, 50 to 400 ms each way', async () => {
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const { context } = await pairBrowser(world, 'slow');
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      for (const ms of [50, 100, 150, 400])
        await test.step(`${ms} ms each way`, async () => {
          const { pageId, path } = json(['create', '--title', 'Slow', '--no-open']) as {
            pageId: string;
            path: string;
          };
          json(['block', 'insert', pageId, '--type', 'paragraph', '--text', 'gamma']);
          const stored = () =>
            (json(['block', 'ls', pageId]) as { blocks: { text?: { s: string } }[] }).blocks.map(
              (block) => block.text?.s,
            );
          const page = await context.newPage();
          await slowLine(page, /\/sync/, ms);
          await page.goto(new URL(path, `${door.address}/`).href);
          await page.locator('[data-block-id]').filter({ hasText: 'gamma' }).click();
          await page.keyboard.press(textEnd);
          await typeLines(page);
          const [first, ...rest] = typedLines;
          await expect.poll(stored, { timeout: 15_000 }).toEqual([`gamma${first}`, ...rest]);
          await expect(page.locator('[data-block-id] [contenteditable="true"]')).toHaveText('zeta');
          await page.close();
        });
    },
    undefined,
    { pageStore: true },
  );
});

// Every letter typed here is another one, so a lost or doubled letter shows wherever it lands. The
// carets move at random, words start and end at random times, and one of the two browsers can no
// longer write to its own store. Colab restarts in the middle.
test('random typing in two browsers loses and doubles nothing, also when one cannot save', async () => {
  test.setTimeout(240_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const browsers = [await pairBrowser(world, 'random-a'), await pairBrowser(world, 'random-b')];
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['create', '--title', 'Random', '--no-open']) as {
        pageId: string;
        path: string;
      };
      const start = 'start';
      json(['block', 'insert', pageId, '--type', 'paragraph', '--text', start]);
      const stored = () =>
        (json(['block', 'ls', pageId]) as { blocks: { text?: { s: string } }[] }).blocks
          .map((block) => block.text?.s ?? '')
          .join('\n');

      const seed = Number(process.env.TMT_COLAB_RANDOM_SEED ?? 8101);
      world.onFailure(async () => console.log(`TMT_COLAB_RANDOM_SEED=${seed}`));
      const tabs = await Promise.all(
        browsers.map(async (browser, n) => {
          const page = await browser.context.newPage();
          const frames = sent(world, page, browser.name);
          const tell = await watchTyping(page);
          await page.goto(new URL(path, `${door.address}/`).href);
          await expect(page.locator('[data-block-id]').filter({ hasText: start })).toBeVisible();
          await expect.poll(() => frames('page-join').length).toBeGreaterThan(0);
          // A small generator of its own for each tab, so that a seed gives the same keys again.
          let state = (seed + n * 7919) >>> 0;
          const random = (below: number) => {
            state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
            return Math.floor((state / 2 ** 32) * below);
          };
          return { page, frames, tell, random, next: 0x4e00 + n * 0x1000, typed: '' };
        }),
      );
      await tabs[1]!.page.evaluate(() => {
        const full = () => {
          throw new DOMException('The disk is full.', 'QuotaExceededError');
        };
        IDBObjectStore.prototype.put = full;
        IDBObjectStore.prototype.add = full;
      });
      for (const { page } of tabs)
        await page.locator('[data-block-id]').filter({ hasText: start }).click();

      const type = async (tab: (typeof tabs)[number], rounds: number) => {
        for (let round = 0; round < rounds; round++) {
          const move = tab.random(10);
          if (move < 2) await tab.page.keyboard.press('Home');
          else if (move < 4) await tab.page.keyboard.press(textEnd);
          else for (let n = tab.random(6); n > 0; n--) await tab.page.keyboard.press('ArrowLeft');
          if (tab === tabs[0] && tab.random(8) === 0) await tab.page.keyboard.press('Enter');
          for (let n = 1 + tab.random(4); n > 0; n--) {
            const letter = String.fromCodePoint(tab.next++);
            tab.typed += letter;
            await tab.page.keyboard.type(letter);
          }
          await tab.page.waitForTimeout(tab.random(250));
        }
      };
      const both = (rounds: number) => Promise.all(tabs.map((tab) => type(tab, rounds)));
      await both(60);
      await restartColab(world, door, async () => {
        await both(6);
      });
      tellPageStoreFailures(door);
      await both(60);

      const letters = (text: string) => [...text].filter((letter) => letter !== '\n').sort();
      const all = letters(start + tabs[0]!.typed + tabs[1]!.typed);
      world.onFailure(async () => {
        const kept = stored();
        for (const { typed, tell } of tabs) {
          const list = [...typed];
          const at = list.findIndex((letter) => !kept.includes(letter));
          if (at >= 0) await tell(list[at]!, list[at - 1] ?? '');
        }
      });
      await expect.poll(() => letters(stored()), { timeout: 30_000 }).toEqual(all);
      const text = stored();
      for (const { page, frames } of tabs) {
        await expect
          .poll(async () =>
            (await page.locator('[data-block-id]').allInnerTexts()).map((t) => t.trim()),
          )
          .toEqual(text.split('\n').map((t) => t.trim()));
        expect(frames('page-change').length).toBeGreaterThan(10);
        expect(frames('blocks')).toHaveLength(0);
      }
    },
    undefined,
    { pageStore: true },
  );
});

// The page looks for text kept on this device when it opens. A letter typed during that look is kept
// too, and must not be offered as unsaved after it reached the page: Keep would write it again (#9757).
test('a letter typed while the page looks for unsaved text is not offered once it is saved', async () => {
  test.setTimeout(120_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['create', '--title', 'Offer', '--no-open']) as {
        pageId: string;
        path: string;
      };
      json(['block', 'insert', pageId, '--type', 'paragraph', '--text', 'start']);
      const stored = () =>
        (json(['block', 'ls', pageId]) as { blocks: { text?: { s: string } }[] }).blocks.map(
          (block) => block.text?.s,
        );
      const { context } = await pairBrowser(world, 'offer');
      const page = await context.newPage();
      // What this tab changes waits here, so nothing is saved until the test lets it go.
      let held: (() => void)[] | undefined = [];
      await page.routeWebSocket(/\/sync/, (ws) => {
        const server = ws.connectToServer();
        server.onMessage((message) => ws.send(message));
        ws.onMessage((message) => {
          const change =
            typeof message === 'string' &&
            (JSON.parse(message) as { type?: unknown }).type === 'page-change';
          if (held && change) held.push(() => server.send(message));
          else server.send(message);
        });
      });
      type Seen = { seen: { kept: number; offered: number }; look(): void };
      // The page's look at its kept drafts waits for `look`.
      await page.addInitScript(() => {
        const request = navigator.locks.request.bind(navigator.locks) as (
          ...args: unknown[]
        ) => Promise<unknown>;
        const seen = { kept: 0, offered: 0 };
        const looked = new Promise<void>((look) => Object.assign(window, { seen, look }));
        Object.assign(navigator.locks, {
          request: async (name: string, ...rest: unknown[]) => {
            if (name.startsWith('owner-block-draft-migration:')) await looked;
            return request(name, ...rest);
          },
        });
        window.addEventListener('colab:block-draft-durable', () => seen.kept++);
        window.addEventListener('colab:block-drafts-offered', (event) => {
          seen.offered += (event as CustomEvent<{ count: number }>).detail.count;
        });
      });
      const seen = (name: 'kept' | 'offered') =>
        page.evaluate((key) => (window as unknown as Seen).seen[key], name);
      await page.goto(new URL(path, `${door.address}/`).href);
      await page.locator('[data-block-id]').filter({ hasText: 'start' }).click();
      await page.keyboard.press(textEnd);
      // `x` is on its way, and `a` is kept and waits for it, when the page looks.
      await page.keyboard.type('x');
      await expect.poll(() => held?.length).toBe(1);
      await expect.poll(() => seen('kept')).toBe(1);
      await page.keyboard.type('a');
      await expect.poll(() => seen('kept')).toBe(2);
      await page.evaluate(() => (window as unknown as Seen).look());
      await expect.poll(() => seen('offered')).toBe(1);
      // The next letters, each kept by itself, stand elsewhere and go out together with `a`.
      await page.keyboard.press('Home');
      const more = '-'.repeat(20);
      for (let n = 1; n <= more.length; n++) {
        await page.keyboard.type('-');
        await expect.poll(() => seen('kept'), { intervals: [20] }).toBe(2 + n);
      }
      expect(stored()).toEqual(['start']);
      const waiting = held;
      held = undefined;
      for (const send of waiting) send();
      await expect.poll(stored, { timeout: 15_000 }).toEqual([`${more}startxa`]);
      await page.keyboard.press(textEnd);
      await page.keyboard.type('b');
      await expect.poll(stored, { timeout: 15_000 }).toEqual([`${more}startxab`]);
      await expect(page.getByText('Your unsaved text was restored')).toHaveCount(0);
      await expect(page.locator('[data-block-id] [contenteditable="true"]')).toHaveText(
        `${more}startxab`,
      );
    },
    undefined,
    { pageStore: true },
  );
});

// The tab ends after the page had its text, and before this device dropped the draft of it. Somebody
// changes that text. The next tab knows that the draft is on the page (#9757).
test('a new tab does not offer text that the tab before it saw saved', async () => {
  test.setTimeout(120_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['create', '--title', 'Next tab', '--no-open']) as {
        pageId: string;
        path: string;
      };
      const { blockIds } = json([
        'block',
        'insert',
        pageId,
        '--type',
        'paragraph',
        '--text',
        'start',
      ]) as { blockIds: string[] };
      const id = blockIds[0]!;
      const stored = () =>
        (json(['block', 'get', pageId, id]) as { block: { base: string } }).block.base;
      const { context } = await pairBrowser(world, 'next-tab');
      type Seen = { seen: { kept: number; looks: number; offered: number; waits: number } };
      const open = async (ends: boolean, shows: string) => {
        const page = await context.newPage();
        // Once a letter is kept, the tab that ends gets its drafts no more, to drop them.
        await page.addInitScript((ends) => {
          const request = navigator.locks.request.bind(navigator.locks) as (
            ...args: unknown[]
          ) => Promise<unknown>;
          const seen = { kept: 0, looks: 0, offered: 0, waits: 0 };
          Object.assign(window, { seen });
          Object.assign(navigator.locks, {
            request: async (name: string, ...rest: unknown[]) => {
              if (ends && seen.kept && name.startsWith('owner-block-drafts:')) {
                seen.waits++;
                await new Promise(() => {});
              }
              return request(name, ...rest);
            },
          });
          window.addEventListener('colab:block-draft-durable', () => seen.kept++);
          window.addEventListener('colab:block-drafts-offered', (event) => {
            seen.looks++;
            seen.offered += (event as CustomEvent<{ count: number }>).detail.count;
          });
        }, ends);
        const seen = (name: keyof Seen['seen']) =>
          page.evaluate((key) => (window as unknown as Seen).seen[key], name);
        await page.goto(new URL(path, `${door.address}/`).href);
        const block = page.locator(`[data-block-id="${id}"]`);
        await expect(block.getByText(shows, { exact: true })).toBeVisible();
        await expect.poll(() => seen('looks')).toBe(1);
        return { page, block, seen };
      };
      const first = await open(true, 'start');
      await first.block.click();
      await first.page.keyboard.press(textEnd);
      await first.page.keyboard.type('x');
      await expect.poll(stored).toBe('startx');
      await expect.poll(() => first.seen('waits')).toBe(1);
      await first.page.close();
      json(['block', 'text', pageId, id, '--find', 'startx', '--replace', 'staQrtxa']);

      const next = await open(false, 'staQrtxa');
      expect(await next.seen('offered')).toBe(0);
      await expect(next.page.getByText('Your unsaved text was restored')).toHaveCount(0);
      expect(stored()).toBe('staQrtxa');
      // Nothing of the note stays once the draft is dropped.
      await expect
        .poll(() =>
          next.page.evaluate(
            () => Object.keys(localStorage).filter((key) => key.includes('block-landed')).length,
          ),
        )
        .toBe(0);
    },
    undefined,
    { pageStore: true },
  );
});

// What an agent took away comes back (#8101): the words it replaced, named after it, and a block it
// deleted. Both are ordinary edits that this tab can undo, and a link reader is offered neither.
test('a person brings back what an agent replaced and deleted', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const json = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
    const { pageId, path } = json(['create', '--title', 'Earlier', '--no-open']) as {
      pageId: string;
      path: string;
    };
    const insert = (text: string) =>
      (
        json(['block', 'insert', pageId, '--type', 'paragraph', '--text', text]) as {
          blockIds: string[];
        }
      ).blockIds[0]!;
    const kept = insert('Try it on two pages, then open it for all.');
    const lost = insert('Ask about the third page.');
    // Start with an existing page. Switch while the real serve lock is free.
    const settings = (action: string): unknown => json(['settings', 'page-store', action]);
    await restartColab(world, door, async () => {
      const dry = settings('dry-run') as { ready: boolean; contentHash: string };
      expect(dry.ready).toBe(true);
      expect(dry.contentHash).toMatch(/^[0-9a-f]{64}$/);
      expect(settings('on')).toMatchObject({
        pageStore: { state: 'on', move: { check: { contentHash: dry.contentHash } } },
      });
    });
    const browser = await pairBrowser(world, 'earlier');
    const agent = await world.startAgent('rewriter');
    const stored = () =>
      (json(['block', 'ls', pageId]) as { blocks: { text?: { s: string } }[] }).blocks.map(
        (block) => block.text?.s,
      );
    const page = await browser.context.newPage();
    const frames = sent(world, page, 'earlier');
    await page.goto(new URL(path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${kept}"]`);
    await expect(block).toContainText('Try it');
    await expect.poll(() => frames('page-join').length).toBeGreaterThan(0);

    const colab = (...args: string[]) =>
      run(world, world.binaries.colab, ['block', ...args, '--json'], undefined, agent.pane);
    // Each change releases its lock (#8722).
    const edit = (verb: string, id: string, target: string, ...rest: string[]) => {
      colab('lock', id, target);
      colab(verb, id, target, ...rest);
    };
    edit('text', pageId, kept, '--find', 'Try it on two pages, then open', '--replace', 'Test');
    await expect(block).toHaveText('Test it for all.');
    edit('text', pageId, kept, '--find', 'Test', '--replace', 'Open');
    edit('delete', pageId, lost);
    await expect(block).toHaveText('Open it for all.');
    await expect(page.locator(`[data-block-id="${lost}"]`)).toHaveCount(0);

    await selectBlockByFocus(block);
    await page.keyboard.press('Shift+F10');
    await page.getByRole('menuitem', { name: 'Earlier text…' }).click();
    const texts = page.getByRole('dialog', { name: 'Earlier text' });
    const versions = texts.getByRole('list', { name: 'Versions' }).getByRole('button');
    const versionLabels = versions.locator('span:has(> strong)');
    await expect(versions).toHaveCount(2);
    await expect(versionLabels).toHaveText([
      /^v\d+ · Today \d\d:\d\drewriter/,
      /^v\d+ · Today \d\d:\d\drewriter/,
    ]);
    const labels = await versionLabels.allTextContents();
    expect(labels[0]!.split(' ')[0]).not.toEqual(labels[1]!.split(' ')[0]);
    await versions.nth(1).click();
    await texts.getByRole('button', { name: 'Put this text back' }).click();
    const first = 'Try it on two pages, then open it for all.';
    await expect(block).toHaveText(first);
    await expect.poll(stored).toEqual([first]);

    await page.getByRole('button', { name: 'More', exact: true }).click();
    await page.getByRole('menuitem', { name: 'Removed blocks…' }).click();
    const removed = page.getByRole('dialog', { name: 'Removed blocks' });
    await expect(removed.getByRole('listitem')).toContainText(['removed by rewriter']);
    await removed.getByRole('button', { name: 'Put back: Ask about the third page.' }).click();
    await expect(removed.getByRole('status')).toHaveText('The block is back.');
    await page.keyboard.press('Escape');
    await expect(page.locator(`[data-block-id="${lost}"]`)).toBeVisible();
    await expect.poll(stored).toEqual([first, 'Ask about the third page.']);

    // One undo for each of the two.
    const undo = process.platform === 'darwin' ? 'Meta+z' : 'Control+z';
    await selectBlockByFocus(block);
    await page.keyboard.press(undo);
    await expect(page.locator(`[data-block-id="${lost}"]`)).toHaveCount(0);
    await page.keyboard.press(undo);
    await expect(block).toHaveText('Open it for all.');
    await expect.poll(stored).toEqual(['Open it for all.']);

    json(['share', 'mode', pageId, 'link', '--yes']);
    const { readerPath } = json(['share', 'link', 'add', pageId, '--yes']) as {
      readerPath: string;
    };
    const reader = await openReaderLink(world, door, readerPath, 'earlier-reader');
    await expect(
      reader.page.frameLocator('main iframe').getByText('Open it for all.', { exact: true }),
    ).toBeVisible({ timeout: 30_000 });
    await reader.page.getByRole('button', { name: 'More', exact: true }).click();
    await expect(reader.page.getByRole('menuitem').first()).toBeVisible();
    await expect(reader.page.getByRole('menuitem', { name: 'Removed blocks…' })).toHaveCount(0);
    await restartColab(world, door, async () => {
      settings('remove-backup');
      expect(settings('off')).toMatchObject({
        pageStore: { state: 'off', move: { on: false, check: { ready: true } } },
      });
    });
    expect(stored()).toEqual(['Open it for all.']);
  });
});

test('QA429 published immediate 320 keys plus restart and reload',async()=>{
  test.setTimeout(150000);
  await withWorld(async world=>{
    const door=await startDoor(world,await freePort());

    const cli=(...args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
    const {pageId,path}=cli('create','--title','Long','--structured','--no-open');
    await restartColab(world,door,async()=>{
      expect(cli('settings','page-store','on')).toMatchObject({pageStore:{state:'on'}});
    });
    expect(cli('settings').pageStore.state).toBe('on');
    const {context}=await pairBrowser(world,'long-slow');
    const [id]=cli('block','insert',pageId,'--type','paragraph','--text','BASE').blockIds;
    const stored=()=>cli('block','ls',pageId).blocks.map((b:any)=>b.text.s);
    const p=await context.newPage();
    await slowLine(p,/\/sync/,500);
    await p.addInitScript(()=>{
      window.addEventListener('colab:block-drafts-offered',()=>document.documentElement.dataset.checked='yes');
      new MutationObserver(()=>{if(document.body?.innerText.includes('Your unsaved text was restored'))document.documentElement.dataset.falseOffer='yes'}).observe(document,{subtree:true,childList:true,characterData:true});
    });
    await p.goto(new URL(path,door.address+'/').href,{waitUntil:'domcontentloaded'});
    const b=p.locator('[data-block-id="'+id+'"]').first();
    await b.click();
    await p.keyboard.press(textEnd);
    await p.keyboard.type('tail');
    await p.keyboard.press('Control+Home');
    const runText='abcdefghij'.repeat(32);
    await p.keyboard.type(runText);
    let value=runText+'BASEtail';
    await expect(b.locator('[contenteditable=true]')).toHaveText(value);
    await expect.poll(stored,{timeout:30000}).toEqual([value]);
    await restartColab(world,door,async()=>{
      await expectReconnecting(p);
      for(let i=0;i<8;i++){
        await p.keyboard.press('Control+Home');
        await p.keyboard.type('L'+i);
        await p.keyboard.press('Control+End');
        await p.keyboard.type('R'+i);
        value='L'+i+value+'R'+i;
      }
      await expect(b.locator('[contenteditable=true]')).toHaveText(value);
    });
    await expect.poll(stored,{timeout:40000}).toEqual([value]);
    await p.keyboard.press('Control+End');
    await p.keyboard.type('END');
    value+='END';
    await expect.poll(stored,{timeout:30000}).toEqual([value]);
    await expect(p.locator('html')).not.toHaveAttribute('data-false-offer','yes');
    await p.reload();
    await expect(p.locator('html')).toHaveAttribute('data-checked','yes',{timeout:15000});
    await expect(b).toHaveText(value);
    await expect(p.locator('html')).not.toHaveAttribute('data-false-offer','yes');
    await p.screenshot({path:process.env.COLAB_CAPTURE_DIR+'/qa9757-long.png'});
    expect(stored()).toEqual([value]);
  });
});

test('QA429 published a letter typed while the page looks for unsaved text is not offered once it is saved', async () => {
  test.setTimeout(120_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['create', '--title', 'Offer', '--no-open']) as {
        pageId: string;
        path: string;
      };
      await restartColab(world,door,async()=>{
        expect(json(['settings','page-store','on']) as unknown).toMatchObject({pageStore:{state:'on'}});
      });
      tellPageStoreFailures(door);
      json(['block', 'insert', pageId, '--type', 'paragraph', '--text', 'start']);
      const stored = () =>
        (json(['block', 'ls', pageId]) as { blocks: { text?: { s: string } }[] }).blocks.map(
          (block) => block.text?.s,
        );
      const { context } = await pairBrowser(world, 'offer');
      const page = await context.newPage();
      // What this tab changes waits here, so nothing is saved until the test lets it go.
      let held: (() => void)[] | undefined = [];
      await page.routeWebSocket(/\/sync/, (ws) => {
        const server = ws.connectToServer();
        server.onMessage((message) => ws.send(message));
        ws.onMessage((message) => {
          const change =
            typeof message === 'string' &&
            (JSON.parse(message) as { type?: unknown }).type === 'page-change';
          if (held && change) held.push(() => server.send(message));
          else server.send(message);
        });
      });
      type Seen = { seen: { kept: number; offered: number }; look(): void };
      // The page's look at its kept drafts waits for `look`.
      await page.addInitScript(() => {
        const request = navigator.locks.request.bind(navigator.locks) as (
          ...args: unknown[]
        ) => Promise<unknown>;
        const seen = { kept: 0, offered: 0 };
        const looked = new Promise<void>((look) => Object.assign(window, { seen, look }));
        Object.assign(navigator.locks, {
          request: async (name: string, ...rest: unknown[]) => {
            if (name.startsWith('owner-block-draft-migration:')) await looked;
            return request(name, ...rest);
          },
        });
        window.addEventListener('colab:block-draft-durable', () => seen.kept++);
        window.addEventListener('colab:block-drafts-offered', (event) => {
          seen.offered += (event as CustomEvent<{ count: number }>).detail.count;
        });
      });
      const seen = (name: 'kept' | 'offered') =>
        page.evaluate((key) => (window as unknown as Seen).seen[key], name);
      await page.goto(new URL(path, `${door.address}/`).href);
      await page.locator('[data-block-id]').filter({ hasText: 'start' }).click();
      await page.keyboard.press(textEnd);
      // `x` is on its way, and `a` is kept and waits for it, when the page looks.
      await page.keyboard.type('x');
      await expect.poll(() => held?.length).toBe(1);
      await expect.poll(() => seen('kept')).toBe(1);
      await page.keyboard.type('a');
      await expect.poll(() => seen('kept')).toBe(2);
      await page.evaluate(() => (window as unknown as Seen).look());
      await expect.poll(() => seen('offered')).toBe(1);
      // The next letters, each kept by itself, stand elsewhere and go out together with `a`.
      await page.keyboard.press('Home');
      const more = '-'.repeat(20);
      for (let n = 1; n <= more.length; n++) {
        await page.keyboard.type('-');
        await expect.poll(() => seen('kept'), { intervals: [20] }).toBe(2 + n);
      }
      expect(stored()).toEqual(['start']);
      const waiting = held;
      held = undefined;
      for (const send of waiting) send();
      await expect.poll(stored, { timeout: 15_000 }).toEqual([`${more}startxa`]);
      await page.keyboard.press(textEnd);
      await page.keyboard.type('b');
      await expect.poll(stored, { timeout: 15_000 }).toEqual([`${more}startxab`]);
      await expect(page.getByText('Your unsaved text was restored')).toHaveCount(0);
      await expect(page.locator('[data-block-id] [contenteditable="true"]')).toHaveText(
        `${more}startxab`,
      );
    },
  );
});

test('QA429 published a new tab does not offer text that the tab before it saw saved', async () => {
  test.setTimeout(120_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      tellPageStoreFailures(door);
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['create', '--title', 'Next tab', '--no-open']) as {
        pageId: string;
        path: string;
      };
      await restartColab(world,door,async()=>{
        expect(json(['settings','page-store','on']) as unknown).toMatchObject({pageStore:{state:'on'}});
      });
      tellPageStoreFailures(door);
      const { blockIds } = json([
        'block',
        'insert',
        pageId,
        '--type',
        'paragraph',
        '--text',
        'start',
      ]) as { blockIds: string[] };
      const id = blockIds[0]!;
      const stored = () =>
        (json(['block', 'get', pageId, id]) as { block: { base: string } }).block.base;
      const { context } = await pairBrowser(world, 'next-tab');
      type Seen = { seen: { kept: number; looks: number; offered: number; waits: number } };
      const open = async (ends: boolean, shows: string) => {
        const page = await context.newPage();
        // Once a letter is kept, the tab that ends gets its drafts no more, to drop them.
        await page.addInitScript((ends) => {
          const request = navigator.locks.request.bind(navigator.locks) as (
            ...args: unknown[]
          ) => Promise<unknown>;
          const seen = { kept: 0, looks: 0, offered: 0, waits: 0 };
          Object.assign(window, { seen });
          Object.assign(navigator.locks, {
            request: async (name: string, ...rest: unknown[]) => {
              if (ends && seen.kept && name.startsWith('owner-block-drafts:')) {
                seen.waits++;
                await new Promise(() => {});
              }
              return request(name, ...rest);
            },
          });
          window.addEventListener('colab:block-draft-durable', () => seen.kept++);
          window.addEventListener('colab:block-drafts-offered', (event) => {
            seen.looks++;
            seen.offered += (event as CustomEvent<{ count: number }>).detail.count;
          });
        }, ends);
        const seen = (name: keyof Seen['seen']) =>
          page.evaluate((key) => (window as unknown as Seen).seen[key], name);
        await page.goto(new URL(path, `${door.address}/`).href);
        const block = page.locator(`[data-block-id="${id}"]`);
        await expect(block.getByText(shows, { exact: true })).toBeVisible();
        await expect.poll(() => seen('looks')).toBe(1);
        return { page, block, seen };
      };
      const first = await open(true, 'start');
      await first.block.click();
      await first.page.keyboard.press(textEnd);
      await first.page.keyboard.type('x');
      await expect.poll(stored).toBe('startx');
      await expect.poll(() => first.seen('waits')).toBe(1);
      await first.page.close();
      json(['block', 'text', pageId, id, '--find', 'startx', '--replace', 'staQrtxa']);

      const next = await open(false, 'staQrtxa');
      expect(await next.seen('offered')).toBe(0);
      await expect(next.page.getByText('Your unsaved text was restored')).toHaveCount(0);
      expect(stored()).toBe('staQrtxa');
      // Nothing of the note stays once the draft is dropped.
      await expect
        .poll(() =>
          next.page.evaluate(
            () => Object.keys(localStorage).filter((key) => key.includes('block-landed')).length,
          ),
        )
        .toBe(0);
    },
  );
});

for(const mode of ['normal','full','refused'])test('QA429 published two tabs on one block with one closed offline '+mode,async()=>{
  test.setTimeout(90000);
  await withWorld(async world=>{
    const door=await startDoor(world,await freePort());

    const cli=(...args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
    const {pageId,path}=cli('create','--title','Overlap','--structured','--no-open');
    await restartColab(world,door,async()=>{
      expect(cli('settings','page-store','on')).toMatchObject({pageStore:{state:'on'}});
    });
    const {context}=await pairBrowser(world,'pair-'+mode);
    const [id]=cli('block','insert',pageId,'--type','paragraph','--text','Plan').blockIds;
    const url=new URL(path,door.address+'/').href;
    const read=()=>cli('block','get',pageId,id).block.base;
    const block=(p:Page)=>p.locator('[data-block-id="'+id+'"]').first();
    await context.addInitScript((mode)=>{
      const state={kept:0,look:0,failed:0};
      Object.assign(window,{state});
      addEventListener('colab:block-draft-durable',()=>state.kept++);
      addEventListener('colab:block-drafts-offered',()=>state.look++);
      for(const key of ['setItem','getItem','removeItem']){
        const method=(Storage.prototype as any)[key];
        (Storage.prototype as any)[key]=function(k:string,...args:any[]){
          if(this===localStorage&&k.includes('block-landed')&&(mode==='refused'||(mode==='full'&&key==='setItem'))){
            state.failed++;throw new DOMException('denied',mode==='full'?'QuotaExceededError':'SecurityError');
          }
          return method.call(this,k,...args);
        };
      }
    },mode);
    const open=async(p:Page)=>{
      await p.goto(url);
      await expect(block(p)).toContainText('Plan');
      await p.waitForFunction(()=>(window as any).state.look>0);
    };
    const a=await context.newPage(),b=await context.newPage();
    const line=await slowLine(a,/\/sync/,10);
    await Promise.all([open(a),open(b)]);
    await line.cut();
    await expectReconnecting(a);
    await block(a).click();await a.keyboard.press(textEnd);await a.keyboard.insertText('-OFF');
    await a.waitForFunction(()=>(window as any).state.kept>0);
    await block(b).click();await b.keyboard.press('Control+Home');await b.keyboard.insertText('ON-');
    await expect.poll(read).toBe('ON-Plan');
    await b.waitForFunction(()=>(window as any).state.kept>0);
    if(mode!=='normal')await b.waitForFunction(()=>(window as any).state.failed>0);
    await a.close();
    await b.close();
    const again=await context.newPage();await open(again);
    const offers=again.getByRole('status').filter({hasText:'Your unsaved text was restored'});
    await expect(offers).toHaveCount(1);
    await expect(offers).toContainText('Plan-OFF');
    expect(read()).toBe('ON-Plan');
    await again.screenshot({path:process.env.COLAB_CAPTURE_DIR+'/qa429-owner-'+mode+'.png'});
    await offers.getByRole('button',{name:'Keep and continue'}).click();
    await expect.poll(read).toBe('ON-Plan-OFF');
    await again.reload();await again.waitForFunction(()=>(window as any).state.look>0);
    await expect(block(again)).toContainText('ON-Plan-OFF');
    await expect(offers).toHaveCount(0);
    expect(read()).toBe('ON-Plan-OFF');
  });
});
