import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { fileURLToPath } from 'node:url';
import { mkdtempSync } from 'node:fs';
import { access, mkdir, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fittingCharacters } from './header-title.js';
import { expect, test, type Page } from '@playwright/test';
import tokens from '../../../../../design/tokens/tokens.json' with { type: 'json' };
import type { Screen } from '../test/chrome-browser.js';

const screens: Screen[] = [
  'pages',
  'archived',
  'empty',
  'page',
  'error',
  'not-found',
  'mounted-opening',
  'mounted-failed',
  'reader',
  'reader-opening',
  'reader-invalid',
  'reader-older',
  'reader-ended',
  'reader-failed',
];
const captureDirectory =
  process.env.COLAB_CHROME_CAPTURE_DIR ??
  fileURLToPath(new URL('../test-results/chrome-captures/', import.meta.url));
const run = promisify(execFile);
const nativeResponses = ['private', 'recovery', 'public-recovery', 'owner', 'css'];
// One setup serves every test of this file: they run in order on one worker (#8192).
test.describe.configure({ mode: 'default' });

let nativeDirectory: string;
let nativeFixture: ReturnType<typeof run> | undefined;

test.beforeAll(async () => {
  const executable = process.env.COLAB_CHROME_FIXTURE_EXECUTABLE;
  // The gating CI job sets this flag: there a missing fixture is a failure, never a skip.
  if (process.env.COLAB_CHROME_REQUIRED === '1')
    expect(executable, 'COLAB_CHROME_REQUIRED needs the native chrome fixture').toBeTruthy();
  test.skip(
    !executable,
    'Needs the native chrome fixture: build the socket test and set COLAB_CHROME_FIXTURE_EXECUTABLE',
  );
  if (!executable) return;
  nativeDirectory = mkdtempSync(join(tmpdir(), 'colab-chrome-'));
  const fixture = run(executable, ['--exact', 'chrome_browser_responses', '--ignored'], {
    env: { ...process.env, COLAB_CHROME_FIXTURE_DIR: nativeDirectory },
    maxBuffer: 65536,
  });
  nativeFixture = fixture;
  // The native test supplies the responses and verifies its own socket teardown before exiting.
  // Playwright bounds this hook, and afterAll reaps the child if the hook is interrupted.
  try {
    await fixture;
  } catch (error) {
    const { signalCode, exitCode } = fixture.child;
    const outcome = signalCode ? `signal ${signalCode}` : `exit code ${exitCode ?? 'unavailable'}`;
    throw new Error(`Native chrome fixture failed (${outcome})`, { cause: error });
  }
  await Promise.all(nativeResponses.map((name) => access(join(nativeDirectory, `${name}.json`))));
  await mkdir(captureDirectory, { recursive: true });
});
test.afterAll(async () => {
  if (nativeFixture) {
    const { child } = nativeFixture;
    if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
    await nativeFixture.catch(() => undefined);
  }
  if (nativeDirectory) await rm(nativeDirectory, { recursive: true, force: true });
});

async function nativeScreen(page: Page, name: 'private' | 'owner') {
  const response = JSON.parse(await readFile(`${nativeDirectory}/${name}.json`, 'utf8')) as {
    headers: Record<string, string>;
    body: string;
  };
  const css = JSON.parse(await readFile(`${nativeDirectory}/css.json`, 'utf8')) as typeof response;
  expect(response.headers['content-security-policy']).not.toContain('unsafe-inline');
  expect(css.headers['content-security-policy']).toBe(response.headers['content-security-policy']);
  await page.route('**/native-chrome/assets/chrome.css', (route) => route.fulfill(css));
  await page.route('**/native-chrome/', (route) => route.fulfill(response));
  await page.goto('/native-chrome/');
  await expect(page.locator('.guidance-card')).toBeVisible();
  if (name === 'owner') {
    await expect(page.locator('.guidance-mark')).toHaveAttribute('fill', 'none');
    await expect(page.locator('.tmt-ui-notice-mark')).toContainText('Update needed');
    await expect(page.locator('.tmt-ui-notice-heading')).toHaveText(
      'Update Work to open this page',
    );
    await expect(page.locator('.guidance-detail')).toContainText('You are signed in as Laptop.');
    await expect(page.locator('.guidance-detail')).toContainText('tmt extension upgrade colab');
    await expect(page.locator('.guidance-detail')).not.toContainText('Build the app:');
  } else {
    await expect(page.locator('.guidance-mark circle')).toBeVisible();
  }
}

async function metrics(page: Page) {
  await expect(page.locator('.tmt-ui-header:visible')).toHaveCount(1);
  return page.locator('.tmt-ui-header:visible').evaluate((header) => {
    const style = getComputedStyle(header);
    const read = (node: Element) => {
      const value = getComputedStyle(node);
      return {
        family: value.fontFamily,
        size: value.fontSize,
        weight: value.fontWeight,
        lineHeight: value.lineHeight,
      };
    };
    // The shell bar draws the page title alone, so the brand parts exist only in standalone headers.
    const brandFont = (selector: string) => {
      const node = header.querySelector(selector);
      return node ? read(node) : null;
    };
    return {
      height: header.getBoundingClientRect().height,
      padding: [style.paddingLeft],
      // The shell bar's header leaves the cluster's room on its end (it differs by screen); it can
      // only add to the token's side padding, clamp(12px, 1.4vw, 20px).
      endClears:
        parseFloat(style.paddingRight) >=
        Math.min(20, Math.max(12, window.innerWidth * 0.014)) - 0.5,
      gap: style.gap,
      background: style.backgroundColor,
      foreground: style.color,
      mark: brandFont('.tmt-ui-mark'),
      wordmark: brandFont('.tmt-ui-wordmark'),
      title: brandFont('.tmt-ui-title'),
      actions: brandFont('.tmt-ui-actions'),
    };
  });
}

/** The shared top bar's own box: one bar at the header token's height, whatever the screen. */
async function barMetrics(page: Page) {
  await expect(page.locator('.tmt-ui-topbar:visible')).toHaveCount(1);
  return page.locator('.tmt-ui-topbar:visible').evaluate((bar) => {
    const style = getComputedStyle(bar);
    return {
      height: bar.getBoundingClientRect().height,
      padding: [style.paddingLeft],
      gap: style.gap,
      background: style.backgroundColor,
      foreground: style.color,
    };
  });
}

async function containment(page: Page) {
  const result = await page.evaluate(() => {
    const nested = Array.from(document.querySelectorAll<HTMLElement>('body *'))
      .filter((node) => {
        // Home is the list viewport, including hero and controls (page-index.spec.ts owns that).
        if (!node.getClientRects().length || node.hasAttribute('data-page-list')) return false;
        const style = getComputedStyle(node);
        return /^(auto|scroll)$/.test(style.overflowY) && node.scrollHeight > node.clientHeight + 1;
      })
      .map((node) => node.className || node.tagName);
    return {
      nested,
      window: document.scrollingElement === document.documentElement,
      horizontal: document.documentElement.scrollWidth > document.documentElement.clientWidth,
    };
  });
  expect(result).toEqual({ nested: [], window: true, horizontal: false });
}

for (const width of [1440, 390, 320])
  for (const theme of ['light', 'dark'] as const) {
    test(`every screen shares chrome and window scrolling: ${width}px ${theme}`, async ({
      page,
    }) => {
      test.setTimeout(90000);
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      // Router screens render in Colab's own shell: the shared top bar (Search, the page's actions,
      // Theme, Remote) with the page's title row as content under it; reader, mounted and native
      // screens keep the standalone fixed header. Each kind shares one chrome. The shell's bar
      // reserves no background on any route (#7158).
      const references = new Map<boolean, { background?: unknown }>();
      let cardReference: unknown;
      let actionReference: unknown;
      for (const screen of [...screens, 'rust-private', 'rust-owner'] as const) {
        await test.step(screen, async () => {
          if (screen === 'rust-private' || screen === 'rust-owner') {
            await nativeScreen(page, screen === 'rust-private' ? 'private' : 'owner');
          } else {
            await page.goto('/');
            await page.evaluate(async (screen) => {
              const path = '/test/chrome-browser.tsx';
              await (await import(path)).mount(screen);
            }, screen);
            if (screen === 'archived') {
              await page.getByRole('tab', { name: /^Archived/ }).click();
            }
            if (screen === 'page' || screen === 'reader') {
              await expect(page.locator('iframe')).toHaveAttribute('data-scroll-mode', 'window');
              // The frame reports its content height asynchronously; under a loaded hosted runner
              // that took longer than the default 5 s once, so bound the wait explicitly.
              await expect
                .poll(
                  () =>
                    page
                      .locator('iframe')
                      .evaluate((frame) => frame.getBoundingClientRect().height),
                  { timeout: 15_000 },
                )
                .toBeGreaterThan(1500);
            }
          }
          const shelled =
            (await page.locator('.tmt-ui-shell-bar > .tmt-ui-topbar:visible').count()) > 0;
          const headerHeight = parseFloat(
            width <= Number.parseFloat(tokens.header['compact-max-width'])
              ? tokens.header['compact-height']
              : tokens.header.height,
          );
          const measure = () => (shelled ? barMetrics(page) : metrics(page));
          const current = await measure();
          const { title, actions, ...frame } = current as Awaited<ReturnType<typeof metrics>>;
          if (actions) {
            actionReference ??= actions;
            expect(actions, `${screen} actions`).toEqual(actionReference);
          } else if (!shelled) {
            expect(screen.startsWith('reader-')).toBe(true);
            await expect(page.locator('.tmt-ui-header:visible .tmt-ui-actions')).toHaveCount(0);
          }
          if (shelled) {
            const bar = page.locator('.tmt-ui-shell-bar:visible');
            await expect(bar).toHaveAttribute('data-flat-topbar', 'flat');
            await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
            expect(frame.background, `${screen} bar background`).toBe('rgba(0, 0, 0, 0)');
            expect(await bar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe(
              'none',
            );
          }
          if (!references.has(shelled)) references.set(shelled, frame);
          expect(frame, screen).toEqual({ ...references.get(shelled), gap: tokens.header.gap });
          expect(current.height).toBe(headerHeight);
          if (shelled) {
            // Top views of a module (Work List: pages/archived/empty) omit the top-bar crumb
            // (#7113) and keep a visually hidden h1 landmark; other screens show their bar title.
            const topView = screen === 'pages' || screen === 'archived' || screen === 'empty';
            if (topView) {
              await expect(
                page.locator('.tmt-ui-topbar:visible .tmt-ui-topbar-title-current'),
              ).toHaveCount(0);
              await expect(page.locator('.colab-catalog-title:visible')).toHaveCount(1);
            } else {
              const heading = page.locator(
                screen === 'page'
                  ? '.tmt-ui-topbar:visible .colab-topbar-label'
                  : '.tmt-ui-topbar:visible .tmt-ui-topbar-title h1',
              );
              await expect(heading).toHaveCount(1);
              await expect(heading).toHaveCSS('font-size', tokens.header['title-size']);
              await expect(page.locator('#chrome-fixture h1:visible')).toHaveCount(1);
            }
            await expect(page.locator('.colab-title-row')).toHaveCount(0);
            await expect(page.locator('.tmt-ui-topbar:visible .tmt-ui-wordmark')).toHaveCount(0);
          } else {
            expect(title?.size).toBe(tokens.header['title-size']);
            expect(frame.wordmark?.size).toBe(tokens.header['wordmark-size']);
            await expect(page.locator('.tmt-ui-header:visible')).toHaveCSS('position', 'fixed');
            await expect(page.locator('.tmt-ui-header:visible')).toHaveCSS('flex-wrap', 'nowrap');
          }
          await containment(page);
          const card = page.locator('.tmt-ui-notice:visible');
          if (await card.count()) {
            const geometry = await card.evaluate((node) => {
              const style = getComputedStyle(node);
              const title = getComputedStyle(node.querySelector('h2')!);
              return {
                width: node.getBoundingClientRect().width,
                border: style.borderWidth,
                padding: style.padding,
                font: style.font,
                title: title.font,
                background: style.backgroundColor,
                foreground: style.color,
              };
            });
            cardReference ??= geometry;
            expect(geometry, `${screen} state card`).toEqual(cardReference);
            const role =
              screen === 'rust-owner'
                ? 'waiting'
                : screen.includes('opening')
                  ? 'waiting'
                  : screen === 'reader-ended' || screen === 'rust-private'
                    ? 'muted'
                    : 'blocked';
            const color = await page.evaluate((role) => {
              const probe = document.createElement('span');
              probe.style.color =
                role === 'muted' ? 'var(--tmt-ui-color-secondary)' : `var(--tmt-ui-color-${role})`;
              document.body.append(probe);
              const value = getComputedStyle(probe).color;
              probe.remove();
              return value;
            }, role);
            // An opening card shows the busy mark; the others their state icon.
            await expect(
              card.locator(screen.includes('opening') ? '.tmt-ui-busy-mark' : 'svg.lucide').first(),
            ).toHaveCSS('color', color);
            await expect(card).toHaveCSS('box-shadow', 'none');
            await expect(card).toHaveCSS('border-top-width', '1px');
            await expect(card).toHaveCSS('border-radius', tokens.browser.metric['radius-card']);
            const stateWord =
              screen === 'rust-owner'
                ? 'Update needed'
                : screen === 'rust-private'
                  ? 'not connected'
                  : screen.includes('opening')
                    ? 'opening'
                    : screen === 'reader-ended'
                      ? 'ended'
                      : 'failed';
            await expect(card.locator('.tmt-ui-notice-mark')).toContainText(stateWord);
            await expect(card.locator('h2')).not.toBeEmpty();
            await expect(card.locator('.tmt-ui-notice-eyebrow')).not.toBeEmpty();
          }
          if (screen === 'pages') {
            const card = page.locator('.page-list-table [data-page-id]:visible').first();
            await expect(card.locator('.tmt-ui-list-title')).toHaveText('Release notes');
            await expect(card.getByRole('button', { name: /^More for/ })).toBeVisible();
            await card.getByRole('button', { name: /^More for/ }).click();
            await expect(page.getByRole('menuitem', { name: 'Copy page ID' })).toBeVisible();
            await expect(page.getByRole('menuitem', { name: 'Manage…' })).toBeVisible();
            await page.getByRole('menu').press('Escape');
            await expect(
              page
                .locator('.page-list-table [data-page-id]:visible')
                .nth(1)
                .locator('.tmt-ui-list-title'),
            ).toHaveText('Untitled page');
          }
          // Every visible icon in one read. The pointer rests on the row whose menu just closed,
          // and a hovered row swaps its lead icon for its checkbox, so the visible icons can change
          // between two reads.
          const strokes = await page.locator('svg.lucide:visible').evaluateAll((icons) =>
            icons.map((icon) => {
              const style = getComputedStyle(icon);
              return {
                round: Boolean(icon.closest('.discussion-caption-actions')),
                stroke: [style.strokeLinecap, style.strokeLinejoin, style.strokeWidth],
              };
            }),
          );
          for (const { round, stroke } of strokes)
            expect(stroke).toEqual([
              round ? 'round' : 'square',
              round ? 'round' : 'miter',
              `${tokens.header['icon-stroke']}px`,
            ]);
          await page.screenshot({
            path: `${captureDirectory}/${screen}-${width}-${theme}-top.png`,
          });
          // Short notices cannot naturally scroll. Stress their actual root/header with an
          // inert block below the notice; top captures remain the natural presentation.
          await page.evaluate(() => {
            if (document.documentElement.scrollHeight <= innerHeight + 1) {
              const probe = document.createElement('div');
              probe.setAttribute('aria-hidden', 'true');
              probe.dataset.chromeScrollProbe = 'true';
              probe.style.height = '1800px';
              // Inside the shell the probe joins the main area: the sticky bar's block is the shell.
              (
                document.querySelector('#chrome-fixture .tmt-ui-shell-main') ?? document.body
              ).append(probe);
            }
            scrollTo(0, (document.documentElement.scrollHeight - innerHeight) / 2);
          });
          await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(0);
          expect(
            (await page
              .locator(shelled ? '.tmt-ui-topbar:visible' : '.tmt-ui-header:visible')
              .boundingBox())!.y,
          ).toBe(0);
          expect(await measure()).toEqual(current);
          await containment(page);
          if (screen === 'page' || screen === 'reader') {
            await expect(page.locator('iframe')).toHaveAttribute('scrolling', 'no');
            expect(
              await page
                .frameLocator('iframe')
                .locator('html')
                .evaluate((node) => node.ownerDocument.defaultView!.scrollY),
            ).toBe(0);
          }
          await page.screenshot({
            path: `${captureDirectory}/${screen}-${width}-${theme}-middle.png`,
          });
        });
      }
    });
  }

test('the Archived tab filters archived pages with a tab, not a native checkbox', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/chrome-browser.tsx';
    await (await import(path)).mount('pages');
  });
  // Rows and the header own selection checkboxes; Archived remains a tab.
  const root = page.locator('#chrome-fixture');
  const rows = root.locator('.page-list-table [data-page-id]');
  await expect(root.getByRole('checkbox', { name: 'Select all matching pages' })).toBeVisible();
  await expect(rows.getByRole('checkbox')).toHaveCount(await rows.count());
  await root.getByRole('button', { name: 'Filter', exact: true }).click();
  await expect(
    page.getByRole('menuitemcheckbox', { name: 'Include archived', exact: true }),
  ).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(root.getByRole('checkbox', { name: 'Archived', exact: true })).toHaveCount(0);
  await expect(rows.first()).toContainText('Release notes');
  const all = page.locator('#chrome-fixture').getByRole('tab', { name: /^All, \d+\+?$/ });
  const archived = page.locator('#chrome-fixture').getByRole('tab', { name: /^Archived/ });
  await expect(all).toHaveAttribute('aria-selected', 'true');
  await archived.click();
  await expect(page.getByText('No archived pages.', { exact: true })).toBeVisible();
  await expect(archived).toHaveAttribute('aria-selected', 'true');
  await archived.press('ArrowRight');
  await expect(all).toHaveAttribute('aria-selected', 'true');
  await expect(rows.first()).toContainText('Release notes');
  await expect(all).toBeFocused();
});

for (const width of [1440, 390, 320])
  for (const theme of ['light', 'dark'] as const)
    test(`archived tab captures: ${width}px ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 700 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto('/');
      await page.evaluate(async () => {
        const path = '/test/chrome-browser.tsx';
        await (await import(path)).mount('archived');
      });
      const archived = page.locator('#chrome-fixture').getByRole('tab', { name: /^Archived/ });
      await expect(archived).toBeVisible();
      await page.screenshot({ path: `/tmp/1716-${width}-${theme}-off.png` });
      await archived.click();
      await expect(page.getByText('No archived pages.', { exact: true })).toHaveCount(0);
      await page.screenshot({ path: `/tmp/1716-${width}-${theme}-on.png` });
    });

for (const width of [1440, 390, 320])
  for (const theme of ['light', 'dark'] as const)
    test(`page header names the connection and fits Pin, Share and More: ${width}px ${theme}`, async ({
      page,
    }, info) => {
      await page.setViewportSize({ width, height: 800 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.goto('/');
      await page.evaluate(async () => {
        const path = '/test/chrome-browser.tsx';
        await (await import(path)).mount('page');
      });
      const header = page.locator('#chrome-fixture .colab-topbar-identity');
      const bar = page.locator('#chrome-fixture .tmt-ui-topbar');
      // The connection is in the title group's accessible name; the bar shows the page title alone.
      await expect(header).toHaveAttribute(
        'aria-label',
        'Work · local · Studio Mac · Release notes',
      );
      // In the shell the pill and its TMT mark lead the row at every width (#7026), and a narrow
      // phone gives the rest of the row to the page title.
      await expect(page.locator('.tmt-ui-shell-open .tmt-brand-mark')).toBeVisible();
      await expect(header.locator('.tmt-ui-brand, .tmt-ui-wordmark')).toHaveCount(0);
      await expect(header.locator('.colab-remote-attribution, .colab-remote-label')).toHaveCount(0);
      const heading = page
        .locator('#chrome-fixture .page-mobile-title')
        .getByRole('heading', { name: 'Release notes', exact: true });
      expect(
        await bar
          .locator('.tmt-ui-topbar-title')
          .evaluate((node) => node.scrollWidth <= node.clientWidth),
      ).toBe(true);
      // The access words stay in the document for assistive technology, never on screen (#4116);
      // The Share button carries them as its description.
      await expect(bar.locator('.page-connection')).toHaveText('Private · Live');
      expect((await bar.locator('.page-connection').boundingBox())!.width).toBeLessThanOrEqual(1);
      await expect(heading).toBeVisible();
      expect(await fittingCharacters(heading)).toBeGreaterThanOrEqual(width === 390 ? 12 : 1);
      // The three actions belong to the title. Only More follows the reader into the top bar.
      await expect(bar.getByRole('navigation', { name: 'Page actions' })).toHaveCount(0);
      const actions = page
        .locator('#chrome-fixture .page-title-row')
        .getByRole('navigation', { name: 'Page actions' });
      await expect(actions.getByRole('button')).toHaveCount(3);
      await expect(actions.getByRole('button', { name: 'Pin tab' })).toBeVisible();
      const share = actions.getByRole('button', { name: 'Share', exact: true });
      await expect(share).toHaveAccessibleDescription('Private · Live');
      await expect(share).toHaveAttribute('title', 'Private · Live');
      const more = actions.getByRole('button', { name: 'More', exact: true });
      await expect(more).toHaveClass(/tmt-ui-icon-action-control/);
      for (const button of await actions.getByRole('button').all()) {
        await expect(button).toBeInViewport();
        expect(await button.getAttribute('aria-label')).toBeTruthy();
        await button.click({ trial: true });
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
      await page.screenshot({ path: info.outputPath(`2314-${width}-${theme}-header.png`) });
      await more.click();
      const menu = actions.getByRole('menu');
      await expect(menu).toBeVisible();
      // The same entries at every width, without duplicating Share.
      for (const name of [/^Comments/, /^Resources/, 'Source', 'Export page'])
        await expect(menu.getByRole('menuitem', { name, exact: true })).toBeVisible();
      // This page holds no file and the viewer cannot add one: no Files entry.
      await expect(menu.getByRole('menuitem', { name: /^Files/ })).toHaveCount(0);
      await expect(menu.getByRole('menuitem', { name: /^Share…/ })).toHaveCount(0);
      await expect(menu.getByRole('menuitem', { name: 'Agent status', exact: true })).toBeVisible();
      const surface = actions.getByRole('dialog', { name: 'More', exact: true });
      expect(await surface.evaluate((node) => node.matches(':modal'))).toBe(true);
      // A floating layer carries the overlay elevation (#5821).
      await expect(surface).toHaveCSS(
        'box-shadow',
        new RegExp(tokens.browser.shadow.overlay[theme].split(' ').slice(1, 3).join(' ')),
      );
      await expect(surface).toHaveCSS('border-width', '1px');
      expect(tokens.browser.metric['radius-menu']).toBe('18px');
      await expect(surface).toHaveCSS('border-radius', tokens.browser.metric['radius-menu']);
      await page.screenshot({ path: info.outputPath(`2314-${width}-${theme}-header-menu.png`) });
      await page.keyboard.press('Escape');
      await expect(menu).toHaveCount(0);
      await expect(more).toBeFocused();
    });

for (const width of [1440, 390, 320])
  for (const theme of ['light', 'dark'] as const)
    test(`the shared pill stays above controls while the empty band passes input: ${width}px ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 800 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto('/');
      await page.evaluate(async () => {
        const path = '/test/chrome-browser.tsx';
        await (await import(path)).mount('page');
      });
      const shellBar = page.locator('#chrome-fixture .tmt-ui-shell-bar:visible');
      const bar = shellBar.locator('.tmt-ui-topbar');
      const pill = bar.locator('.tmt-ui-shell-open');
      await expect(bar).toBeVisible();
      await expect(pill).toBeVisible();
      const covered = await shellBar.evaluate((root) => {
        const topbar = root.querySelector(':scope > .tmt-ui-topbar')!;
        const nav = topbar.querySelector(':scope > .tmt-ui-topbar-navigation')!;
        const title = nav.querySelector(':scope > .tmt-ui-topbar-title')!;
        const boxes = (node: Element): Element[] =>
          // A place the bar only keeps passes the pointer (#8814); what stands in it is a target.
          getComputedStyle(node).display === 'contents' ||
          getComputedStyle(node).pointerEvents === 'none'
            ? [...node.children].flatMap(boxes)
            : [node];
        const targets = [
          ...[...root.children].filter((node) => node !== topbar),
          ...[...topbar.children].filter((node) => node !== nav),
          ...[...nav.children].filter((node) => node !== title),
          ...title.children,
        ].flatMap(boxes);
        return targets
          .filter((node) => {
            const box = node.getBoundingClientRect();
            if (!box.width || !box.height || getComputedStyle(node).visibility !== 'visible')
              return false;
            const hit = document.elementFromPoint(
              box.left + box.width / 2,
              box.top + box.height / 2,
            );
            return !node.contains(hit);
          })
          .map((node) => node.getAttribute('class') ?? node.tagName);
      });
      expect(covered).toEqual([]);
      await page.waitForFunction(() => document.documentElement.scrollHeight >= innerHeight + 240);
      await page.evaluate(() => window.scrollTo(0, 240));
      await expect.poll(() => page.evaluate(() => scrollY)).toBe(240);
      // What the bar shows takes the pointer; the page under the rest of it does too.
      await expect
        .poll(() =>
          bar.evaluate((node) => {
            // On a narrow phone 20px past the title can be inside More. Probe the shared gap.
            const start = node
              .querySelector('.tmt-ui-topbar-navigation')!
              .getBoundingClientRect().right;
            const end = node.querySelector('.tmt-ui-topbar-controls')!.getBoundingClientRect().left;
            const x = (start + end) / 2;
            const hit = document.elementFromPoint(x, 20);
            return {
              inside: start < x && x < end && x < innerWidth,
              content: !!hit?.closest('#chrome-fixture .tmt-ui-shell-main'),
            };
          }),
        )
        .toEqual({ inside: true, content: true });
      for (const className of ['selection-control', 'update-notice']) {
        const painted = await pill.evaluate((pill, className) => {
          const button = pill.getBoundingClientRect();
          const x = button.left + button.width / 2;
          const y = button.top + button.height / 2;
          const overlay = document.createElement('div');
          overlay.className = className;
          overlay.textContent = 'Overlapping control';
          // Stress the real host overlay styles without changing their z-index.
          Object.assign(overlay.style, {
            left: `${x - 8}px`,
            top: `${y - 8}px`,
            width: '80px',
            height: '32px',
          });
          document.body.append(overlay);
          const result = {
            pillOnTop: pill.contains(document.elementFromPoint(x, y)),
            position: getComputedStyle(overlay).position,
            zIndex: Number(getComputedStyle(overlay).zIndex),
          };
          overlay.remove();
          return result;
        }, className);
        expect(painted.position).toBe('fixed');
        expect(painted.zIndex).toBeGreaterThan(0);
        expect(painted.pillOnTop, `${className} must not cover the shared pill`).toBe(true);
      }
    });

// Use actual socket-produced HTML with the production recovery entry, never a React stand-in.
for (const entry of ['restart', 'public'] as const) {
  for (const [cause, sentence, pairing] of [
    ['unpaired', 'This browser is not paired with Remote for this page.', true],
    ['revoked', "This browser's pairing was removed.", true],
    ['expired', "This browser's pairing expired.", true],
    ['mismatch', 'Your access to this page ended. Open it again to continue.', false],
    [
      'capacity',
      "This browser has reached your machine's connection limit. Close another tab, or change the limit on your machine. Your pairing is unchanged.",
      false,
    ],
    ['unreachable', 'Reopen the page to try again.', false],
    ['unconfirmed', 'Reopen the page to try again.', false],
    ['transient', 'Reopen the page to try again.', false],
    ['storage', 'Reopen the page to try again.', false],
    ['plain-revoked', 'Reopen the page to try again.', false],
  ] as const) {
    test(`native ${entry} recovery ${cause} offers only evidence-based guidance`, async ({
      page,
    }) => {
      const mount = '/r/abcdefghijklmnop/x/colab/';
      const path = entry === 'restart' ? mount : '/colab';
      const response = JSON.parse(
        await readFile(
          `${nativeDirectory}/${entry === 'restart' ? 'recovery' : 'public-recovery'}.json`,
          'utf8',
        ),
      );
      const css = JSON.parse(await readFile(`${nativeDirectory}/css.json`, 'utf8'));
      await page.route('**/assets/chrome.css', (route) => route.fulfill(css));
      await page.route(`**${path}`, (route) => route.fulfill(response));
      await page.route('**/sdk/remote-v1.js*', (route) =>
        route.fulfill({
          contentType: 'text/javascript',
          body: `export async function reopenSession(previous, options) {
          sessionStorage.setItem('fixture:typed', String(previous === undefined && Boolean(options?.signal) && !options.retry));
          const count = Number(sessionStorage.getItem('fixture:attempts') ?? 0) + 1;
          sessionStorage.setItem('fixture:attempts', String(count));
          const cause = ${JSON.stringify(cause)};
          if (cause === 'storage') throw new Error('IndexedDB unavailable');
          if (cause === 'plain-revoked') throw new Error('REMOTE_DEVICE_REVOKED');
          const error = Object.assign(new Error('SDK result'), {name:'ReopenSessionError', reason:cause});
          if (cause === 'capacity') error.cause = Object.assign(new Error('limit'), {name:'RefusalError',code:'REMOTE_SESSION_LIMIT',limit:8});
          throw error;
        }`,
        }),
      );
      if (entry === 'public' && cause === 'capacity') {
        await page.route(`**${mount}index.html`, (route) =>
          route.fulfill({
            contentType: 'text/html',
            body: '<script type="module" src="./assets/fixture-capacity.js"></script>',
          }),
        );
        await page.route(`**${mount}assets/fixture-capacity.js`, (route) =>
          route.fulfill({
            contentType: 'text/javascript',
            body: 'document.body.dataset.appLoaded = "true";',
          }),
        );
        await page.goto(path);
        await expect(page.locator('body')).toHaveAttribute('data-app-loaded', 'true');
        await expect(page.locator('body')).not.toContainText('tmt remote pair');
        expect(await page.evaluate(() => sessionStorage.getItem('fixture:attempts'))).toBe('1');
        return;
      }
      await page.goto(path);
      const detail = page.locator('#colab-guidance');
      await expect(detail).toBeVisible();
      await expect(detail).toContainText(sentence);
      await expect(page.locator('#colab-recovery-status')).toBeHidden();
      await expect(page.locator('.tmt-ui-notice-heading')).toHaveText(
        pairing ? 'Pair this browser first' : 'Could not reconnect',
      );
      const blocked = pairing || cause === 'mismatch';
      await expect(page.locator('.guidance-card')).toHaveAttribute(
        'data-tone',
        blocked ? 'blocked' : 'muted',
      );
      await expect(page.locator('.tmt-ui-notice-mark')).toContainText(
        blocked ? 'failed' : 'not connected',
      );
      await expect(
        page.locator(blocked ? '.guidance-mark path' : '.guidance-mark circle'),
      ).toBeVisible();
      await expect(detail.locator('code')).toHaveCount(pairing ? 1 : 0);
      if (pairing) await expect(detail.locator('code')).toHaveText('tmt remote pair');
      else await expect(page.locator('body')).not.toContainText('tmt remote pair');
      expect(await page.evaluate(() => sessionStorage.getItem('fixture:attempts'))).toBe('1');
      expect(await page.evaluate(() => sessionStorage.getItem('fixture:typed'))).toBe('true');
      for (const theme of ['light', 'dark']) {
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        for (const width of [1440, 390]) {
          await page.setViewportSize({ width, height: 844 });
          await containment(page);
          await page.screenshot({
            path: `${captureDirectory}/recovery-${entry}-${cause}-${width}-${theme}.png`,
          });
        }
      }
      if (entry === 'restart') {
        await page.reload();
        await expect(detail).toContainText('Reopen the page to try again.');
        await expect(detail.locator('code')).toHaveCount(0);
        expect(await page.evaluate(() => sessionStorage.getItem('fixture:attempts'))).toBe('1');
      }
    });
  }
}
