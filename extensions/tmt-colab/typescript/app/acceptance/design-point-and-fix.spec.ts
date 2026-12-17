// Point-and-fix on a design-system page (#5866): a person comments on an example with @agent, the
// agent patches that example through the CLI, and the open Design page re-renders it live; Chat
// works on the same page.
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test, type Locator, type Page, type WebSocket } from '@playwright/test';
import { capturePath } from '../e2e/captures.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import {
  annotationInput,
  composeChat,
  createPage,
  freePort,
  run,
  sendChat,
} from './harness/ask.js';
import { withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

/** A new design system's creation, as its dialog reports it (#7240). Creating copies the template's
 * pages and then publishes the first version; the dialog's status line names each step, says "Still
 * creating" after 60 s with no step, and an alert names a refusal. This waits while the steps
 * advance, and fails at once in the dialog's own words on a stall or a refusal, never on a fixed
 * budget shorter than a slow runner's creation. */
/** What sits above a title that is not at its rest position (#7293): each ancestor's top margin
 * and padding, and the heights of its earlier visible siblings, so a CI log names the element. */
function titleChain(title: Locator) {
  return title.evaluate((node) => {
    const chain: string[] = [];
    for (
      let at: Element | null = node;
      at && !at.matches('.tmt-ui-shell-main');
      at = at.parentElement
    ) {
      const style = getComputedStyle(at);
      const earlier = [...(at.parentElement?.children ?? [])]
        .slice(0, [...(at.parentElement?.children ?? [])].indexOf(at))
        .filter((sibling) => sibling.getBoundingClientRect().height > 0)
        .map(
          (sibling) =>
            `${sibling.tagName.toLowerCase()}.${sibling.className}=${sibling.getBoundingClientRect().height}`,
        );
      chain.push(
        `${at.tagName.toLowerCase()}.${at.className} y=${at.getBoundingClientRect().y} mt=${style.marginTop} pt=${style.paddingTop}${earlier.length ? ` after [${earlier.join(', ')}]` : ''}`,
      );
    }
    return chain.join(' < ');
  });
}

async function awaitCreation(dialog: Locator, limit: number) {
  const started = Date.now();
  let step = '';
  const state = async () => {
    if ((await dialog.count()) === 0) return 'closed';
    const refusal = (await dialog.getByRole('alert').allTextContents()).join(' ');
    if (refusal) return `refused: ${refusal}`;
    step = (await dialog.getByRole('status').allTextContents()).join(' ') || step;
    return step.startsWith('Still creating') ? `stalled: ${step}` : 'creating';
  };
  let last = 'creating';
  await expect
    .poll(async () => (last = await state()), { timeout: limit, intervals: [250] })
    .not.toBe('creating');
  // The CI log keeps how long creation took on that runner and where it ended (#7240).
  console.log(
    `design system creation: ${last} after ${Date.now() - started} ms (last step: ${step || 'none'})`,
  );
  expect(last, 'the New design system dialog').toBe('closed');
}

test('an @agent comment on a design-system example becomes a live patch of that example', async () => {
  test.setTimeout(360_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('sample-1');
    const browser = await pairBrowser(world, 'sample-lead', { talk: true });
    // A serve without `page.new` makes a new system's root under an existing page and detaches it.
    createPage(world, 'sample-lead notes', '<h1>Notes</h1>');
    const page = await browser.context.newPage();
    // Open page connections (Colab sync sockets), as the door sees them.
    const sync = new Set<WebSocket>();
    // Page connections opened so far: each is one page read (a component compile opens each page).
    let syncOpened = 0;
    page.on('websocket', (socket) => {
      if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
      syncOpened++;
      sync.add(socket);
      socket.on('close', () => sync.delete(socket));
    });
    // Held list reads in flight across this browser's tabs (#6162), counted from the first request.
    // A closed tab never reports its last request finished, so each tab counts its own.
    const inFlight = new Map<number, number>();
    const detached = new Map<number, number>();
    let measuringEdit = false;
    // Held list reads answered so far, across tabs: one answers after each change to the list.
    let heldAnswers = 0;
    const held = {
      by: new Set<number>(),
      get now() {
        return [...inFlight.values()].reduce((sum, count) => sum + count, 0);
      },
    };
    const watch = (tab: number, target: typeof page) => {
      target.on('framedetached', () => {
        if (measuringEdit) detached.set(tab, (detached.get(tab) ?? 0) + 1);
      });
      const isHeld = (url: string) =>
        /\/api\/pages\/after\/[0-9a-f]{64}$/.test(new URL(url).pathname);
      target.on('request', (request) => {
        if (!isHeld(request.url())) return;
        inFlight.set(tab, (inFlight.get(tab) ?? 0) + 1);
        held.by.add(tab);
      });
      const done = (request: { url(): string }) => {
        if (!isHeld(request.url())) return;
        inFlight.set(tab, (inFlight.get(tab) ?? 1) - 1);
        heldAnswers++;
      };
      target.on('requestfinished', done);
      target.on('requestfailed', done);
    };
    watch(0, page);
    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.goto(`${door.origin}/design/`);
    await page.locator('.tmt-ui-shell-open:visible').click();
    await page
      .locator('.tmt-ui-rail-current-menu')
      .getByRole('button', { name: 'New design system', exact: true })
      .click();
    const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
    await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Brio');
    await dialog.getByRole('textbox', { name: 'Tag prefix', exact: true }).fill('brio');
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    await awaitCreation(dialog, 120_000);
    const created = Date.now();
    // The dialog closes once Design has listed and opened the new system (#7952); its overview, not
    // the tmt GUI overview the dialog covered (which has a Button card too), holds the card.
    await expect(page).toHaveURL(/\/design\/systems\/[0-9a-f-]+$/, { timeout: 60_000 });
    // The system opens at its overview (#7113): its Button card opens the page.
    const frame = page.locator('.design-workspace iframe').first().contentFrame();
    await frame.getByRole('link', { name: 'Button', exact: true }).click();
    const opened = Date.now();
    await expect(page).toHaveURL(/\/design\/systems\/[0-9a-f-]+\/[0-9a-f-]+$/);
    const pageId = page.url().split('/').pop()!;
    const example = frame.locator('[data-ds-example="button:secondary"]');
    const draft = example.getByRole('button', { name: 'Draft', exact: true });
    // A new system's tree comes from the owner list and its page reuses the docs the system page
    // just compiled from, so the first draft draws within the default wait (#6177).
    await expect(draft).toBeVisible();
    // The measurement #6177 reports: from the dialog closing to the first Draft, and the part
    // after the system page drew and its component link was followed.
    console.log(
      `first draft ${Date.now() - created} ms after creation (${Date.now() - opened} ms after opening the page)`,
    );
    await expect(draft).not.toHaveAttribute('data-variant', 'outline');

    // The open page follows its system's draft (#6162). A new system has far more component pages
    // than the door's 16 tunnels, yet the page holds two connections: its own and its system's root.
    // Component changes come from the live page list, never a connection per component.
    await expect.poll(() => sync.size, { timeout: 30_000 }).toBe(2);
    // A CLI edit to a component page no browser has open recompiles the draft the page follows.
    const card = page.getByRole('link', { name: 'Card brio-card', exact: true });
    const cardId = (await card.getAttribute('href'))!.split('/').pop()!;
    run(world, world.binaries.colab, [
      'page',
      'patch',
      cardId,
      '--find',
      '"css": "',
      '--replace',
      '"css": ".zz-live-6162{outline:0}',
      '--json',
    ]);
    await expect
      .poll(
        () =>
          frame
            .locator('style')
            .evaluateAll((nodes) =>
              nodes.some((node) => node.textContent?.includes('.zz-live-6162')),
            ),
        { timeout: 30_000 },
      )
      .toBe(true);
    expect(sync.size).toBe(2);

    // A membership change elsewhere in the space (a new page) moves every page's revision but no
    // component's content revision: the follow reads no component page for it (#6179). The next
    // component edit then reads only that page and the root.
    const answered = heldAnswers;
    const connectionsBefore = syncOpened;
    const membershipAt = Date.now();
    createPage(world, 'sample-lead elsewhere', '<h1>Elsewhere</h1>');
    await expect.poll(() => heldAnswers, { timeout: 30_000 }).toBeGreaterThan(answered);
    run(world, world.binaries.colab, [
      'page',
      'patch',
      cardId,
      '--find',
      '"css": "',
      '--replace',
      '"css": ".zz-live-6179{outline:0}',
      '--json',
    ]);
    const editAt = Date.now();
    await expect
      .poll(
        () =>
          frame
            .locator('style')
            .evaluateAll((nodes) =>
              nodes.some((node) => node.textContent?.includes('.zz-live-6179')),
            ),
        { timeout: 30_000 },
      )
      .toBe(true);
    // The measurement #6179 reports.
    console.log(
      `after a membership change the follow drew a component edit ${Date.now() - editAt} ms after it (${Date.now() - membershipAt} ms after the change), opening ${syncOpened - connectionsBefore} page connections`,
    );
    expect(syncOpened - connectionsBefore).toBeLessThanOrEqual(2);
    await expect.poll(() => sync.size, { timeout: 30_000 }).toBe(2);

    // Selection mode, then a click anywhere in the example quotes the whole example.
    await frame.locator('h1').click();
    await page.keyboard.press('c');
    await draft.click();
    const popover = page.getByRole('dialog', { name: 'Annotate selection' });
    await expect(popover).toContainText('button:secondary');
    const input = await annotationInput(popover, agent.name);
    await input.fill(`@${agent.name} Make this the outline variant.`);
    await input.press('Enter');
    await expect.poll(() => agent.received().length).toBe(1);
    const asked = String(agent.received()[0]!.message);
    expect(asked).toContain('button:secondary');
    expect(asked).toContain('Make this the outline variant.');

    // The agent finds the example by its root and patches its live markup and snippet together.
    const read = JSON.parse(
      run(world, world.binaries.colab, [
        'page',
        'read',
        pageId,
        '--grep',
        'data-ds-example="button:secondary"',
        '--context',
        '6',
        '--json',
      ]),
    ) as unknown;
    const strings = (value: unknown): string[] =>
      typeof value === 'string'
        ? [value]
        : value && typeof value === 'object'
          ? Object.values(value).flatMap(strings)
          : [];
    expect(strings(read).join('\n')).toContain('variant="secondary">Draft</brio-button>');
    run(world, world.binaries.colab, [
      'page',
      'patch',
      pageId,
      '--find',
      '<brio-button variant="secondary">Draft</brio-button>',
      '--replace',
      '<brio-button variant="outline">Draft</brio-button>',
      '--find',
      '&lt;brio-button variant=&quot;secondary&quot;&gt;Draft',
      '--replace',
      '&lt;brio-button variant=&quot;outline&quot;&gt;Draft',
      '--json',
    ]);
    // The patched page is also one of its system's components: the draft recompiles once the edit
    // settles and the frame draws again, so this waits past the in-place update.
    await expect(draft).toHaveAttribute('data-variant', 'outline', { timeout: 20_000 });
    await expect(example.locator('pre')).toContainText(
      '<brio-button variant="outline">Draft</brio-button>',
    );

    // Chat with @agent on the same Design page.
    await page.keyboard.press('Escape');
    const composed = await composeChat(page, agent, 'Which examples use the outline variant?');
    await sendChat(page, composed);
    expect(composed.delivered()).toContain('Which examples use the outline variant?');

    // Five tabs follow the draft. Browsers allow six HTTP/1.1 connections per host across tabs, so
    // one tab holds the list read for the whole browser and the others hear it (#6162).
    const tabs = [page];
    for (let tab = 1; tab < 5; tab++) {
      const next = await browser.context.newPage();
      await next.setViewportSize({ width: 1440, height: 1000 });
      watch(tab, next);
      await next.goto(page.url());
      await expect(
        next
          .locator('.design-workspace iframe')
          .first()
          .contentFrame()
          .locator('[data-ds-example]')
          .first(),
      ).toBeVisible({ timeout: 60_000 });
      // The source's example exists even when the initial frame still has a draft-unavailable
      // notice. Begin measuring only after the actual component from the prior edit is drawn.
      await expect(
        next
          .locator('.design-workspace iframe')
          .first()
          .contentFrame()
          .locator('[data-ds-example="button:secondary"]')
          .getByRole('button', { name: 'Draft', exact: true }),
      ).toHaveAttribute('data-variant', 'outline', { timeout: 60_000 });
      tabs.push(next);
    }
    // Settled: one held read in flight for the five tabs.
    await expect.poll(() => held.now, { timeout: 30_000 }).toBe(1);
    held.by.clear();
    // A CLI edit to an unopened component page reaches every tab through that one read.
    measuringEdit = true;
    run(world, world.binaries.colab, [
      'page',
      'patch',
      cardId,
      '--find',
      '.zz-live-6162{outline:0}',
      '--replace',
      '.zz-live-6162b{outline:0}',
      '--json',
    ]);
    const patched = Date.now();
    const drawTimes: number[] = [];
    await Promise.all(
      tabs.map(async (tab, index) => {
        try {
          await expect
            .poll(
              async () => {
                try {
                  return await tab
                    .locator('.design-workspace iframe')
                    .first()
                    .contentFrame()
                    .locator('style')
                    .evaluateAll((nodes) =>
                      nodes.some((node) => node.textContent?.includes('.zz-live-6162b')),
                    );
                } catch (error) {
                  // A draft refresh replaces the frame; inspect its replacement on the next poll.
                  if (error instanceof Error && /frame was detached/i.test(error.message))
                    return false;
                  throw error;
                }
              },
              { timeout: 30_000, intervals: [50, 100, 200] },
            )
            .toBe(true);
        } catch (error) {
          // Which tab missed the edit, and which tabs held the list meanwhile.
          console.log(
            `tab ${index} of ${tabs.length} did not draw the CLI edit; held reads by tab: ${[...held.by].join(',')}; in flight: ${JSON.stringify([...inFlight])}`,
          );
          throw error;
        }
        drawTimes[index] = Date.now() - patched;
        console.log(`tab ${index} drew the CLI edit ${drawTimes[index]} ms after it`);
      }),
    );
    measuringEdit = false;
    console.log(
      `frame detach count per tab: ${tabs.map((_, tab) => detached.get(tab) ?? 0).join(' / ')}`,
    );
    // One tab issued every held read meanwhile (a request's finished event can trail the next
    // request, so the in-flight count is read only when settled).
    expect(held.by.size).toBe(1);
    await expect.poll(() => held.now, { timeout: 30_000 }).toBe(1);
    const holder = [...held.by][0]!;
    // The holder may still be catching up on an earlier code change, which requires a remount;
    // peers must apply this CSS-only edit without replacing their frames.
    expect(tabs.flatMap((_, tab) => (tab === holder ? [] : [detached.get(tab) ?? 0]))).toEqual([
      0, 0, 0, 0,
    ]);
    // The holding tab closes: another tab takes the read over.
    await tabs[holder]!.close();
    inFlight.delete(holder);
    held.by.clear();
    await expect.poll(() => held.by.size, { timeout: 30_000 }).toBe(1);
    expect(held.by.has(holder)).toBe(false);
    await expect.poll(() => held.now, { timeout: 30_000 }).toBe(1);
  });
});

test('hosted Colab, Digest and Design share the hosted content start below the pill (#7220, #7113)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'design-content-alignment');
    const colab = JSON.parse(
      run(world, world.binaries.colab, [
        'page',
        'create',
        '--title',
        'Colab content reference',
        '--no-open',
        '--json',
      ]),
    ) as { pageId: string; path: string };
    run(world, world.binaries.colab, [
      'block',
      'insert',
      colab.pageId,
      '--type',
      'paragraph',
      '--text',
      'Private geometry reference.',
      '--json',
    ]);
    const page = await owner.context.newPage();
    const go = (path: string) => page.goto(new URL(path, door.origin).href);
    await page.setViewportSize({ width: 1440, height: 900 });
    await go('/design/');
    await expect(page.locator('.design-workspace')).toBeVisible();
    await page.locator('.tmt-ui-shell-bar:visible .tmt-ui-shell-open').click();
    await page
      .locator('.tmt-ui-rail-current-menu')
      .getByRole('button', { name: 'New design system', exact: true })
      .click();
    const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
    await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Brio');
    await dialog.getByRole('textbox', { name: 'Tag prefix', exact: true }).fill('brio');
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    await awaitCreation(dialog, 150_000);
    await expect(page).toHaveURL(/\/design\/systems\//, { timeout: 60_000 });
    const userSystem = new URL(page.url()).pathname;

    const routes = [
      {
        name: 'remote',
        path: '/remote/overview',
        heading: page.getByRole('heading', { level: 2, name: 'Remote', exact: true }),
      },
      { name: 'colab', path: colab.path, heading: page.locator('.page-mobile-title h1') },
      {
        name: 'all-pages',
        path: '/colab/work/list',
        heading: page.getByRole('heading', { level: 1, name: 'Work', exact: true }),
      },
      ...(['Pages only', 'To-dos only'] as const).map((mode) => ({
        name: mode === 'Pages only' ? 'work' : 'to-dos',
        path: `/colab/?view=${mode === 'Pages only' ? 'pages' : 'todos'}`,
        heading: page.getByRole('heading', { level: 1, name: 'Work', exact: true }),
        mode,
      })),
      {
        name: 'digest',
        path: '/digest/',
        heading: page.getByRole('heading', { level: 1, name: 'Digest', exact: true }),
      },
      {
        name: 'gui',
        path: '/design/ds/gui',
        heading: page.locator('.design-system-head').filter({
          has: page.getByRole('heading', { level: 2, name: 'tmt GUI', exact: true }),
        }),
      },
      {
        name: 'tui',
        path: '/design/ds/tui',
        heading: page.getByRole('heading', {
          level: 1,
          name: 'TMT TUI design system',
          exact: true,
        }),
      },
      {
        name: 'user',
        path: userSystem,
        heading: page.locator('.design-system-head').filter({
          has: page.getByRole('heading', { level: 2, name: 'Brio', exact: true }),
        }),
      },
    ];

    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      const barHeight = width === 1440 ? 62 : 56;
      for (const theme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        for (const route of routes) {
          await test.step(`${route.name} ${width} ${theme}`, async () => {
            await go(route.path);
            await expect(route.heading).toHaveCount(1, { timeout: 15_000 });
            await expect(route.heading).toBeVisible();
            if ('mode' in route && route.mode) {
              const view = route.mode === 'Pages only' ? 'pages' : 'todos';
              await expect(page).toHaveURL(new RegExp(`[?&]view=${view}(?:&|$)`));
            }
            await route.heading.evaluate(() => document.fonts.ready.then(() => undefined));
            const bar = page.locator('.tmt-ui-shell-bar:visible');
            await expect(bar.locator('.tmt-ui-shell-open')).toBeVisible();
            await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
            expect(await bar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe(
              'none',
            );
            // The scrollport still starts under the bar; the resting content uses the shell offset.
            const main = page.locator('.tmt-ui-shell-main');
            const content = await main.boundingBox();
            const heading = await route.heading.boundingBox();
            const pill = await bar.locator('.tmt-ui-shell-open').boundingBox();
            const headTop = width === 1440 ? pill!.y + pill!.height + 24 : barHeight;
            expect(content?.y).toBe(0);
            expect(await main.evaluate((node) => getComputedStyle(node).paddingBlockStart)).toBe(
              `${headTop}px`,
            );
            const sharedWork = ['all-pages', 'work', 'to-dos'].includes(route.name);
            // All Work tabs use the former catalog title's exact centered offset on phones.
            const restY = headTop + (width === 390 && sharedWork ? 0.59375 : 0);
            if (width === 1440) {
              expect(headTop).toBe(71);
              await expect(page.locator('[data-shell-head-row]:visible')).toHaveCSS(
                'padding-inline-start',
                '0px',
              );
              if (route.name === 'gui' || route.name === 'user')
                await expect(page.locator('.design-page-tree')).toHaveCount(0);
            }
            if (heading?.y !== restY)
              console.log(
                `#7293 ${route.name} ${width} ${theme}: ${await titleChain(route.heading)}`,
              );
            expect(heading?.y).toBe(restY);
            if (width === 390) {
              // Keep the same reading widths as the original routes, with the Pages/Menu
              // affordance occupying only the top line.
              if (route.name === 'gui' || route.name === 'user') {
                // The overview's column is the window less its 16px gutters.
                expect((await page.locator('.design-system-main').boundingBox())?.width).toBe(390);
                expect(heading?.width).toBe(358);
              } else if (route.name === 'tui') {
                expect((await page.locator('.docs-article').boundingBox())?.width).toBe(358);
              }
            }
            if (route.name === 'user') {
              // A space system's version and actions sit in its head row, at the row's end.
              const controls = page.locator('.design-system-head');
              await expect(
                controls.getByRole('button', { name: /^Shown version: Draft$/ }),
              ).toBeVisible();
              await expect(
                controls.getByRole('link', { name: 'Open in Work', exact: true }),
              ).toBeVisible();
              await expect(controls.getByRole('button', { name: /^Publish / })).toBeVisible();
              const actions = await controls.locator('.design-header-actions').boundingBox();
              expect(actions).not.toBeNull();
              expect(actions!.x + actions!.width).toBe(heading!.x + heading!.width);
              expect(actions!.y).toBeGreaterThanOrEqual(heading!.y);
              expect(actions!.y + actions!.height).toBeLessThanOrEqual(
                heading!.y + heading!.height,
              );
            }
            if (process.env.COLAB_CAPTURE_DIR) {
              await page.screenshot({
                path: capturePath(`7220-${route.name}-${width}-${theme}.png`),
                animations: 'disabled',
              });
            }
          });
        }
      }
    }
  });
});

test('every remaining hosted route starts below the pill, and a centred notice keeps its offset (#7305)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'head-row-routes');
    const create = (title: string, extra: string[] = []) =>
      JSON.parse(
        run(world, world.binaries.colab, [
          'page',
          'create',
          '--title',
          title,
          '--no-open',
          '--json',
          ...extra,
        ]),
      ) as { pageId: string; path: string };
    const block = create('Block reference');
    // A long title wraps in its head row instead of running under the page tools.
    const long = create(
      'A long page title that wraps onto a second line before it could run under the page tools',
    );
    const htmlFile = join(world.root, 'html-reference.html');
    writeFileSync(htmlFile, '<p>An HTML page.</p>');
    const html = create('HTML reference', [
      '--html',
      '--reason',
      'An HTML page beside the block page in the head-row check',
      '--layout',
      'column',
      '--file',
      htmlFile,
    ]);
    // The Team dashboard draws its own head row, with its own column and gutter.
    const dashboard = JSON.parse(
      run(world, world.binaries.colab, [
        'dashboard',
        'create',
        '--title',
        'Team reference',
        '--json',
      ]),
    ) as { pageId: string; path: string };
    const page = await owner.context.newPage();
    const go = (path: string) => page.goto(new URL(path, door.origin).href);
    const title = page.locator('.page-mobile-title h1');
    const heading = (name: string, level = 2) =>
      page.getByRole('heading', { level, name, exact: true });
    // A head's other lines: the page's meta line, or the machine and access lines of a Remote
    // section. They share the head row's start.
    // The meta line's first item's content: the line itself starts one hidden dot early (#7305).
    const meta = page.locator(
      '.page-mobile-title .page-meta-line > .page-meta-item:first-child > .page-meta-separator + *',
    );
    const identity = page.locator('#remote-section-identity');
    const routes: {
      name: string;
      path: string;
      first: Locator;
      lines?: Locator;
      /** The body under the head, which keeps the column's start. */
      body?: Locator;
    }[] = [
      { name: 'block', path: block.path, first: title, lines: meta },
      { name: 'long', path: long.path, first: title, lines: meta },
      { name: 'html', path: html.path, first: title, lines: meta },
      // The bar no longer names these pages, so their own title is the page's h1.
      { name: 'settings', path: '/colab/settings', first: heading('Settings', 1) },
      { name: 'templates', path: '/colab/templates', first: heading('Templates', 1) },
      {
        name: 'dashboard',
        path: dashboard.path,
        first: heading('Team reference', 1),
        body: page.locator('.shell-page > :not([data-shell-head-row])').first(),
      },
      // The TUI docs: the article's title is the head row, past the docs nav (#7305).
      {
        name: 'tui',
        path: '/design/ds/tui',
        first: heading('TMT TUI design system', 1),
        body: page.locator('.docs-article > .docs-lead'),
      },
      { name: 'my-remotes', path: '/remote/', first: heading('My Remotes') },
      { name: 'members', path: '/remote/members', first: heading('People'), lines: identity },
      {
        name: 'my-devices',
        path: '/remote/my-devices',
        first: heading('My devices'),
        lines: identity,
      },
      {
        name: 'remote-settings',
        path: '/remote/settings',
        first: heading('Settings'),
        lines: identity,
      },
      {
        name: 'tmt-settings',
        path: '/settings/',
        first: page.getByRole('navigation', { name: 'TMT settings', exact: true }),
      },
    ];
    for (const width of [1440, 901, 390]) {
      await page.setViewportSize({ width, height: 900 });
      const phone = width <= 900;
      const barHeight = phone ? 56 : 62;
      for (const route of routes)
        await test.step(`${route.name} ${width}`, async () => {
          await go(route.path);
          await expect(route.first).toBeVisible({ timeout: 15_000 });
          await route.first.evaluate(() => document.fonts.ready.then(() => undefined));
          // The title block eases its start in as the page's columns settle: measure at rest.
          await page.evaluate(() =>
            Promise.all(
              document
                .getAnimations()
                .filter((animation) => animation instanceof CSSTransition)
                .map((animation) => animation.finished.catch(() => undefined)),
            ).then(() => undefined),
          );
          const pill = (await page
            .locator('.tmt-ui-shell-bar:visible .tmt-ui-shell-open')
            .boundingBox())!;
          const row = page.locator('[data-shell-head-row]:visible');
          await expect(row).toHaveCount(1);
          await expect(row).toContainText((await route.first.textContent())!.trim().slice(0, 12));
          const box = (await row.boundingBox())!;
          const first = (await route.first.boundingBox())!;
          expect(box.y).toBe(phone ? barHeight : pill.y + pill.height + 24);
          if (!phone) expect(box.y).toBe(71);
          await expect(row).toHaveCSS('padding-inline-start', '0px');
          const start = box.x;
          if (route.body) {
            const column = (await route.body.boundingBox())!.x;
            expect(start, `${route.name} ${width}: head and body start`).toBe(column);
          }
          // The head's lines share one start, the row's content start.
          if (route.lines) {
            // Within a layout pixel: the two boxes round their subpixel starts apart.
            const lineStart = (await route.lines.boundingBox())!.x;
            expect(
              Math.abs(lineStart - start),
              `${route.name} ${width}: ${lineStart} vs ${start}`,
            ).toBeLessThanOrEqual(1);
          }
          // The bar names nothing beside the pill: the page names itself in its row.
          await expect(
            page.locator('.tmt-ui-shell-bar:visible .tmt-ui-topbar-title-current:visible'),
          ).toHaveCount(0);
          if (route.name === 'long' && !phone) {
            const tools = (await page
              .getByRole('group', { name: 'Page tools', exact: true })
              .boundingBox())!;
            expect(first.height).toBeGreaterThan(60);
            expect(first.x + first.width).toBeLessThanOrEqual(tools.x);
          }
        });
      await test.step(`blocked ${width}`, async () => {
        // A centred notice is not a page head: it says so, and clears the pill by centring.
        await go('/colab/blocked');
        const notice = page.locator('[data-shell-head-none]');
        await expect(notice).toHaveCount(1);
        await expect(page.locator('[data-shell-head-row]:visible')).toHaveCount(0);
        const pill = (await page
          .locator('.tmt-ui-shell-bar:visible .tmt-ui-shell-open')
          .boundingBox())!;
        const card = (await notice.locator('> .tmt-ui-notice').boundingBox())!;
        // Centred in the page at the notice's measure, its top margin below the bar: 11vh within
        // 44-104px on a wide screen, 48px on a phone.
        expect(card.width).toBe(phone ? width - 40 : Math.min(680, width - 48));
        expect(Math.abs(card.x - (width - card.width) / 2)).toBeLessThanOrEqual(0.5);
        expect(card.y).toBe(barHeight + (phone ? 48 : Math.min(104, Math.max(44, 900 * 0.11))));
        expect(card.y).toBeGreaterThan(pill.y + pill.height);
      });
    }
    await test.step('views with no head row keep the bar offset', async () => {
      // A view with no head row of its own keeps the bar's offset: a Design system the space
      // doesn't hold, and the
      // Colab list while it loads. The paired space opens on its first page list read, so the
      // list's hold starts after it; it comes last, so no later step loads after a held read.
      const views: {
        name: string;
        path: string;
        state: (tab: Page) => Locator;
        hold?: string;
        /** Requests that pass before the hold starts. */
        pass?: number;
        fresh?: boolean;
      }[] = [
        {
          name: 'design',
          path: '/design/systems/00000000-0000-4000-8000-000000000000',
          state: (tab) =>
            tab.getByRole('alert').filter({ hasText: 'not in the space’s Design trees' }),
        },
        {
          name: 'list',
          path: '/colab/work/list',
          state: (tab) => tab.getByLabel('Loading pages', { exact: true }),
          hold: '**/x/colab/api/pages',
          pass: 1,
        },
      ];
      for (const { name, path, state, hold, pass = 0, fresh } of views) {
        const tab = fresh ? await owner.context.newPage() : page;
        await tab.setViewportSize({ width: 1440, height: 900 });
        let release = () => {};
        if (hold) {
          const held = new Promise<void>((resolve) => (release = resolve));
          let seen = 0;
          await tab.route(hold, async (route) => {
            if (++seen <= pass) return route.continue();
            await held;
            await route.continue().catch(() => undefined);
          });
        }
        await tab.goto(new URL(path, door.origin).href);
        await expect(state(tab), name).toBeVisible({ timeout: 15_000 });
        await expect(tab.locator('[data-shell-head-row]:visible'), name).toHaveCount(0);
        await expect(tab.locator('[data-shell-head-none]'), name).toHaveCount(1);
        const bar = (await tab.locator('.tmt-ui-shell-bar:visible').boundingBox())!;
        await expect(tab.locator('.tmt-ui-shell-main'), name).toHaveCSS(
          'padding-block-start',
          `${bar.height}px`,
        );
        release();
        if (hold) await tab.unroute(hold);
        if (fresh) await tab.close();
      }
    });
  });
});

function createStructuredScrollPage(world: AcceptanceWorld, title: string) {
  return JSON.parse(
    run(world, world.binaries.colab, ['page', 'create', '--title', title, '--no-open', '--json']),
  ) as { pageId: string; path: string };
}

function seedWorkScrollCatalog(world: AcceptanceWorld): number {
  const count = 28;
  for (let i = 1; i <= count; i++) {
    const entry = createStructuredScrollPage(world, 'Private catalog page ' + i);
    run(world, world.binaries.colab, [
      'block',
      'insert',
      entry.pageId,
      '--type',
      'todo',
      '--text',
      'Review the release checklist for page ' + i,
      '--props',
      JSON.stringify({ assignee: 'Release reviewer' }),
      '--json',
    ]);
  }
  return count;
}

test('hosted routes scroll behind the floating pill without clipping or blocking content (#7242)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'shared-shell-scroll');
    const colab = createStructuredScrollPage(
      world,
      'A long Colab page heading that must leave room beside the pill',
    );
    run(
      world,
      world.binaries.colab,
      ['block', 'batch', colab.pageId, '--file', '-', '--json'],
      JSON.stringify(
        Array.from({ length: 30 }, (_, i) => ({
          op: 'insert',
          type: 'paragraph',
          text: `Private scroll row ${i + 1}`,
          id: `60000000-0000-4000-8000-${String(i + 1).padStart(12, '0')}`,
        })),
      ),
    );
    const catalogSize = seedWorkScrollCatalog(world);

    const page = await owner.context.newPage();
    const shellMain = page.locator('.tmt-ui-shell-main');
    const bar = page.locator('.tmt-ui-shell-bar:visible');
    const pill = bar.locator('.tmt-ui-shell-open');
    const routes = [
      { name: 'colab', path: colab.path, ready: page.locator('.page-mobile-title h1') },
      {
        name: 'work-landing',
        path: '/colab/',
        inner: '.work-frame',
        ready: page
          .locator('[data-work-home]')
          .getByRole('heading', { level: 1, name: 'Work', exact: true }),
      },
      {
        name: 'all-pages',
        path: '/colab/work/list',
        ready: page.getByRole('heading', { level: 1, name: 'Work', exact: true }),
        inner: '.work-frame',
      },
      ...(['Pages only', 'To-dos only'] as const).map((mode) => ({
        name: mode === 'Pages only' ? 'work' : 'to-dos',
        path: `/colab/?view=${mode === 'Pages only' ? 'pages' : 'todos'}`,
        ready: page.getByRole('heading', { level: 1, name: 'Work', exact: true }),
        mode,
        inner: '.work-frame',
      })),
      {
        name: 'design-gui',
        path: '/design/ds/gui',
        ready: page.getByRole('heading', { level: 2, name: 'tmt GUI', exact: true }),
        inner: '.design-workspace',
      },
      {
        name: 'design-tui',
        path: '/design/ds/tui',
        ready: page.getByRole('heading', {
          level: 1,
          name: 'TMT TUI design system',
          exact: true,
        }),
        inner: '.design-workspace',
      },
      {
        name: 'digest',
        path: '/digest/',
        ready: page.getByRole('heading', { level: 1, name: 'Digest', exact: true }),
      },
      { name: 'remote', path: '/remote/overview', ready: page.locator('#remote-overview-head h2') },
      {
        name: 'settings',
        path: '/settings#general',
        ready: page.getByRole('heading', { name: 'Appearance', exact: true }),
      },
    ];

    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        for (const route of routes) {
          await test.step(`${route.name} ${width} ${theme}`, async () => {
            await page.goto(new URL(route.path, door.origin).href);
            await expect(route.ready).toBeVisible({ timeout: 15_000 });
            if ('mode' in route && route.mode) {
              const view = route.mode === 'Pages only' ? 'pages' : 'todos';
              await expect(page).toHaveURL(new RegExp(`[?&]view=${view}(?:&|$)`));
            }
            const workRows =
              route.name === 'work'
                ? page.locator('.work-home-page-row').filter({ hasText: 'Private catalog page' })
                : route.name === 'to-dos'
                  ? page.locator('.work-home-todo')
                  : undefined;
            if (workRows) {
              if (route.name === 'work') {
                const expanded = page.locator(
                  '.work-home-page-group .work-home-more[aria-expanded="false"]',
                );
                await expect(expanded).toHaveCount(1);
                await expanded.click();
                await expect(
                  page.locator('.work-home-page-group .work-home-more[aria-expanded="true"]'),
                ).toBeVisible();
              }
              await expect(workRows).toHaveCount(catalogSize);
              await page.locator('.work-frame').evaluate((node) => node.scrollTo(0, 0));
            }
            await route.ready.evaluate(() => document.fonts.ready.then(() => undefined));
            await expect(pill).toBeVisible();
            // The main area starts under the bar and reserves no band of its own (#7113).
            expect((await shellMain.boundingBox())?.y).toBe(0);
            const inner = 'inner' in route ? route.inner : undefined;
            if (inner) expect((await page.locator(inner).boundingBox())?.y).toBe(0);
            const pillBox = (await pill.boundingBox())!;
            const barBox = (await bar.boundingBox())!;
            const shellTop =
              width === 1440 ? pillBox.y + pillBox.height + 24 : barBox.y + barBox.height;
            if (width === 1440) {
              await expect(shellMain).toHaveCSS('padding-block-start', `${shellTop}px`);
              await expect(shellMain).toHaveCSS('padding-block-start', '71px');
              if (route.name === 'all-pages') {
                const catalog = page.locator('.home[data-page-list] > .colab-catalog-head');
                await expect(catalog).toBeVisible();
                expect((await catalog.boundingBox())!.y - pillBox.y - pillBox.height).toBe(24);
              }
            }
            const workTop =
              route.name === 'work-landing' ? shellTop + (width === 390 ? 0.59375 : 0) : undefined;
            if (workTop !== undefined) {
              const workHeading = (await route.ready.boundingBox())!;
              expect(workHeading.y).toBe(workTop);
              expect(workHeading.y).toBeGreaterThanOrEqual(pillBox.y + pillBox.height);
              expect(
                await route.ready.evaluate((heading) => {
                  const box = heading.getBoundingClientRect();
                  return heading.contains(
                    document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2),
                  );
                }),
              ).toBe(true);
            }
            const capture = async (state: 'rest' | 'scrolled') => {
              if (!process.env.COLAB_CAPTURE_DIR) return;
              await page.screenshot({
                path: capturePath(`7242-${route.name}-${width}-${theme}-${state}.png`),
                animations: 'disabled',
              });
            };
            await capture('rest');

            const crossingRow = workRows?.nth(5);
            const scroll = crossingRow
              ? await crossingRow.evaluate((row) =>
                  Math.round(
                    row.getBoundingClientRect().top + row.closest('.work-frame')!.scrollTop - 8,
                  ),
                )
              : route.name === 'all-pages'
                ? 520
                : 240;
            await shellMain.evaluate(
              (main, { inner, populated, scroll }) => {
                const scroller = inner ? main.querySelector(inner)! : document.scrollingElement!;
                if (populated && scroller.scrollHeight - scroller.clientHeight < scroll) {
                  throw new Error(
                    'Populated List, Work and To-dos must scroll without fixture padding',
                  );
                }
                if (scroller.scrollHeight - scroller.clientHeight < scroll) {
                  // Empty private routes still exercise their real scroller. Trailing room
                  // cannot be the hit target at the top of the viewport.
                  const tail = document.createElement('div');
                  tail.dataset.geometryTail = '';
                  tail.style.minBlockSize = '100vh';
                  (inner ? scroller : main).append(tail);
                }
                scroller.scrollTo(0, scroll);
              },
              { inner, populated: route.name === 'all-pages' || !!crossingRow, scroll },
            );
            const compact = page.locator('.page-list-controls');
            if (route.name === 'all-pages') {
              await expect(page.locator('.home[data-page-list]')).toHaveAttribute(
                'data-compact',
                '',
              );
              expect((await compact.boundingBox())?.y).toBe((await pill.boundingBox())?.y);
              const search = await compact.locator('.page-list-search').boundingBox();
              const capsule = await pill.boundingBox();
              expect(search!.x).toBeGreaterThanOrEqual(capsule!.x + capsule!.width);
              const paint = await compact.evaluate((row) => {
                const box = row.getBoundingClientRect();
                const paper = getComputedStyle(row, '::before');
                const rule = getComputedStyle(row, '::after');
                const catalog = row
                  .closest('.home')!
                  .querySelector('.colab-catalog-head')!
                  .getBoundingClientRect();
                return {
                  paper: paper.backgroundColor,
                  canvas: getComputedStyle(row.closest('.tmt-ui-shell')!).backgroundColor,
                  top: box.top + Number.parseFloat(paper.top),
                  ruleLeft: box.left + Number.parseFloat(rule.left),
                  ruleRight: box.right - Number.parseFloat(rule.right),
                  columnLeft: catalog.left,
                  columnRight: catalog.right,
                };
              });
              expect(paint.paper).toBe(paint.canvas);
              expect(paint.paper).not.toBe('rgba(0, 0, 0, 0)');
              expect(paint.top).toBe(0);
              // CSSOM rounds the pseudo-element's inset when serializing it. Compare exact
              // Chromium layout units (1/64 CSS px), the precision of the actual column rect.
              const layoutUnit = (px: number) => Math.round(px * 64);
              expect(layoutUnit(paint.ruleLeft)).toBe(layoutUnit(paint.columnLeft));
              expect(layoutUnit(paint.ruleRight)).toBe(layoutUnit(paint.columnRight));
            }
            if (crossingRow) {
              await expect
                .poll(() =>
                  crossingRow.evaluate((row) => {
                    const { top, bottom } = row.getBoundingClientRect();
                    return top < 20 && bottom > 20;
                  }),
                )
                .toBe(true);
            }

            await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
            await expect
              .poll(() =>
                pill.evaluate((button, selector) => {
                  const main = document.querySelector('.tmt-ui-shell-main')!;
                  const content = selector ? main.querySelector(selector)! : main;
                  const scroller = selector ? content : document.scrollingElement!;
                  const x = button.getBoundingClientRect().right + 40;
                  const hit = document.elementFromPoint(x, 20);
                  return {
                    xInViewport: x < innerWidth,
                    scroll: scroller.scrollTop,
                    hitsContent:
                      !!hit && content.contains(hit) && !hit.closest('[data-geometry-tail]'),
                    shellHit: !!hit?.closest('.tmt-ui-shell-bar'),
                  };
                }, inner),
              )
              .toEqual({ xInViewport: true, scroll, hitsContent: true, shellHit: false });
            if (workTop !== undefined) {
              const scrolledPill = (await pill.boundingBox())!;
              expect(
                await route.ready.evaluate((heading, pillTop) => {
                  const workHeading = heading.getBoundingClientRect();
                  return { top: workHeading.y, abovePill: workHeading.bottom <= pillTop };
                }, scrolledPill.y),
              ).toEqual({
                top: workTop - scroll,
                abovePill: true,
              });
            }
            await capture('scrolled');
            if (route.name === 'colab') {
              const title = pill.locator('.tmt-ui-shell-pill-title');
              await expect(title).toHaveAttribute(
                'title',
                'A long Colab page heading that must leave room beside the pill',
              );
              await title.hover();
              expect(await title.evaluate((node) => node.matches(':hover'))).toBe(true);
              await title.click();
              await expect(pill).toHaveAttribute('aria-expanded', 'true');
              await page.keyboard.press('Escape');
              await expect(pill).toHaveAttribute('aria-expanded', 'false');
            }
          });
        }
      }
    }
  });
});

test('Work tabs scroll from the keyboard and restore their exact position on browser Back', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'work-keyboard-scroll');
    seedWorkScrollCatalog(world);
    const page = await owner.context.newPage();
    const shellMain = page.locator('.tmt-ui-shell-main');
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const frame = shellMain.locator('.work-frame');
    const scrollTop = () => frame.evaluate((node) => node.scrollTop);
    const workTabs = [
      { path: '/colab/' },
      { path: '/colab/work/list', link: '[data-page-id] .tmt-ui-list-title a' },
      { path: '/colab/?view=todos', link: '.work-home-todo' },
    ];
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 460 });
      for (const tab of workTabs) {
        const url = new URL(tab.path, door.origin).href;
        const openView = async () => {
          await page.goto(url);
          await expect(frame.getByRole('heading', { name: 'Work', exact: true })).toBeVisible();
          await expect
            .poll(() => frame.evaluate((node) => node.scrollHeight - node.clientHeight))
            .toBeGreaterThan(48);
          expect(await scrollTop()).toBe(0);
          await expect(frame).not.toBeFocused();
        };
        const pressAndSettle = async (key: string) => {
          await frame.evaluate((node) => {
            node.removeAttribute('data-test-scroll-ended');
            node.addEventListener(
              'scrollend',
              () => node.setAttribute('data-test-scroll-ended', ''),
              {
                once: true,
              },
            );
          });
          await page.keyboard.press(key);
          await expect(frame, key).toHaveAttribute('data-test-scroll-ended', '');
          return scrollTop();
        };
        await test.step('Work keyboard scrolling: ' + tab.path + ' at ' + width, async () => {
          const offsets: Record<string, number> = {};
          for (const key of ['PageDown', 'Space', 'ArrowDown']) {
            await openView();
            offsets[key] = await pressAndSettle(key);
            expect(offsets[key], key).toBeGreaterThan(0);
            if (key === 'PageDown') {
              await expect(frame).toBeFocused();
              await expect(frame).toHaveCSS('outline-style', 'none');
              const search = frame.getByRole('button', { name: 'Search pages', exact: true });
              const idleBorder = await search.evaluate(
                (node) => getComputedStyle(node).borderTopColor,
              );
              await page.keyboard.press('Tab');
              await expect(search).toBeFocused();
              await expect(search).not.toHaveCSS('border-top-color', idleBorder);
              await expect
                .poll(() =>
                  search.evaluate((node) => {
                    const style = getComputedStyle(node);
                    return (
                      node.matches(':focus-visible') &&
                      style.borderTopStyle === 'solid' &&
                      parseFloat(style.borderTopWidth) > 0 &&
                      style.borderTopColor === style.outlineColor
                    );
                  }),
                )
                .toBe(true);
            }
          }
          await openView();
          const beforeUp = await pressAndSettle('PageDown');
          expect(beforeUp).toBeGreaterThan(offsets.ArrowDown);
          const afterUp = await pressAndSettle('ArrowUp');
          console.log(
            'Work keyboard ' + JSON.stringify({ width, tab: tab.path, offsets, beforeUp, afterUp }),
          );
          expect(afterUp).toBeLessThan(beforeUp);
          expect(beforeUp - afterUp).toBe(offsets.ArrowDown);
          expect(await page.evaluate(() => window.scrollY)).toBe(0);
        });

        await test.step('Work browser Back: ' + tab.path + ' at ' + width, async () => {
          const link = tab.link
            ? frame.locator(tab.link).nth(3)
            : frame
                .getByRole('region', { name: 'Recently updated', exact: true })
                .getByRole('listitem')
                .last()
                .getByRole('link');
          await link.evaluate((node) => node.scrollIntoView({ block: 'center' }));
          const hit = () =>
            link.evaluate((node) => {
              const box = node.getBoundingClientRect();
              const x = box.left + box.width / 2;
              const y = box.top + box.height / 2;
              return node.contains(document.elementFromPoint(x, y)) ? { x, y } : null;
            });
          await expect.poll(hit).not.toBeNull();
          const point = (await hit())!;
          const before = await scrollTop();
          expect(before).toBeGreaterThan(0);
          await page.mouse.click(point.x, point.y);
          await expect(shellMain.locator('.page-mobile-title h1')).toBeVisible();
          await page.goBack();
          await expect(page).toHaveURL(url);
          await expect.poll(scrollTop).toBe(before);
          console.log(
            'Work Back ' +
              JSON.stringify({ width, tab: tab.path, before, restored: await scrollTop() }),
          );
        });
      }
    }
  });
});
