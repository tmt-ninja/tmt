// Where every hosted route starts and scrolls under the floating pill, through the real door.
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { capturePath } from '../e2e/captures.js';
import { pairBrowser, startDoor, type PairedBrowser } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { awaitCreation } from './harness/design-system.js';
import { withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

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

// Check the resting geometry before any expansion or scrolling. The populated routes
// reuse this visit for #7242, including Remote's separate readiness check.
async function expectContentStart(
  page: Page,
  name: string,
  headingNode: Locator,
  width: number,
  theme: 'light' | 'dark',
) {
  await expect(headingNode).toHaveCount(1, { timeout: 15_000 });
  await expect(headingNode).toBeVisible();
  await headingNode.evaluate(() => document.fonts.ready.then(() => undefined));
  const bar = page.locator('.tmt-ui-shell-bar:visible');
  await expect(bar.locator('.tmt-ui-shell-open')).toBeVisible();
  await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  expect(await bar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe('none');
  // The scrollport still starts under the bar; the resting content uses the shell offset.
  const main = page.locator('.tmt-ui-shell-main');
  const content = await main.boundingBox();
  const heading = await headingNode.boundingBox();
  const pill = await bar.locator('.tmt-ui-shell-open').boundingBox();
  const headTop = width === 1440 ? pill!.y + pill!.height + 24 : 56;
  expect(content?.y).toBe(0);
  expect(await main.evaluate((node) => getComputedStyle(node).paddingBlockStart)).toBe(
    `${headTop}px`,
  );
  const sharedWork = ['all-pages', 'work', 'to-dos'].includes(name);
  // All Work tabs use the former catalog title's exact centered offset on phones.
  const restY = headTop + (width === 390 && sharedWork ? 0.59375 : 0);
  if (width === 1440) {
    expect(headTop).toBe(71);
    await expect(page.locator('[data-shell-head-row]:visible')).toHaveCSS(
      'padding-inline-start',
      '0px',
    );
    if (name === 'gui' || name === 'user')
      await expect(page.locator('.design-page-tree')).toHaveCount(0);
  }
  if (heading?.y !== restY)
    console.log(`#7293 ${name} ${width} ${theme}: ${await titleChain(headingNode)}`);
  expect(heading?.y).toBe(restY);
  if (width === 390) {
    // Keep the same reading widths as the original routes, with the Pages/Menu
    // affordance occupying only the top line.
    if (name === 'gui' || name === 'user') {
      // The overview's column is the window less its 16px gutters.
      expect((await page.locator('.design-system-main').boundingBox())?.width).toBe(390);
      expect(heading?.width).toBe(358);
    } else if (name === 'tui') {
      expect((await page.locator('.docs-article').boundingBox())?.width).toBe(358);
    }
  }
  if (name === 'user') {
    // A space system's version and actions sit in its head row, at the row's end.
    const controls = page.locator('.design-system-head');
    await expect(controls.getByRole('button', { name: /^Shown version: Draft$/ })).toBeVisible();
    await expect(controls.getByRole('link', { name: 'Open in Work', exact: true })).toBeVisible();
    await expect(controls.getByRole('button', { name: /^Publish / })).toBeVisible();
    const actions = await controls.locator('.design-header-actions').boundingBox();
    expect(actions).not.toBeNull();
    expect(actions!.x + actions!.width).toBe(heading!.x + heading!.width);
    expect(actions!.y).toBeGreaterThanOrEqual(heading!.y);
    expect(actions!.y + actions!.height).toBeLessThanOrEqual(heading!.y + heading!.height);
  }
  if (process.env.COLAB_CAPTURE_DIR) {
    await page.screenshot({
      path: capturePath(`7220-${name}-${width}-${theme}.png`),
      animations: 'disabled',
    });
  }
}

test('a short Colab page and a new Design system start below the hosted pill (#7220, #7113)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'design-content-alignment');
    const colab = JSON.parse(
      run(world, world.binaries.colab, [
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
      { name: 'colab', path: colab.path, heading: page.locator('.page-mobile-title h1') },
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
      for (const theme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        for (const route of routes) {
          await test.step(`${route.name} ${width} ${theme}`, async () => {
            await go(route.path);
            await expectContentStart(page, route.name, route.heading, width, theme);
          });
        }
      }
    }
  });
});

/** A paired browser and how many signed calls its pages made; the pairing itself opened one Session. */
async function pairCounted(world: AcceptanceWorld, name: string) {
  const browser = await pairBrowser(world, name);
  let calls = 1;
  browser.context.on('request', (request) => {
    if (request.method() === 'POST' && /\/(append|subscribe|ack)$/.test(request.url())) calls += 1;
  });
  return { browser, calls: () => calls };
}

test('every remaining hosted route starts below the pill, and a centred notice keeps its offset (#7305)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    // About 40 page loads: one browser would spend the 120 signed calls that a device has in a
    // minute (#9063), so the phone width has a browser of its own.
    const desk = await pairCounted(world, 'head-row-routes');
    const hand = await pairCounted(world, 'head-row-phone');
    const create = (title: string, extra: string[] = []) =>
      JSON.parse(
        run(world, world.binaries.colab, [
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
    const views = async (browser: PairedBrowser) => {
      const page = await browser.context.newPage();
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
        { name: 'settings', path: '/page/settings', first: heading('Settings', 1) },
        { name: 'templates', path: '/page/templates', first: heading('Templates', 1) },
        {
          name: 'dashboard',
          path: dashboard.path,
          first: heading('Team reference', 1),
          // Its loading state has the same title and another body, which the read replaces (#8563).
          body: page.locator('.shell-page > .shell-glance'),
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
      return { page, go, routes };
    };
    const wide = await views(desk.browser);
    const narrow = await views(hand.browser);
    for (const width of [1440, 901, 390]) {
      const { page, go, routes } = width === 390 ? narrow : wide;
      await page.setViewportSize({ width, height: 900 });
      const phone = width <= 900;
      const barHeight = phone ? 56 : 62;
      for (const route of routes)
        await test.step(`${route.name} ${width}`, async () => {
          await go(route.path);
          await expect(route.first).toBeVisible({ timeout: 15_000 });
          if (route.body) await expect(route.body).toBeVisible();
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
        await go('/page/blocked');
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
    await test.step('pending Work has its final head row and missing Design keeps the bar offset', async () => {
      // The paired space opens on its first page list read, so the
      // list's hold starts after it; it comes last, so no later step loads after a held read.
      const { page } = wide;
      const waiting: {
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
          path: '/page/work/list',
          state: (tab) => tab.getByLabel('Loading pages', { exact: true }),
          hold: '**/x/colab/api/pages',
          pass: 1,
        },
      ];
      for (const { name, path, state, hold, pass = 0, fresh } of waiting) {
        const tab = fresh ? await desk.browser.context.newPage() : page;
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
        const list = name === 'list';
        await expect(tab.locator('[data-shell-head-row]:visible'), name).toHaveCount(list ? 1 : 0);
        await expect(tab.locator('[data-shell-head-none]'), name).toHaveCount(list ? 0 : 1);
        const bar = (await tab.locator('.tmt-ui-shell-bar:visible').boundingBox())!;
        await expect(tab.locator('.tmt-ui-shell-main'), name).toHaveCSS(
          'padding-block-start',
          list ? '71px' : `${bar.height}px`,
        );
        release();
        if (hold) await tab.unroute(hold);
        if (fresh) await tab.close();
      }
    });
    for (const { browser, calls } of [desk, hand]) {
      console.log(`#9063 ${browser.name}: ${calls()} signed calls of 120 a minute`);
      // Say it here, before a page is refused and only its missing content is reported.
      expect(calls(), `${browser.name} needs a second browser`).toBeLessThanOrEqual(100);
    }
  });
});

function createStructuredScrollPage(world: AcceptanceWorld, title: string) {
  return JSON.parse(
    run(world, world.binaries.colab, ['create', '--title', title, '--no-open', '--json']),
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

test('hosted routes start below the pill and scroll behind it without clipping or blocking content (#7220, #7113, #7242)', async () => {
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
    const workHeading = page.getByRole('heading', { level: 1, name: 'Work', exact: true });
    const guiHeading = page.getByRole('heading', { level: 2, name: 'tmt GUI', exact: true });
    const tuiHeading = page.getByRole('heading', {
      level: 1,
      name: 'TMT TUI design system',
      exact: true,
    });
    const digestHeading = page.getByRole('heading', { level: 1, name: 'Digest', exact: true });
    const routes = [
      { name: 'colab', path: colab.path, ready: page.locator('.page-mobile-title h1') },
      {
        name: 'work-landing',
        path: '/page/',
        inner: '.work-frame',
        ready: page
          .locator('[data-work-home]')
          .getByRole('heading', { level: 1, name: 'Work', exact: true }),
      },
      {
        name: 'all-pages',
        path: '/page/work/list',
        ready: workHeading,
        heading: workHeading,
        inner: '.work-frame',
      },
      ...(['Pages only', 'To-dos only'] as const).map((mode) => ({
        name: mode === 'Pages only' ? 'work' : 'to-dos',
        path: `/page/?view=${mode === 'Pages only' ? 'pages' : 'todos'}`,
        ready: workHeading,
        heading: workHeading,
        mode,
        inner: '.work-frame',
      })),
      {
        name: 'gui',
        path: '/design/ds/gui',
        ready: guiHeading,
        heading: page.locator('.design-system-head').filter({ has: guiHeading }),
        inner: '.design-workspace',
      },
      {
        name: 'tui',
        path: '/design/ds/tui',
        ready: tuiHeading,
        heading: tuiHeading,
        inner: '.design-workspace',
      },
      {
        name: 'digest',
        path: '/digest/',
        ready: digestHeading,
        heading: digestHeading,
      },
      {
        name: 'remote',
        path: '/remote/overview',
        // The last line above the list. A scroll before it arrives is moved down by its height.
        ready: page.locator('#remote-needs-you'),
        heading: page.getByRole('heading', { level: 2, name: 'Remote', exact: true }),
      },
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
            // The heading stands while the catalog is still read: the list is there with its rows.
            if (route.name === 'all-pages')
              await expect(
                page
                  .locator('.home[data-page-list]')
                  .getByRole('row')
                  .filter({ hasText: 'Private catalog page' })
                  .first(),
              ).toBeVisible();
            if ('heading' in route && route.heading)
              await expectContentStart(page, route.name, route.heading, width, theme);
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
                path: capturePath(
                  `7242-${route.name === 'gui' || route.name === 'tui' ? 'design-' : ''}${route.name}-${width}-${theme}-${state}.png`,
                ),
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
            // #7442: sample the boxes in the scroll call itself. A failure sample only reads
            // geometry, so it cannot reset a scroll offset that moved after layout.
            const scrollGeometry = (target?: number) =>
              shellMain.evaluate(
                (main, { inner, populated, target }) => {
                  const scroller = inner ? main.querySelector(inner)! : document.scrollingElement!;
                  if (
                    target !== undefined &&
                    scroller.scrollHeight - scroller.clientHeight < target
                  ) {
                    if (populated) {
                      throw new Error(
                        'Populated List, Work and To-dos must scroll without fixture padding',
                      );
                    }
                    // Empty private routes still exercise their real scroller. Trailing room
                    // cannot be the hit target at the top of the viewport.
                    const tail = document.createElement('div');
                    tail.dataset.geometryTail = '';
                    tail.style.minBlockSize = '100vh';
                    (inner ? scroller : main).append(tail);
                  }
                  const height = (selector: string) =>
                    main.querySelector(selector)?.getBoundingClientRect().height ?? null;
                  const sample = {
                    top: scroller.scrollTop,
                    viewport: scroller.clientHeight,
                    extent: scroller.scrollHeight,
                    main: main.getBoundingClientRect().height,
                    head: height('[data-shell-head-row]'),
                    title: height('.page-mobile-title'),
                    meta: height('.page-meta-line'),
                    blocks: height('.structured-page-stage'),
                    remoteStatus: height('#remote-needs-you'),
                    digestTabs: height('.digest-head .tmt-ui-tabs-header'),
                    digestSeats: height('.digest-seats-head'),
                  };
                  if (target !== undefined) scroller.scrollTo(0, target);
                  return sample;
                },
                { inner, populated: route.name === 'all-pages' || !!crossingRow, target },
                target === undefined ? { timeout: 1000 } : {},
              );
            const before = await scrollGeometry(scroll);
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
                  // The empty bar: the first place past the pill where nothing stands, nor the room
                  // for a finger around it (#8814).
                  const taken = [
                    ...document.querySelectorAll(
                      '.tmt-ui-shell-bar :is(.tmt-ui-document-tabs > *, .tmt-ui-topbar-title :is(button, .tmt-ui-topbar-title-current), .tmt-ui-topbar-controls :is(button, a, .page-state-chip, .page-attention))',
                    ),
                  ]
                    .map((node) => node.getBoundingClientRect())
                    .filter((box) => box.width);
                  let x = button.getBoundingClientRect().right + 40;
                  while (taken.some((box) => x > box.left - 8 && x < box.right + 8)) x += 1;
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
              .toEqual({ xInViewport: true, scroll, hitsContent: true, shellHit: false })
              .catch(async (error: unknown) => {
                const after = await scrollGeometry().catch(() => null);
                // What stands in the bar at the tested height, from left to right.
                const barTakes = await page
                  .evaluate(() => {
                    const found: string[] = [];
                    let last: Element | null = null;
                    for (let x = 0; x < innerWidth; x += 2) {
                      const hit = document.elementFromPoint(x, 20);
                      if (hit === last) continue;
                      last = hit;
                      const box = hit?.getBoundingClientRect();
                      found.push(
                        hit?.closest('.tmt-ui-shell-bar')
                          ? `${x} ${hit.tagName}.${hit.getAttribute('class')} ${box!.left}-${box!.right}`
                          : `${x} content`,
                      );
                    }
                    return found;
                  })
                  .catch(() => null);
                console.log(
                  '#7442 hosted scroll',
                  JSON.stringify({
                    view: route.name,
                    width,
                    theme,
                    scroll,
                    before,
                    after,
                    barTakes,
                  }),
                );
                throw error;
              });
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
              // Its tab names the page; a phone has the name beside its tabs button (#8814).
              const title = bar.locator(
                width === 390 ? '.tmt-ui-topbar-title-current' : '[data-document-tab]',
              );
              await expect(title).toHaveAttribute(
                'title',
                'A long Colab page heading that must leave room beside the pill',
              );
              // The page's head has the icon; the bar's room is the name's.
              await expect(bar.locator('.page-icon-bar:visible')).toHaveCount(0);
              await title.hover();
              expect(await title.evaluate((node) => node.matches(':hover'))).toBe(true);
              await pill.click();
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

/** What a page asked for since its last `clear`, and what it got: a failed run keeps no trace (#9741). */
function watchAnswers(page: Page) {
  const seen: string[] = [];
  let since = Date.now();
  const note = (what: string, url: string) =>
    // The end of the path names the operation; what is before it is the address of this pairing.
    seen.push(`${Date.now() - since} ms ${what} ${new URL(url).pathname.split('/').at(-1)}`);
  page.on('request', (request) => {
    if (request.method() === 'POST') note('asks', request.url());
  });
  page.on('response', async (response) => {
    const failed = response.status() >= 400;
    if (!failed && response.request().method() !== 'POST') return;
    note(String(response.status()), response.url());
    if (failed) seen.push((await response.text().catch(() => '')).slice(0, 200));
  });
  page.on('requestfailed', (request) =>
    note(`failed (${request.failure()?.errorText})`, request.url()),
  );
  page.on('pageerror', (error) => seen.push(error.message.slice(0, 200)));
  return {
    clear: () => {
      seen.length = 0;
      since = Date.now();
    },
    seen,
  };
}

test('Work tabs scroll from the keyboard and restore their exact position on browser Back', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'work-keyboard-scroll');
    seedWorkScrollCatalog(world);
    const page = await owner.context.newPage();
    const answers = watchAnswers(page);
    const shellMain = page.locator('.tmt-ui-shell-main');
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const frame = shellMain.locator('.work-frame');
    const scrollTop = () => frame.evaluate((node) => node.scrollTop);
    const workTabs = [
      { path: '/page/' },
      { path: '/page/work/list', link: '[data-page-id] .tmt-ui-list-title a' },
      { path: '/page/?view=todos', link: '.work-home-todo' },
    ];
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 460 });
      for (const tab of workTabs) {
        const url = new URL(tab.path, door.origin).href;
        const openView = async () => {
          answers.clear();
          await page.goto(url);
          await expect(frame.getByRole('heading', { name: 'Work', exact: true }))
            .toBeVisible()
            .catch(async (error: unknown) => {
              const shows = await page
                .locator('body')
                .innerText()
                .catch(() => null);
              console.log(
                '#9741 no Work heading',
                JSON.stringify({ path: tab.path, width, shows, answers: answers.seen }),
              );
              throw error;
            });
          // While the list loads, a frame of its own stands here and scrolls too. The list's frame
          // takes its place and starts at the top (#8938).
          await expect(frame.locator('.work-frame-tabs')).not.toHaveAttribute('inert');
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
