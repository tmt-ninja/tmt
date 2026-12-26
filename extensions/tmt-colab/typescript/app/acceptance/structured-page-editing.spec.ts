import { heldSends } from './harness/held-sends.js';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { expect, type Page, test } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { recordBlocksResults } from './harness/blocks-results.js';
import {
  expectReconnecting,
  freePort,
  openChat,
  pairedMachine,
  revokeMachine,
  run,
  pageAddress,
} from './harness/ask.js';
import { pageTest } from './harness/page-journey.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { text } from '../src/strings.js';
import { blockWords } from '../src/block-strings.js';
import { commentsClose, commentsRegion, discussionThread } from '../test/comments-region.js';
import { capturePath } from '../e2e/captures.js';
import { backToPageList, showAllPages } from '../test/home-list.js';
import { sidePanelAtRest } from '../test/page-actions.js';
import { expectNewWindow, selectBlockByFocus, textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);

/** A case that found a mistake in the page store (#8101) also runs with it on. */
const on = (pageStore: boolean) => (pageStore ? ' on the page store' : '');

test('Keep and continue only adds the unsaved end of a partially landed insertion', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'partial-draft');
    world.linkExtensions();
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli(
      'page',
      'create',
      '--title',
      'Partial save',
      '--structured',
      '--no-open',
    ) as { pageId: string; path: string };
    const id = (
      cli('block', 'insert', created.pageId, '--type', 'paragraph', '--text', 'Plan') as {
        blockIds: string[];
      }
    ).blockIds[0]!;
    const stored = () =>
      (cli('block', 'get', created.pageId, id) as { block: { base: string } }).block.base;
    const url = new URL(created.path, door.address + '/').href;
    const page = await owner.context.newPage();
    await page.goto(url);
    const selector = `[data-block-id="${id}"]`;
    await expect(page.locator(selector)).toHaveText('Plan');
    await restartColab(world, door, async () => {
      await expectReconnecting(page);
      await page.evaluate(() => {
        window.addEventListener(
          'colab:block-draft-durable',
          () => {
            document.documentElement.dataset.durable = 'true';
          },
          { once: true },
        );
      });
      await page.locator(selector).click();
      await page.locator(selector).locator('[contenteditable=true]').press(textEnd);
      await page.keyboard.insertText(' blue green ');
      await expect(page.locator('html')).toHaveAttribute('data-durable', 'true');
      await page.close();
    });
    // Recreate the saved prefix independently of the timing of the autosave (#8510).
    expect(stored()).toBe('Plan');
    cli('block', 'text', created.pageId, id, '--find', 'Plan', '--replace', 'Plan blue green');
    expect(stored()).toBe('Plan blue green');
    const reopened = await owner.context.newPage();
    await reopened.goto(url);
    const keep = reopened.getByRole('button', { name: 'Keep and continue' });
    await keep.click();
    await expect.poll(stored).toBe('Plan blue green ');
    await reopened.reload();
    await expect(reopened.locator(selector)).toHaveText('Plan blue green');
    await expect(keep).toHaveCount(0);
    expect(stored()).toBe('Plan blue green ');
  });
});

test('a page whose code is missing when Colab stops opens by itself once Colab is back (#8174)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { page } = await pairBrowser(world, 'late-code');
    const colab = world.binaries.colab;
    const { pageId, path } = JSON.parse(
      run(world, colab, ['page', 'create', '--title', 'Late code', '--no-open', '--json']),
    ) as { pageId: string; path: string };
    run(world, colab, ['block', 'insert', pageId, '--type', 'paragraph', '--text', 'Here']);
    let asked = 0;
    let cut = () => {};
    const stopped = new Promise<void>((resolve) => (cut = resolve));
    await page.route(/structured-page-live-[^/]*\.js$/, async (route) => {
      if (asked++) return route.continue();
      await stopped;
      await route.abort();
    });
    const live = page.locator('.page-connection .status-label');
    // The page itself is read before the stop, so only its code is missing.
    let read = false;
    page.on('websocket', (socket) =>
      socket.on('framesent', (frame) => (read ||= String(frame.payload).includes('"subscribe"'))),
    );
    await page.goto(new URL(path, door.address).href);
    await expect.poll(() => asked).toBe(1);
    await expect.poll(() => read).toBe(true);
    await restartColab(world, door, async () => {
      // Without its code the page does not say that it is Live.
      await expect(live).toHaveCount(0);
      cut();
      await expect(page.getByTestId('page-open-failure')).toBeVisible();
    });
    await expect(page.getByText('Here', { exact: true })).toBeVisible({ timeout: 30_000 });
    await expect(live).toHaveText('Live');
  });
});

// Each request is one step of an open: the web app loads Colab's module and waits for it
// itself, Colab starts, it reads the list, the address is resolved.
for (const [request, nth] of [
  ['assets/colab-module.js', 1],
  ['api/session', 1],
  ['api/pages', 1],
  ['api/pages', 2],
] as const)
  test(`a page whose ${request} request ${nth} is cut when Colab stops opens by itself once Colab is back (#8174)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const { page } = await pairBrowser(world, 'late-read');
      const colab = world.binaries.colab;
      const { pageId, path } = JSON.parse(
        run(world, colab, ['page', 'create', '--title', 'Late read', '--no-open', '--json']),
      ) as { pageId: string; path: string };
      run(world, colab, ['block', 'insert', pageId, '--type', 'paragraph', '--text', 'Here']);
      // Nothing comes back for that request until Colab stops.
      let asked = 0;
      let cut = () => {};
      const stopped = new Promise<void>((resolve) => (cut = resolve));
      await page.route(new RegExp(`/${request}$`), async (route) => {
        if (++asked !== nth) return route.continue();
        await stopped;
        await route.abort();
      });
      await page.goto(new URL(path, door.address).href);
      await expect.poll(() => asked).toBe(nth);
      await restartColab(world, door, async () => {
        cut();
        if (request.startsWith('api/'))
          await expect(page.getByText('This view will come back on its own.')).toBeVisible();
      });
      await expect(page.getByText('Here', { exact: true })).toBeVisible({ timeout: 60_000 });
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    });
  });

test('a replacement owner pairing offers the old device’s kept typing without sending it', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const original = await pairBrowser(world, 'draft-original');
    const oldId = pairedMachine(world, original).clientId;
    const colab = world.binaries.colab;
    world.linkExtensions();
    const create = JSON.parse(
      run(world, colab, ['page', 'create', '--title', 'Re-pair draft', '--no-open', '--json']),
    ) as { pageId: string; path: string };
    run(world, colab, ['share', 'mode', create.pageId, 'link', '--yes', '--json']);
    const { readerPath } = JSON.parse(
      run(world, colab, ['share', 'link', 'add', create.pageId, '--yes', '--json']),
    ) as { readerPath: string };
    const id = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          create.pageId,
          '--type',
          'paragraph',
          '--text',
          'Before',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const savedText = () =>
      (
        JSON.parse(run(world, colab, ['block', 'get', create.pageId, id, '--json'])) as {
          block: { base: string };
        }
      ).block.base;
    const address = new URL(create.path, `${door.address}/`).href;
    const selector = `[data-block-id="${id}"]`;
    const page = await original.context.newPage();
    await page.goto(address);
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    await restartColab(world, door, async () => {
      await expectReconnecting(page);
      await page.evaluate((id) => {
        window.addEventListener('colab:block-draft-durable', (event) => {
          if ((event as CustomEvent<{ id: string }>).detail.id === id)
            document.documentElement.dataset.testDraftKept = 'true';
        });
      }, id);
      const block = page.locator(selector);
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.insertText(' kept through pairing');
      await expect(page.locator('html')).toHaveAttribute('data-test-draft-kept', 'true');
      await page.close();
      revokeMachine(world, original);
    });
    const fresh = await pairBrowser(world, 'draft-replacement', { reuse: original });
    expect(pairedMachine(world, fresh).clientId).not.toBe(oldId);
    const reopened = await fresh.context.newPage();
    await reopened.goto(address);
    const notice = reopened.getByRole('status').filter({ hasText: blockWords.blockEdit.restored });
    await expect(notice).toHaveCount(1, { timeout: 30_000 });
    await expect(reopened.locator(selector)).toHaveAttribute('aria-label', 'paragraph: Before');
    await expect(notice).toContainText('Before kept through pairing');
    expect(savedText()).toBe('Before');
    // The same profile holds the sealed draft. Opening the link reader must not offer it.
    const reader = await fresh.context.newPage();
    await reader.goto(new URL(readerPath, address).href);
    const rendered = reader.frameLocator('main iframe');
    await expect(rendered.getByText('Before', { exact: true })).toBeVisible({ timeout: 30_000 });
    await expect(rendered.getByText('Before kept through pairing', { exact: true })).toHaveCount(0);
    await expect(
      reader.getByRole('status').filter({ hasText: blockWords.blockEdit.restored }),
    ).toHaveCount(0);
    await reader.close();
    await expect(notice).toHaveCount(1);
    const mutations = await notice.evaluateHandle((shown) => {
      const evidence = { withdrawn: false, offers: 1 };
      new MutationObserver((records) => {
        for (const record of records)
          for (const removed of record.removedNodes)
            if (removed === shown || removed.contains(shown)) evidence.withdrawn = true;
      }).observe(document.body, { childList: true, subtree: true });
      window.addEventListener('colab:block-drafts-offered', (event) => {
        if ((event as CustomEvent<{ count: number }>).detail.count > 0) evidence.offers++;
      });
      return evidence;
    });
    const keep = notice.getByRole('button', { name: blockWords.blockEdit.keepRestored });
    const discard = notice.getByRole('button', { name: text.blockDelete.discard });
    for (let reconnect = 0; reconnect < 2; reconnect++) {
      await restartColab(world, door, async () => {
        await expectReconnecting(reopened);
        await expect(notice).toBeVisible();
        await expect(keep).toBeDisabled();
        await expect(discard).toBeDisabled();
      });
      await expect(reopened.locator('.page-connection .status-label')).toHaveText('Live', {
        timeout: 30_000,
      });
      await expect(keep).toBeEnabled();
      await expect(discard).toBeEnabled();
    }
    expect(await mutations.jsonValue()).toEqual({ withdrawn: false, offers: 1 });

    // A real epoch advance replaces the mounted binding while the same owner and draft persist.
    const epoch = () =>
      BigInt(JSON.parse(run(world, colab, ['show', create.pageId, '--json'])).page.epoch as string);
    const temporaryLink = JSON.parse(
      run(world, colab, ['share', 'link', 'add', create.pageId, '--yes', '--json']),
    ) as { linkId: string };
    const beforeEpoch = epoch();
    run(world, colab, [
      'share',
      'link',
      'remove',
      create.pageId,
      temporaryLink.linkId,
      '--yes',
      '--json',
    ]);
    // The next write to the page advances it.
    const epochMarker = 'Published after the epoch advance';
    run(world, colab, [
      'block',
      'insert',
      create.pageId,
      '--type',
      'paragraph',
      '--text',
      epochMarker,
      '--json',
    ]);
    expect(epoch()).toBe(beforeEpoch + 1n);
    await expect(reopened.getByText(epochMarker, { exact: true })).toBeVisible({ timeout: 30_000 });
    await expect(reopened.locator('.page-connection .status-label')).toHaveText('Live');
    await expect(notice).toHaveCount(1);
    await expect(keep).toBeEnabled();
    await expect(discard).toBeEnabled();
    expect(await mutations.jsonValue()).toEqual({ withdrawn: false, offers: 1 });
    expect(savedText()).toBe('Before');
    await mutations.dispose();
    await notice.getByRole('button', { name: 'Keep and continue' }).click();
    await expect.poll(savedText, { timeout: 30_000 }).toBe('Before kept through pairing');
    await reopened.reload();
    await expect(reopened.locator(selector)).toHaveText('Before kept through pairing');
    await expect(notice).toHaveCount(0);
  });
});

// #9050: undo set the marks back at their old places, so a link moved onto other words and was
// stored there; and words another person had typed into could not be taken back at all.
test('undo and redo beside another tab’s typing keep the link on its words and the other’s text', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'undo-beside');
    world.linkExtensions();
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli('page', 'create', '--title', 'Two people', '--no-open');
    const link = 'https://example.org';
    const id: string = cli(
      'block',
      'insert',
      created.pageId,
      '--type',
      'paragraph',
      '--text',
      `See ${link} now`,
    ).blockIds[0];
    cli(
      'block',
      'text',
      created.pageId,
      id,
      '--mark',
      'link',
      '--from',
      '4',
      '--to',
      String(4 + link.length),
      '--value',
      link,
    );
    const url = new URL(created.path, door.address + '/').href;
    const mine = await owner.context.newPage();
    const other = await owner.context.newPage();
    const block = (tab: Page) => tab.locator(`[data-block-id="${id}"]`);
    for (const tab of [mine, other]) await tab.goto(url);
    /** Both tabs and the store hold exactly this text, with the link on its address alone. */
    const both = async (whole: string) => {
      for (const tab of [mine, other]) {
        await expect(block(tab)).toHaveText(whole);
        // A block being edited draws its link as underlined text, one at rest as a link.
        await expect(block(tab).locator('a, [style*="underline"]')).toHaveText([link]);
      }
      const from = whole.indexOf(link);
      await expect
        .poll(() => {
          const { text } = cli('block', 'get', created.pageId, id).block;
          return { text: text.s, marks: text.marks };
        })
        .toEqual({
          text: whole,
          marks: [{ mark: 'link', from, to: from + link.length, value: link }],
        });
    };
    /** Types `words` after `steps` letters from the start of the paragraph. */
    const type = async (tab: Page, steps: number, words: string) => {
      await tab.bringToFront();
      await block(tab).click({ position: { x: 4, y: 10 } });
      const field = block(tab).locator('[contenteditable=true]');
      await field.press(process.platform === 'darwin' ? 'Meta+ArrowLeft' : 'Home');
      for (let step = 0; step < steps; step++) await field.press('ArrowRight');
      await tab.keyboard.type(words);
    };
    await both(`See ${link} now`);
    await type(mine, 3, 'ing');
    await both(`Seeing ${link} now`);
    await type(other, 0, 'Hello ');
    await both(`Hello Seeing ${link} now`);

    await mine.bringToFront();
    await mine.keyboard.press('ControlOrMeta+z');
    await both(`Hello See ${link} now`);
    await mine.keyboard.press('ControlOrMeta+Shift+z');
    await both(`Hello Seeing ${link} now`);

    // The other person types inside this person's new words: those words go, theirs stay.
    const line = `Hello Seeing ${link} now`;
    await type(mine, line.length, ' and then');
    await both(`${line} and then`);
    await type(other, line.length + ' and '.length, 'OTHER ');
    await both(`${line} and OTHER then`);
    await mine.bringToFront();
    await mine.keyboard.press('ControlOrMeta+z');
    await both(`${line}OTHER `);
  });
});

// #6005: a structured page made and changed by the CLI draws in the browser from the fold, and the
// person's typing goes out as a block batch that merges with an agent's edit of the same block.
test('a structured page draws CLI blocks and keeps typing and an agent edit of the same block', async () => {
  test.setTimeout(360_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-author');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Structured',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const insert = (type: string, text: string) =>
      (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            created.pageId,
            '--type',
            type,
            '--text',
            text,
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
    insert('heading', 'Plan');
    const paragraph = insert('paragraph', 'Ship the stack.');
    const textNow = () =>
      (
        JSON.parse(run(world, colab, ['block', 'get', created.pageId, paragraph, '--json'])) as {
          block: { base: string };
        }
      ).block.base;

    let page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    await expect(page.getByRole('heading', { name: 'Plan', exact: true })).toBeVisible();
    let block = page.locator(`[data-block-id="${paragraph}"]`);
    await expect(block).toHaveText('Ship the stack.');
    // At rest no block holds an editor.
    await expect(page.locator('[contenteditable="true"]')).toHaveCount(0);

    await block.click();
    const editor = block.locator('[contenteditable="true"]');
    await editor.press(textEnd);
    await editor.pressSequentially(' Today.', { delay: 40 });
    // The person's typing reaches the page as a block batch.
    await expect.poll(textNow, { timeout: 30_000 }).toBe('Ship the stack. Today.');

    // An agent changes the start of the same block while the person types at its end.
    await editor.pressSequentially(' Then', { delay: 40 });
    run(world, colab, [
      'block',
      'text',
      created.pageId,
      paragraph,
      '--find',
      'Ship',
      '--replace',
      'Merge',
      '--json',
    ]);
    await editor.pressSequentially(' rest.', { delay: 40 });
    const merged = 'Merge the stack. Today. Then rest.';
    await expect(editor).toHaveText(merged, { timeout: 30_000 });
    await expect.poll(textNow, { timeout: 30_000 }).toBe(merged);

    // #6741: a phone may background and discard the tab while typing is pending.
    const expected = `${merged} background`;
    const address = new URL(created.path, `${door.address}/`).href;
    await page.setViewportSize({ width: 390, height: 900 });
    const cdp = await browser.context.newCDPSession(page);
    await cdp.send('Emulation.setCPUThrottlingRate', { rate: 6 });
    const other = await browser.context.newPage();
    await page.bringToFront();
    await block.click();
    await block.locator('[contenteditable="true"]').press(textEnd);
    await page.evaluate((id) => {
      const state = window as Window & { inputSerial?: number; durableSerial?: number };
      state.inputSerial = 0;
      state.durableSerial = 0;
      document.addEventListener(
        'input',
        (event) => {
          if (event.isTrusted) state.inputSerial!++;
        },
        true,
      );
      window.addEventListener('colab:block-draft-durable', (event) => {
        if ((event as CustomEvent<{ id: string }>).detail.id === id)
          state.durableSerial = state.inputSerial;
      });
    }, paragraph);
    await page.keyboard.type(' background');
    await other.bringToFront();
    await expect
      .poll(
        () =>
          page.evaluate(() => {
            const state = window as Window & { inputSerial?: number; durableSerial?: number };
            return !!state.inputSerial && state.inputSerial === state.durableSerial;
          }),
        { timeout: 30_000 },
      )
      .toBe(true);
    await page.close();
    page = await browser.context.newPage();
    await page.setViewportSize({ width: 390, height: 900 });
    await page.goto(address);
    await other.close();
    block = page.locator(`[data-block-id="${paragraph}"]`);
    const notice = page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
    await expect
      .poll(
        async () => (await block.textContent())?.includes(expected) || (await notice.isVisible()),
        { timeout: 30_000 },
      )
      .toBe(true);
    if (await notice.isVisible())
      await notice.getByRole('button', { name: 'Keep and continue' }).click();
    await expect(block).toContainText(expected);
    await expect.poll(textNow, { timeout: 30_000 }).toBe(expected);

    // Create a same-document list history entry while the server is reachable.
    await backToPageList(page);
    const listAddress = page.url();
    await showAllPages(page);
    await page
      .locator(`[data-page-id="${created.pageId}"]`)
      .getByRole('link', { name: 'Structured', exact: true })
      .click();
    await expect(block).toContainText(expected);

    // Keep a draft while the serve is down; a concurrent CLI edit must survive its recovery.
    // The error view also probes the serve on its own and would bring the list back before a press
    // could (#7294). Refuse only that probe (its fetch alone asks for redirect: 'error'), so the
    // list can come back only through Try again and this case proves the button recovers.
    await page.evaluate(() => {
      const original = window.fetch;
      const held = Object.assign(window, { heldMountProbes: 0, originalFetch: original });
      window.fetch = (input, init) =>
        String(input instanceof Request ? input.url : input).endsWith('/api/session') &&
        init?.redirect === 'error'
          ? (held.heldMountProbes++, Promise.reject(new TypeError('mount probe held')))
          : original(input, init);
    });
    await block.click();
    await block.locator('[contenteditable="true"]').press(textEnd);
    await restartColab(world, door, async () => {
      await page.keyboard.type(' unsent');
      await expect(block).toContainText(`${expected} unsent`);
      await page.goBack();
      await expect(page).toHaveURL(listAddress);
      await expect(
        page.getByRole('alert').getByRole('heading', { name: 'Page unavailable', exact: true }),
      ).toBeVisible();
      run(world, colab, [
        'block',
        'text',
        created.pageId,
        paragraph,
        '--find',
        'Merge',
        '--replace',
        'Reviewed',
        '--json',
      ]);
    });
    await expect
      .poll(() =>
        page.evaluate(() => (window as unknown as { heldMountProbes: number }).heldMountProbes),
      )
      .toBeGreaterThan(0);
    await page.getByRole('button', { name: 'Try again', exact: true }).click();
    await expect(page.getByRole('tab', { name: /^All, \d+\+?$/ })).toBeVisible({ timeout: 30_000 });
    await page.evaluate(() => {
      window.fetch = (window as unknown as { originalFetch: typeof fetch }).originalFetch;
    });
    await showAllPages(page);
    await page.getByRole('link', { name: 'Structured', exact: true }).click();
    const restored = page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
    await expect(restored).toBeVisible({ timeout: 30_000 });
    expect(textNow()).toContain('Reviewed');
    expect(textNow()).not.toContain(' unsent');
    const captureDir = process.env.COLAB_6741_CAPTURE_DIR;
    if (captureDir) {
      fs.mkdirSync(captureDir, { recursive: true });
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const theme of ['light', 'dark']) {
          await page.evaluate((value) => {
            document.documentElement.dataset.theme = value;
          }, theme);
          await page.screenshot({ path: path.join(captureDir, `${width}-${theme}-restored.png`) });
        }
      }
    }
    await restored.getByRole('button', { name: 'Keep and continue' }).click();
    await expect
      .poll(textNow, { timeout: 30_000 })
      .toBe(`${expected.replace('Merge', 'Reviewed')} unsent`);
    await page.reload();
    await expect(
      page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' }),
    ).toHaveCount(0);
    await expect(block).toContainText(`${expected.replace('Merge', 'Reviewed')} unsent`);
  });
});

for (const departure of ['reload', 'navigate'] as const) {
  test(`#6741 block typing survives immediate ${departure}`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, `block-recovery-${departure}`);
      const colab = world.binaries.colab;
      const created = JSON.parse(
        run(world, colab, [
          'page',
          'create',
          '--title',
          'Recovery',
          '--structured',
          '--json',
          '--no-open',
        ]),
      ) as { pageId: string; path: string };
      const paragraph = (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            created.pageId,
            '--type',
            'paragraph',
            '--text',
            'Plan',
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
      const page = await browser.context.newPage();
      await page.goto(new URL(created.path, `${door.address}/`).href);
      const block = page.locator(`[data-block-id="${paragraph}"]`);
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.evaluate((id) => {
        const state = window as Window & { inputSerial?: number; durableSerial?: number };
        state.inputSerial = 0;
        state.durableSerial = 0;
        document.addEventListener(
          'input',
          (event) => {
            if (event.isTrusted) state.inputSerial!++;
          },
          true,
        );
        window.addEventListener('colab:block-draft-durable', (event) => {
          if ((event as CustomEvent<{ id: string }>).detail.id === id)
            state.durableSerial = state.inputSerial;
        });
      }, paragraph);
      let savedRecord: { key: string; value: unknown } | undefined;
      let guarded = false;
      page.on('dialog', async (dialog) => {
        expect(dialog.type()).toBe('beforeunload');
        guarded = true;
        await dialog.dismiss();
      });
      await page.keyboard.type(' publish Friday');
      if (departure === 'reload') {
        await expect
          .poll(
            () =>
              page.evaluate(() => {
                const state = window as Window & { inputSerial?: number; durableSerial?: number };
                return !!state.inputSerial && state.durableSerial === state.inputSerial;
              }),
            { timeout: 5_000 },
          )
          .toBe(true);
        const beforeReload = (
          JSON.parse(run(world, colab, ['block', 'get', created.pageId, paragraph, '--json'])) as {
            block: { base: string };
          }
        ).block.base;
        expect(beforeReload).toBe('Plan');
        // Capture the real sealed recovery record while the server still has the old text.
        savedRecord = await page.evaluate(async (pageId) => {
          const database = await new Promise<IDBDatabase>((resolve, reject) => {
            const request = indexedDB.open('tmt-colab', 1);
            request.onsuccess = () => resolve(request.result);
            request.onerror = () => reject(request.error);
          });
          try {
            const store = database.transaction('keys').objectStore('keys');
            const keys = await new Promise<IDBValidKey[]>((resolve, reject) => {
              const request = store.getAllKeys();
              request.onsuccess = () => resolve(request.result);
              request.onerror = () => reject(request.error);
            });
            const key = keys.find(
              (item) =>
                typeof item === 'string' &&
                /^(owner-)?block-drafts:/.test(item) &&
                item.endsWith(`:${pageId}`),
            );
            if (typeof key !== 'string') throw new Error('Missing sealed block draft');
            const value = await new Promise<unknown>((resolve, reject) => {
              const request = database.transaction('keys').objectStore('keys').get(key);
              request.onsuccess = () => resolve(request.result);
              request.onerror = () => reject(request.error);
            });
            return { key, value };
          } finally {
            database.close();
          }
        }, created.pageId);
        await page.reload();
        expect(guarded).toBe(false);
      } else {
        await backToPageList(page);
        await showAllPages(page);
        await page.getByRole('link', { name: 'Recovery', exact: true }).click();
      }
      const notice = page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
      await expect
        .poll(
          async () =>
            (await block.textContent())?.includes('Plan publish Friday') ||
            (await notice.isVisible()),
          { timeout: 30_000 },
        )
        .toBe(true);
      if (await notice.isVisible())
        await notice.getByRole('button', { name: 'Keep and continue' }).click();
      await expect(block).toContainText('Plan publish Friday');
      await expect
        .poll(
          () =>
            (
              JSON.parse(
                run(world, colab, ['block', 'get', created.pageId, paragraph, '--json']),
              ) as { block: { base: string } }
            ).block.base,
          { timeout: 30_000 },
        )
        .toBe('Plan publish Friday');
      if (savedRecord) {
        // Restore the actual encrypted record for a block deleted elsewhere, then fail its clear.
        run(world, colab, ['block', 'delete', created.pageId, paragraph, '--json']);
        await page.evaluate(async ({ key, value }) => {
          const database = await new Promise<IDBDatabase>((resolve, reject) => {
            const request = indexedDB.open('tmt-colab', 1);
            request.onsuccess = () => resolve(request.result);
            request.onerror = () => reject(request.error);
          });
          try {
            await new Promise<void>((resolve, reject) => {
              const transaction = database.transaction('keys', 'readwrite');
              transaction.objectStore('keys').put(value, key);
              transaction.oncomplete = () => resolve();
              transaction.onerror = () => reject(transaction.error);
              transaction.onabort = () => reject(transaction.error);
            });
          } finally {
            database.close();
          }
        }, savedRecord);
        await page.reload();
        const deleted = page
          .getByRole('status')
          .filter({ hasText: 'This block was deleted while you were editing it.' });
        await expect(deleted).toBeVisible();
        await page.evaluate((key) => {
          const original = IDBObjectStore.prototype.put;
          (window as Window & { restoreDraftPut?: () => void }).restoreDraftPut = () => {
            IDBObjectStore.prototype.put = original;
          };
          IDBObjectStore.prototype.put = function (value, recordKey) {
            if (recordKey === key) throw new Error('Simulated local storage failure');
            return original.call(this, value, recordKey);
          };
        }, savedRecord.key);
        await deleted.getByRole('button', { name: 'Discard', exact: true }).click();
        await expect(
          page.getByRole('status').filter({ hasText: 'Your last change was not applied.' }),
        ).toBeVisible();
        await expect(deleted).toBeVisible();
        await page.evaluate(() => {
          const restore = (window as Window & { restoreDraftPut?: () => void }).restoreDraftPut;
          if (!restore) throw new Error('Missing draft storage restore hook');
          restore();
        });
        await deleted.getByRole('button', { name: 'Discard', exact: true }).click();
        await expect(deleted).toHaveCount(0);
      }
    });
  });
}

// #6749: a phone join that lands while the split before it is still being saved. A reload offered
// the split's half ("First half "), and Keep put it back over the joined paragraph. Only the
// page's draft store is held, through its lock, as a slow phone's is.
test('a reload after a landed join offers no stale draft, and still offers one newer than the page', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-join');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Join with Backspace',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const first = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'First half Second half',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const texts = () =>
      (
        JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
          blocks: { depth: number; text?: { s: string } }[];
        }
      ).blocks
        .filter((block) => block.depth === 0 && block.text)
        .map((block) => block.text!.s);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 390, height: 844 });
    const address = new URL(created.path, `${door.address}/`).href;
    await page.goto(address);
    const block = page.locator(`[data-block-id="${first}"]`);
    await expect(block).toHaveText('First half Second half', { timeout: 30_000 });
    const notice = page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
    // Leaving with a draft on its way asks first; this person leaves.
    page.on('dialog', (dialog) => void dialog.accept());
    await page.evaluate(() => {
      const locks = navigator.locks;
      const request = locks.request.bind(locks);
      const gate = { hold: true, held: [] as (() => void)[], done: 0 };
      (window as Window & { draftGate?: typeof gate }).draftGate = gate;
      Object.defineProperty(locks, 'request', {
        value: (name: string, callback: LockGrantedCallback<unknown>) => {
          if (!name.startsWith('owner-block-drafts:') || !gate.hold) return request(name, callback);
          return new Promise<void>((resolve) => gate.held.push(resolve))
            .then(() => request(name, callback))
            .finally(() => gate.done++);
        },
      });
    });
    await block.click();
    const editor = block.locator('[contenteditable="true"]');
    await editor.press('Home');
    for (let i = 0; i < 'First half '.length; i++) await editor.press('ArrowRight');
    await editor.press('Enter');
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['First half ', 'Second half']);
    const gate = () =>
      page.evaluate(() => {
        const gate = (window as Window & { draftGate?: { held: unknown[]; done: number } })
          .draftGate!;
        return { held: gate.held.length, done: gate.done };
      });
    // The split's saves are queued behind the slow store.
    const split = (await gate()).held;
    expect(split).toBeGreaterThan(0);
    const second = page.locator('[contenteditable="true"]');
    await expect(second).toHaveText('Second half');
    await second.press('Backspace');
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['First half Second half']);
    // The split's saves finish now and the join's still wait: the store holds "First half ".
    await page.evaluate((count) => {
      const gate = (window as Window & { draftGate?: { held: (() => void)[] } }).draftGate!;
      for (const release of gate.held.splice(0, count)) release();
    }, split);
    await expect.poll(async () => (await gate()).done).toBe(split);
    // What the reload offers, once it has read the page's stored drafts.
    await page.addInitScript(() => {
      window.addEventListener('colab:block-drafts-offered', (event) => {
        (window as Window & { offered?: number }).offered = (
          event as CustomEvent<{ count: number }>
        ).detail.count;
      });
    });
    const offered = async () =>
      (
        await page.waitForFunction(
          () => {
            const count = (window as Window & { offered?: number }).offered;
            return count === undefined ? undefined : { count };
          },
          undefined,
          { timeout: 30_000 },
        )
      ).jsonValue();
    await page.reload();
    await expect(block).toHaveText('First half Second half', { timeout: 30_000 });
    expect(await offered()).toEqual({ count: 0 });
    await expect(notice).toHaveCount(0);
    expect(texts()).toEqual(['First half Second half']);

    // A draft newer than the page is still offered: typed while the serve is down, kept over a
    // reload there, and offered once the page is back. The edit starts after the page says it is
    // reconnecting, as a person would meet it (#6795); before, it opened only when the click beat
    // the page to the dropped connection.
    await page.evaluate(() => {
      window.addEventListener('colab:block-draft-durable', () => {
        (window as Window & { durable?: boolean }).durable = true;
      });
    });
    await restartColab(world, door, async () => {
      // At phone width the bar says it in the title's place.
      await expect(page.locator('.colab-topbar-phone-title')).toBeVisible({ timeout: 30_000 });
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(' later');
      await page.waitForFunction(() => (window as Window & { durable?: boolean }).durable);
      await page.reload();
    });
    await page.reload();
    await expect(notice).toBeVisible({ timeout: 30_000 });
    expect(await offered()).toEqual({ count: 1 });
    await notice.getByRole('button', { name: 'Keep and continue' }).click();
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['First half Second half later']);
  });
});

test('a page of blocks keeps typing while Colab is stopped, says so, and sends it once on reconnect (#6795)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-held');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Offline typing',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const insert = (text: string) =>
      (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            created.pageId,
            '--type',
            'paragraph',
            '--text',
            text,
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
    const kept = insert('First half Second half');
    const gone = insert('Other block');
    const texts = () =>
      (
        JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
          blocks: { depth: number; deleted?: boolean; text?: { s: string } }[];
        }
      ).blocks
        .filter((block) => block.depth === 0 && block.text && !block.deleted)
        .map((block) => block.text!.s);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const first = page.locator(`[data-block-id="${kept}"]`);
    const second = page.locator(`[data-block-id="${gone}"]`);
    await expect(first).toHaveText('First half Second half', { timeout: 30_000 });
    const status = page.locator('.page-attention[data-attention="reconnecting"]');
    const label = page.locator('.page-connection .status-label');
    await expect(label).toHaveText('Live', { timeout: 30_000 });
    await expect(status).toHaveCount(0);
    await page.evaluate(() => {
      window.addEventListener('colab:block-draft-durable', () => {
        const w = window as Window & { durable?: number };
        w.durable = (w.durable ?? 0) + 1;
      });
    });
    const durable = (count: number) =>
      page.waitForFunction(
        (count) => ((window as Window & { durable?: number }).durable ?? 0) >= count,
        count,
      );
    await restartColab(world, door, async () => {
      // The person is told, once to assistive technology, and keeps typing.
      await expect(status).toHaveText('◐Reconnecting… what you type is kept', { timeout: 30_000 });
      await page.setViewportSize({ width: 390, height: 844 });
      const phone = page.locator('.colab-topbar-phone-title');
      await expect(phone).toContainText('Reconnecting… what you type is kept');
      await expect(phone).toBeInViewport({ ratio: 0.99 });
      expect(
        await phone.evaluate(
          (el) => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight,
        ),
      ).toBe(true);
      await page.setViewportSize({ width: 1280, height: 800 });
      await expect(page.locator('.connection-announcement')).toHaveText(
        'Reconnecting… what you type is kept',
      );
      await first.click();
      await first.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(' later');
      await durable(1);
      await second.click();
      await second.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(' too');
      await durable(2);
      expect(texts()).toEqual(['First half Second half', 'Other block']);
      // Meanwhile the page changes elsewhere: a word of the first block, and the second is deleted.
      run(world, colab, [
        'block',
        'text',
        created.pageId,
        kept,
        '--find',
        'First',
        '--replace',
        'Primo',
      ]);
      run(world, colab, ['block', 'delete', created.pageId, gone]);
    });
    await expect(label).toHaveText('Live', { timeout: 60_000 });
    await expect(status).toHaveCount(0);
    // The first block's typing lands once, merged with the change made meanwhile.
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['Primo half Second half later']);
    // The second block's typing has no block to land in: the page offers it back in its place, as
    // for any block deleted while it was being edited, never dropping it.
    const offer = page
      .getByRole('status')
      .filter({ hasText: 'This block was deleted while you were editing it.' });
    await expect(offer).toBeVisible({ timeout: 30_000 });
    await expect(second).toContainText('Other block too');
    await offer.getByRole('button', { name: 'Keep as a new block' }).click();
    await expect
      .poll(texts, { timeout: 30_000 })
      .toEqual(['Primo half Second half later', 'Other block too']);
  });
});

for (const pageStore of [false, true])
  test(`typing kept while Colab is stopped survives the page being archived meanwhile, and lands once when it is restored (#6795, #6820)${on(pageStore)}`, async () => {
    test.setTimeout(240_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const browser = await pairBrowser(world, 'structured-held-archived');
        const colab = world.binaries.colab;
        world.linkExtensions();
        const created = JSON.parse(
          run(world, colab, [
            'page',
            'create',
            '--title',
            'Archived meanwhile',
            '--structured',
            '--json',
            '--no-open',
          ]),
        ) as { pageId: string; path: string };
        const id = (
          JSON.parse(
            run(world, colab, [
              'block',
              'insert',
              created.pageId,
              '--type',
              'paragraph',
              '--text',
              'Before',
              '--json',
            ]),
          ) as { blockIds: string[] }
        ).blockIds[0]!;
        const texts = () =>
          (
            JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
              blocks: { depth: number; text?: { s: string } }[];
            }
          ).blocks
            .filter((block) => block.depth === 0 && block.text)
            .map((block) => block.text!.s);
        const page = await browser.context.newPage();
        await page.setViewportSize({ width: 1280, height: 800 });
        await page.goto(new URL(created.path, `${door.address}/`).href);
        const block = page.locator(`[data-block-id="${id}"]`);
        await expect(block).toHaveText('Before', { timeout: 30_000 });
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
          timeout: 30_000,
        });
        await page.evaluate(() => {
          window.addEventListener('colab:block-draft-durable', () => {
            (window as Window & { durable?: boolean }).durable = true;
          });
        });
        await restartColab(world, door, async () => {
          await expectReconnecting(page);
          await block.click();
          await block.locator('[contenteditable="true"]').press(textEnd);
          await page.keyboard.type(' after');
          await page.waitForFunction(() => (window as Window & { durable?: boolean }).durable);
          run(world, colab, ['archive', created.pageId]);
        });
        // Back, but archived: the text cannot land, and the page says it is kept, not lost. The page
        // draws what it holds, not the text that has not landed (#6820).
        await expect(page.locator('.page-attention[data-attention="archived"]')).toBeVisible({
          timeout: 60_000,
        });
        await expect(
          page.getByText(`${text.archiveAnnouncement} ${text.archivedDraftsKept}`),
        ).toBeVisible({ timeout: 30_000 });
        await expect(block).toHaveText('Before');
        // Wherever the person has scrolled, the block line says where the text went.
        await expect(page.getByText(blockWords.blockEdit.kept)).toBeVisible();
        expect(texts()).toEqual(['Before']);
        // Restored: the kept text lands once by itself, so nothing is left to choose. The page offers
        // what is still unlanded only after its own sends settle, so it never shows an offer and
        // withdraws it (#6820).
        await page.evaluate(() => {
          const w = window as Window & { offers?: number[] };
          w.offers = [];
          window.addEventListener('colab:block-drafts-offered', (event) =>
            w.offers!.push((event as CustomEvent<{ count: number }>).detail.count),
          );
        });
        run(world, colab, ['unarchive', created.pageId]);
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
          timeout: 60_000,
        });
        await page.waitForFunction(
          () => ((window as Window & { offers?: number[] }).offers ?? []).length > 0,
        );
        await expect.poll(texts, { timeout: 30_000 }).toEqual(['Before after']);
        await expect(
          page.getByRole('status').filter({ hasText: blockWords.blockEdit.restored }),
        ).toHaveCount(0);
        await expect(block).toHaveText('Before after');
        // The status region says what is true now.
        await expect(page.locator('.archive-announcement')).toHaveText(text.restoreAnnouncement);
      },
      undefined,
      { pageStore },
    );
  });

for (const pageStore of [false, true])
  test(`typing whose block is deleted while the page is archived is offered once it is restored, and stays until chosen (#6820)${on(pageStore)}`, async () => {
    test.setTimeout(240_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const browser = await pairBrowser(world, 'structured-held-archived-gone');
        const colab = world.binaries.colab;
        world.linkExtensions();
        const created = JSON.parse(
          run(world, colab, [
            'page',
            'create',
            '--title',
            'Archived and deleted meanwhile',
            '--structured',
            '--json',
            '--no-open',
          ]),
        ) as { pageId: string; path: string };
        const id = (
          JSON.parse(
            run(world, colab, [
              'block',
              'insert',
              created.pageId,
              '--type',
              'paragraph',
              '--text',
              'Before',
              '--json',
            ]),
          ) as { blockIds: string[] }
        ).blockIds[0]!;
        const texts = () =>
          (
            JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
              blocks: { depth: number; text?: { s: string } }[];
            }
          ).blocks
            .filter((block) => block.depth === 0 && block.text)
            .map((block) => block.text!.s);
        const page = await browser.context.newPage();
        await page.setViewportSize({ width: 1280, height: 800 });
        await page.goto(new URL(created.path, `${door.address}/`).href);
        const block = page.locator(`[data-block-id="${id}"]`);
        await expect(block).toHaveText('Before', { timeout: 30_000 });
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
          timeout: 30_000,
        });
        await page.evaluate(() => {
          window.addEventListener('colab:block-draft-durable', () => {
            (window as Window & { durable?: boolean }).durable = true;
          });
        });
        await restartColab(world, door, async () => {
          await expectReconnecting(page);
          await block.click();
          await block.locator('[contenteditable="true"]').press(textEnd);
          await page.keyboard.type(' after');
          await page.waitForFunction(() => (window as Window & { durable?: boolean }).durable);
          run(world, colab, ['block', 'delete', created.pageId, id]);
          run(world, colab, ['archive', created.pageId]);
        });
        await expect(page.locator('.page-attention[data-attention="archived"]')).toBeVisible({
          timeout: 60_000,
        });
        expect(texts()).toEqual([]);
        await page.evaluate(() => {
          const w = window as Window & { offers?: number[] };
          w.offers = [];
          window.addEventListener('colab:block-drafts-offered', (event) =>
            w.offers!.push((event as CustomEvent<{ count: number }>).detail.count),
          );
        });
        run(world, colab, ['unarchive', created.pageId]);
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
          timeout: 60_000,
        });
        // The typing has no block to land in: once the page's own sends settle it is offered in its
        // place, and the offer stays through a later change to the page until the person chooses.
        const offer = page.getByRole('status').filter({ hasText: text.blockDelete.draft });
        await expect(offer).toBeVisible({ timeout: 30_000 });
        // As for any block deleted while it was being edited, the kept text draws in its place.
        await expect(block).toContainText('Before after');
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Later',
        ]);
        await expect(page.getByText('Later', { exact: true })).toBeVisible({ timeout: 30_000 });
        await expect(offer).toBeVisible();
        expect(texts()).toEqual(['Later']);
        await offer.getByRole('button', { name: text.blockDelete.keep }).click();
        await expect
          .poll(texts, { timeout: 30_000 })
          .toEqual(expect.arrayContaining(['Later', 'Before after']));
        expect(texts()).toHaveLength(2);
        await expect(offer).toHaveCount(0);
      },
      undefined,
      { pageStore },
    );
  });

test('#6741 warns before leaving while a draft write is pending', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'block-draft-guard');
    const colab = world.binaries.colab;
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Guard',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const paragraph = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Plan',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${paragraph}"]`);
    await block.click();
    await block.locator('[contenteditable="true"]').press(textEnd);
    await page.evaluate(() => {
      const locks = navigator.locks;
      const request = locks.request.bind(locks);
      let release!: () => void;
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      (window as Window & { releaseDraftWrite?: () => void }).releaseDraftWrite = release;
      Object.defineProperty(locks, 'request', {
        value: (name: string, callback: LockGrantedCallback<unknown>) =>
          name.startsWith('block-drafts:')
            ? held.then(() => request(name, callback))
            : request(name, callback),
      });
    });
    let warned = false;
    const navigations: string[] = [];
    page.on('framenavigated', (frame) => {
      if (frame === page.mainFrame()) navigations.push(frame.url());
    });
    page.on('dialog', async (dialog) => {
      expect(dialog.type()).toBe('beforeunload');
      warned = true;
      await dialog.dismiss();
    });
    await page.keyboard.type(' Friday');
    const diagnostic = async (stage: string) => {
      const dom = await page.evaluate((id) => {
        const block = document.querySelector(`[data-block-id="${id}"]`);
        const editor = block?.querySelector('[contenteditable="true"]');
        const active = document.activeElement;
        return {
          url: location.href,
          block: block?.textContent,
          editor: editor?.textContent,
          active: active?.outerHTML.slice(0, 300),
        };
      }, paragraph);
      const server = (
        JSON.parse(run(world, colab, ['block', 'get', created.pageId, paragraph, '--json'])) as {
          block: { base: string };
        }
      ).block.base;
      console.log(`#6741 case B ${stage} ${JSON.stringify({ dom, server, navigations })}`);
    };
    await diagnostic('before-dismissal');
    try {
      await page.reload({ timeout: 10_000 });
    } catch (error) {
      if (!warned) throw error;
    }
    expect(warned).toBe(true);
    await diagnostic('after-dismissal');
    await expect(block).toContainText('Plan Friday');
    await page.evaluate(() =>
      (window as Window & { releaseDraftWrite?: () => void }).releaseDraftWrite?.(),
    );
    await expect
      .poll(
        () =>
          (
            JSON.parse(
              run(world, colab, ['block', 'get', created.pageId, paragraph, '--json']),
            ) as { block: { base: string } }
          ).block.base,
        { timeout: 30_000 },
      )
      .toBe('Plan Friday');
  });
});

test('one press asks once about leaving while text is not stored (#9068)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'leave-once');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const make = (title: string) =>
      cli('page', 'create', '--title', title, '--structured', '--no-open') as {
        pageId: string;
        path: string;
      };
    const plan = make('Plan');
    const notes = make('Notes');
    const add = (pageId: string, words: string) =>
      (
        cli('block', 'insert', pageId, '--type', 'paragraph', '--text', words) as {
          blockIds: string[];
        }
      ).blockIds[0]!;
    const paragraph = add(plan.pageId, 'Plan');
    const other = add(notes.pageId, 'Notes');
    const sends = await heldSends(browser.context);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    const address = new URL(plan.path, `${door.address}/`);
    address.searchParams.set('tabs', `-,${notes.pageId}`);
    await page.goto(address.href);
    const tab = (id: string) => page.locator(`[data-document-tab="${id}"]`);
    const block = page.locator(`[data-block-id="${paragraph}"]`);
    await expect(tab(notes.pageId)).toBeVisible();
    // The text cannot be stored before the test lets it, and the page does not get it either (#9344).
    await page.evaluate(() => {
      const locks = navigator.locks;
      const request = locks.request.bind(locks);
      let release!: () => void;
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      const state = window as Window & { releaseDraftWrite?: () => void };
      state.releaseDraftWrite = release;
      Object.defineProperty(locks, 'request', {
        value: (name: string, callback: LockGrantedCallback<unknown>) =>
          name.startsWith('block-drafts:')
            ? held.then(() => Promise.reject(new Error('storage refused')))
            : request(name, callback),
      });
    });
    const asked: string[] = [];
    let answer: 'stay' | 'leave' = 'stay';
    page.on('dialog', async (dialog) => {
      asked.push(dialog.message());
      await (answer === 'stay' ? dialog.dismiss() : dialog.accept());
      // The other page needs the line.
      if (answer === 'leave') sends.release();
    });
    await block.click();
    await block.locator('[contenteditable="true"]').press(textEnd);
    sends.hold();
    await page.keyboard.type(' Friday');

    // Another order of the tabs leaves no page, so nothing is asked.
    await tab(plan.pageId).focus();
    await page.keyboard.press('Control+Shift+ArrowRight');
    await expect
      .poll(() =>
        page
          .locator('[data-document-tab]')
          .evaluateAll((tabs) => tabs.map((one) => (one as HTMLElement).dataset.documentTab)),
      )
      .toEqual([notes.pageId, plan.pageId]);
    expect(asked).toEqual([]);

    // The press and its click arrive while the store still works; then it fails and the page asks.
    await tab(notes.pageId).click();
    await page.evaluate(() =>
      (window as Window & { releaseDraftWrite?: () => void }).releaseDraftWrite?.(),
    );
    await expect.poll(() => asked).toEqual([blockWords.blockEdit.leaveUnsaved]);
    await expect(block).toContainText('Plan Friday');
    await expect(tab(plan.pageId)).toHaveAttribute('aria-selected', 'true');

    // Each further way asks for itself, once, and "stay" keeps the page and its text.
    await tab(notes.pageId).click();
    await expect.poll(() => asked.length).toBe(2);
    await expect(block).toContainText('Plan Friday');

    answer = 'leave';
    await tab(notes.pageId).click();
    await expect(page.locator(`[data-block-id="${other}"]`)).toHaveText('Notes');
    expect(asked).toHaveLength(3);
  });
});

// #6449: the comment remains anchored after a real page reload. #6611: text selected in a block
// offers Annotate as on an HTML page. Comment on block can annotate a block without text.
pageTest('a comment on a structured block survives reopening', async ({ runPage }) => {
  await runPage(async (world, sharedDoor) => {
    const door = sharedDoor ?? (await startDoor(world, await freePort()));
    const browser = await pairBrowser(world, 'block-comment');
    world.linkExtensions();
    const colab = world.binaries.colab;
    const created = JSON.parse(
      run(
        world,
        colab,
        [
          'page',
          'create',
          '--title',
          'Review notes',
          '--html',
          '--reason',
          'Exercise the HTML source path',
          '--layout',
          'column',
          '--file',
          '-',
          '--json',
          '--no-open',
        ],
        '<p>Legacy review page.</p>',
      ),
    ) as { pageId: string; path: string };
    run(world, colab, ['page', 'convert', created.pageId, '--yes', '--json']);
    const paragraph = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Review this release before launch.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const duplicate = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Review this release before launch.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const mockup = crypto.randomUUID();
    run(
      world,
      colab,
      ['block', 'batch', created.pageId, '--file', '-', '--json'],
      JSON.stringify([
        {
          op: 'insert',
          id: mockup,
          type: 'mockup',
          parent: 'root',
          after: duplicate,
          props: { markup: '<p>Mockup</p>' },
        },
      ]),
    );
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${paragraph}"]`);
    await expect(block).toContainText('Review this release before launch.');
    // A person selects with the pointer (#6636): a drag across words of a block at rest selects
    // that text, not the block, and offers Annotate quoting exactly the dragged words.
    const dragAcross = async (phrase: string) => {
      const words = await block.evaluate((node, phrase) => {
        const text = [...node.querySelectorAll('*')]
          .flatMap((element) => [...element.childNodes])
          .find(
            (child) => child.nodeType === Node.TEXT_NODE && child.textContent?.includes(phrase),
          )!;
        const range = document.createRange();
        const start = text.textContent!.indexOf(phrase);
        range.setStart(text, start);
        range.setEnd(text, start + phrase.length);
        const rects = range.getClientRects();
        const first = rects[0]!;
        const last = rects[rects.length - 1]!;
        return {
          x1: first.left + 1,
          y1: first.top + first.height / 2,
          x2: last.right - 1,
          y2: last.top + last.height / 2,
        };
      }, phrase);
      await page.mouse.move(words.x1, words.y1);
      await page.mouse.down();
      await page.mouse.move(words.x2, words.y2, { steps: 12 });
      await page.mouse.up();
    };
    await dragAcross('this release');
    await expect(block).not.toHaveAttribute('data-selected');
    await expect(page.locator('[contenteditable="true"]')).toHaveCount(0);
    await page.getByRole('button', { name: 'Annotate', exact: true }).click();
    const dragged = page.getByRole('dialog', { name: 'Annotate selection' });
    await expectNewWindow(dragged, 'Annotate the selection');
    expect(
      await page.evaluate(() =>
        [...(CSS.highlights.get('colab-annotating') ?? [])].map((range) => range.toString()),
      ),
    ).toEqual(['this release']);
    await page.keyboard.press('Escape');
    await expect(dragged).toHaveCount(0);
    // The control leaves with its window instead of staying where the selection was (#6636).
    await expect(page.getByRole('button', { name: 'Annotate', exact: true })).toHaveCount(0);
    // The keyboard path selects the same way.
    await block.getByText('Review this release before launch.').click();
    await page.keyboard.press(textEnd);
    await page.keyboard.press('Shift+ArrowLeft');
    const annotate = page.getByRole('button', { name: 'Annotate', exact: true });
    await expect(annotate).toBeVisible();
    // The browser tells of the other keys when the control has the focus already (#9168).
    await page.evaluate(() => {
      const late = (event: Event) => event.stopImmediatePropagation();
      addEventListener('selectionchange', late, true);
      addEventListener('focusin', () => removeEventListener('selectionchange', late, true), {
        once: true,
      });
    });
    for (let n = 1; n < 'launch.'.length; n++) await page.keyboard.press('Shift+ArrowLeft');
    await annotate.focus();
    await page.keyboard.press('Enter');
    const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
    // Titled and marked as an HTML page's selection: the quoted text stays marked while it is open.
    await expectNewWindow(annotation, 'Annotate the selection');
    expect(
      await page.evaluate(() => {
        const marked = [...(CSS.highlights.get('colab-annotating') ?? [])];
        return marked.map((range) => range.toString());
      }),
    ).toEqual(['launch.']);
    const message = 'Please check this block.';
    const composer = annotation.getByRole('combobox', { name: 'Message' });
    await composer.fill(message);
    await annotation
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    // Once the first comment is admitted, the composer hands off to the saved Discussion.
    const discussion = discussionThread(page);
    await expect(
      discussion.getByTestId('comment-entry').getByText(message, { exact: true }),
    ).toBeVisible();
    await expect(annotation).toHaveCount(0);
    await expect(commentsRegion(page).getByRole('combobox', { name: 'Message' })).toHaveText('');
    // Wait for the admitted thread before navigating away.
    await expect(block.getByRole('button', { name: 'Open comment 1' })).toBeAttached();
    await expect(
      page
        .locator(`[data-block-id="${duplicate}"]`)
        .getByRole('button', { name: 'Open comment 1' }),
    ).toHaveCount(0);
    await page.reload();
    await block.getByRole('button', { name: 'Open comment 1' }).click();
    await expect(
      page.getByTestId('comments-panel').getByTestId('comment-entry').getByText(message, {
        exact: true,
      }),
    ).toBeVisible();
    const inline = page.locator('.inline-discussion');
    await expect(inline.getByText(message, { exact: true })).toBeVisible();
    await inline.getByRole('button', { name: 'Close (Esc)', exact: true }).click();
    await expect(inline).toBeHidden();
    await expect(page.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(0);
    // The same drag quotes the selected text at phone width.
    await sidePanelAtRest(page);
    await page.setViewportSize({ width: 390, height: 844 });
    await dragAcross('release before');
    await page.getByRole('button', { name: 'Annotate', exact: true }).click();
    const narrow = page.getByRole('dialog', { name: 'Annotate selection' });
    await expectNewWindow(narrow, 'Annotate the selection');
    await expect(narrow.locator('.annotation-quote')).toHaveText('release before');
    await page.keyboard.press('Escape');
    await expect(narrow).toHaveCount(0);
    await page.setViewportSize({ width: 1280, height: 900 });
    const preview = page.locator(`[data-block-id="${mockup}"]`);
    await preview.hover();
    await preview.getByRole('button', { name: 'Comment on block', exact: true }).click();
    const mockupComment = page.getByRole('dialog', { name: 'Annotate selection' });
    await expectNewWindow(mockupComment, 'Annotate the block');
    await mockupComment.getByRole('combobox', { name: 'Message' }).fill('Review this mockup.');
    await mockupComment
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect(preview.getByRole('button', { name: 'Open comment 2' })).toBeAttached();
    await page.reload();
    // The preview keeps to the text column, so its marker sits at the column's edge, where the
    // comments card the reload restores covers it: close the card first, as for comment 1.
    await commentsClose(page, 'discussion').click();
    await preview.getByRole('button', { name: 'Open comment 2' }).click();
    await expect(page.getByText('Review this mockup.', { exact: true })).toBeVisible();
    const threads = JSON.parse(run(world, colab, ['threads', created.pageId, '--json']))
      .threads as {
      id: string;
      anchor: { block?: string; quote?: { exact: string } } | null;
    }[];
    expect(threads.map((thread) => thread.anchor?.block).sort()).toEqual(
      [paragraph, mockup].sort(),
    );
    // The selection's text is the quote; the editor kept its text.
    expect(threads.find((thread) => thread.anchor?.block === paragraph)?.anchor?.quote?.exact).toBe(
      'launch.',
    );
    await expect(block).toContainText('Review this release before launch.');
    const target = threads.find((thread) => thread.anchor?.block === mockup)!;
    run(world, colab, ['page', 'convert', created.pageId, '--revert', '--yes', '--json']);
    await page.reload();
    await expect(page.locator('iframe')).toBeVisible();
    // The reload restores Comments on the thread the address names (#t=), as it did above.
    await expect(commentsRegion(page)).toBeVisible();
    await expect(page.getByText('Review this mockup.', { exact: true })).toBeVisible();
    const after = JSON.parse(run(world, colab, ['threads', created.pageId, '--json'])) as {
      threads: { id: string; anchor: { block?: string } | null; resolved: boolean }[];
    };
    expect(after.threads.find((thread) => thread.id === target.id)?.anchor?.block).toBe(mockup);
    run(world, colab, ['threads', 'resolve', created.pageId, target.id, '--json']);
    const resolved = JSON.parse(run(world, colab, ['threads', created.pageId, '--json'])) as {
      threads: { id: string; resolved: boolean }[];
    };
    expect(resolved.threads.find((thread) => thread.id === target.id)?.resolved).toBe(true);
    run(world, colab, ['threads', 'reopen', created.pageId, target.id, '--json']);
    const reopened = JSON.parse(run(world, colab, ['threads', created.pageId, '--json'])) as {
      threads: { id: string; resolved: boolean }[];
    };
    expect(reopened.threads.find((thread) => thread.id === target.id)?.resolved).toBe(false);
  });
});

for (const width of [1440, 1280]) {
  test(`the Comment gutter accepts a real pointer crossing at ${width} beside the collapsed rail`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const cli = (args: string[], input?: string) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
      const created = cli([
        'page',
        'create',
        '--title',
        'Comment pointer crossing',
        '--structured',
        '--no-open',
      ]);
      const id = crypto.randomUUID();
      const sentence = 'Review the release checklist.';
      cli(
        ['block', 'batch', created.pageId, '--file', '-'],
        JSON.stringify([
          {
            op: 'insert',
            type: 'heading',
            id: crypto.randomUUID(),
            text: 'First heading',
            props: { level: 2 },
          },
          { op: 'insert', type: 'todo', id, text: sentence },
          {
            op: 'insert',
            type: 'todo',
            id: crypto.randomUUID(),
            text: 'Update the release notes.',
          },
        ]),
      );
      const owner = await pairBrowser(world, 'comment-pointer-owner');
      const page = await owner.context.newPage();
      // A ResizeObserver loop is reported to the window's error event, never thrown.
      await page.addInitScript(() => {
        const loops: string[] = [];
        (window as unknown as { resizeLoops: string[] }).resizeLoops = loops;
        addEventListener('error', (event) => {
          if (/ResizeObserver/.test(event.message)) loops.push(event.message);
        });
      });
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await page.goto(new URL(created.path, door.origin).href);
      await expect(page.locator('.tmt-ui-shell')).not.toHaveAttribute('data-nav-open');
      const block = page.locator(`[data-block-id="${id}"]`);
      const label = block.locator('.tmt-block-todo-text');
      await expect(label).toContainText(sentence);
      const origin = await label.evaluate((node, sentence) => {
        const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
        for (let run = walker.nextNode(); run; run = walker.nextNode()) {
          if (run.textContent?.trim() !== sentence) continue;
          const range = document.createRange();
          range.selectNodeContents(run);
          const first = range.getClientRects()[0]!;
          return { x: first.x + Math.min(10, first.width / 2), y: first.y + first.height / 2 };
        }
        throw new Error('To-do text has no rendered run');
      }, sentence);
      await page.mouse.move(origin.x, origin.y);
      const action = block.getByRole('button', { name: 'Comment on block', exact: true });
      const slot = block.locator('.structured-comment-action');
      await expect(slot).toHaveCSS('opacity', '1');
      await expect(action).toBeVisible();
      const target = (await action.boundingBox())!;
      const textEnd = await block.evaluate((node) => {
        const box = node.getBoundingClientRect();
        return box.right - parseFloat(getComputedStyle(node).paddingInlineEnd);
      });
      expect(target.x - textEnd, 'Comment starts 4 px after the text').toBeCloseTo(4, 0);
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({
          path: capturePath(`6952-todo-${width}.png`),
        });
      const destination = { x: target.x + target.width / 2, y: target.y + target.height / 2 };
      // Sample the last 55 px at pixel resolution so a narrow dead gap cannot be skipped.
      const approach = destination.x - 55;
      const approachY =
        origin.y +
        (destination.y - origin.y) * ((approach - origin.x) / (destination.x - origin.x));
      await page.mouse.move(approach, approachY, { steps: 20 });
      await page.mouse.move(destination.x, destination.y, { steps: 55 });
      await page.mouse.down();
      await page.mouse.up();
      await expectNewWindow(
        page.getByRole('dialog', { name: 'Annotate selection' }),
        'Annotate the block',
      );
      // Escape puts the draft window away and restores focus to the block.
      const composer = page.getByRole('dialog', { name: 'Annotate selection' });
      const message = composer.getByRole('combobox', { name: 'Message' });
      await message.fill('Gutter check');
      if (width === 1440) {
        await message.press('Escape');
        await expect(composer).toHaveCount(0);
        await expect(commentsRegion(page)).toBeVisible();
        await expect(block).toBeFocused();
        // Outside Selection mode the restored block owns its next Escape. Close the panel
        // explicitly before exercising the gutter again; the keyboard-only case checks the ladder.
        await commentsClose(page, 'discussion').click();
        await expect(commentsRegion(page)).toHaveCount(0);
        await page.mouse.move(origin.x, origin.y);
        await action.click();
        await expect(message).toHaveText('Gutter check');
      }
      // Publishing a marker keeps the text measure and moves the next action below the marker.
      await composer
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      const marker = block.getByRole('button', { name: 'Open comment 1' });
      await expect(marker).toBeAttached();
      await expect(composer).toHaveCount(0);
      await expect(discussionThread(page).getByTestId('comment-entry')).toContainText(
        'Gutter check',
      );
      // The saved thread has already taken over from the selection. Escape closes its panel.
      await page.keyboard.press('Escape');
      await expect(commentsRegion(page)).toHaveCount(0);
      await page.mouse.move(origin.x, origin.y);
      await expect(slot).toHaveCSS('opacity', '1');
      // The panel can leave the DOM before the lane finishes measuring the restored column.
      await expect.poll(async () => (await marker.boundingBox())?.x).toBeCloseTo(target.x, 0);
      const markerBox = (await marker.boundingBox())!;
      await expect
        .poll(async () => (await action.boundingBox())?.y)
        .toBeCloseTo(markerBox.y + markerBox.height, 0);
      expect((await action.boundingBox())!.x).toBeCloseTo(target.x, 0);
      const markedTextEnd = await block.evaluate((node) => {
        const box = node.getBoundingClientRect();
        return box.right - parseFloat(getComputedStyle(node).paddingInlineEnd);
      });
      expect(markedTextEnd).toBeCloseTo(textEnd, 0);
      if (width !== 1280) return;
      // No geometry feedback during width changes: the lane remains stable across animation frames.
      const plain = page.locator('.tmt-block').filter({ hasText: 'Update the release notes.' });
      await expect(plain).toBeAttached();
      const plainAction = plain.locator('.structured-comment-action');
      const laneOffset = (node: HTMLElement) => {
        const row = node.parentElement!;
        const contentEnd =
          row.getBoundingClientRect().right - parseFloat(getComputedStyle(row).paddingInlineEnd);
        return node.getBoundingClientRect().left - contentEnd;
      };
      for (const at of [901, 1024, 1280, 1440, 1600]) {
        await page.setViewportSize({ width: at, height: 900 });
        // The button is on the block while the pointer is (#9243).
        await plain.hover();
        // Wait for the ResizeObserver-owned lane to apply the new measure, then check that it
        // stays there on successive animation frames.
        await expect.poll(() => plainAction.evaluate(laneOffset)).toBeCloseTo(4, 0);
        const frames: number[] = [];
        for (let frame = 0; frame < 4; frame++) {
          await page.evaluate(() => new Promise(requestAnimationFrame));
          frames.push(await plainAction.evaluate(laneOffset));
        }
        for (const offset of frames) expect(offset, `lane at ${at}px`).toBeCloseTo(4, 0);
      }
      expect(
        await page.evaluate(() => (window as unknown as { resizeLoops: string[] }).resizeLoops),
      ).toEqual([]);
    });
  });
}

test('whole-block comments open from the gutter and grip without selecting text', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'whole-block-comment');
    world.linkExtensions();
    const cli = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const created = cli([
      'page',
      'create',
      '--title',
      'Release review',
      '--structured',
      '--no-open',
    ]);
    const paragraph = crypto.randomUUID();
    const card = crypto.randomUUID();
    const table = crypto.randomUUID();
    const row = crypto.randomUUID();
    cli(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify([
        { op: 'insert', id: paragraph, type: 'paragraph', text: 'Review the release checklist.' },
        { op: 'insert', id: card, type: 'card', props: { title: 'Release details' } },
        {
          op: 'insert',
          id: table,
          parent: card,
          type: 'table',
          props: { columns: [{ id: 'status', name: 'Status' }] },
        },
        { op: 'table', id: table, action: 'add-row', row, cells: { status: 'Ready' } },
      ]),
    );
    const page = await browser.context.newPage();
    // The full-width image needs a clear gutter beside the desktop stage, which the
    // always-collapsed rail (#6997) leaves.
    await page.setViewportSize({ width: 1440, height: 960 });
    await page.goto(new URL(created.path, door.origin).href);
    await expect(page.getByText('Review the release checklist.')).toBeVisible();
    async function insertImage(alt: string, width: number, height: number) {
      const png = path.join(world.root, `${alt}.png`);
      const sketch = await page.evaluate(
        ({ width, height }) => {
          const canvas = document.createElement('canvas');
          canvas.width = width;
          canvas.height = height;
          const context = canvas.getContext('2d')!;
          context.fillStyle = '#eeefeb';
          context.fillRect(0, 0, width, height);
          return canvas.toDataURL('image/png').split(',')[1]!;
        },
        { width, height },
      );
      fs.writeFileSync(png, Buffer.from(sketch, 'base64'));
      const { attachment } = cli(['attachment', 'attach', created.pageId, png]);
      return cli([
        'block',
        'insert',
        created.pageId,
        '--type',
        'image',
        '--props',
        JSON.stringify({
          layout: 'single',
          images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt }],
        }),
      ]).blockIds[0] as string;
    }

    const image = await insertImage('Release sketch', 1200, 160);
    const preview = page.getByRole('img', { name: 'Release sketch' });
    await expect(preview).toBeVisible();
    // The image's frame fills the column; the image sits inside its inset (#7310).
    const framed = preview.locator('xpath=..');
    await expect.poll(async () => (await framed.boundingBox())?.width).toBeCloseTo(800, 0);

    const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
    const action = (id: string) =>
      block(id).getByRole('button', { name: 'Comment on block', exact: true });
    const handle = (id: string) =>
      block(id).getByRole('button', { name: 'Block actions', exact: true });
    const menu = page.getByRole('menu', { name: 'Block actions' });
    const comment = menu.getByRole('menuitem', { name: 'Comment', exact: true });
    const composer = page.getByRole('dialog', { name: 'Annotate selection' });
    const shot = async (name: string) => {
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(name), animations: 'disabled' });
    };
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await page.mouse.move(0, 0);
      await shot(`6917-resting-1440-${colorScheme}.png`);
      for (const [kind, id] of [
        ['paragraph', paragraph],
        ['table', table],
        ['image', image],
      ] as const) {
        const before = await block(id).boundingBox();
        await block(id).hover();
        const button = action(id);
        await expect(button).toBeInViewport();
        await expect(button.locator('xpath=../..')).toHaveCSS('opacity', '1');
        if (kind === 'paragraph') {
          const paragraphText = 'Review the release checklist.';
          await expect(button).toHaveAccessibleDescription(text.blockActions.commentHelp);
          await expect(block(id)).toHaveText(paragraphText);
          const quote = await block(id).evaluate((element) => {
            const range = document.createRange();
            range.selectNodeContents(element);
            return range.toString();
          });
          expect(quote).toBe(paragraphText);
        }
        const [body, control, column] = await Promise.all([
          block(id).boundingBox(),
          button.boundingBox(),
          page.locator('.tmt-block-doc[data-comment-lane]').boundingBox(),
        ]);
        expect(body?.width).toBe(before?.width);
        // Unlike a full-width paragraph, a table or image row may end before the shared lane.
        expect(control!.x).toBeCloseTo(column!.x + column!.width - 24, 0);
        await shot(`6917-${kind}-1440-${colorScheme}.png`);
        if (kind === 'paragraph' && colorScheme === 'light') {
          await button.hover();
          const tooltip = page.locator('.tmt-ui-icon-action-tooltip:popover-open');
          await expect(tooltip).toHaveText(text.blockActions.commentHelp);
          expect(
            await tooltip.evaluate((node) => node.closest('[data-block-id], [contenteditable]')),
          ).toBeNull();
        }
      }
    }
    // The full-width block takes the pointer beyond the document edge on its way to the button.
    await block(image).hover();
    const [imageBox, imageAction] = await Promise.all([
      block(image).boundingBox(),
      action(image).boundingBox(),
    ]);
    const crossingY = imageAction!.y + imageAction!.height / 2;
    const crossingX = imageAction!.x + imageAction!.width / 2;
    expect(crossingY).toBeGreaterThan(imageBox!.y);
    expect(crossingY).toBeLessThan(imageBox!.y + imageBox!.height);
    await page.mouse.move(imageBox!.x + imageBox!.width - 20, crossingY);
    await page.mouse.move(crossingX, crossingY, { steps: 42 });
    await page.mouse.down();
    await page.mouse.up();
    await expectNewWindow(composer, 'Annotate the block');
    // A new thread's window closes by its own label (#7026).
    await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
    await expect(composer).toHaveCount(0);
    async function send(body: string, id: string, ordinal: number) {
      await expectNewWindow(composer, 'Annotate the block');
      await composer.getByRole('combobox', { name: 'Message' }).fill(body);
      await composer
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      await expect(
        block(id).getByRole('button', { name: `Open comment ${ordinal}` }),
      ).toBeAttached();
      await page.keyboard.press('Escape');
      await expect(composer).toHaveCount(0);
    }

    await block(paragraph).hover();
    await handle(paragraph).click();
    await comment.click();
    await send('Paragraph review', paragraph, 1);

    await selectBlockByFocus(block(table));
    await page.keyboard.press('Shift+F10');
    await page.keyboard.press('Home');
    await expect(menu).toHaveAttribute('aria-activedescendant', 'block-action-comment');
    await page.keyboard.press('Enter');
    await send('Table review', table, 2);

    // The otherwise visually hidden desktop button is keyboard reachable and opens the same path.
    await page.mouse.move(0, 0);
    await selectBlockByFocus(block(image));
    await page.keyboard.press('Tab');
    await expect(action(image)).toBeFocused();
    await page.keyboard.press('Enter');
    await expectNewWindow(composer, 'Annotate the block');
    // A new thread's window closes by its own label (#7026).
    await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
    await expect(composer).toHaveCount(0);
    // Comments stays open once the window goes (#7026); a phone's sheet would lie over the page.
    await commentsClose(page, 'discussion').click();
    await expect(commentsRegion(page)).toHaveCount(0);

    await page.setViewportSize({ width: 390, height: 844 });
    await expect(action(image)).toHaveCount(0);
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await selectBlockByFocus(block(image));
      await handle(image).click();
      await expect(comment).toBeVisible();
      await shot(`6917-menu-390-${colorScheme}.png`);
      await comment.click();
      await expectNewWindow(composer, 'Annotate the block');
      await shot(`6917-composer-390-${colorScheme}.png`);
      if (colorScheme === 'dark') await send('Image review', image, 3);
      else {
        await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
        await expect(composer).toHaveCount(0);
        await commentsClose(page, 'discussion').click();
        await expect(commentsRegion(page)).toHaveCount(0);
      }
    }

    const threads = cli(['threads', created.pageId]).threads as {
      anchor: { block: string; quote?: { exact: string } };
    }[];
    expect(threads.map(({ anchor }) => [anchor.block, anchor.quote?.exact])).toEqual(
      expect.arrayContaining([
        [paragraph, 'Review the release checklist.'],
        [table, undefined],
        [image, undefined],
      ]),
    );
    expect(threads).toHaveLength(3);
    await page.reload();
    for (const [id, ordinal] of [
      [paragraph, 1],
      [table, 2],
      [image, 3],
    ] as const) {
      await expect(
        block(id).getByRole('button', { name: `Open comment ${ordinal}` }),
      ).toBeAttached();
    }

    await page.setViewportSize({ width: 1440, height: 960 });
    const smallImage = await insertImage('Status dot', 2, 2);
    const dot = block(smallImage).getByRole('img', { name: 'Status dot' });
    await expect(dot).toHaveCSS('width', '2px');
    await expect(dot).toHaveCSS('height', '2px');
    await dot.hover();
    const dotComment = action(smallImage);
    await expect(dotComment.locator('xpath=../..')).toHaveCSS('opacity', '1');
    await dotComment.click();
    await expectNewWindow(composer, 'Annotate the block');
    // A new thread's window closes by its own label (#7026).
    await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
    await expect(composer).toHaveCount(0);
  });
});

// #6611: an agent's edit never moves a person's typing out of the Chat composer, even with a
// block selected on the page before they moved there.
test('an agent edit keeps focus in Chat and never moves it into the page', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'chat-focus', { talk: true });
    world.linkExtensions();
    const colab = world.binaries.colab;
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Focus',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const id = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'First block.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${id}"]`);
    await block.getByText('First block.').click();
    await page.keyboard.press('Escape');
    await expect(block).toBeFocused();
    await openChat(page);
    const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
    await input.click();
    await page.keyboard.type('hello ');
    run(world, colab, [
      'block',
      'text',
      created.pageId,
      id,
      '--find',
      'First',
      '--replace',
      'Second',
      '--json',
    ]);
    await expect(block).toContainText('Second block.');
    await expect(input).toBeFocused();
    await page.keyboard.type('there');
    await expect.poll(() => input.innerText()).toBe('hello there');
    await expect(page.locator('[data-block-id]')).toHaveText(['Second block.']);
    // Focus the person left on the empty page is not taken by the selected block either: a key
    // after the agent's next edit changes nothing on the page.
    await page
      .locator('.tmt-side-panel[aria-label="Page panel"]')
      .getByRole('button', { name: 'Close (Esc)', exact: true })
      .click();
    await block.getByText('Second block.').click();
    await page.keyboard.press('Escape');
    await expect(block).toBeFocused();
    const empty = (await page.locator('.structured-page-stage').boundingBox())!;
    await page.mouse.click(empty.x + empty.width / 2, empty.y + empty.height + 120);
    await expect(block).not.toBeFocused();
    run(world, colab, [
      'block',
      'text',
      created.pageId,
      id,
      '--find',
      'Second',
      '--replace',
      'Third',
      '--json',
    ]);
    await expect(block).toContainText('Third block.');
    await expect(block).not.toBeFocused();
    await page.keyboard.press('Backspace');
    await page.keyboard.type('x');
    await expect(page.locator('[data-block-id]')).toHaveText(['Third block.']);
  });
});

// #6005's done condition: a person writes and rearranges a page in the browser, and edits its
// table, while an agent edits the same page through the CLI; both land, and the page the CLI reads
// back is the page the browser draws.
test('a person writes, rearranges and edits a table while an agent edits the same page', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-together');
    const colab = world.binaries.colab;
    world.linkExtensions();
    // Block and row IDs are UUIDs, as the serve requires.
    const id = Object.fromEntries(
      ['plan', 'first', 'second', 'work', 'w1', 'w2', 'w3', 'note'].map((key) => [
        key,
        crypto.randomUUID(),
      ]),
    ) as Record<'plan' | 'first' | 'second' | 'work' | 'w1' | 'w2' | 'w3' | 'note', string>;
    const { pageId, path } = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Together',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const batch = (ops: unknown[]) =>
      run(world, colab, ['block', 'batch', pageId, '--file', '-', '--json'], JSON.stringify(ops));
    batch([
      {
        op: 'insert',
        id: id.plan,
        type: 'heading',
        parent: 'root',
        text: 'Plan',
        props: { level: 2 },
      },
      {
        op: 'insert',
        id: id.first,
        type: 'paragraph',
        parent: 'root',
        after: id.plan,
        text: 'First step.',
      },
      {
        op: 'insert',
        id: id.second,
        type: 'paragraph',
        parent: 'root',
        after: id.first,
        text: 'Second step.',
      },
      {
        op: 'insert',
        id: id.work,
        type: 'table',
        parent: 'root',
        after: id.second,
        props: {
          label: 'Work',
          columns: [
            { id: 'task', name: 'Task' },
            { id: 'state', name: 'State' },
          ],
        },
      },
      { op: 'table', id: id.work, action: 'add-row', row: id.w1, cells: { task: 'Model' } },
      { op: 'table', id: id.work, action: 'add-row', row: id.w2, cells: { task: 'Menus' } },
    ]);
    type Listed = {
      id: string;
      type: string;
      depth: number;
      text?: { s: string };
      cells?: Record<string, { s: string }>;
      props?: { columns?: { id: string; name: string }[] };
    };
    const listed = () =>
      (JSON.parse(run(world, colab, ['block', 'ls', pageId, '--json'])) as { blocks: Listed[] })
        .blocks;
    const texts = () =>
      listed()
        .filter((block) => block.depth === 0 && block.text)
        .map((block) => block.text!.s);
    const table = () => {
      const blocks = listed();
      return {
        columns: blocks.find((block) => block.id === id.work)!.props!.columns!.map((c) => c.name),
        rows: blocks
          .filter((block) => block.type === 'row')
          .map((row) =>
            Object.fromEntries(Object.entries(row.cells ?? {}).map(([key, cell]) => [key, cell.s])),
          ),
      };
    };

    const page = await browser.context.newPage();
    recordBlocksResults(page);
    await page.goto(new URL(path, `${door.address}/`).href);
    const second = page.locator(`[data-block-id="${id.second}"]`);
    await expect(second).toHaveText('Second step.');

    // The person writes at the end of a block and starts a new one with Enter.
    await second.click();
    const editor = page.locator('[contenteditable="true"]');
    await editor.press(textEnd);
    await editor.pressSequentially(' Now.', { delay: 40 });
    // Meanwhile the agent adds a note under the heading and fills a cell.
    batch([
      {
        op: 'insert',
        id: id.note,
        type: 'paragraph',
        parent: 'root',
        after: id.plan,
        text: 'Agent note.',
      },
      { op: 'table', id: id.work, action: 'set-cell', row: id.w1, column: 'state', text: 'done' },
    ]);
    await editor.press('Enter');
    await editor.pressSequentially('Third step.', { delay: 40 });
    await expect
      .poll(texts, { timeout: 30_000 })
      .toEqual(['Plan', 'Agent note.', 'First step.', 'Second step. Now.', 'Third step.']);

    // The person rearranges: Esc selects the block, and ⌥⇧↑ moves it above the first step.
    await editor.press('Escape');
    await page.locator(`[data-block-id="${id.second}"]`).click();
    await page.keyboard.press('Escape');
    await expect(second).toHaveAttribute('data-selected', '');
    await page.keyboard.press('Alt+Shift+ArrowUp');
    await expect
      .poll(texts, { timeout: 30_000 })
      .toEqual(['Plan', 'Agent note.', 'Second step. Now.', 'First step.', 'Third step.']);

    // The table: the person fills a cell and adds a column while the agent adds a row.
    const work = page.locator(`[data-block-id="${id.work}"]`);
    await expect(work.locator('tbody tr').first()).toContainText('done');
    await work.locator('tbody tr').nth(1).locator('td').first().click();
    await editor.pressSequentially('open', { delay: 40 });
    batch([{ op: 'table', id: id.work, action: 'add-row', row: id.w3, cells: { task: 'Review' } }]);
    await editor.press('Escape');
    await work.getByRole('button', { name: 'Column actions: State' }).click();
    await page.getByRole('menuitem', { name: 'Add a column after' }).click();
    const name = work.getByRole('textbox', { name: 'Column name' });
    await name.fill('Owner');
    await name.press('Enter');
    await expect.poll(table, { timeout: 30_000 }).toEqual({
      columns: ['Task', 'State', 'Owner'],
      rows: [
        { task: 'Model', state: 'done' },
        { task: 'Menus', state: 'open' },
        { task: 'Review' },
      ],
    });

    // The browser draws the page the CLI reads back.
    const drawn = page.locator('[data-block-id]');
    await expect(drawn).toHaveText([
      'Plan',
      'Agent note.',
      'Second step. Now.',
      'First step.',
      'Third step.',
      /Task.*State.*Owner.*Model.*done.*Menus.*open.*Review/,
    ]);
    // A batch of the person's that the page could not get through (#6220) shows its notice.
    await expect(page.getByRole('status').filter({ hasText: 'not saved' })).toHaveCount(0);

    // A long cell typed at full speed, then Esc and a reload at once: the page holds it all, and
    // nothing typed on the way is offered back, neither part of this cell nor the keys the Enter
    // above moved to the new block (#6795).
    const long = ` ${'abcdefgh'.repeat(18)}`;
    // The row's first column is its header cell: Owner is the second data cell.
    await work.locator('tbody tr').first().locator('td').nth(1).click();
    await editor.press(textEnd);
    await page.keyboard.type(long);
    await editor.press('Escape');
    await page.addInitScript(() => {
      window.addEventListener('colab:block-drafts-offered', () => {
        (window as Window & { offered?: boolean }).offered = true;
      });
    });
    await page.reload();
    await expect(work.locator('tbody tr').first()).toContainText(long.trim(), { timeout: 30_000 });
    await page.waitForFunction(() => (window as Window & { offered?: boolean }).offered);
    await expect(page.getByText(blockWords.blockEdit.restored)).toHaveCount(0);
    await expect
      .poll(() => Object.values(table().rows[0]!).some((cell) => cell.trim() === long.trim()))
      .toBe(true);
  });
});

// #6005 image step: an agent attaches a file and inserts an image naming it; the browser draws it
// through the page's authorized read; a delete keeps the file, so undo draws it again.
test('an attached image draws on a page of blocks and comes back on undo', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-image');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId, path: pagePath } = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Images',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    run(world, colab, [
      'block',
      'insert',
      pageId,
      '--type',
      'paragraph',
      '--text',
      'The sketch follows.',
      '--json',
    ]);
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'structured-image-'));
    // The serve reaches the page's object channel once a browser has opened it.
    const page = await browser.context.newPage();
    await page.goto(new URL(pagePath, `${door.address}/`).href);
    await expect(page.getByText('The sketch follows.')).toBeVisible({ timeout: 30_000 });
    try {
      // A 2x2 PNG.
      const file = path.join(out, 'sketch.png');
      fs.writeFileSync(
        file,
        Buffer.from(
          'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEklEQVR4nGP4z8DwnwEJMOAQBACsjQf5o4qoqgAAAABJRU5ErkJggg==',
          'base64',
        ),
      );
      const attached = JSON.parse(
        run(world, colab, ['attachment', 'attach', pageId, file, '--json']),
      ) as { attachment: { attachmentId: string } };
      const reference = `colab-attachment:${attached.attachment.attachmentId}`;
      const image = (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            pageId,
            '--type',
            'image',
            '--props',
            JSON.stringify({ images: [{ src: reference, alt: 'Sketch' }], layout: 'single' }),
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;

      const block = page.locator(`[data-block-id="${image}"]`);
      const drawn = block.getByRole('img', { name: 'Sketch' });
      await expect(drawn).toBeVisible({ timeout: 30_000 });
      await expect(drawn).toHaveAttribute('src', /^blob:/);
      const url = (await drawn.getAttribute('src'))!;
      const decodes = () =>
        page.evaluate(async (src) => {
          const image = new Image();
          image.src = src;
          return image.decode().then(
            () => true,
            () => false,
          );
        }, url);
      expect(await decodes()).toBe(true);
      // An agent's insert draws the block without selecting it.
      expect(await block.getAttribute('aria-label')).toBe('image');
      await expect
        .poll(() => drawn.evaluate((node) => (node as HTMLImageElement).naturalWidth))
        .toBe(2);

      // Delete from the block menu, then Undo: the file stayed on the page, so it draws again.
      await block.hover();
      await page.getByRole('button', { name: 'Block actions' }).click();
      await page
        .getByRole('menu', { name: 'Block actions' })
        .getByRole('menuitem', { name: /Delete/ })
        .click();
      await expect(block).toHaveCount(0);
      const listed = () =>
        (
          JSON.parse(run(world, colab, ['block', 'ls', pageId, '--all', '--json'])) as {
            blocks: { id: string; deleted?: unknown }[];
          }
        ).blocks.find((entry) => entry.id === image);
      await expect.poll(() => listed()?.deleted !== undefined, { timeout: 30_000 }).toBe(true);
      // The deleted block still keeps the file: the serve reads it out, verified.
      const kept = JSON.parse(
        run(world, colab, [
          'attachment',
          'read',
          pageId,
          attached.attachment.attachmentId,
          '--output',
          out,
          '--json',
        ]),
      ) as { path: string };
      expect(fs.readFileSync(kept.path)).toEqual(fs.readFileSync(file));
      await page.getByRole('button', { name: 'Undo' }).click();
      await expect(drawn).toHaveAttribute('src', url, { timeout: 30_000 });
      await expect.poll(() => listed()?.deleted, { timeout: 30_000 }).toBeUndefined();
      revokeMachine(world, browser);
      await expect(page.locator('.tmt-ui-notice')).toContainText(text.failurePairingRemoved, {
        timeout: 90_000,
      });
      await expect(drawn).toHaveCount(0);
      expect(await decodes()).toBe(false);
      await page.close();
    } finally {
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

// #6202: a person drops an image and pastes a text file onto a page of blocks; each uploads, and
// one batch inserts its block and lists the file, so the CLI reads both back byte for byte. A
// delete in the browser keeps the file listed, so Undo draws the card again.
test('a dropped image and a pasted file upload, list and come back on undo', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-files');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId, path: pagePath } = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Files',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const anchor = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          pageId,
          '--type',
          'paragraph',
          '--text',
          'Files follow.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'structured-files-'));
    const page = await browser.context.newPage();
    await page.goto(new URL(pagePath, `${door.address}/`).href);
    await expect(page.getByText('Files follow.')).toBeVisible({ timeout: 30_000 });
    try {
      // A 2x2 PNG, and a text file whose name claims an image: its bytes decide it is a file card.
      const png = Buffer.from(
        'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEklEQVR4nGP4z8DwnwEJMOAQBACsjQf5o4qoqgAAAABJRU5ErkJggg==',
        'base64',
      );
      const notes = Buffer.from('Ship the stack.\n');
      const add = (how: 'drop' | 'paste', name: string, bytes: Buffer, type: string) =>
        page.evaluate(
          ({ how, name, data, type, anchor }) => {
            const transfer = new DataTransfer();
            const raw = Uint8Array.from(atob(data), (char) => char.charCodeAt(0));
            transfer.items.add(new File([raw], name, { type }));
            const block = document.querySelector(`[data-block-id="${anchor}"]`)!;
            const target =
              how === 'paste' ? (block.querySelector('[contenteditable="true"]') ?? block) : block;
            target.dispatchEvent(
              how === 'paste'
                ? new ClipboardEvent('paste', {
                    clipboardData: transfer,
                    bubbles: true,
                    cancelable: true,
                  })
                : new DragEvent('drop', {
                    dataTransfer: transfer,
                    bubbles: true,
                    cancelable: true,
                  }),
            );
          },
          { how, name, data: bytes.toString('base64'), type, anchor },
        );
      type Listed = {
        id: string;
        type: string;
        props: Record<string, unknown>;
        deleted?: unknown;
      };
      const listed = () =>
        (
          JSON.parse(run(world, colab, ['block', 'ls', pageId, '--all', '--json'])) as {
            blocks: Listed[];
          }
        ).blocks;
      const reference = (block: Listed) =>
        String(
          (block.props.images as { src: string }[] | undefined)?.[0]?.src ??
            (block.props.files as { href: string }[])[0]!.href,
        ).slice('colab-attachment:'.length);
      const readBack = (block: Listed) =>
        fs.readFileSync(
          (
            JSON.parse(
              run(world, colab, [
                'attachment',
                'read',
                pageId,
                reference(block),
                '--output',
                out,
                '--json',
              ]),
            ) as { path: string }
          ).path,
        );

      await add('drop', 'sketch.png', png, 'image/png');
      const image = page.locator('[data-block-id]').getByRole('img', { name: 'sketch.png' });
      try {
        await expect(image).toBeVisible({ timeout: 30_000 });
      } catch (error) {
        // #6274: say which stage the drop stopped at (ignored, tile drawn, upload failed, batch
        // not listed), bounded to one line, then fail as before.
        const diagnostic = await page
          .locator('[data-block-file-failure]')
          .first()
          .getAttribute('data-block-file-failure', { timeout: 500 })
          .catch(() => null);
        if (diagnostic)
          await test.info().attach('colab-block-file-failure', {
            body: diagnostic,
            contentType: 'application/json',
          });
        const view = await page.evaluate((anchor) => {
          const block = document.querySelector(`[data-block-id="${anchor}"]`);
          return {
            anchorFound: !!block,
            anchorReadonly: !!block?.hasAttribute('data-readonly'),
            tiles: document.querySelectorAll('.tmt-block-image-placeholder').length,
            failedTiles: document.querySelectorAll('.tmt-block-image-failed').length,
            images: document.querySelectorAll('[data-block-id] img').length,
          };
        }, anchor);
        const blocks = listed().map((block) => ({
          type: block.type,
          images: (block.props.images as unknown[] | undefined)?.length ?? 0,
          files: (block.props.files as unknown[] | undefined)?.length ?? 0,
          deleted: !!block.deleted,
        }));
        console.log(`#6274 drop diagnostics ${JSON.stringify({ view, blocks }).slice(0, 2000)}`);
        throw error;
      }
      await expect.poll(() => image.evaluate((n) => (n as HTMLImageElement).naturalWidth)).toBe(2);
      await page.getByText('Files follow.').click();
      await add('paste', 'notes.png', notes, 'image/png');
      const card = page.locator('.tmt-block-file');
      await expect(card).toContainText('notes.png', { timeout: 30_000 });
      await expect(card.locator('.tmt-block-file-size')).toHaveText('16 B');

      // The serve holds both blocks, each naming a file the page lists, with the same bytes.
      await expect
        .poll(() => listed().filter((block) => block.type === 'image').length, { timeout: 30_000 })
        .toBe(2);
      const blocks = listed();
      const files = blocks.filter((block) => block.type === 'image');
      const drawnImage = files.find((block) => Array.isArray(block.props.images))!;
      const fileCard = files.find((block) => block.props.variant === 'file')!;
      expect(readBack(drawnImage)).toEqual(png);
      expect(readBack(fileCard)).toEqual(notes);
      // Its bytes, not its name, made it a text file card.
      expect((fileCard.props.files as { type: string }[])[0]!.type).toBe('text/plain');
      // The paste went after the focused paragraph; the drop after the paragraph it landed on.
      expect(blocks.filter((block) => !block.deleted).map((block) => block.id)).toEqual([
        anchor,
        fileCard.id,
        drawnImage.id,
      ]);

      // Download asks the page's confirmation bar, then saves the file through the authorized read.
      await card.getByRole('button', { name: 'Download notes.png' }).click();
      const bar = page.getByRole('dialog', { name: 'Download attachment' });
      await expect(bar).toContainText('notes.png');
      const pending = page.waitForEvent('download');
      await bar.getByRole('button', { name: 'Download' }).click();
      const saved = await pending;
      expect(saved.suggestedFilename()).toBe('notes.png');
      expect(fs.readFileSync((await saved.path())!)).toEqual(notes);

      // Delete the card from the block menu, then Undo: the file stayed listed, so it draws again.
      const cardBlock = page.locator(`[data-block-id="${fileCard.id}"]`);
      await cardBlock.hover();
      await cardBlock.getByRole('button', { name: 'Block actions' }).click();
      await page
        .getByRole('menu', { name: 'Block actions' })
        .getByRole('menuitem', { name: /Delete/ })
        .click();
      await expect(cardBlock).toHaveCount(0);
      const state = () => listed().find((block) => block.id === fileCard.id)?.deleted;
      await expect.poll(() => state() !== undefined, { timeout: 30_000 }).toBe(true);
      expect(readBack(fileCard)).toEqual(notes);
      await page.getByRole('button', { name: 'Undo' }).click();
      await expect(card).toContainText('notes.png', { timeout: 30_000 });
      await expect.poll(state, { timeout: 30_000 }).toBeUndefined();
      await page.close();
    } finally {
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

// #6208: the @ picker opens another of the owner's pages and marks its block with the page; the serve
// admits the `<pageId>/<blockId>` value. Activating it reaches the offscreen block through the
// normal owner shell (#6749), and history keeps each entry's actual scroll position.
test('@ marks a block on another page and opens it in the viewport', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-at-pages');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const create = (title: string) =>
      JSON.parse(
        run(world, colab, [
          'page',
          'create',
          '--title',
          title,
          '--structured',
          '--json',
          '--no-open',
        ]),
      ) as { pageId: string; path: string };
    const insert = (pageId: string, type: string, text: string) =>
      (
        JSON.parse(
          run(world, colab, ['block', 'insert', pageId, '--type', type, '--text', text, '--json']),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
    const spacer = 'The following content stays below the fold. '.repeat(200);
    const other = create('Release checklist');
    insert(other.pageId, 'heading', 'Overview');
    insert(other.pageId, 'paragraph', spacer);
    insert(other.pageId, 'heading', 'Release steps');
    const tag = insert(other.pageId, 'todo', 'Tag the release');
    insert(other.pageId, 'paragraph', spacer);
    insert(other.pageId, 'heading', 'Follow-up');
    const here = create('Plan');
    insert(here.pageId, 'paragraph', spacer);
    const paragraph = insert(here.pageId, 'paragraph', 'See');
    const page = await browser.context.newPage();
    await page.goto(new URL(here.path, `${door.address}/`).href);
    await expect(page.getByText('See', { exact: true })).toBeVisible({ timeout: 30_000 });
    await page.getByText('See', { exact: true }).click();
    const editor = page.locator(`[data-block-id="${paragraph}"] [contenteditable="true"]`);
    await editor.press(textEnd);
    await editor.pressSequentially(' @rel', { delay: 20 });
    const menu = page.getByRole('listbox', { name: '@ mention' });
    await menu.getByRole('option', { name: 'Release checklist' }).click({ timeout: 30_000 });
    await menu.getByRole('option', { name: 'To-do: Tag the release' }).click({
      timeout: 30_000,
    });
    await expect(menu).toHaveCount(0);
    // The serve holds the mark with the other page's ID, and the HTML export names that page.
    const value = `${other.pageId}/${tag}`;
    await expect
      .poll(
        () =>
          (
            JSON.parse(run(world, colab, ['block', 'get', here.pageId, paragraph, '--json'])) as {
              block: { text?: { marks?: { mark: string; value?: string }[] } };
            }
          ).block.text?.marks?.find((mark) => mark.mark === 'block')?.value,
        { timeout: 30_000 },
      )
      .toBe(value);
    const hereUrl = new URL(here.path, door.origin).href;
    const otherUrl = new URL(other.path, door.origin).href;
    const target = page.locator(`[data-block-id="${tag}"]`);
    const mention = page.locator(`[data-block-id="${paragraph}"]`).getByRole('link');
    const direct = JSON.parse(
      run(world, colab, ['open', other.pageId, '--block', tag, '--json']),
    ) as { link: string };
    const scroll = () => page.evaluate(() => window.scrollY);
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(otherUrl);
      await expect(target).toContainText('Tag the release');
      await expect(target).not.toBeInViewport();
      await page.goto(direct.link);
      await expect(target).toBeInViewport();
      const directTop = (await target.boundingBox())!.y;
      await page.goto(hereUrl);
      await expect(mention).toContainText('Tag the release');
      // The router records the document's scroll event before it snapshots a history entry.
      const sourceScroll = await mention.evaluate(async (link) => {
        const before = window.scrollY;
        await new Promise<void>((resolve) => {
          const onScroll = () => resolve();
          document.addEventListener('scroll', onScroll, { once: true });
          link.scrollIntoView({ block: 'center', behavior: 'instant' });
          if (window.scrollY === before) {
            document.removeEventListener('scroll', onScroll);
            resolve();
          }
        });
        return window.scrollY;
      });
      const sourceUrl = page.url();
      expect(sourceScroll).toBeGreaterThan(0);
      if (width === 1440) await mention.click();
      else {
        await mention.focus();
        await expect(mention).toBeFocused();
        await page.keyboard.press('Enter');
      }
      const destination = new URL(pageAddress(other), door.origin);
      destination.searchParams.set('anchor', `block-${tag}`);
      await expect(page).toHaveURL(destination.href);
      await expect(target).toContainText('Tag the release');
      await expect(target, `mention destination at ${width}px`).toBeInViewport();
      // Both paths land at the same block, including after the rail has mounted.
      await expect
        .poll(async () => Math.abs((await target.boundingBox())!.y - directTop))
        .toBeLessThanOrEqual(1);
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      if (width === 390)
        await expect(outline.locator('.page-outline-toggle')).toContainText('Release steps');
      else {
        // A wide page's outline is the strip beside the always-collapsed side menu (#6997); its
        // floated list marks the section the mention landed in.
        await outline.locator('.page-outline-strip').hover();
        await expect(outline.getByRole('button', { name: /Release steps/ })).toHaveAttribute(
          'aria-current',
          'location',
        );
        await page.mouse.move(width / 2, 450);
      }

      const landing = await scroll();
      const destinationScroll = await page.evaluate(async () => {
        const scrolled = new Promise<void>((resolve) =>
          document.addEventListener('scroll', () => resolve(), { once: true }),
        );
        window.scrollBy({ top: 160, behavior: 'instant' });
        await scrolled;
        return window.scrollY;
      });
      expect(destinationScroll).toBeGreaterThan(landing);
      await page.goBack();
      await expect(page).toHaveURL(sourceUrl);
      await expect.poll(scroll).toBe(sourceScroll);
      await page.goForward();
      await expect(page).toHaveURL(destination.href);
      await expect.poll(scroll).toBe(destinationScroll);
    }
    await page.close();
  });
});

for (const pageStore of [false, true])
  test(`blocks that were cut and pasted back are kept by the page with their settings (#9057)${on(pageStore)}`, async () => {
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const owner = await pairBrowser(world, 'cut-paste');
        await owner.context.grantPermissions(['clipboard-read', 'clipboard-write']);
        world.linkExtensions();
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const created = cli('page', 'create', '--title', 'Cut and paste', '--no-open') as {
          pageId: string;
          path: string;
        };
        const wanted = [
          { type: 'paragraph', text: 'Before.', props: {} },
          {
            type: 'todo',
            text: 'Notes',
            props: { checked: true, due: '2026-12-30', assignee: 'ann' },
          },
          { type: 'heading', text: 'A topic', props: { level: 2, topic: true } },
          { type: 'quote', text: 'Somebody said this.', props: {} },
          { type: 'code', text: 'tmt ls', props: { language: 'sh', filename: 'try.sh' } },
          { type: 'callout', text: 'Waiting.', props: { tone: 'waiting', heading: 'Blocked' } },
        ];
        const file = path.join(world.root, 'cut-paste.json');
        fs.writeFileSync(file, JSON.stringify(wanted.map((one) => ({ op: 'insert', ...one }))));
        cli('block', 'batch', created.pageId, '--file', file);
        const listed = () =>
          (
            cli('block', 'ls', created.pageId) as {
              blocks: {
                id: string;
                type: string;
                text: string | { s: string };
                props?: Record<string, unknown>;
              }[];
            }
          ).blocks;
        // A topic's code comes from its block's id, so a pasted topic has another one.
        const stored = () =>
          listed().map(({ type, text, props: { code: _code, ...props } = {} }) => ({
            type,
            text: typeof text === 'string' ? text : text.s,
            props,
          }));
        expect(stored()).toEqual(wanted);
        const ids = () => listed().map(({ id }) => id);
        const before = ids();

        const page = await owner.context.newPage();
        const address = new URL(created.path, `${door.address}/`).href;
        await page.goto(address);
        const blocks = page.locator('[data-slot="block"]');
        await blocks.nth(1).click();
        for (let n = 0; n < 4; n++) await page.keyboard.press('Shift+ArrowDown');
        await expect(page.locator('[data-block-id][data-chosen]')).toHaveCount(5);
        await page.keyboard.press('ControlOrMeta+x');
        await expect.poll(stored).toEqual(wanted.slice(0, 1));
        await page.keyboard.press('ControlOrMeta+v');
        await expect.poll(stored).toEqual(wanted);
        expect(ids()).not.toEqual(before);
        await page.keyboard.press('ControlOrMeta+z');
        await expect.poll(stored).toEqual(wanted.slice(0, 1));
        await page.keyboard.press('ControlOrMeta+z');
        await expect.poll(ids).toEqual(before);
        expect(stored()).toEqual(wanted);

        // Undo of a paste takes the caret's paragraph away, and Redo needs no click (#9162).
        await blocks.first().click();
        await page.keyboard.press(textEnd);
        await page.keyboard.press('ControlOrMeta+v');
        // The first pasted text goes on in the caret's paragraph.
        const twice = wanted.length + 4;
        await expect.poll(() => stored().length).toBe(twice);
        await page.keyboard.press('ControlOrMeta+z');
        await expect.poll(ids).toEqual(before);
        await page.keyboard.press('ControlOrMeta+Shift+z');
        await expect.poll(() => stored().length).toBe(twice);
      },
      undefined,
      { pageStore },
    );
  });
