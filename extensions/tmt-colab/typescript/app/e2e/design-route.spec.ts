import { expect, test, type Locator, type Page } from '@playwright/test';
import { mkdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { servePageRuntime } from './page-runtime.js';
import { APP_POLICY } from '../test/document-policy.js';
/** The selected product mark's shape, as product-brand.spec reads it. */
const brandShape = readFileSync(
  new URL('../../../../../design/browser-ui/src/brand-mark.svg', import.meta.url),
  'utf8',
).match(/<path[^>]* d="([^"]+)"/)![1]!;
const base = '/colab/design';
// A new system creates one page per section and one for each document in that section.
const templateSections = JSON.parse(
  readFileSync(
    new URL('../../../../../design/systems/tmt-gui/generated/pages.json', import.meta.url),
    'utf8',
  ),
) as { pages: unknown[] }[];
const creationTotal = templateSections.reduce(
  (total, section) => total + 1 + section.pages.length,
  0,
);
const captures = process.env.COLAB_DESIGN_CAPTURE_DIR;
async function capture(page: Page, name: string) {
  if (!captures) return;
  mkdirSync(captures, { recursive: true });
  await page.evaluate(() => document.fonts.ready);
  await page.screenshot({ path: join(captures, name), fullPage: true });
}
async function open(
  page: Page,
  owner = true,
  routeBase = base,
  terminal = false,
  {
    at = '/',
    holdHome = false,
    libraryIntake = false,
    libraryProposals = false,
  }: { at?: string; holdHome?: boolean; libraryIntake?: boolean; libraryProposals?: boolean } = {},
) {
  // Match the native door's renderer entries; Vite otherwise returns the parent SPA.
  await page.route(/\/colab\/(renderer\.html|mockup-renderer\.html)$/, async (route) => {
    const file = new URL(route.request().url()).pathname.endsWith('/mockup-renderer.html')
      ? '/mockup-renderer.html'
      : '/renderer.html';
    await route.fulfill({
      response: await route.fetch({ url: new URL(file, route.request().url()).href }),
    });
  });
  await servePageRuntime(page);
  await page.addInitScript((policy) => {
    (
      window as unknown as { designParentPolicy: string; designViolations: string[] }
    ).designParentPolicy = policy;
    (window as unknown as { designViolations: string[] }).designViolations = [];
    document.addEventListener('securitypolicyviolation', (event) => {
      (window as unknown as { designViolations: string[] }).designViolations.push(
        `${event.effectiveDirective}: ${event.blockedURI}`,
      );
    });
  }, APP_POLICY);
  await page.route('**/src/main.tsx', (route) =>
    route.fulfill({
      contentType: 'text/javascript',
      body: `import {mountDesign} from '/test/design-route-browser.tsx'; void mountDesign('${routeBase}${at}',${owner},{terminal:${terminal},holdHome:${holdHome},libraryIntake:${libraryIntake},libraryProposals:${libraryProposals}});`,
    }),
  );
  await page.goto(`${routeBase}${at}`);
  if (!holdHome) await expect.poll(() => systemNames(page)).toContain('Acme');
}
const systemMenu = (page: Page) => page.locator('.tmt-ui-shell-open:visible');
const systemLinks = (page: Page) => page.locator('.tmt-ui-rail-leading').getByRole('link');
async function openSystemMenu(page: Page) {
  const trigger = systemMenu(page);
  if ((await trigger.getAttribute('aria-expanded')) !== 'true') await trigger.click();
}
async function systemNames(page: Page): Promise<string[]> {
  await openSystemMenu(page);
  const names = await systemLinks(page).allTextContents();
  await page.keyboard.press('Escape');
  return names.map((name) => name.trim());
}
async function pickSystem(page: Page, name: string) {
  await openSystemMenu(page);
  await page.locator('.tmt-ui-rail-leading').getByRole('link', { name, exact: true }).click();
}
async function newSystem(page: Page) {
  await openSystemMenu(page);
  await page
    .locator('.tmt-ui-rail-leading')
    .getByRole('button', { name: 'New design system', exact: true })
    .click();
}
async function chromePaint(page: Page) {
  // Compare resting paint. Closing the pill can leave the pointer over it, which paints hover.
  const { width, height } = page.viewportSize()!;
  await page.mouse.move(width - 1, height - 1);
  return page
    .locator('.tmt-ui-shell-open:visible')
    .first()
    .evaluate((element) => {
      const style = getComputedStyle(element);
      return Object.fromEntries(
        [
          'color',
          'backgroundColor',
          'fontFamily',
          'fontSize',
          'lineHeight',
          'padding',
          'borderRadius',
          'height',
          // Not its width: the pill names the route's module, Design here and Colab there. Its
          // left edge holds instead.
        ]
          .map((key) => [
            key,
            style.getPropertyValue(key.replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`)),
          ])
          .concat([['left', String(element.getBoundingClientRect().left)]]),
      );
    });
}
async function docsMenu(page: Page) {
  await expect(page.locator('.tmt-design-docs .docs-main')).toBeVisible();
  const menu = page.locator('.docs-menu-button');
  if (page.viewportSize()!.width <= 900) {
    await expect(menu).toBeVisible();
    await menu.click();
    await expect(page.locator('.docs-nav')).toBeVisible();
  }
}
/** The reader frame of the open Design page. */
const designFrame = (page: Page) => page.locator('.design-workspace iframe').first().contentFrame();
/** The built-in tmt GUI, drawn from what the build ships (#6060). Open Button from the overview's
 * Components cards (#7113): the system's root is its overview, and a page keeps the tree. */
async function openGuiButton(page: Page) {
  await expect(page.getByRole('tab', { name: 'Components', selected: true })).toBeVisible({
    timeout: 60_000,
  });
  await designFrame(page).getByRole('link', { name: 'Button', exact: true }).click();
  await expect(page).toHaveURL(/\/ds\/gui\/components\/button$/);
  const frame = designFrame(page);
  await expect(frame.getByRole('heading', { name: 'Button', exact: true })).toBeVisible();
  // The docs' own scenes: the hero groups Send, New timer and Cancel as on the docs site.
  for (const name of ['Send', 'New timer', 'Cancel'])
    await expect(frame.getByRole('button', { name, exact: true }).first()).toBeVisible();
  // A Design page is only the renderer, annotations and Chat: no page header, ... row or work band.
  const workspace = page.locator('.design-workspace');
  await expect(workspace.locator('.colab-embedded-bar')).toHaveCount(0);
  await expect(workspace.locator('.page-header-actions')).toHaveCount(0);
  await expect(workspace.locator('.work-band')).toHaveCount(0);
  // The head row names the system; the tree, the docs nav, starts at the Overview (it may be
  // collapsed), and the page sits under the Components tab.
  await expect(page.locator('.design-system-title')).toHaveText('tmt GUI');
  await expect(page.locator('.design-page-tree a').first()).toHaveText('Overview');
  await expect(page.getByRole('tab', { name: 'Components', selected: true })).toBeVisible();
}
/** Opens a system's page from its overview (#7113): the system's root is the overview, whose tabs
 * hold the cards, and an opened page keeps the tree. */
async function openFromOverview(page: Page, tab: string, title: string) {
  await page.getByRole('tab', { name: tab, exact: true }).click();
  await expect(page.getByRole('tab', { name: tab, selected: true })).toBeVisible();
  await designFrame(page).getByRole('link', { name: title, exact: true }).click();
  await expect(page.locator('.design-user-system[data-overview]')).toHaveCount(0);
}
/** The built-in Brand page draws the product mark (the brand spec covers the viewer's
 * code docs). */
async function expectGuiBrand(page: Page) {
  const tree = page.getByRole('navigation', { name: 'tmt GUI pages', exact: true });
  const toggle = page.locator('.design-nav-toggle');
  if (!(await tree.isVisible())) await toggle.click();
  await tree.getByRole('link', { name: 'Brand', exact: true }).click();
  await expect(page).toHaveURL(/\/ds\/gui\/[a-z-]+\/brand$/);
  const marks = designFrame(page).locator('svg.tmt-brand-mark');
  await expect(marks.first()).toBeVisible();
  expect(await marks.first().locator('path').first().getAttribute('d')).toBe(brandShape);
}
async function railMenu(page: Page) {
  const menu = page.locator('.tmt-ui-shell-open');
  if (await menu.isVisible()) await menu.click();
}
/** The fixture's pages that hold a built-in page's discussion. */
const discussionPages = (page: Page) =>
  page.evaluate(() =>
    [
      ...(
        window as unknown as {
          designFixture: { pages: Map<string, { id: string; title: string; source: string }> };
        }
      ).designFixture.pages.values(),
    ]
      .filter((item) => item.source.includes('data-tmt-ds="annotates"'))
      .map((item) => ({ id: item.id, title: item.title })),
  );
/** Turn on selection mode once the page can select (its discussion verified). */
async function selectionOn(page: Page) {
  const toggle = page.getByRole('button', { name: 'Selection mode', exact: true });
  await expect(async () => {
    if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click();
    await expect(toggle).toHaveAttribute('aria-pressed', 'true', { timeout: 1000 });
  }).toPass();
}
test('a Design system view with no head row of its own says so and keeps the bar offset (#7305)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const main = page.locator('.tmt-ui-shell-main');
  const barOffset = async () =>
    `${(await page.locator('.tmt-ui-shell-bar:visible').boundingBox())!.height}px`;
  // While the space's page list loads, and once it says the system isn't there: no head row.
  await open(page, true, base, false, {
    at: '/systems/00000000-0000-4000-8000-000000000000',
    holdHome: true,
  });
  const loading = page.getByRole('status').filter({ hasText: 'Loading design systems…' });
  await expect(loading).toHaveAttribute('data-shell-head-none');
  await expect(page.locator('[data-shell-head-row]')).toHaveCount(0);
  await expect(main).toHaveCSS('padding-block-start', await barOffset());
  await page.evaluate(() =>
    (
      window as unknown as { designFixture: { controls: { releaseHome: () => void } } }
    ).designFixture.controls.releaseHome(),
  );
  const missing = page.getByRole('alert').filter({ hasText: 'not in the space’s Design trees' });
  await expect(missing).toHaveAttribute('data-shell-head-none');
  await expect(main).toHaveCSS('padding-block-start', await barOffset());
  // Once the docs draw, the desktop title starts below the pill.
  await open(page, true, base, false, { at: '/ds/tui' });
  const title = page.getByRole('heading', { level: 1, name: 'TMT TUI design system' });
  await expect(title).toHaveAttribute('data-shell-head-row');
  const pill = (await page.locator('.tmt-ui-shell-open:visible').boundingBox())!;
  await expect(main).toHaveCSS('padding-block-start', `${pill.y + pill.height + 24}px`);
});

test('Design loads the TUI frame model only when a TUI page opens', async ({ page }) => {
  const modelRequests: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (/\/docs\/tui\/(?:model|oracle-source)\.(?:ts|js)$/.test(path)) modelRequests.push(path);
  });
  await page.setViewportSize({ width: 1440, height: 1000 });
  await open(page);
  // The pill names Design; its logo is a circle and the crumb starts at the system (#7113).
  await expect(page.locator('.tmt-ui-topbar-title-prefix')).toHaveCount(0);
  await expect(page.locator('.tmt-ui-shell-open-mark').first()).toHaveCSS('border-radius', '50%');
  await expect(page.locator('.tmt-ui-shell-open-mark > .tmt-brand-mark').first()).toHaveCSS(
    'border-radius',
    '50%',
  );
  await openGuiButton(page);
  expect(modelRequests).toEqual([]);

  await pickSystem(page, 'tmt TUI');
  await docsMenu(page);
  await page.locator('.docs-nav a[href$="/ds/tui/roles"]').click();
  await expect(page.locator('tmt-tui-frame').first()).toContainText('worker');
  expect(modelRequests.some((path) => /\/model\.(?:ts|js)$/.test(path))).toBe(true);
});

test('a system opens at its overview: tabs keep their place in the address and a card opens its page (#7113)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page);
  await expect(page).toHaveURL(/\/ds\/gui$/);
  const tabs = page.getByRole('tablist', { name: 'tmt GUI sections', exact: true });
  await expect(tabs.getByRole('tab', { name: 'Components', selected: true })).toBeVisible({
    timeout: 60_000,
  });
  // Each component page is a card: its live first example over its name and tag.
  const button = designFrame(page)
    .locator('.docs-overview-card')
    .filter({ has: designFrame(page).getByRole('link', { name: 'Button', exact: true }) });
  await expect(button.getByText('tmt-ui-button', { exact: true })).toBeVisible();
  // The preview is a picture (hidden from the accessibility tree); its page is where it is used.
  await expect(
    button.locator('.docs-overview-preview[aria-hidden="true"] button', { hasText: 'Send' }),
  ).toBeVisible();
  // A tall example shows from its top, never a slice from its middle.
  const menus = designFrame(page)
    .locator('.docs-overview-card')
    .filter({ has: designFrame(page).getByRole('link', { name: 'Block menus', exact: true }) });
  const menuBox = (await menus.locator('.docs-overview-preview').boundingBox())!;
  const menuShown = (await menus.locator('.docs-overview-example[data-shown]').boundingBox())!;
  // Its top is the stage's inset: 8px drawn at 0.68.
  expect(menuShown.y - menuBox.y).toBeCloseTo(8 * 0.68, 1);
  // A form control is content: Checkbox shows its box though its label is visually hidden. A
  // component that draws nothing to see (a rule line) keeps its title and line.
  const card = (name: string) =>
    designFrame(page)
      .locator('.docs-overview-card')
      .filter({ has: designFrame(page).getByRole('link', { name, exact: true }) });
  await expect(card('Checkbox').locator('.docs-overview-preview')).toBeVisible();
  await expect(card('Separator').locator('.docs-overview-preview')).toBeHidden();
  await expect(card('Separator').getByText('tmt-ui-separator', { exact: true })).toBeVisible();
  // An example that starts at its corner stays inside the preview's rounded clip: the chart's
  // caption starts past the 5.3px an 18px corner takes at 45 degrees.
  const chart = card('Chart block');
  const chartBox = (await chart.locator('.docs-overview-preview').boundingBox())!;
  const caption = (await chart
    .locator('.docs-overview-example[data-shown] .tmt-ui-chart-title')
    .boundingBox())!;
  const corner = 18 * (1 - Math.SQRT1_2);
  expect(caption.x - chartBox.x).toBeGreaterThanOrEqual(corner);
  expect(caption.y - chartBox.y).toBeGreaterThanOrEqual(corner);
  // Wait until the frame has drawn: no part is waiting for its first paint over two frames (the
  // renderer's own settle signal, renderer.html), its fonts are in, and the choice has run after
  // that (#7506). Before that, a part that paints late still changes its card's choice.
  await designFrame(page)
    .locator('.docs-overview-cards')
    .evaluate(
      () =>
        new Promise<void>((resolve) => {
          const next = () => new Promise((done) => requestAnimationFrame(done));
          let quiet = 0;
          const frame = async () => {
            const pending = (globalThis as { __tmtPartsPending?: number }).__tmtPartsPending ?? 0;
            quiet = pending > 0 ? 0 : quiet + 1;
            if (quiet < 2) return void requestAnimationFrame(frame);
            await document.fonts.ready;
            await next();
            await next();
            resolve();
          };
          requestAnimationFrame(frame);
        }),
    );
  // The choice settles once made, the chart's redraws included: no card changes its shown example
  // or its empty mark over the next second. A change names its card, so a failure says which.
  const changes = await designFrame(page)
    .locator('.docs-overview-cards')
    .evaluate(
      (cards) =>
        new Promise<string[]>((resolve) => {
          const changed: string[] = [];
          const observer = new MutationObserver((records) => {
            for (const record of records) {
              const card = (record.target as Element).closest('.docs-overview-card');
              changed.push(`${card?.querySelector('a')?.textContent}: ${record.attributeName}`);
            }
          });
          observer.observe(cards, {
            subtree: true,
            attributes: true,
            attributeFilter: ['data-shown', 'data-chosen', 'data-empty'],
          });
          setTimeout(() => {
            observer.disconnect();
            resolve(changed);
          }, 1000);
        }),
    );
  expect(changes.length, changes.join('; ')).toBe(0);
  // A preview is inert: its controls take no focus, so Tab goes from card link to card link.
  const send = button.locator('.docs-overview-preview button', { hasText: 'Send' });
  await expect(button.locator('.docs-overview-preview')).toHaveAttribute('inert', '');
  await send.evaluate((node: HTMLElement) => node.focus());
  await expect(send).not.toBeFocused();
  // A modified click opens the card's page in a new tab and leaves the overview where it is.
  const [opened] = await Promise.all([
    page.waitForEvent('popup'),
    designFrame(page)
      .getByRole('link', { name: 'Button', exact: true })
      .click({ modifiers: ['ControlOrMeta'] }),
  ]);
  await expect(opened).toHaveURL(/\/ds\/gui\/components\/button$/);
  await opened.close();
  await expect(page).toHaveURL(/\/ds\/gui$/);
  // Only components are cards: a docs page with no tag of its own stays in the tree.
  await expect(designFrame(page).getByRole('link', { name: 'Action', exact: true })).toHaveCount(0);
  // The built-in system ships with TMT: nothing to publish.
  await expect(page.getByRole('button', { name: /^Publish/ })).toHaveCount(0);
  await expect(page.locator('.design-version-chip')).toHaveText(/^built-in · /);
  // The tabs move by keyboard, and each keeps its place in the address.
  await tabs.getByRole('tab', { name: 'Components' }).focus();
  await page.keyboard.press('ArrowRight');
  await expect(page).toHaveURL(/\/ds\/gui\?tab=tokens$/);
  await expect(tabs.getByRole('tab', { name: 'Tokens', selected: true })).toBeFocused();
  const colour = designFrame(page)
    .locator('.docs-overview-card')
    .filter({ has: designFrame(page).getByRole('link', { name: 'Colour', exact: true }) });
  const sample = colour.locator('.docs-overview-preview');
  await expect(sample).toBeVisible();
  await page.keyboard.press('ArrowRight');
  await expect(page).toHaveURL(/\?tab=principles$/);
  // The Introduction's summary lives on Principles now.
  const principles = page.getByRole('region', { name: 'Principles', exact: true });
  await expect(principles).toContainText('Red is rare');
  await expect(principles.getByRole('link', { name: 'Read the Principles page' })).toHaveAttribute(
    'href',
    /\/ds\/gui\/principles$/,
  );
  await page.keyboard.press('ArrowRight');
  await expect(page).toHaveURL(/\?tab=versions$/);
  await expect(page.getByRole('region', { name: 'Versions', exact: true })).toContainText(
    'Ships with this TMT.',
  );
  // A token page that draws nothing (a broken user token page) leaves its card the title and
  // line, with no box.
  await tabs.getByRole('tab', { name: 'Tokens' }).click();
  await expect(sample).toBeVisible();
  await sample.evaluate((node) => {
    for (const host of node.querySelectorAll('.docs-overview-example > *')) host.replaceChildren();
  });
  await expect(sample).toBeHidden();
  await expect(colour.getByText('tokens/colour', { exact: true })).toBeVisible();
  // A card opens its page under its tab, with the tree; Back returns to the same tab.
  await designFrame(page).getByRole('link', { name: 'Type', exact: true }).click();
  await expect(page).toHaveURL(/\/ds\/gui\/tokens\/type$/);
  await expect(tabs.getByRole('tab', { name: 'Tokens', selected: true })).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'tmt GUI pages', exact: true })).toBeVisible();
  await expect(designFrame(page).getByRole('heading', { name: 'Type', exact: true })).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(/\/ds\/gui\?tab=tokens$/);
  await expect(tabs.getByRole('tab', { name: 'Tokens', selected: true })).toBeVisible();
  // From a page, a tab is the way back to the overview.
  await page.goForward();
  await tabs.getByRole('tab', { name: 'Components' }).click();
  await expect(page).toHaveURL(/\/ds\/gui$/);
  await expect(page.locator('.design-user-system[data-overview]')).toBeVisible();
  // Its cards draw again, so no frame is still loading when the test ends.
  await expect(designFrame(page).getByRole('link', { name: 'Button', exact: true })).toBeVisible();
});

test('a card low in the overview opens its page at the top, not where the overview was (#7113)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page);
  const workspace = page.locator('.design-workspace');
  // At rest the overview stays at its top while its parts draw: nothing in an example that isn't
  // shown can scroll the page.
  await workspace.evaluate((node) => {
    const at = node as HTMLElement & { furthest?: number };
    at.furthest = node.scrollTop;
    node.addEventListener('scroll', () => (at.furthest = Math.max(at.furthest!, node.scrollTop)));
  });
  await expect(
    designFrame(page).locator('.docs-overview-example[data-shown] .tmt-ui-chart-title'),
  ).toBeVisible();
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
  );
  expect(
    await workspace.evaluate((node) => (node as HTMLElement & { furthest?: number }).furthest),
  ).toBe(0);
  // Button is a few cards down: reaching it scrolls the workspace, which stays across pages.
  await designFrame(page).getByRole('link', { name: 'Button', exact: true }).click();
  await expect(page).toHaveURL(/\/ds\/gui\/components\/button$/);
  await expect(
    designFrame(page).getByRole('heading', { name: 'Button', exact: true }),
  ).toBeVisible();
  expect(await workspace.evaluate((node) => node.scrollTop)).toBe(0);
  const bar = (await page.locator('.tmt-ui-shell-bar:visible').boundingBox())!;
  expect((await page.locator('.design-system-head').boundingBox())!.y).toBe(bar.y + bar.height);
});

test('a space system publishes from its head row and lists its versions (#7113)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page);
  await pickSystem(page, 'Acme');
  await expect(page.locator('.design-system-title')).toHaveText('Acme');
  const head = page.locator('.design-system-head');
  await expect(head.getByRole('button', { name: /^Shown version: Draft$/ })).toBeVisible();
  await page.getByRole('tab', { name: 'Versions', exact: true }).click();
  const versions = page.getByRole('region', { name: 'Versions', exact: true });
  const draft = versions.getByRole('listitem').first();
  await expect(draft).toContainText('Draft');
  await expect(draft).toContainText('The next Publish makes 0.1.1.');
  await expect(draft).toHaveAttribute('aria-current', 'true');
  await head.getByRole('button', { name: 'Publish 0.1.1', exact: true }).click();
  await expect(head.getByRole('status')).toHaveText('Published 0.1.1.');
  await expect(versions.getByRole('listitem').nth(1)).toContainText('Release 0.1.1');
});

test('tmt GUI draws the shipped pages and makes a discussion page only on the first Comment', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.addInitScript(() => {
    // No docs fallback and no updating state may ever show in the workspace.
    const state = window as unknown as { designSeen: string[] };
    state.designSeen = [];
    new MutationObserver(() => {
      const workspace = document.querySelector('.design-workspace');
      if (!workspace) return;
      if (workspace.querySelector(':scope .tmt-design-docs')) state.designSeen.push('docs');
      if (/Updating|Making|Preparing/.test(workspace.textContent ?? ''))
        state.designSeen.push(workspace.textContent!.slice(0, 80));
    }).observe(document, { childList: true, subtree: true, characterData: true });
  });
  await open(page);
  const before = await page.evaluate(
    () =>
      (window as unknown as { designFixture: { pages: Map<string, unknown> } }).designFixture.pages
        .size,
  );
  await openGuiButton(page);
  expect(await discussionPages(page)).toEqual([]);
  // The first Comment makes the page's discussion page; the page still draws the shipped source.
  await page.getByRole('button', { name: 'Selection mode', exact: true }).click();
  await expect
    .poll(() => discussionPages(page))
    .toEqual([{ id: expect.any(String), title: 'Button · tmt GUI' }]);
  const [made] = await discussionPages(page);
  await expect(
    designFrame(page).getByRole('heading', { name: 'Button', exact: true }),
  ).toBeVisible();
  // Its usage leads with what a Colab page writes, the examples `design show` prints; the app's
  // React import follows under its own label (#6716).
  const frame = designFrame(page);
  const usage = frame.locator('h2:text-is("Usage") ~ :is(h3, .docs-snippet, .docs-more-examples)');
  await expect(usage.first()).toHaveText('In a page');
  // As an author writes it: one element per line.
  const first = frame.locator('.docs-snippet').first();
  expect(await first.locator('code').evaluate((code) => code.textContent)).toBe(
    [
      '<tmt-ui-button>Send</tmt-ui-button>',
      '<tmt-ui-button variant="outline">New timer</tmt-ui-button>',
      '<tmt-ui-button variant="ghost">Cancel</tmt-ui-button>',
    ].join('\n'),
  );
  // Copy sits on its own row: its box never covers the code's.
  const copy = (await first.getByRole('button', { name: 'Copy' }).boundingBox())!;
  const code = (await first.locator('code').boundingBox())!;
  expect(copy.y + copy.height).toBeLessThanOrEqual(code.y);
  // A long line wraps inside the box rather than running off it.
  expect(await first.locator('pre').evaluate((pre) => pre.scrollWidth <= pre.clientWidth)).toBe(
    true,
  );
  await expect(frame.getByText('More page examples (9)')).toBeVisible();
  await expect(frame.getByRole('heading', { name: 'In the app', exact: true })).toBeVisible();
  const order = await frame
    .locator('h3')
    .evaluateAll((headings) => headings.map((heading) => heading.textContent));
  expect(order.indexOf('In a page')).toBeLessThan(order.indexOf('In the app'));
  // Comments now work as on any page, once the discussion page has opened.
  await selectionOn(page);
  // An edit to the stored copy never reaches Design: it draws what the build ships.
  await page.evaluate((id) => {
    const fixture = (
      window as unknown as {
        designFixture: { patch(id: string, find: string, replace: string): void };
      }
    ).designFixture;
    fixture.patch(
      id,
      '<tmt-ui-component-docs page="components/button">',
      '<tmt-ui-component-docs page="components/badge">',
    );
  }, made!.id);
  await page.waitForTimeout(300);
  await expect(
    designFrame(page).getByRole('heading', { name: 'Button', exact: true }),
  ).toBeVisible();
  // Another visit finds the same page.
  const tree = page.getByRole('navigation', { name: 'tmt GUI pages', exact: true });
  await tree.getByRole('link', { name: /^Badge/ }).click();
  await expect(
    designFrame(page).getByRole('heading', { name: 'Badge', exact: true }),
  ).toBeVisible();
  await tree.getByRole('link', { name: /^Button/ }).click();
  await expect(
    designFrame(page).getByRole('heading', { name: 'Button', exact: true }),
  ).toBeVisible();
  await selectionOn(page);
  expect(await discussionPages(page)).toEqual([made]);
  expect(
    await page.evaluate(
      () =>
        (window as unknown as { designFixture: { pages: Map<string, unknown> } }).designFixture
          .pages.size,
    ),
  ).toBe(before + 1);
  expect(
    await page.evaluate(() => (window as unknown as { designSeen: string[] }).designSeen),
  ).toEqual([]);
});

for (const width of [1440, 390])
  test(`the Design nav scrolls on its own, apart from the page, at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 700 });
    await open(page);
    await openGuiButton(page);
    const tree = page.getByRole('navigation', { name: 'tmt GUI pages', exact: true });
    if (width === 390) await page.locator('.design-nav-toggle').click();
    await expect(tree).toBeVisible();
    // Scroll the nav part way, then the page: the nav keeps its place, scroll and items.
    await tree.evaluate((nav) => {
      nav.scrollTop = 200;
    });
    const read = () =>
      tree.evaluate((nav) => {
        const box = nav.getBoundingClientRect();
        const visible = [...nav.querySelectorAll('a')]
          .filter((link) => {
            const item = link.getBoundingClientRect();
            return item.bottom > box.top && item.top < box.bottom;
          })
          .map((link) => link.textContent);
        return { scroll: nav.scrollTop, visible, top: Math.round(box.top) };
      });
    const before = await read();
    expect(before.scroll).toBeGreaterThan(0);
    await page.locator('.design-workspace').evaluate((workspace) => {
      workspace.scrollTop = 600;
    });
    await expect
      .poll(() => page.locator('.design-workspace').evaluate((node) => node.scrollTop))
      .toBeGreaterThan(0);
    // On a phone the open nav sticks to the workspace's top; on a desktop it never moves.
    const after = await read();
    expect({ ...after, top: width === 390 ? 0 : after.top }).toEqual({
      ...before,
      top: width === 390 ? 0 : before.top,
    });
  });

/** The docs site's own nav, as compile.mjs writes it from design/browser-ui/docs/app.tsx. */
const docsNav = JSON.parse(
  readFileSync(
    new URL('../../../../../design/systems/tmt-gui/generated/nav.json', import.meta.url),
    'utf8',
  ),
) as { sections: { title: string; pages: { title: string; path: string }[] }[] };

for (const width of [1440, 390])
  test(`the Design nav keeps the docs type and the title aligns with the shell inset, at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await open(page);
    await openGuiButton(page);
    const tree = page.getByRole('navigation', { name: 'tmt GUI pages', exact: true });
    const toggle = page.locator('.design-nav-toggle');
    if (width === 390 && (await toggle.getAttribute('aria-expanded')) !== 'true')
      await toggle.click();
    await expect(tree).toBeVisible();
    // The same sections, names and pages as the docs nav (Principles included), and no tag lines.
    const drawn = await tree.evaluate((nav) =>
      [...nav.querySelectorAll('.design-page-tree-section')].map((section) => ({
        title: section.querySelector(':scope > p')!.textContent,
        pages: [...section.querySelectorAll('a')].map((link) => ({ title: link.textContent })),
      })),
    );
    expect(drawn).toEqual(
      docsNav.sections.map((section) => ({
        title: section.title,
        // The root reads Overview: it is the system's overview (#7113).
        pages: section.pages.map(({ title, path }) => ({ title: path ? title : 'Overview' })),
      })),
    );
    await expect(tree.locator('.design-page-tree-tag')).toHaveCount(0);
    // The docs nav's type (docs.css .docs-nav): 14 px headings and links, quiet links, a bold
    // selected link on the ink surface.
    const type = await tree.evaluate((nav) => {
      const style = (element: Element) => getComputedStyle(element);
      const root = style(document.documentElement);
      const link = nav.querySelector('a:not([aria-current])')!;
      const current = nav.querySelector('a[aria-current="page"]')!;
      const probe = document.createElement('i');
      nav.append(probe);
      const paint = (value: string) => {
        probe.style.color = value;
        return style(probe).color;
      };
      const read = {
        heading: [
          style(nav.querySelector('.design-page-tree-section > p')!).fontSize,
          style(nav.querySelector('.design-page-tree-section > p')!).fontWeight,
        ],
        link: [style(link).fontSize, style(link).fontWeight, style(link).color],
        current: [
          current.textContent,
          style(current).fontWeight,
          style(current).color,
          style(current).backgroundColor,
        ],
        expected: {
          size: root.getPropertyValue('--tmt-ui-ref-size-3').trim(),
          secondary: paint('var(--tmt-ui-color-secondary)'),
          onAccent: paint('var(--tmt-ui-color-on-accent)'),
          ink: (() => {
            probe.style.color = '';
            probe.style.backgroundColor = 'var(--tmt-ui-color-accent-fill)';
            return style(probe).backgroundColor;
          })(),
        },
      };
      probe.remove();
      return read;
    });
    const { size, secondary, onAccent, ink } = type.expected;
    expect(type.heading).toEqual([size, '600']);
    expect(type.link).toEqual([size, '400', secondary]);
    expect(type.current).toEqual(['Button', '600', onAccent, ink]);
    if (width === 390) {
      await toggle.click();
      await expect(tree).toBeHidden();
    } else {
      await expect(tree).toBeVisible();
    }
    const workspace = await page.locator('.design-workspace').boundingBox();
    const head = await page.locator('.design-system-head').boundingBox();
    const tabs = await page.getByRole('tablist', { name: 'tmt GUI sections' }).boundingBox();
    const heading = await designFrame(page)
      .getByRole('heading', { name: 'Button', exact: true })
      .boundingBox();
    expect(workspace).not.toBeNull();
    expect(heading).not.toBeNull();
    expect(workspace!.y).toBe(0);
    const pill = await page.locator('.tmt-ui-shell-bar:visible .tmt-ui-shell-open').boundingBox();
    const bar = await page.locator('.tmt-ui-shell-bar:visible').boundingBox();
    expect((await page.locator('.tmt-ui-shell-main').boundingBox())!.y).toBe(0);
    expect(head!.y).toBe(width === 1440 ? pill!.y + pill!.height + 24 : bar!.y + bar!.height);
    if (width === 1440) expect(head!.x).toBe(tabs!.x);
    expect(heading!.y).toBeGreaterThan(tabs!.y + tabs!.height);
  });

for (const width of [1440, 390]) {
  test(`block document uses its canvas width in Design at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await open(page);
    await openFromOverview(page, 'Components', 'Block document');
    await expect(page).toHaveURL(/\/ds\/gui\/components\/block-document$/);
    const frame = designFrame(page);
    const document = frame.locator('.docs-canvas-hero .tmt-block-doc').first();
    await expect(document).toBeVisible();
    await expect.poll(async () => (await document.boundingBox())?.width ?? 0).toBeGreaterThan(150);
    // Its text runs across the line, not one letter per line.
    const title = document.locator(':is(h1, h2, h3, p)').first();
    await expect(title).toBeVisible();
    await expect.poll(async () => (await title.boundingBox())?.width ?? 0).toBeGreaterThan(150);
  });
}

test('a Browser component page opens with a live chart example', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await open(page);
  // A Browser docs page has no tag of its own, so no card: it is in the tree.
  await openGuiButton(page);
  await page
    .getByRole('navigation', { name: 'tmt GUI pages', exact: true })
    .getByRole('link', { name: 'Chart', exact: true })
    .click();
  await expect(page).toHaveURL(/\/ds\/gui\/browser\/chart$/);
  const frame = designFrame(page);
  await expect(frame.getByRole('heading', { name: 'Chart', exact: true })).toBeVisible();
  await expect(frame.getByRole('img', { name: /Activity/ }).first()).toBeVisible();
});
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Design owns docs, user trees and header actions, ${width}, ${theme}`, async ({
      page,
    }) => {
      test.skip(!captures && (width === 1440 ? theme !== 'light' : theme !== 'dark'));
      const errors: string[] = [];
      page.on('pageerror', (error) => errors.push(error.message));
      await page.setViewportSize({ width, height: 1000 });
      // The docs follow the GUI theme (#5866): here the device's, since nothing is stored.
      await page.emulateMedia({ colorScheme: theme });
      await open(page);
      await expect(page.locator('.tmt-ui-rail [aria-current="page"]')).toHaveCount(1);
      await expect(page.locator('.tmt-ui-rail [aria-current="page"]')).toHaveText('tmt GUI');
      await expect(page.locator('.colab-route .tmt-ui-rail-sub')).toHaveCount(0);
      await openSystemMenu(page);
      await expect(
        page
          .locator('.tmt-ui-rail-leading')
          .getByRole('button', { name: 'New design system', exact: true }),
      ).toBeVisible();
      await page.keyboard.press('Escape');
      await openGuiButton(page);
      await capture(page, `design-gui-button-${width}-${theme}.png`);
      await expectGuiBrand(page);
      const withDesignDocs = await chromePaint(page);
      await capture(page, `design-gui-brand-${width}-${theme}.png`);
      await pickSystem(page, 'tmt TUI');
      await docsMenu(page);
      await page.locator('.docs-nav a[href$="/ds/tui/roles"]').click();
      await expect(page).toHaveURL(new RegExp(`${base}/ds/tui/roles$`));
      await expect(page.locator('.tmt-design-docs')).toHaveAttribute('data-theme', theme);
      await expect(page.locator('.docs-main h1')).toContainText('Roles');
      await expect(page.locator('tmt-tui-frame').first()).toContainText('worker');
      await capture(page, `design-tui-roles-${width}-${theme}.png`);
      await newSystem(page);
      const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
      await expect(dialog).toBeVisible();
      await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Brio');
      await dialog.getByRole('textbox', { name: 'Tag prefix', exact: true }).fill('brio');
      await capture(page, `design-new-${width}-${theme}.png`);
      await dialog.getByRole('button', { name: 'Create', exact: true }).click();
      await expect(dialog).toHaveCount(0);
      await expect.poll(() => systemNames(page)).toContain('Brio');
      // A new system opens at its overview (#7113): its name in the head row and a card per
      // component, drawn with its own tags.
      await expect(page.locator('.design-system-title')).toHaveText('Brio');
      await expect(page.getByRole('tab', { name: 'Components', selected: true })).toBeVisible();
      await expect(
        designFrame(page).locator('.docs-overview-card').filter({ hasText: 'brio-button' }),
      ).toBeVisible();
      await openSystemMenu(page);
      const chosen = page.locator('.tmt-ui-rail-leading a[aria-current="page"]');
      await expect(chosen).toHaveText('Brio');
      await expect(chosen).toHaveAccessibleName('Brio');
      await page.keyboard.press('Escape');
      await capture(page, `design-user-home-${width}-${theme}.png`);
      await page.getByRole('button', { name: 'Publish 0.1.1', exact: true }).click();
      await expect(page.locator('.design-system-head [role="status"]')).toContainText(
        'Published 0.1.1.',
      );
      await expect(page.getByRole('button', { name: 'Publish 0.1.2', exact: true })).toHaveCount(0);
      await openFromOverview(page, 'Tokens', 'Colour');
      await expect(page.getByRole('tab', { name: 'Tokens', selected: true })).toBeVisible();
      await expect(
        designFrame(page).getByRole('heading', { name: 'Colour', exact: true }),
      ).toBeVisible();
      // A Design page is the Colab page in its reader frame, with Chat and the discussion (#5866).
      await expect(page.getByRole('button', { name: 'Chat', exact: true })).toBeVisible();
      await expect(page.getByRole('button', { name: /^Comments/ })).toBeVisible();
      await expect(designFrame(page).locator('.docs-swatch .docs-value').first()).toHaveText(
        /^#[0-9a-f]{6}/,
      );
      if (width === 390) await page.getByRole('button', { name: 'Pages', exact: true }).click();
      await page
        .getByRole('navigation', { name: 'Brio pages', exact: true })
        .getByRole('link', { name: /^Tabs row with actions/ })
        .click();
      await expect(
        designFrame(page).getByRole('heading', { name: 'Tabs row with actions', exact: true }),
      ).toBeVisible();
      const patternStage = designFrame(page).locator(
        'figure[data-width="1440"][data-theme="light"]',
      );
      await patternStage.getByRole('tab', { name: /Needs you/ }).click();
      await expect(patternStage.getByRole('tab', { name: /Needs you/ })).toHaveAttribute(
        'data-state',
        'active',
      );
      await capture(page, `design-user-pattern-${width}-${theme}.png`);
      if (width === 390) await page.getByRole('button', { name: 'Pages', exact: true }).click();
      await page
        .getByRole('navigation', { name: 'Brio pages', exact: true })
        // The tree shows each page's title, and a component page's tag under it.
        .getByRole('link', { name: /^Button\s*brio-button$/ })
        .click();
      await expect(
        designFrame(page).getByRole('heading', { name: 'Button', exact: true }),
      ).toBeVisible();
      await expect(
        designFrame(page).getByRole('heading', { name: 'Props', exact: true }),
      ).toBeVisible();
      // A component edit makes the next version available again.
      const componentPage = page.url().split('/').pop()!;
      await page.evaluate((id) => {
        (
          window as unknown as {
            designFixture: { patch(id: string, find: string, replace: string): void };
          }
        ).designFixture.patch(id, '"css": "', '"css": "/* changed */');
      }, componentPage);
      await expect(page.getByRole('button', { name: 'Publish 0.1.2', exact: true })).toBeEnabled();
      await expect(designFrame(page).locator('table')).toContainText('variant');
      await expect(page.getByRole('link', { name: 'Open in Work', exact: true })).toHaveAttribute(
        'href',
        /\/colab\/pages\/[0-9a-f-]+$/,
      );
      const bundlePaint = await designFrame(page)
        .locator('[data-ds-example="button:primary"]')
        .getByRole('button', { name: 'Send', exact: true })
        .evaluate((element) => {
          const style = getComputedStyle(element);
          const swatch = document.createElement('span');
          swatch.style.color = 'var(--tmt-ui-color-accent-fill)';
          document.body.append(swatch);
          const accentPaint = getComputedStyle(swatch).color;
          swatch.remove();
          return {
            accentPaint,
            display: style.display,
            height: style.height,
            background: style.backgroundColor,
            classes: element.className,
            controlSize: style.getPropertyValue('--tmt-ui-control-size-l'),
            accent: style.getPropertyValue('--tmt-ui-color-accent-fill'),
            layers: [...document.styleSheets].map((sheet) => {
              try {
                return [...sheet.cssRules].map((rule) => rule.cssText.slice(0, 200));
              } catch {
                return [];
              }
            }),
          };
        });
      await test.info().attach('published-bundle-computed-style', {
        body: JSON.stringify(bundlePaint, null, 2),
        contentType: 'application/json',
      });
      expect(bundlePaint.display).toMatch(/^(inline-)?flex$/);
      expect(bundlePaint.height).toBe(bundlePaint.controlSize.trim());
      expect(bundlePaint.background).not.toBe('rgba(0, 0, 0, 0)');
      expect(bundlePaint.background).toBe(bundlePaint.accentPaint);
      // Each example is a live element of the page, anchored by `<component>:<example id>`.
      const examples = designFrame(page).locator('[data-ds-example]');
      await expect(examples).toHaveCount(10);
      expect(
        await examples.evaluateAll((nodes) =>
          nodes.map((node) => node.getAttribute('data-ds-example')),
        ),
      ).toEqual([
        'button:primary',
        'button:outline',
        'button:secondary',
        'button:ghost',
        'button:destructive',
        'button:sizes',
        'button:with-an-icon',
        'button:disabled',
        'button:variants',
        'button:collapsing-action',
      ]);
      for (let index = 0; index < 10; index++) {
        const button = examples.nth(index).getByRole('button').first();
        // The port of browser-ui's ui Button (#5866): its slot and the ui utility classes.
        await expect(button).toHaveAttribute('data-slot', 'button');
        await expect(button).toHaveClass(/tmt:inline-flex/);
        await expect(button).toHaveCSS('display', /^(inline-)?flex$/);
        if (index === 7) await expect(button).toBeDisabled();
      }
      // A point-and-fix link opens the page at its example (#5961 review): the anchor reaches the page.
      if (width === 1440 && theme === 'light') {
        const last = designFrame(page).locator('[id="button:disabled"]');
        // In page coordinates: whichever box scrolls (the frame or the workspace), it is on screen.
        const inView = async () => {
          const box = await last.boundingBox();
          const bar = await page.locator('.tmt-ui-shell-bar:visible').boundingBox();
          return (
            !!box &&
            !!bar &&
            Math.round(box.y) >= Math.round(bar.y + bar.height) &&
            box.y < page.viewportSize()!.height
          );
        };
        const component = page.url();
        await page.goto(`${component}#${encodeURIComponent('button:disabled')}`);
        await expect.poll(inView).toBe(true);
        // Back within the same document: the fixture space lives in this page.
        await page.goBack();
        await expect(page).toHaveURL(component);
      }
      await page.locator('.design-workspace').evaluate((element) => element.scrollTo({ top: 0 }));
      await capture(page, `design-user-component-${width}-${theme}.png`);
      expect(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1)).toBe(
        false,
      );
      const tree = await page.evaluate(() => {
        const f = (
          window as unknown as {
            designFixture: { pages: Map<string, { title: string; order: string[] }> };
          }
        ).designFixture;
        const root = [...f.pages].find(([, p]) => p.title === 'Brio')![0];
        return [...f.pages.values()].some((p) => p.order.includes(root));
      });
      expect(tree, 'the new design system is not nested under another page').toBe(false);
      await railMenu(page);
      await page
        .locator('.tmt-ui-rail a[data-id="colab"]')
        .getByText('Colab', { exact: true })
        .click();
      await expect(page.locator('.design-workspace')).toHaveCount(0);
      await expect(page).toHaveURL(/\/colab\/$/);
      await railMenu(page);
      // Colab's bare address is Work: no list row is current there.
      await expect(page.locator('[data-work-home] .work-landing')).toBeVisible();
      await expect(page.locator('nav.tmt-ui-rail a[data-id="all"]')).toHaveCount(0);
      await expect(
        page
          .getByRole('navigation', { name: 'Work views', exact: true })
          .getByRole('link', { name: 'Overview', exact: true }),
      ).toHaveAttribute('aria-current', 'page');
      await page.keyboard.press('Escape');
      expect(
        await chromePaint(page),
        'scoped docs CSS leaves Colab common controls unchanged',
      ).toEqual(withDesignDocs);
      await expect
        .poll(() =>
          page.evaluate(
            () =>
              (window as unknown as { designFixture: { counts: { active: number } } }).designFixture
                .counts.active,
          ),
        )
        .toBe(0);
      await page.goBack();
      await expect(
        designFrame(page).getByRole('heading', { name: 'Button', exact: true }),
      ).toBeVisible();
      expect(errors).toEqual([]);
      expect(
        await page.evaluate(
          () => (window as unknown as { designViolations: string[] }).designViolations,
        ),
      ).toEqual([]);
    });
test('read-only Design viewers can select a tree but cannot create or publish', async ({
  page,
}) => {
  await open(page, false);
  await openSystemMenu(page);
  await expect(
    page
      .locator('.tmt-ui-rail-leading')
      .getByRole('button', { name: 'New design system', exact: true }),
  ).toHaveCount(0);
  await pickSystem(page, 'Acme');
  await expect(page.locator('.design-system-title')).toHaveText('Acme');
  await expect(page.getByRole('button', { name: /^Publish / })).toHaveCount(0);
});

test('a refused Publish remains visible, keeps the version and supports an explicit retry', async ({
  page,
}) => {
  await open(page);
  await pickSystem(page, 'Acme');
  await expect(page.getByRole('button', { name: 'Publish 0.1.1', exact: true })).toBeEnabled();
  await page.evaluate(
    () =>
      ((
        window as unknown as { designFixture: { controls: { failUpload: boolean } } }
      ).designFixture.controls.failUpload = true),
  );
  await page.getByRole('button', { name: 'Publish 0.1.1', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText('Fixture upload refused');
  await expect(page.getByRole('button', { name: 'Publish 0.1.1', exact: true })).toBeDisabled();
  await expect(page.locator('.design-system-head [role="status"]')).toHaveCount(0);
  await page.evaluate(
    () =>
      ((
        window as unknown as { designFixture: { controls: { failUpload: boolean } } }
      ).designFixture.controls.failUpload = false),
  );
  await page.getByRole('button', { name: 'Reload design systems', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Publish 0.1.1', exact: true })).toBeEnabled();
  await page.getByRole('button', { name: 'Publish 0.1.1', exact: true }).click();
  await expect(page.locator('.design-system-head [role="status"]')).toContainText(
    'Published 0.1.1.',
  );
  await expect(page.getByRole('button', { name: 'Publish 0.1.2', exact: true })).toHaveCount(0);
});

test('the Published notice sits in the header over the content, then goes away (#6272)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page);
  await pickSystem(page, 'Acme');
  await page.getByRole('button', { name: 'Publish 0.1.1', exact: true }).click();
  const notice = page.getByRole('status').filter({ hasText: 'Published 0.1.1.' });
  await expect(notice).toBeVisible();
  await expect(page.locator('.design-system-head').getByRole('status')).toHaveText(
    'Published 0.1.1.',
  );
  await expect(page.locator('.tmt-ui-topbar').getByRole('status')).toHaveCount(0);
  await expect(page.locator('h1')).toHaveCount(1);
  await expect(page.locator('.tmt-ui-topbar-navigation h1')).toHaveAccessibleName('Design');
  // The document header starts below the pill and contains the notice.
  const pill = (await page.locator('.tmt-ui-shell-bar:visible .tmt-ui-shell-open').boundingBox())!;
  const header = (await page.locator('.design-system-head').boundingBox())!;
  const note = (await notice.boundingBox())!;
  expect(header.y - pill.y - pill.height).toBe(24);
  expect(note.x).toBeGreaterThanOrEqual(header.x);
  expect(note.y).toBeGreaterThanOrEqual(header.y);
  expect(note.y + note.height).toBeLessThanOrEqual(header.y + header.height);
  expect(note.x + note.width).toBeLessThanOrEqual((page.viewportSize()?.width ?? 1440) - 16);
  // Like the page's other status lines it goes after a while; an unchanged draft stays published.
  await expect(notice).toHaveCount(0, { timeout: 12_000 });
  await expect(page.getByRole('button', { name: 'Publish 0.1.2', exact: true })).toHaveCount(0);
});

test('a page titled by its own tag shows the tag once in the Design sidebar (#6272)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, true, base, true);
  await pickSystem(page, 'tmt-tui');
  await openFromOverview(page, 'Components', 'Gauge');
  const tree = page.getByRole('navigation', { name: 'tmt-tui pages', exact: true });
  const mark = tree.getByRole('link', { name: /^tui-mark/ });
  await expect(mark).toBeVisible();
  // The title is the tag: one line, not the same word twice.
  await expect(mark).toHaveText('tui-mark');
  await expect(mark.locator('.design-page-tree-tag')).toHaveCount(0);
  // A page with a name of its own keeps its tag under it.
  const gauge = tree.getByRole('link', { name: /^Gauge/ });
  await expect(gauge.locator('.design-page-tree-tag')).toHaveText('tui-gauge');
});

test('a system with no CSS of its own still draws its docs pages in the Design docs chrome (#6272)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, true, base, true);
  await pickSystem(page, 'tmt-tui');
  await openFromOverview(page, 'Components', 'tui-mark');
  const frame = designFrame(page);
  await expect(frame.getByRole('heading', { name: 'Terminal mark', exact: true })).toBeVisible();
  const canvas = frame.locator('.docs-canvas').first();
  const snippet = frame.locator('.docs-snippet').first();
  await expect(canvas).toBeVisible();
  // The canvas is a bordered, padded stage and the snippet a mono code box, as on the docs site.
  const paint = async () => ({
    canvas: await canvas.evaluate((node) => {
      const style = getComputedStyle(node);
      return {
        display: style.display,
        padding: style.paddingTop,
        border: style.borderTopWidth,
        radius: style.borderTopLeftRadius,
        cardRadius: style.getPropertyValue('--tmt-ui-radius-card').trim(),
      };
    }),
    snippet: await snippet.evaluate((node) => {
      const style = getComputedStyle(node);
      const pre = getComputedStyle(node.querySelector('pre')!);
      return {
        border: style.borderTopWidth,
        font: pre.fontFamily,
        padding: pre.paddingTop,
        white: pre.whiteSpace,
      };
    }),
  });
  const drawn = await paint();
  expect(drawn.canvas.display).toBe('flex');
  expect(Number.parseFloat(drawn.canvas.padding)).toBeGreaterThanOrEqual(16);
  expect(Number.parseFloat(drawn.canvas.border)).toBeGreaterThan(0);
  expect(Number.parseFloat(drawn.canvas.radius)).toBeGreaterThan(0);
  expect(drawn.canvas.radius).toBe(drawn.canvas.cardRadius);
  expect(Number.parseFloat(drawn.snippet.border)).toBeGreaterThan(0);
  expect(drawn.snippet.font).toMatch(/mono|Menlo|Consolas|monospace/i);
  // The code keeps its line breaks and indent; a long line wraps inside the box (#6716).
  expect(drawn.snippet.white).toBe('pre-wrap');
  // With no Usage section of its own, the page keeps its hero's heading and code, and the stage
  // fits a one-line example.
  const hero = frame.locator('.docs-hero');
  await expect(hero.getByRole('heading', { name: 'tmt', exact: true })).toBeVisible();
  await expect(hero.locator('.docs-snippet')).toBeVisible();
  await expect(hero.locator('.docs-snippet')).toContainText('<tui-mark data="working"></tui-mark>');
  expect((await canvas.boundingBox())!.height).toBeLessThan(120);
  // The tmt GUI draws the same chrome, so one set of rules serves every system.
  await pickSystem(page, 'Acme');
  await openFromOverview(page, 'Components', 'Button');
  await expect(designFrame(page).locator('.docs-canvas').first()).toBeVisible();
  const reference = await designFrame(page)
    .locator('.docs-canvas')
    .first()
    .evaluate((node) => {
      const style = getComputedStyle(node);
      return { padding: style.paddingTop, border: style.borderTopWidth };
    });
  expect(reference).toEqual({ padding: drawn.canvas.padding, border: drawn.canvas.border });
  // A tmt GUI page has its Usage snippet, so its hero stays a bare stage.
  await expect(designFrame(page).locator('.docs-hero > h3')).toBeHidden();
  await expect(designFrame(page).locator('.docs-hero .docs-snippet')).toBeHidden();
});

test('standalone Design keeps its docs, system cards and editing links on their owning mounts', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await open(page, true, '/design');
  await expect(page).toHaveURL(/\/design\/ds\/gui$/);
  await openGuiButton(page);
  await pickSystem(page, 'Acme');
  await expect(page.locator('.design-system-title')).toHaveText('Acme');
  // A card in the system's overview opens its page in Design.
  await openFromOverview(page, 'Components', 'Button');
  await expect(page).toHaveURL(/\/design\/systems\/[0-9a-f-]+\/[0-9a-f-]+$/);
  await expect(
    designFrame(page).getByRole('heading', { name: 'Button', exact: true }),
  ).toBeVisible();
  await expect(page.getByRole('link', { name: 'Open in Work', exact: true })).toHaveAttribute(
    'href',
    /^http:\/\/127\.0\.0\.1:[0-9]+\/colab\/pages\/[0-9a-f-]+$/,
  );
});

test('the pill opens the design-system group from the keyboard and closes on Escape', async ({
  page,
}) => {
  await open(page);
  await expect(
    page.locator('.tmt-ui-topbar').getByRole('button', { name: /^Design system/ }),
  ).toHaveCount(0);
  const trigger = systemMenu(page);
  await trigger.focus();
  await trigger.press('Enter');
  const current = systemLinks(page).filter({ hasText: 'tmt GUI' });
  await expect(current).toHaveAttribute('aria-current', 'page');
  await expect(current).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(systemLinks(page).filter({ hasText: 'tmt TUI' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(systemLinks(page).first()).toBeHidden();
  await expect(trigger).toBeFocused();
});

for (const slow of [false, true])
  test(`a click on a design-system example in selection mode quotes the whole example${slow ? ' on a slow computer (#9049)' : ''}`, async ({
    page,
  }, info) => {
    // Every look of a frame at its clock costs a millisecond, so no reading fits in one go.
    if (slow)
      await page.addInitScript(() => {
        if (window === top) return;
        const now = performance.now.bind(performance);
        let spent = 0;
        performance.now = () => now() + ++spent;
      });
    await page.setViewportSize({ width: 1440, height: 1000 });
    await open(page);
    await pickSystem(page, 'Acme');
    await openFromOverview(page, 'Components', 'Button');
    const example = designFrame(page).locator('[data-ds-example="button:secondary"]');
    await expect(example.getByRole('button', { name: 'Draft', exact: true })).toBeVisible();
    // C in the page toggles selection mode, as on any Colab page.
    await designFrame(page).locator('h1').click();
    await page.keyboard.press('c');
    // The rail and its panel stand beside the Design header, which ends where they start (#7026).
    const designHeader = page.locator('.tmt-ui-shell-bar');
    const beside = (other: Locator) => async () => {
      const [bar, box] = await Promise.all([designHeader.boundingBox(), other.boundingBox()]);
      return !!bar && !!box && box.x >= bar.x + bar.width - 0.5;
    };
    await expect.poll(beside(page.locator('.tmt-side-rail'))).toBe(true);
    await example.getByRole('button', { name: 'Draft', exact: true }).click();
    const popover = page.getByRole('dialog', { name: 'Annotate selection' });
    await expect(popover).toBeVisible();
    await expect.poll(beside(popover)).toBe(true);
    // The anchor is the example's text: its live label and the markup that draws it.
    await expect(popover).toContainText('<acme-button variant="secondary">Draft</acme-button>');
    await page.screenshot({ path: info.outputPath('annotate-the-example.png') });
    await page.keyboard.type('Make this the outline variant');
    await page.keyboard.press('Enter');
    const anchors = () =>
      page.evaluate(
        () =>
          (window as unknown as { designFixture: { anchors: { anchor: { exact: string } }[] } })
            .designFixture.anchors,
      );
    await expect.poll(async () => (await anchors()).length).toBe(1);
    const [{ anchor }] = await anchors();
    // The label line keeps the quote unique; then the live label and the markup.
    expect(anchor.exact).toBe(
      'button:secondaryDraft<acme-button variant="secondary">Draft</acme-button>',
    );
  });

test('Design attachment confirmation is placed below the Design header', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await open(page);
  // The pill names Design; its logo is a circle and the crumb starts at the system (#7113).
  await expect(page.locator('.tmt-ui-topbar-title-prefix')).toHaveCount(0);
  await expect(page.locator('.tmt-ui-shell-open-mark').first()).toHaveCSS('border-radius', '50%');
  await expect(page.locator('.tmt-ui-shell-open-mark > .tmt-brand-mark').first()).toHaveCSS(
    'border-radius',
    '50%',
  );
  await openGuiButton(page);
  // A built-in page holds files on its discussion page, made by the first Comment.
  await page.getByRole('button', { name: 'Selection mode', exact: true }).click();
  await expect.poll(async () => (await discussionPages(page)).length).toBe(1);
  const id = '11111111-1111-4111-8111-111111111111';
  await page.evaluate((attachmentId) => {
    const fixture = (
      window as unknown as {
        designFixture: {
          pages: Map<string, { title: string; source: string }>;
          addAttachment(page: string, id: string): void;
        };
      }
    ).designFixture;
    const selected = [...fixture.pages].find(([, item]) => item.title === 'Button · tmt GUI')![0];
    fixture.addAttachment(selected, attachmentId);
  }, id);
  await designFrame(page)
    .locator('body')
    .evaluate((body, attachmentId) => {
      const link = body.ownerDocument.createElement('a');
      link.href = `colab-attachment:${attachmentId}`;
      link.download = 'example.txt';
      link.textContent = 'Download example';
      body.prepend(link);
    }, id);
  await designFrame(page).getByRole('link', { name: 'Download example' }).click();
  const dialog = page.getByRole('dialog', { name: 'Download attachment' });
  await expect(dialog).toBeVisible();
  await expect
    .poll(async () => {
      const [bar, box] = await Promise.all([
        page.locator('.tmt-ui-shell-bar').boundingBox(),
        dialog.boundingBox(),
      ]);
      return !!bar && !!box && box.y >= bar.y + bar.height;
    })
    .toBe(true);
});

test('an agent patch of an example re-renders the open Design page live', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await open(page);
  await pickSystem(page, 'Acme');
  await openFromOverview(page, 'Components', 'Button');
  const example = designFrame(page).locator('[data-ds-example="button:secondary"]');
  await expect(example.getByRole('button', { name: 'Draft', exact: true })).not.toHaveAttribute(
    'data-variant',
    'outline',
  );
  // The anchored edit the agent makes from the example's quote: its live markup and its snippet.
  const pageId = page.url().split('/').pop()!;
  await page.evaluate((id) => {
    const fixture = (
      window as unknown as {
        designFixture: { patch(id: string, find: string, replace: string): void };
      }
    ).designFixture;
    fixture.patch(
      id,
      '<acme-button variant="secondary">Draft</acme-button>',
      '<acme-button variant="outline">Draft</acme-button>',
    );
    fixture.patch(
      id,
      '&lt;acme-button variant=&quot;secondary&quot;&gt;Draft',
      '&lt;acme-button variant=&quot;outline&quot;&gt;Draft',
    );
  }, pageId);
  await expect(example.getByRole('button', { name: 'Draft', exact: true })).toHaveAttribute(
    'data-variant',
    'outline',
  );
  await expect(example.locator('pre')).toContainText(
    '<acme-button variant="outline">Draft</acme-button>',
  );
  // One place holds each example: the page's block keeps only what publish compiles.
  const block = await page.evaluate((id) => {
    const source = (
      window as unknown as { designFixture: { pages: Map<string, { source: string }> } }
    ).designFixture.pages.get(id)!.source;
    return JSON.parse(/data-tmt-ds="component">([\s\S]*?)<\/script>/.exec(source)![1]);
  }, pageId);
  expect(Object.keys(block)).not.toContain('examples');
  expect(Object.keys(block)).not.toContain('notes');
});

test('a component edit shows at once on the draft, and the header can show a release (#5967)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await open(page);
  await pickSystem(page, 'Acme');
  await openFromOverview(page, 'Components', 'Button');
  const button = designFrame(page)
    .locator('[data-ds-example="button:secondary"]')
    .getByRole('button', { name: 'Draft', exact: true });
  await expect(button).toBeVisible();
  // A draft edit redraws the page in a new frame; a read during that swap is not an answer yet.
  const outline = () =>
    button.evaluate((element) => getComputedStyle(element).outlineColor).catch(() => 'detached');
  const marked = 'rgb(1, 2, 3)';
  expect(await outline()).not.toBe(marked);
  // A Design author's edit of the component's CSS, unpublished: the draft draws it.
  const pageId = page.url().split('/').pop()!;
  await page.evaluate((id) => {
    (
      window as unknown as {
        designFixture: { patch(id: string, find: string, replace: string): void };
      }
    ).designFixture.patch(id, '"css": "', '"css": "[data-variant]{outline:3px solid rgb(1, 2, 3)}');
  }, pageId);
  await expect.poll(outline).toBe(marked);
  const shown = page.getByRole('button', { name: /^Shown version/ });
  await expect(shown).toContainText('Draft');
  // The release view shows what 0.1.0 locked, without the edit, and Draft brings it back.
  await shown.click();
  await page.getByRole('menuitemradio', { name: 'Release 0.1.0', exact: true }).click();
  await expect(shown).toContainText('Release 0.1.0');
  await expect.poll(outline).not.toBe(marked);
  await shown.click();
  await page.getByRole('menuitemradio', { name: 'Draft', exact: true }).click();
  await expect.poll(outline).toBe(marked);
});

for (const stage of ['progress', 'stalled'] as const) {
  test(`a ${stage} design-system create can close without cancelling`, async ({ page }) => {
    await open(page);
    const before = page.url();
    await page.evaluate(() => {
      const fixture = (window as any).designFixture;
      fixture.controls.holdCreate = true;
      const original = window.setTimeout;
      window.setTimeout = ((callback: TimerHandler, delay?: number, ...args: unknown[]) =>
        original(callback, delay === 60_000 ? 1_000 : delay, ...args)) as typeof window.setTimeout;
    });
    await newSystem(page);
    const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
    await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Brio');
    await dialog.getByRole('textbox', { name: 'Tag prefix', exact: true }).fill('brio');
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(dialog.getByRole('status')).toHaveText(`Creating pages: 0 of ${creationTotal}`);
    await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toBeDisabled();
    await expect(dialog.getByRole('textbox', { name: 'Tag prefix', exact: true })).toBeDisabled();
    const ink = await dialog
      .locator('p')
      .first()
      .evaluate((node) => getComputedStyle(node).color);
    await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toHaveCSS(
      'color',
      ink,
    );
    await expect(dialog.getByRole('textbox', { name: 'Tag prefix', exact: true })).toHaveCSS(
      'color',
      ink,
    );
    await expect(dialog.getByRole('button', { name: 'Creating…', exact: true })).toBeDisabled();
    if (stage === 'stalled')
      await expect(dialog.getByRole('status')).toHaveText(
        `Still creating (0 of ${creationTotal}). This can take a while.`,
      );
    await dialog.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(dialog).toHaveCount(0);
    await newSystem(page);
    await expect(dialog.getByRole('button', { name: 'Creating…', exact: true })).toBeDisabled();
    await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('Brio');
    await dialog.getByRole('button', { name: 'Close', exact: true }).click();
    await page.evaluate(() => (window as any).designFixture.controls.releaseCreate());
    await expect
      .poll(
        () =>
          page.evaluate(() =>
            [...(window as any).designFixture.pages.values()].some(
              (entry: any) =>
                entry.title === 'Brio' &&
                entry.source.includes('"releases"') &&
                entry.attachments.length > 0,
            ),
          ),
        { timeout: 30_000 },
      )
      .toBe(true);
    await expect(page).toHaveURL(before);
  });
}

test('a long Design name fits the overview and component workspace on a phone', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page);
  await newSystem(page);
  const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
  const name = 'InternationalCommerceAccessibilityGuidelines';
  await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill(name);
  await dialog.getByRole('textbox', { name: 'Tag prefix', exact: true }).fill('brio');
  await dialog.getByRole('button', { name: 'Create', exact: true }).click();
  const fits = async () => {
    await expect(page.locator('.design-system-title')).toHaveText(name);
    expect(
      await page.locator('.design-workspace').evaluate((el) => el.scrollWidth <= el.clientWidth),
    ).toBe(true);
  };
  await fits();
  await designFrame(page).getByRole('link', { name: 'Button', exact: true }).click();
  await expect(
    designFrame(page).getByRole('heading', { name: 'Button', exact: true }),
  ).toBeVisible();
  await fits();
});

test('a refused create offers retry; an unknown outcome offers a status check', async ({
  page,
}) => {
  await open(page);
  await page.evaluate(() => {
    (window as any).designFixture.controls.refuseCreate = true;
  });
  await newSystem(page);
  let dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
  await dialog.getByRole('button', { name: 'Create', exact: true }).click();
  await expect(dialog.getByRole('alert')).toHaveText('Fixture creation refused');
  await expect(dialog.getByRole('button', { name: 'Try again', exact: true })).toBeEnabled();
  await dialog.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(dialog).toHaveCount(0);
  const roots = () =>
    page.evaluate(
      () =>
        [...(window as any).designFixture.pages.values()].filter(
          (entry: any) => entry.title === 'My design system',
        ).length,
    );
  await page.setViewportSize({ width: 390, height: 420 });
  const beforeUnknown = await roots();
  await page.evaluate(() => {
    (window as any).designFixture.controls.unknownCreate = true;
  });
  await newSystem(page);
  dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
  await dialog.getByRole('button', { name: 'Create', exact: true }).click();
  await expect(dialog.getByRole('alert')).toHaveText(
    'Could not confirm a page. Resume to check the result before continuing.',
  );
  await expect(dialog.getByRole('button', { name: 'Try again', exact: true })).toHaveCount(0);
  await expect(dialog.getByRole('button', { name: 'Resume', exact: true })).toBeEnabled();
  await expect(dialog.getByRole('button', { name: 'Close', exact: true })).toBeEnabled();
  await expect(dialog.getByRole('alert')).toBeInViewport({ ratio: 0.99 });
  // The owner made the root before its acknowledgment was lost.
  expect(await roots()).toBe(beforeUnknown + 1);
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await newSystem(page);
  dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
  // Resume sends the same page.new again: it finds that root and finishes it, never a second one.
  await dialog.getByRole('button', { name: 'Resume', exact: true }).click();
  await expect(dialog).toHaveCount(0);
  // The dialog closes before the resumed overview's renderer has finished loading.
  await expect(page.locator('.design-system-title')).toHaveText('My design system');
  await expect(designFrame(page).getByRole('link', { name: 'Button', exact: true })).toBeVisible();
  expect(await roots()).toBe(beforeUnknown + 1);
});

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`capture uncertain creation resume ${width} ${theme}`, async ({ page }) => {
      test.skip(!captures);
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await open(page);
      await page.evaluate(() => {
        (window as any).designFixture.controls.unknownCreate = true;
      });
      await newSystem(page);
      const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
      await dialog.getByRole('button', { name: 'Create', exact: true }).click();
      await expect(dialog.getByRole('button', { name: 'Resume', exact: true })).toBeEnabled();
      await capture(page, `resume-${width}-${theme}.png`);
    });
    for (const stage of ['progress', 'stalled'] as const) {
      test(`capture ${stage} creation ${width} ${theme}`, async ({ page }) => {
        test.skip(!captures);
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await open(page);
        await page.evaluate(() => {
          (window as any).designFixture.controls.holdCreate = true;
          const original = window.setTimeout;
          window.setTimeout = ((callback: TimerHandler, delay?: number, ...args: unknown[]) =>
            original(
              callback,
              delay === 60_000 ? 1_000 : delay,
              ...args,
            )) as typeof window.setTimeout;
        });
        await newSystem(page);
        const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
        await dialog.getByRole('button', { name: 'Create', exact: true }).click();
        await expect(dialog.getByRole('status')).toHaveText(
          stage === 'stalled'
            ? `Still creating (0 of ${creationTotal}). This can take a while.`
            : `Creating pages: 0 of ${creationTotal}`,
        );
        await capture(page, `${stage}-${width}-${theme}.png`);
        await dialog.getByRole('button', { name: 'Close', exact: true }).click();
        await page.evaluate(() => (window as any).designFixture.controls.releaseCreate());
      });
    }
  }
}

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Design library confirmation and autocomplete at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 950 });
      await page.emulateMedia({ colorScheme: theme });
      const external: string[] = [];
      page.on('request', (request) => {
        const host = new URL(request.url()).hostname;
        if (host === 'esm.sh' || host === 'registry.npmjs.org') external.push(request.url());
      });
      await open(page, true, base, false, { libraryIntake: true });
      await pickSystem(page, 'Acme');
      await newSystem(page);
      const reference = page.getByRole('dialog', { name: 'New design system', exact: true });
      await expect(reference).toBeVisible();
      await capture(page, `library-reference-${width}-${theme}.png`);
      await reference.getByRole('button', { name: 'Cancel', exact: true }).click();

      await page.getByRole('button', { name: 'Libraries', exact: true }).click();
      const libraries = page.getByRole('dialog', { name: 'Libraries', exact: true });
      await libraries
        .getByRole('textbox', { name: 'Package and exact version' })
        .fill('@radix-ui/react-checkbox@1.3.3');
      await libraries.getByRole('textbox', { name: 'Library name' }).fill('checkbox');
      await capture(page, `library-input-${width}-${theme}.png`);
      await libraries.getByRole('button', { name: 'Continue', exact: true }).click();
      const confirm = page.getByRole('dialog', { name: 'Confirm library download', exact: true });
      await expect(
        confirm.getByText('@radix-ui/react-checkbox@1.3.3', { exact: true }),
      ).toBeVisible();
      await expect(confirm.getByText('esm.sh', { exact: true })).toBeVisible();
      await capture(page, `library-confirm-${width}-${theme}.png`);
      await confirm.getByRole('button', { name: 'Back', exact: true }).click();
      expect(external).toEqual([]);

      // Reopen with fresh fields. Keyboard selection and the native version popup
      // use the same system, viewport and request observer as the typed entry.
      await libraries.getByRole('button', { name: 'Cancel', exact: true }).click();
      await page.getByRole('button', { name: 'Libraries', exact: true }).click();
      const entry = libraries.getByRole('textbox', { name: 'Package and exact version' });
      await entry.fill('mui');
      const suggestions = libraries.getByRole('listbox', { name: 'Package suggestions' });
      const options = suggestions.getByRole('option');
      await expect(options.first()).toBeVisible();
      await capture(page, `library-suggestions-${width}-${theme}.png`);

      // Arrow keys move through the rows and Enter picks one.
      await entry.press('ArrowDown');
      await expect(options.nth(1)).toHaveAttribute('aria-selected', 'true');
      await entry.press('ArrowUp');
      await entry.press('Enter');
      await expect(entry).toHaveValue('@mui/material');
      await expect(libraries.getByRole('textbox', { name: 'Library name' })).toHaveValue(
        'material',
      );
      // One control: the tags first, then the full list once the owner opens it.
      const version = libraries.getByRole('combobox', { name: 'Version', exact: true });
      await version.click();
      await page.getByRole('option', { name: 'latest · 7.3.4', exact: true }).click();
      await expect(entry).toHaveValue('@mui/material@7.3.4');
      await version.click();
      await expect(page.getByRole('option', { name: '7.3.3', exact: true })).toBeVisible();
      await capture(page, `library-versions-${width}-${theme}.png`);
      await page.getByRole('option', { name: '7.3.3', exact: true }).click();
      await expect(entry).toHaveValue('@mui/material@7.3.3');
      await libraries.getByRole('button', { name: 'Continue', exact: true }).click();
      await expect(confirm.getByText('@mui/material@7.3.3', { exact: true })).toBeVisible();
      expect(external).toEqual([]);
    });

// #8034: agents' proposals are inert text; Add opens the same confirmation naming the proposer,
// and only the owner's Download runs the intake; Decline fetches nothing.
test('Design library proposals wait for the owner to add or decline them', async ({ browser }) => {
  test.setTimeout(90000);
  for (const width of [1440, 390]) {
    for (const theme of ['light', 'dark'] as const) {
      const page = await browser.newPage({ viewport: { width, height: 950 }, colorScheme: theme });
      const external: string[] = [];
      page.on('request', (request) => {
        const host = new URL(request.url()).hostname;
        if (host === 'esm.sh' || host === 'registry.npmjs.org') external.push(request.url());
      });
      try {
        await open(page, true, base, false, { libraryIntake: true, libraryProposals: true });
        await pickSystem(page, 'Acme');
        await page.getByRole('button', { name: 'Libraries', exact: true }).click();
        const libraries = page.getByRole('dialog', { name: 'Libraries', exact: true });
        const proposed = libraries.getByRole('region', { name: 'Proposed by agents' });
        await expect(proposed).toBeVisible();
        await capture(page, `library-proposals-${width}-${theme}.png`);

        await proposed
          .getByRole('button', { name: 'Add @radix-ui/react-checkbox@1.3.3', exact: true })
          .click();
        const confirm = page.getByRole('dialog', { name: 'Confirm library download', exact: true });
        await expect(confirm.getByText('esm.sh', { exact: true })).toBeVisible();
        await capture(page, `library-proposal-confirm-${width}-${theme}.png`);
        // The fixture refuses the download: the proposal stays pending.
        await confirm.getByRole('button', { name: 'Download and add', exact: true }).click();
        await expect(confirm.getByRole('alert')).toHaveText('Fixture download is disabled.');
        await confirm.getByRole('button', { name: 'Back', exact: true }).click();
        await expect(proposed.getByRole('listitem')).toHaveCount(2);

        await proposed.getByRole('button', { name: 'Decline clsx@1.3.3', exact: true }).click();
        // The dialog stays open and the list follows the saved root.
        await expect(proposed.getByRole('listitem')).toHaveCount(1);
        await expect(proposed).not.toContainText('clsx');
        expect(external).toEqual([]);
      } finally {
        await page.close();
      }
    }
  }
});
