import { APP_POLICY, RENDERER_POLICY, atLeastAsStrict } from '../test/document-policy.js';
import { expect, test, type Frame, type Page } from '@playwright/test';

import { mkdir } from 'node:fs/promises';
import { spawnSync } from 'node:child_process';
import { commentsRegion, discussionThread } from '../test/comments-region.js';
import { backToPageList, showAllPages, workTabs } from '../test/home-list.js';
import { menuSearch, openShellMenu, shellPill } from '../test/shell-menu.js';
import { annotationInput } from '../acceptance/harness/ask.js';
import { servePageRuntime } from './page-runtime.js';
import {
  binariesBuilt,
  remoteBinary,
  startIsolatedDoor,
  type IsolatedDoor,
} from './isolated-door.js';

/**
 * Conditions for Colab as a route of the one TMT web app at `/page/...` (#3937; feat-lead's and
 * tmt-lead's conditions): every link form printed so far lands on `/page/...` with its search
 * keys, a reload of a page route works, the app document's policy is no looser than today's,
 * the renderer stays a separate sandboxed opaque frame, and unmounting releases what Colab started.
 *
 * The router and module tests run over the local transports (test/spa-links-browser.tsx). The
 * door tests run against a private door: the real tmt-remote and tmt-colab binaries in a throwaway
 * HOME (e2e/isolated-door.ts; use `go/bin/tmt-remote` and `go/bin/tmt-page`, or set
 * TMT_REMOTE_BINARY and TMT_COLAB_BINARY). TMT_SPA_DOOR_ORIGIN instead points the unpaired checks at
 * a door that is already running. The paired tests pair through the door's own pairing page.
 */
const fixture = '/test/spa-links-browser.tsx';
const space = '10000000-0000-4000-8000-000000000001';
const page1 = '12345678-0000-4000-8000-000000000001';
const reading = '10000000-0000-4000-8000-000000000401';
const externalDoor = process.env.TMT_SPA_DOOR_ORIGIN;

// Renderer routing may still be fulfilling when a home-only assertion completes.
// Finish those callbacks before Playwright closes this fixture's page.
test.afterEach(async ({ page }) => {
  await page.unrouteAll({ behavior: 'wait' });
});

/** The door answers `/page/renderer.html` with the renderer document and its policy; the dev
 * server serves the same file at `/renderer.html`. */
async function serveRendererLikeTheDoor(page: Page) {
  const origin = new URL(page.url()).origin;
  await page.route('**/page/renderer.html', async (route) =>
    route.fulfill({ response: await route.fetch({ url: `${origin}/renderer.html` }) }),
  );
}

/** The renderer frame once it has navigated: the iframe element and its `src` exist before the frame's
 * own URL does, and until then the frame is still `about:blank`. */
async function rendererFrame(page: Page): Promise<Frame> {
  const find = () =>
    page.frames().find((candidate) => candidate.url().endsWith('/page/renderer.html'));
  await expect.poll(find).toBeDefined();
  return find()!;
}

async function open(page: Page, url: string) {
  await page.goto('/');
  await serveRendererLikeTheDoor(page);
  await page.evaluate(async ({ fixture, url }) => (await import(fixture)).mountAt(url), {
    fixture,
    url,
  });
}
const here = (page: Page) => page.evaluate(() => location.pathname + location.search);

const owner = `#space=${space}&path=${encodeURIComponent(`/pages/${page1}`)}`;
const forms: [string, string, string][] = [
  ['the printed short link', '/page/12345678', `/page/${page1}`],
  [
    'a short link with a reading',
    `/page/12345678#read=${reading}`,
    `/page/${page1}?read=${reading}`,
  ],
  [
    'a short link with an anchor',
    '/page/12345678#anchor=digest-matrix',
    `/page/${page1}?anchor=digest-matrix`,
  ],
  ['a short link with a thread', `/page/12345678#t=${reading}`, `/page/${page1}`],
  ['an owner link on the moved mount', `/page/${owner}`, `/page/${page1}`],
  [
    'an owner link with a reading',
    `/page/${owner}&read=${reading}`,
    `/page/${page1}?read=${reading}`,
  ],
  [
    'an owner link with an anchor',
    `/page/${owner}&anchor=digest-matrix`,
    `/page/${page1}?anchor=digest-matrix`,
  ],
  [
    'an owner link that kept its query',
    `/page/?read=${reading}${owner}`,
    `/page/${page1}?read=${reading}`,
  ],
  ['the preview hash path', `/page/#/pages/${page1}`, `/page/${page1}`],
  ['the page route itself', `/page/${page1}`, `/page/${page1}`],
  [
    'a page route with a reading',
    `/page/${page1}?read=${reading}`,
    `/page/${page1}?read=${reading}`,
  ],
];
for (const [name, start, landing] of forms) {
  test(`${name} lands on ${landing}`, async ({ page }) => {
    await open(page, start);
    await expect.poll(() => here(page)).toBe(landing);
    await expect(
      page.frameLocator('iframe').getByRole('heading', { name: 'Original content' }),
    ).toBeVisible();
  });
}

const numberedForms: [string, string, string][] = [
  ['its number', '/page/W-116', '/page/W-116'],
  ['its ID route', `/page/${page1}`, '/page/W-116'],
  ['its ID prefix', '/page/12345678', '/page/W-116'],
  [
    'its number and an anchor',
    '/page/W-116#anchor=digest-matrix',
    '/page/W-116?anchor=digest-matrix',
  ],
];
for (const [name, start, landing] of numberedForms) {
  test(`a numbered page opened by ${name} shows its number, through a list, Back and Forward`, async ({
    page,
  }) => {
    await page.goto('/');
    await serveRendererLikeTheDoor(page);
    await page.evaluate(
      async ({ fixture, url }) =>
        (await import(fixture)).mountAt(url, undefined, undefined, 'W-116'),
      { fixture, url: start },
    );
    const content = page.frameLocator('iframe').getByRole('heading', { name: 'Original content' });
    await expect(content).toBeVisible();
    await expect.poll(() => here(page)).toBe(landing);
    await backToPageList(page);
    await expect(content).toHaveCount(0);
    await expect.poll(() => here(page)).toBe('/page/work/list');
    // Work, then the list: the page's entry is two back.
    await page.goBack();
    await page.goBack();
    await expect(content).toBeVisible();
    await expect.poll(() => here(page)).toBe(landing);
    await page.goForward();
    await page.goForward();
    await expect.poll(() => here(page)).toBe('/page/work/list');
  });
}

test('a page link in a body opens in the one document, not as a new load', async ({ page }) => {
  await page.goto('/');
  await serveRendererLikeTheDoor(page);
  await page.evaluate(
    async ({ fixture, url }) =>
      (await import(fixture)).mountAt(url, 'See [the proposal](/page/12345678#digest-matrix) now'),
    {
      fixture,
      url: '/page/',
    },
  );
  const link = page.locator('#spa-body').getByRole('link', { name: 'the proposal' });
  // Inside the app the printed link is the app's own short location.
  await expect(link).toHaveAttribute('href', '/page/12345678#digest-matrix');
  await page.evaluate(() => {
    (window as unknown as { __document: string }).__document = 'same';
  });
  await link.click();
  await expect.poll(() => here(page)).toBe(`/page/${page1}?anchor=digest-matrix`);
  // The same document: its own state survived, and no navigation was recorded after the first.
  expect(await page.evaluate(() => (window as unknown as { __document?: string }).__document)).toBe(
    'same',
  );
  expect(await page.evaluate(() => performance.getEntriesByType('navigation').length)).toBe(1);
});

test('a short link with a thread keeps the thread fragment on the page route', async ({ page }) => {
  await open(page, `/page/12345678#t=${reading}`);
  await expect.poll(() => here(page)).toBe(`/page/${page1}`);
  // The page route carries the fragment the deep-thread handler reads.
  expect(await page.evaluate(() => location.hash)).toBe(`#t=${reading}`);
});

test('the printed space link and a bare mount land on Work', async ({ page }) => {
  for (const start of ['/page/', `/page/#space=${space}`]) {
    await open(page, start);
    await expect.poll(() => here(page)).toBe('/page/');
    await expect(page.getByRole('heading', { name: 'Work', exact: true })).toBeVisible();
    await expect(
      page
        .getByRole('region', { name: 'Recently updated', exact: true })
        .getByRole('link', { name: 'Original proposal', exact: true }),
    ).toBeVisible();
  }
});

test('an owner link to the old list lands on All pages without retaining the alias', async ({
  page,
}) => {
  await open(page, `/page/#space=${space}&path=%2Fall`);
  await expect.poll(() => here(page)).toBe('/page/work/list');
});

test('an open key on a link survives to the page route', async ({ page }) => {
  await open(page, `/page/12345678#open=${page1}`);
  await expect.poll(() => here(page)).toBe(`/page/${page1}?open=${page1}`);
});

test('the renderer is still a separate sandboxed frame with an opaque origin', async ({ page }) => {
  await open(page, `/page/${page1}`);
  const frame = page.locator('iframe');
  await expect(frame).toHaveCount(1);
  // Scripts run, and nothing else: never the app's origin, forms, popups or navigation.
  await expect(frame).toHaveAttribute('sandbox', 'allow-scripts');
  await expect(frame).toHaveAttribute('referrerpolicy', 'no-referrer');
  const src = new URL((await frame.getAttribute('src'))!, page.url());
  expect(src.pathname).toBe('/page/renderer.html');
  // The frame is its own document, not the app's, and its origin is opaque.
  const inside = await rendererFrame(page);
  expect(await inside.evaluate(() => window.origin)).toBe('null');
  expect(await frame.evaluate((node) => (node as HTMLIFrameElement).contentDocument)).toBe(null);
  expect(
    await page.evaluate(() => (document.querySelector('iframe') as HTMLIFrameElement).srcdoc),
  ).toBe('');
});

test('a page that opts in to the runtime renders in the shell with the runtime from /page/assets/', async ({
  page,
}) => {
  const fetched: string[] = [];
  page.on('request', (request) => {
    const url = new URL(request.url());
    if (url.pathname.includes('/assets/colab-runtime')) fetched.push(url.pathname);
  });
  await servePageRuntime(page);
  await page.goto('/');
  await serveRendererLikeTheDoor(page);
  await page.evaluate(
    async ({ fixture, url }) =>
      (await import(fixture)).mountAt(
        url,
        undefined,
        '<meta name="tmt-colab-runtime" content="react tailwind"><p id="opted">Marker</p>' +
          '<script>document.getElementById("opted").dataset.tmt = String(typeof window.tmt.html === "function")</script>',
      ),
    { fixture, url: `/page/${page1}` },
  );
  // The renderer and the runtime it loads share one base: beside /page/, not the page's route.
  const frame = page.locator('iframe');
  await expect(frame).toHaveAttribute('src', /\/page\/renderer\.html/);
  const inside = await rendererFrame(page);
  await expect(inside.locator('#opted')).toHaveAttribute('data-tmt', 'true');
  // A React page loads the base, Tailwind compiler and React (#6077, #8064) and nothing else.
  expect(fetched.sort()).toEqual([
    expect.stringMatching(/^\/page\/assets\/colab-runtime-base-[0-9a-f]{16}\.js$/),
    expect.stringMatching(/^\/page\/assets\/colab-runtime-react-[0-9a-f]{16}\.js$/),
    expect.stringMatching(/^\/page\/assets\/colab-runtime-tailwind-[0-9a-f]{16}\.js$/),
    '/page/assets/colab-runtime.css',
  ]);
});

// One setup serves every test of this file: they run in order on one worker (#8192).
test.describe.configure({ mode: 'default' });

test.describe('the door serving the TMT app', () => {
  let opening: ReturnType<typeof startIsolatedDoor> | undefined;
  let door: IsolatedDoor | undefined;
  let origin: string;
  test.beforeAll(async () => {
    // TMT_SPA_DOOR_ORIGIN points the unpaired checks at a door that is already running; it cannot
    // pair a browser, so the paired checks need the isolated door below.
    if (externalDoor) {
      origin = externalDoor;
      return;
    }
    if (!binariesBuilt()) return;
    opening = startIsolatedDoor();
    door = await opening.ready;
    origin = door.origin;
  });
  test.afterAll(async () => {
    await opening?.stop();
  });
  test.beforeEach(() => {
    test.skip(
      !externalDoor && !door,
      'Needs the native binaries: go/bin/tmt-remote and go/bin/tmt-page (or TMT_REMOTE_BINARY and TMT_COLAB_BINARY)',
    );
  });

  test('the app document of a short link has a policy no looser than today’s app document', async ({
    request,
  }) => {
    const response = await request.get(`${origin}/page/12345678`);
    expect(response.ok()).toBe(true);
    const policy = response.headers()['content-security-policy'];
    expect(policy, 'the document carries a Content-Security-Policy').toBeTruthy();
    expect(atLeastAsStrict(policy!, APP_POLICY)).toEqual([]);
  });

  test('every Colab route serves that same app document, unpaired', async ({ request }) => {
    const policies = new Set<string>();
    for (const path of ['/page/', '/page/12345678', `/page/${page1}`, '/page/settings']) {
      const response = await request.get(`${origin}${path}`);
      expect(response.status(), path).toBe(200);
      policies.add(response.headers()['content-security-policy'] ?? '');
    }
    expect(policies.size).toBe(1);
  });

  test('the renderer is served by the Colab mount with its own policy, not by the app', async ({
    request,
  }) => {
    test.skip(!door, 'The mount path needs the isolated door’s machine address');
    const renderer = await request.get(`${door!.mount}renderer.html`);
    expect(renderer.ok()).toBe(true);
    expect(renderer.headers()['content-security-policy']).toBe(RENDERER_POLICY);
    expect(await renderer.text()).toContain('Work page renderer');
    // The app origin has no renderer of its own: the frame never loads from the app document's path.
    expect((await request.get(`${origin}/page/renderer.html`)).status()).toBe(404);
  });

  test('the old short entry redirects into /page/ and keeps its path', async ({ request }) => {
    const short = await request.get(`${origin}/p/12345678`, { maxRedirects: 0 });
    expect(short.status()).toBe(308);
    expect(short.headers().location).toBe('/page/12345678');
  });

  test('a reload of a page route serves the TMT app, unpaired', async ({ page }) => {
    await page.goto(`${origin}/page/${page1}`);
    // The app's shell leads its bar with the pill (#7026).
    await expect(shellPill(page)).toBeVisible();
    await page.reload();
    await expect(shellPill(page)).toBeVisible();
    expect(new URL(page.url()).pathname).toBe(`/page/${page1}`);
  });

  test.describe('with a paired browser', () => {
    test('an old link to the Colab mount opens its page in /page/ and keeps its keys', async ({
      page,
    }) => {
      // The door refuses a query on mount paths (unchanged), so old owner links carry their keys
      // in the fragment; the mount's document moves them into the app before reading anything.
      const id = await door!.createPage('Moved page', '<h1>Moved content</h1>');
      await door!.pair(page);
      await page.goto(`${door!.mount}#path=${encodeURIComponent(`/pages/${id}`)}&read=${reading}`);
      await expect.poll(() => here(page)).toBe(`${door!.pagePath(id)}?read=${reading}`);
      await expect(page.locator('.colab-route')).toBeVisible();
    });

    test('an owner link to another space lands on the blocked view', async ({ page }) => {
      const id = await door!.createPage('Foreign page', '<h1>Foreign content</h1>');
      await door!.pair(page);
      const other = 'a'.repeat(32);
      await page.goto(
        `${door!.mount}#space=${other}&path=${encodeURIComponent(`/pages/${id}`)}&read=${reading}`,
      );
      await expect.poll(() => here(page)).toBe('/page/blocked');
      await expect(page.frameLocator('iframe').getByText('Foreign content')).toHaveCount(0);
    });

    test('a reload of a page route opens the same page in the TMT app', async ({ page }) => {
      const id = await door!.createPage('Reload page', '<h1>Reload content</h1>');
      await door!.pair(page);
      await page.goto(`${door!.origin}/page/${id}`);
      await expect(page.locator('.colab-route')).toBeVisible();
      await page.reload();
      await expect(page.locator('.colab-route')).toBeVisible();
      expect(new URL(page.url()).pathname).toBe(door!.pagePath(id));
      await expect(
        page.frameLocator('iframe').getByRole('heading', { name: 'Reload content' }),
      ).toBeVisible();
    });

    test('a paired browser opens Colab again after the door restarts', async ({ page }) => {
      const id = await door!.createPage('Restart page', '<h1>Restart content</h1>');
      await door!.pair(page);
      await door!.restartRemote();
      // The door's sessions ended; the route reopens this browser's session from its pairing.
      await page.goto(`${door!.origin}/page/${id}`);
      await expect(page.locator('.colab-route')).toBeVisible();
      await expect(
        page.frameLocator('iframe').getByRole('heading', { name: 'Restart content' }),
      ).toBeVisible();
      await expect(
        (await openShellMenu(page))
          .getByRole('link', { name: 'Work', exact: true })
          .and(page.locator('a[data-id="colab"]')),
      ).not.toHaveAttribute('aria-disabled', 'true');
    });

    test('a tab whose Colab was upgraded before it mounted still shows the update row in the shell bar', async ({
      page,
    }) => {
      const id = await door!.createPage('Upgrade page', '<h1>Upgrade content</h1>');
      await door!.pair(page);
      // The upgrade landed after the Colab module loaded and before anything read the mount's
      // entry, so every read of it names an upgraded build and only the module can say which
      // build it is. Only fetches are rewritten, never a navigation.
      let reads = 0;
      await page.route(
        (url) => url.pathname === new URL(door!.mount).pathname,
        async (route) => {
          if (route.request().isNavigationRequest()) return route.continue();
          reads++;
          const response = await route.fetch();
          const html = (await response.text()).replace(
            /index-[A-Za-z0-9_-]{8}\.js/,
            'index-NEWNEW34.js',
          );
          await route.fulfill({ response, body: html });
        },
      );
      await page.goto(`${door!.origin}/page/${id}`);
      await expect(page.locator('.colab-route')).toBeVisible();
      // The shell's notices row is the bar's last line, under the header Colab adopted on mount.
      const row = page.locator('.tmt-ui-shell-bar > .tmt-ui-shell-notices > [data-update-notice]');
      await expect(row).toBeVisible();
      await expect(row).toHaveAttribute('role', 'status');
      expect(reads).toBeGreaterThanOrEqual(1);
      const below = async () => {
        const [header, notice] = await Promise.all([
          page.locator('.tmt-ui-shell-bar > .tmt-ui-topbar').boundingBox(),
          row.boundingBox(),
        ]);
        expect(notice!.y).toBeGreaterThanOrEqual(header!.y + header!.height - 1);
      };
      await below();
      // Leaving through the rail suspends Colab: its notice leaves with it, so a Remote page shows
      // none. Coming back redraws the bar, and the notice is under the header again.
      await (await openShellMenu(page)).locator('a[data-id="digest"]').click();
      await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
      await expect(page.locator('[data-update-notice]')).toHaveCount(0);
      await expect(page.locator('.tmt-ui-shell-bar .tmt-ui-shell-notices')).toHaveCount(0);
      await (
        await openShellMenu(page)
      )
        .getByRole('link', { name: 'Work', exact: true })
        .and(page.locator('a[data-id="colab"]'))
        .click();
      await expect(page.locator('.colab-route')).toBeVisible();
      await expect(row).toBeVisible();
      await below();
      await Promise.all([
        page.waitForEvent('framenavigated', { predicate: (frame) => frame === page.mainFrame() }),
        row.getByRole('button', { name: 'Reload', exact: true }).click(),
      ]);
      await expect(page.locator('.colab-route')).toBeVisible();
    });

    test('a tab that runs the build the door serves shows no update row', async ({ page }) => {
      const id = await door!.createPage('Current page', '<h1>Current content</h1>');
      await door!.pair(page);
      const mount = new URL(door!.mount).pathname;
      const read = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === mount && !response.request().isNavigationRequest(),
      );
      await page.goto(`${door!.origin}/page/${id}`);
      await expect(page.locator('.colab-route')).toBeVisible();
      // The check has read the served build; give its result two frames to reach the shell.
      await (await read).finished();
      await page.evaluate(
        () =>
          new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          ),
      );
      await expect(page.locator('[data-update-notice]')).toHaveCount(0);
    });

    test('the list tab survives reload, Back and Forward in the TMT app', async ({ page }) => {
      const id = await door!.createPage('Tab page', '<h1>Tab content</h1>');
      await door!.pair(page);
      await page.goto(`${door!.origin}/page/work/list`);
      // A fresh visit to the bare list opens the default tab, All.
      await expect(page.getByRole('tab', { name: /^All, \d+\+?$/ })).toHaveAttribute(
        'aria-selected',
        'true',
      );
      await expect(page.locator(`[data-page-id="${id}"] a`)).toBeVisible();
      // Another tab is what the entry keeps; the page may not have reported its stage yet, so the
      // list leaves for it by its address.
      const discussion = page.getByRole('tab', { name: /^Discussion/ });
      await discussion.click();
      await page.reload();
      await expect(discussion).toHaveAttribute('aria-selected', 'true');
      await page.goto(`${door!.origin}/page/${id}`);
      await expect.poll(() => here(page)).toBe(door!.pagePath(id));
      await page.goBack();
      await expect(discussion).toHaveAttribute('aria-selected', 'true');
      await page.goForward();
      await expect.poll(() => here(page)).toBe(door!.pagePath(id));
      await expect(page.locator('.colab-route')).toBeVisible();
    });

    test('a page on the Work landing opens in the same document', async ({ page }) => {
      const id = await door!.createPage('Work fixture page', '<h1>Work fixture content</h1>');
      await door!.pair(page);
      // The shell's Home launcher opens Colab's Work landing.
      const home = page.locator('[data-work-home] .work-landing');
      const card = home
        .getByRole('region', { name: 'Recently updated', exact: true })
        .getByRole('link', { name: 'Work fixture page', exact: true });
      // Colab claims the shell's Home. Re-read it until the owner has folded the new page summary.
      await expect(async () => {
        await page.goto(`${door!.origin}/`);
        await expect.poll(() => here(page), { timeout: 2000 }).toBe('/page/');
        await expect(card).toBeVisible({ timeout: 1000 });
      }).toPass({ timeout: 20000 });
      // Module links stay stable; the active module adds its own nested pages. The closed menu keeps
      // its rows in the tree.
      const moduleLinks = page.locator('nav.tmt-ui-rail > .tmt-ui-rail-items > li > a');
      const items = await moduleLinks.allTextContents();
      await page.evaluate(() => ((window as unknown as { __same: boolean }).__same = true));
      await card.click();
      await expect.poll(() => here(page)).toBe(door!.pagePath(id));
      await expect(page.locator('.colab-route')).toBeVisible();
      // The address moves before the page replaces Work: wait for the page itself (#7457).
      await expect(
        page
          .frameLocator('.colab-route iframe')
          .getByRole('heading', { name: 'Work fixture content' }),
      ).toBeVisible();
      expect(await page.evaluate(() => (window as unknown as { __same?: boolean }).__same)).toBe(
        true,
      );
      expect(items.length).toBeGreaterThan(0);
      expect(await moduleLinks.allTextContents()).toEqual(items);
      const menu = await openShellMenu(page);
      await expect(menu.locator('a[data-id="all"]')).toHaveCount(0);
      await expect(menu.locator('a[data-id="colab"]')).toHaveAttribute('aria-current', 'page');
      await page.keyboard.press('Escape');
      await backToPageList(page);
      await expect(
        page
          .getByRole('navigation', { name: 'Work views', exact: true })
          .getByRole('link', { name: /^All pages / }),
      ).toHaveAttribute('aria-current', 'page');
    });

    test('moving between routes never runs out of this device’s sessions', async ({ page }) => {
      const limit = spawnSync(remoteBinary, ['settings', 'sessions-per-device', '2'], {
        env: door!.env,
        cwd: door!.env.HOME,
      });
      expect(limit.status, String(limit.stderr)).toBe(0);
      await door!.createPage('Session page', '<h1>Session content</h1>');
      await door!.pair(page);
      await page.goto(`${door!.origin}/remote/my-devices`);
      // In-document moves, as the rail and in-page links make them.
      const go = (path: string) =>
        page.evaluate((path) => {
          history.pushState(null, '', path);
          dispatchEvent(new PopStateEvent('popstate'));
        }, path);
      const thisDevice = page.locator('.device-summary').filter({ hasText: 'This device' });
      const live = async () =>
        Number(/(\d+) live session/.exec((await thisDevice.textContent()) ?? '')?.[1]);
      for (let round = 0; round < 5; round++) {
        await expect(thisDevice, `round ${round}`).toBeVisible();
        await expect(page.locator('#access')).not.toContainText('connection limit');
        expect(await live(), `round ${round}`).toBeLessThanOrEqual(2);
        await go('/digest');
        await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
        await go('/remote/my-devices');
        await expect(thisDevice).toBeVisible();
        await expect(page.locator('#access')).not.toContainText('connection limit');
        await go('/page/work/list');
        await expect(page.locator('.colab-route')).toBeVisible();
        await expect(page.getByRole('tab', { name: /^Discussion/ })).toBeVisible();
        await go('/remote/my-devices');
      }
      await expect(thisDevice).toBeVisible();
      expect(await live()).toBeLessThanOrEqual(2);
    });

    for (const width of [390, 1440]) {
      test(`rail switch recording keeps shell geometry at ${width}`, async ({
        browser,
      }, testInfo) => {
        const id = await door!.createPage(`Recording ${width}`, '<h1>Recording content</h1>');
        const videoDir = testInfo.outputPath('video');
        await mkdir(videoDir, { recursive: true });
        const context = await browser.newContext({
          viewport: { width, height: 900 },
          reducedMotion: 'reduce',
          recordVideo: { dir: videoDir, size: { width, height: 900 } },
        });
        try {
          const pairing = await context.newPage();
          await door!.pair(pairing);
          await pairing.close();
          const page = await context.newPage();
          await page.goto(`${door!.origin}/page/${id}`);
          await expect(
            page
              .frameLocator('.colab-route iframe')
              .getByRole('heading', { name: 'Recording content' }),
          ).toBeVisible();
          const rail = page.locator('nav[aria-label="TMT"]');
          const openRail = async () => {
            await openShellMenu(page);
            await expect(rail).toBeVisible();
          };
          await openRail();
          await page.evaluate(() => {
            const state = {
              active: true,
              frames: [] as {
                rail: number[] | null;
                bar: number[];
                tools: number[] | null;
                route: string | undefined;
                opening: boolean;
              }[],
            };
            (window as unknown as { switchRecording: typeof state }).switchRecording = state;
            const box = (element: Element) => {
              const rect = element.getBoundingClientRect();
              return [rect.x, rect.y, rect.width, rect.height];
            };
            const sample = () => {
              if (!state.active) return;
              const nav = document.querySelector('nav[aria-label="TMT"]')!;
              const bar = document.querySelector('.tmt-ui-shell-bar')!;
              const tools = document.querySelector('[role="group"][aria-label="Page tools"]');
              const main = [...document.querySelectorAll<HTMLElement>('.tmt-ui-shell-main')].find(
                (node) => node.getClientRects().length,
              );
              state.frames.push({
                rail: nav.getClientRects().length ? box(nav) : null,
                bar: box(bar),
                tools: tools?.getClientRects().length ? box(tools) : null,
                route: main?.dataset.route,
                opening: document.body.innerText.includes('Opening space'),
              });
              requestAnimationFrame(sample);
            };
            sample();
          });
          // Let the compositor present each state for the 25 fps recording before the next step.
          const present = () =>
            page.evaluate(
              () =>
                new Promise<void>((resolve) => {
                  let frames = 0;
                  const next = () => {
                    if (++frames === 16) resolve();
                    else requestAnimationFrame(next);
                  };
                  requestAnimationFrame(next);
                }),
            );
          await present();
          await (await openShellMenu(page)).locator('a[data-id="digest"]').click();
          await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
          await present();
          await openRail();
          await (await openShellMenu(page)).locator('a[data-id="colab"]').click();
          await expect(
            page
              .frameLocator('.colab-route iframe')
              .getByRole('heading', { name: 'Recording content' }),
          ).toBeVisible();
          await present();
          await page.goBack();
          await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
          await present();
          await page.goForward();
          await expect(
            page
              .frameLocator('.colab-route iframe')
              .getByRole('heading', { name: 'Recording content' }),
          ).toBeVisible();
          await present();
          const frames = await page.evaluate(() => {
            const state = (
              window as unknown as {
                switchRecording: {
                  active: boolean;
                  frames: {
                    rail: number[] | null;
                    bar: number[];
                    tools: number[] | null;
                    route: string | undefined;
                    opening: boolean;
                  }[];
                };
              }
            ).switchRecording;
            state.active = false;
            return state.frames;
          });
          expect(frames.length).toBeGreaterThan(1);
          const [x, y, , height] = frames[0]!.bar;
          for (const frame of frames) {
            if (frame.rail) expect(frame.rail).toEqual(frames[0]!.rail);
            // A Colab page shows its page tools from its first frame; Digest has none.
            expect(frame.tools !== null).toBe(frame.route === 'colab');
            // The desktop shell reserves the rail, its 14px outer inset and an 8px gap.
            // Digest and the phone keep the full bar.
            const desktopTools = width > 900 && frame.tools;
            if (desktopTools) expect(desktopTools.slice(0, 3)).toEqual([width - 62, 15, 48]);
            const end = desktopTools ? desktopTools[0]! - 8 : width;
            expect(frame.bar).toEqual([x, y, end - x, height]);
            expect(frame.opening).toBe(false);
          }
          const video = page.video()!;
          await page.close();
          const path = testInfo.outputPath(`rail-walk-${width}.webm`);
          await video.saveAs(path);
          await testInfo.attach(`rail-walk-${width}`, { path, contentType: 'video/webm' });
        } finally {
          await context.close();
        }
      });
    }

    test('navigation retains root search until the session changes', async ({ page }) => {
      await door!.pair(page);
      await page.route('**/x/colab/assets/colab-module.js*', (route) =>
        route.fulfill({
          contentType: 'text/javascript',
          body: `
            const proof = window.searchLifetime = { mounts: 0, closes: 0 };
            export async function mount(slot) {
              const session = await slot.session();
              window.forgetTestSession = () => slot.forgetSession(session);
              slot.setTopBar();
              slot.main.textContent = 'Search route';
              return { release() {}, suspend() {}, resume() {} };
            }
            export function mountSearchSession() {
              proof.mounts++;
              return { open() {}, dispose() { proof.closes++; } };
            }
          `,
        }),
      );
      await page.goto(`${door!.origin}/page/`);
      await expect(page.getByText('Search route')).toBeVisible();
      await (await menuSearch(page)).click();
      const proof = () =>
        page.evaluate(
          () =>
            (window as unknown as { searchLifetime: { mounts: number; closes: number } })
              .searchLifetime,
        );
      await expect.poll(proof).toEqual({ mounts: 1, closes: 0 });
      await (await openShellMenu(page)).locator('a[data-id="digest"]').click();
      await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
      await (await openShellMenu(page)).locator('a[data-id="colab"]').click();
      await expect(page.getByText('Search route')).toBeVisible();
      expect(await proof()).toEqual({ mounts: 1, closes: 0 });
      await page.evaluate(() =>
        (window as unknown as { forgetTestSession(): void }).forgetTestSession(),
      );
      await expect.poll(proof).toEqual({ mounts: 1, closes: 1 });
    });

    test('signal-less shell session calls join an in-flight admission', async ({ page }) => {
      await door!.pair(page);
      let admissions = 0;
      page.on('request', (request) => {
        try {
          if (request.postDataJSON()?.operation === 'session.open') admissions++;
        } catch {
          // Other requests may carry non-JSON bodies.
        }
      });
      await page.route('**/x/colab/assets/colab-module.js*', (route) =>
        route.fulfill({
          contentType: 'text/javascript',
          body: `export async function mount(slot) {
            const [first, second] = await Promise.all([
              slot.session(new AbortController().signal), slot.session()
            ]);
            slot.main.textContent = first === second ? 'One shared session' : 'Different sessions';
            return () => {};
          }`,
        }),
      );
      await page.goto(`${door!.origin}/page/`);
      await expect(page.getByText('One shared session')).toBeVisible();
      expect(admissions).toBe(1);
    });

    test('a suspended route keeps its Remote signal until release', async ({ page }) => {
      await door!.pair(page);
      await page.addInitScript(() => {
        (
          window as unknown as {
            originalPush: History['pushState'];
            originalReplace: History['replaceState'];
          }
        ).originalPush = history.pushState;
        (
          window as unknown as {
            originalPush: History['pushState'];
            originalReplace: History['replaceState'];
          }
        ).originalReplace = history.replaceState;
      });
      await page.route('**/x/colab/assets/colab-module.js*', (route) =>
        route.fulfill({
          contentType: 'text/javascript',
          body: `export function mount(slot) {
            const signal = slot.routeSignal;
            window.routeProof = { signal, mounts: 1, resumes: 0 };
            slot.main.textContent = 'Kept route';
            return { release() {}, suspend() {}, resume() { window.routeProof.resumes++; } };
          }`,
        }),
      );
      await page.goto(`${door!.origin}/page/`);
      await expect(page.getByText('Kept route')).toBeVisible();
      expect(
        await page.evaluate(() => {
          const original = window as unknown as {
            originalPush: History['pushState'];
            originalReplace: History['replaceState'];
          };
          return (
            history.pushState === original.originalPush &&
            history.replaceState === original.originalReplace
          );
        }),
      ).toBe(true);
      const proof = () =>
        page.evaluate(() => {
          const route = (
            window as unknown as {
              routeProof: { signal: AbortSignal; mounts: number; resumes: number };
            }
          ).routeProof;
          return { aborted: route.signal.aborted, mounts: route.mounts, resumes: route.resumes };
        });
      await (await openShellMenu(page)).locator('a[data-id="digest"]').click();
      await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
      expect(await proof()).toEqual({ aborted: false, mounts: 1, resumes: 0 });
      await (await openShellMenu(page)).locator('a[data-id="colab"]').click();
      await expect(page.getByText('Kept route')).toBeVisible();
      expect(await proof()).toEqual({ aborted: false, mounts: 1, resumes: 1 });
      await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')));
      expect((await proof()).aborted).toBe(true);
    });

    test('disposing a real Colab route restores history methods', async ({ page }) => {
      const id = await door!.createPage('Disposal page', '<h1>Disposal content</h1>');
      await door!.pair(page);
      await page.addInitScript(() => {
        (window as unknown as { originalHistory: History['pushState'] }).originalHistory =
          history.pushState;
      });
      await page.goto(`${door!.origin}/page/${id}`);
      await expect(
        page.frameLocator('.colab-route iframe').getByRole('heading', { name: 'Disposal content' }),
      ).toBeVisible();
      await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide')));
      expect(
        await page.evaluate(
          () =>
            history.pushState ===
            (window as unknown as { originalHistory: History['pushState'] }).originalHistory,
        ),
      ).toBe(true);
    });

    test('picking Colab again while Work loads leaves one Back to Digest (#7465)', async ({
      page,
    }) => {
      await door!.pair(page);
      await page.goto(`${door!.origin}/digest/`);
      const digest = page.locator('.tmt-ui-shell-main[data-route="digest"]');
      await expect(digest).toBeVisible();
      // Let the paired mount discover the space, then hold the Work loader's catalog read.
      const catalog = `${door!.mount}api/pages`;
      let release!: () => void;
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      await page.route(catalog, async (route) => {
        await held;
        await route.continue();
      });
      await page.route(catalog, (route) => route.continue(), { times: 1 });
      try {
        await (await openShellMenu(page)).locator('a[data-id="colab"]').click();
        await expect.poll(() => here(page)).toBe('/page/');
        const work = page.locator('.colab-route [data-work-home]');
        await expect(work.getByRole('tablist', { name: 'Page views' })).toBeVisible();
        const menu = await openShellMenu(page);
        // The module has installed its handler. Work reserves the tabs but cannot navigate yet.
        await expect(menu.locator('a[data-id="colab-settings"]')).toBeVisible();
        await expect(work.locator('.work-frame-tabs[inert]')).toBeVisible();
        await expect(workTabs(page).and(page.locator(':not([inert])'))).toHaveCount(0);
        await menu.locator('a[data-id="colab"]').click();
      } finally {
        release();
      }
      await expect(workTabs(page)).toBeVisible();
      await expect(workTabs(page)).not.toHaveAttribute('inert');
      await page.goBack();
      await expect(digest).toBeVisible();
      await expect.poll(() => here(page)).toBe('/digest/');
    });

    test('the rail remembers a page when browser history leaves its module', async ({ page }) => {
      const id = await door!.createPage('History page', '<h1>History content</h1>');
      await door!.pair(page);
      await page.goto(`${door!.origin}/digest/`);
      await (await openShellMenu(page)).locator('a[data-id="colab"]').click();
      // The rail opens Work once Colab has mounted (#7457); its All pages tab opens the list.
      await expect(workTabs(page)).toBeVisible();
      await backToPageList(page);
      await showAllPages(page);
      await page.locator(`[data-page-id="${id}"] a`).click();
      await expect(
        page.frameLocator('.colab-route iframe').getByRole('heading', { name: 'History content' }),
      ).toBeVisible();
      // Home, the list and the page are Colab's three entries since Digest.
      await page.evaluate(() => history.go(-3));
      await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
      await (await openShellMenu(page)).locator('a[data-id="colab"]').click();
      await expect.poll(() => here(page)).toBe(door!.pagePath(id));
    });

    for (const returnBy of ['rail', 'Back'] as const) {
      test(`a page keeps its frame when returning via ${returnBy}`, async ({ page }) => {
        const id = await door!.createPage('Return page', '<h1>Return content</h1>');
        await door!.pair(page);
        await page.goto(`${door!.origin}/page/work/list`);
        await showAllPages(page);
        await page.locator(`[data-page-id="${id}"] a`).click();
        await expect.poll(() => here(page)).toBe(door!.pagePath(id));
        const frame = page.locator('.colab-route iframe').first();
        await expect(
          page.frameLocator('.colab-route iframe').getByRole('heading', { name: 'Return content' }),
        ).toBeVisible();
        const original = (await frame.elementHandle())!;
        const renderer = (await original.contentFrame())!;
        await original.evaluate((node) => ((node as HTMLElement & { kept?: boolean }).kept = true));
        await renderer.evaluate(() => ((window as Window & { kept?: boolean }).kept = true));
        await (await openShellMenu(page)).locator('a[data-id="digest"]').click();
        await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
        if (returnBy === 'rail')
          await (await openShellMenu(page)).locator('a[data-id="colab"]').click();
        else await page.goBack();
        await expect.poll(() => here(page)).toBe(door!.pagePath(id));
        await expect(
          page.frameLocator('.colab-route iframe').getByRole('heading', { name: 'Return content' }),
        ).toBeVisible();
        expect(
          await frame.evaluate((node) => (node as HTMLElement & { kept?: boolean }).kept),
        ).toBe(true);
        expect(await (await frame.elementHandle())!.contentFrame()).toBe(renderer);
        expect(await renderer.evaluate(() => (window as Window & { kept?: boolean }).kept)).toBe(
          true,
        );
      });
    }

    test('a paired Colab keeps its session, page bindings and frame across a rail switch', async ({
      page,
      browser,
    }) => {
      // The page's timers run on a clock that the test can put forward. That clock answers for
      // `performance` too, with no entries, so the browser's own is kept to count the sessions.
      await page.addInitScript(() => {
        Object.assign(window, { __performance: performance });
      });
      await page.clock.install();
      await page.addInitScript(() => {
        const opened: WebSocket[] = [];
        const Native = window.WebSocket;
        window.WebSocket = class extends Native {
          constructor(...args: ConstructorParameters<typeof WebSocket>) {
            super(...args);
            opened.push(this);
          }
        };
        (window as unknown as { __opened: WebSocket[] }).__opened = opened;
      });
      const id = await door!.createPage(
        'Kept page',
        `<h1>Kept content</h1><p id="lead">${'A lead paragraph that keeps the quote context. '.repeat(4)}</p>` +
          '<p id="quote">The passage a thread is anchored to.</p>',
      );
      await door!.pair(page);
      // Colab's own requests, and those of them that have no answer yet.
      const colabs = (request: { url(): string }) =>
        new URL(request.url()).pathname.includes('/x/colab/');
      const unanswered = new Set<object>();
      page.on('request', (request) => colabs(request) && unanswered.add(request));
      page.on('requestfinished', (request) => unanswered.delete(request));
      page.on('requestfailed', (request) => unanswered.delete(request));
      let admissions = 0;
      let registrations = 0;
      page.on('request', (request) => {
        if (new URL(request.url()).pathname.endsWith('/api/devices/register')) registrations++;
        try {
          if (request.postDataJSON()?.operation === 'session.open') admissions++;
        } catch {
          // Other requests may carry non-JSON bodies.
        }
      });
      const url = `${door!.origin}/page/${id}`;
      await page.goto(`${door!.origin}/`);
      await (await openShellMenu(page)).locator('a[data-id="colab"]').click();
      // The rail opens Work once Colab has mounted (#7457); its All pages tab opens the list.
      await expect(workTabs(page)).toBeVisible();
      await backToPageList(page);
      await showAllPages(page);
      await page.locator(`[data-page-id="${id}"] a`).click();
      const sockets = () =>
        page.evaluate(() => {
          const opened = (window as unknown as { __opened: WebSocket[] }).__opened;
          return {
            opened: opened.length,
            live: opened.filter((socket) => socket.readyState < WebSocket.CLOSING).length,
          };
        });
      const sessions = () =>
        page.evaluate(
          () =>
            (window as unknown as { __performance: Performance }).__performance
              .getEntriesByType('resource')
              .filter((entry) => new URL(entry.name).pathname.endsWith('/api/session')).length,
        );
      const frame = page.locator('.colab-route iframe').first();
      await expect(
        page.frameLocator('.colab-route iframe').getByRole('heading', { name: 'Kept content' }),
      ).toBeVisible();
      await expect.poll(async () => (await sockets()).live).toBeGreaterThan(0);
      // An anchored thread, whose marker the frame places at its passage.
      const view = page.frameLocator('.colab-route iframe');
      await view.locator('#quote').evaluate((node) => {
        const range = node.ownerDocument.createRange();
        range.selectNodeContents(node);
        const selection = node.ownerDocument.getSelection()!;
        selection.removeAllRanges();
        selection.addRange(range);
      });
      await page.getByTestId('selection-ask').click();
      const input = await annotationInput(page.locator('.annotation-new'));
      await input.fill('Anchored note');
      await input.press('Enter');
      await expect(view.locator('[data-colab-thread]')).toHaveCount(1);
      // The saved annotation takes over in Discussion. Put the page at rest before the rail
      // switch: an open Comments panel pushes the page from 1280 px.
      await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(0);
      await expect(
        discussionThread(page).getByTestId('comment-entry').locator('.comment-body'),
      ).toHaveText('Anchored note');
      await page.keyboard.press('Escape');
      await expect(commentsRegion(page)).toHaveCount(0);
      const before = await sockets();
      const registered = await sessions();
      expect(registered).toBeGreaterThan(0);
      // The renderer is an opaque-origin frame: mark its own window from inside it.
      const renderer = (await (await frame.elementHandle())!.contentFrame())!;
      await renderer.evaluate(() => ((window as Window & { kept?: boolean }).kept = true));
      await frame.evaluate((node) => ((node as HTMLElement & { kept?: boolean }).kept = true));
      const styles = page.locator('link[href$="/colab-module.css"]');
      // Leaving Colab through the rail suspends it: its sockets stay open and its styles are off.
      await (await openShellMenu(page)).locator('a[data-id="digest"]').click();
      await expect(page.locator('.tmt-ui-shell-main[data-route="digest"]')).toBeVisible();
      expect(await sockets()).toEqual(before);
      expect(await sessions()).toBe(registered);
      // The parsed sheet is kept and switched off, so a return draws with it at once (#7317).
      expect(await styles.evaluate((link: HTMLLinkElement) => link.sheet?.disabled)).toBe(true);
      // A suspended Colab is as quiet as a background tab. No request waits for an answer (a held one
      // is asked again when it ends), and none begins in 20 s of the page's timers.
      const requests: string[] = [];
      const record = (request: { url(): string }) => {
        if (colabs(request)) requests.push(request.url());
      };
      page.on('request', record);
      await expect.poll(() => unanswered.size).toBe(0);
      await page.clock.runFor(20_000);
      expect(requests).toEqual([]);
      // A live write while it is hidden still reaches the kept frame. It moves the passage down
      // without touching the quote's own context.
      await door!.patchPage(id, '<p id="lead">', '<p>Inserted while away.</p><p id="lead">');
      await expect
        .poll(() => renderer.evaluate(() => document.body.textContent ?? ''))
        .toContain('Inserted while away.');
      // The write has the page read its summary: that is seen, and nothing from before it came late.
      await expect.poll(() => requests).not.toEqual([]);
      for (const url of requests) expect(url).toContain(`/api/pages/${id}/summary-details`);
      page.off('request', record);
      // The global search opened on the other route shares Colab's stylesheet: it keeps its styles
      // while Colab is suspended.
      await page.keyboard.press('ControlOrMeta+k');
      const search = page.getByRole('dialog', { name: 'Search TMT', exact: true });
      await expect(search).toBeVisible();
      await expect(search.getByRole('option', { name: /Kept page/ })).toBeVisible();
      expect(await styles.evaluate((link: HTMLLinkElement) => link.sheet?.disabled)).toBe(false);
      expect(
        await search
          .locator('.quick-switcher-search-mark')
          .evaluate((mark) => getComputedStyle(mark).position),
      ).toBe('absolute');
      await page.keyboard.press('Escape');
      await expect(search).toHaveCount(0);
      // Search and the return share the original admission across the entire walk.
      expect(await sessions()).toBe(registered);
      const searched = { sockets: await sockets(), sessions: await sessions() };
      // Coming back opens nothing: the same frame document, no new socket or registration.
      // Back returns to the same page.
      await page.goBack();
      await expect(
        page.frameLocator('.colab-route iframe').getByRole('heading', { name: 'Kept content' }),
      ).toBeVisible();
      await expect(page.getByText('Opening space')).toHaveCount(0);
      expect(await (await frame.elementHandle())!.contentFrame()).toBe(renderer);
      expect(await renderer.evaluate(() => (window as Window & { kept?: boolean }).kept)).toBe(
        true,
      );
      expect(await sockets()).toEqual(searched.sockets);
      expect(await sessions()).toBe(searched.sessions);
      expect(admissions).toBe(1);
      expect(registrations).toBe(1);
      expect(await styles.evaluate((link: HTMLLinkElement) => link.sheet?.disabled)).toBe(false);
      // Resume measures again: the same frame element shows the new text, and the frame and the
      // thread's marker sit where a fresh open puts them.
      expect(await frame.evaluate((node) => (node as HTMLElement & { kept?: boolean }).kept)).toBe(
        true,
      );
      const placed = async (target: Page) => {
        const shown = target.locator('.colab-route iframe').first();
        const inner = target.frameLocator('.colab-route iframe');
        await expect(inner.locator('[data-colab-thread]')).toHaveCount(1);
        await expect(inner.getByText('Inserted while away.')).toBeVisible();
        // The frame places the marker after the text shows (#7337): read it once its box is drawn
        // and holds still across two frames. A marker that is never placed still fails below.
        const read = () =>
          inner.locator('[data-colab-thread]').evaluate(
            (node) =>
              new Promise<{ x: number; y: number; placed: boolean }>((resolve) => {
                const box = () => {
                  const rect = node.getBoundingClientRect();
                  return [rect.left + scrollX, rect.top + scrollY, rect.width, rect.height];
                };
                const first = box();
                requestAnimationFrame(() =>
                  requestAnimationFrame(() => {
                    const [x, y, width, height] = box();
                    resolve({
                      x,
                      y,
                      placed:
                        width > 0 &&
                        height > 0 &&
                        (x !== 0 || y !== 0) &&
                        [x, y, width, height].every((value, index) => value === first[index]),
                    });
                  }),
                );
              }),
          );
        let marker = await read();
        await expect
          .poll(async () => (marker = await read()).placed, { timeout: 5_000 })
          .toBe(true);
        const box = (await shown.boundingBox())!;
        return { width: box.width, height: box.height, x: marker.x, y: marker.y };
      };
      // A context's clock runs its moves again in each new document, so another browser opens the page.
      const other = await browser.newContext();
      const fresh = await other.newPage();
      await door!.pair(fresh, 'Another browser');
      await fresh.goto(url);
      const [kept, opened] = [await placed(page), await placed(fresh)];
      for (const key of ['width', 'height', 'x', 'y'] as const)
        expect(Math.abs(kept[key] - opened[key]), key).toBeLessThanOrEqual(1);
      await other.close();
    });
  });
});

// #5954: leaving Colab through the rail suspends it in place; coming back resumes it, never mounts.
test('a rail switch keeps Colab in place and brings it back without opening again', async ({
  page,
}) => {
  // A resume that touched what the kept tree drew into the shell would fail in React's commit.
  const errors: string[] = [];
  page.on('console', (message) => {
    // The preview fixture has no door: its resource 404s are not the module's.
    if (message.type() === 'error' && !message.text().startsWith('Failed to load resource'))
      errors.push(message.text());
  });
  await page.goto('/');
  await serveRendererLikeTheDoor(page);
  await page.evaluate(
    async (fixture) => (await import(fixture)).mountKeptHostApp('/page/'),
    fixture,
  );
  const route = page.locator('#spa-slot .colab-route');
  await expect(route.locator('> *').first()).toBeVisible();
  const go = (path: string) =>
    page.evaluate((path) => {
      history.pushState(null, '', path);
      dispatchEvent(new PopStateEvent('popstate'));
    }, path);
  const box = (selector: string) =>
    page
      .locator(selector)
      .first()
      .evaluate((node) => node.getBoundingClientRect().toJSON());
  const bar = await box('#spa-slot .tmt-ui-shell-bar');
  await route.evaluate((node) => ((node as HTMLElement & { kept?: boolean }).kept = true));
  for (const round of [1, 2]) {
    await go('/digest/');
    await expect(page.getByText('Digest activity')).toBeVisible();
    await expect(route).toBeHidden();
    // Suspended is a hidden document to Colab: its polling and observation pause.
    expect(
      await page.evaluate(async (fixture) => (await import(fixture)).pageHidden(), fixture),
    ).toBe(true);
    expect(
      await route.evaluate((node) => node.closest<HTMLElement>('.tmt-ui-shell-kept')!.inert),
    ).toBe(true);
    await go('/page/');
    await expect(route.locator('> *').first()).toBeVisible();
    await expect(page.getByText('Digest activity')).toHaveCount(0);
    await expect(page.getByText('Opening space')).toHaveCount(0);
    expect(
      await page.evaluate(async (fixture) => (await import(fixture)).pageHidden(), fixture),
    ).toBe(false);
    expect(
      await route.evaluate((node) => (node as HTMLElement & { kept?: boolean }).kept),
      `round ${round}`,
    ).toBe(true);
    expect(await box('#spa-slot .tmt-ui-shell-bar'), `round ${round}`).toEqual(bar);
  }
  expect(await page.evaluate(() => window.__colabMounts)).toBe(1);
  expect(errors).toEqual([]);
});

test('unmounting Colab closes what it started', async ({ page }) => {
  await page.goto('/');
  await serveRendererLikeTheDoor(page);
  await page.evaluate(async (fixture) => (await import(fixture)).trackStarted(), fixture);
  await page.evaluate(async ({ fixture, url }) => (await import(fixture)).mountModule(url), {
    fixture,
    url: `/page/${page1}`,
  });
  // The local preview has no pages of its own: the route is the Colab home inside the slot.
  await expect(page.locator('#spa-slot .colab-route > *').first()).toBeVisible();
  await page.evaluate(async (fixture) => (await import(fixture)).unmountModule(), fixture);
  // The route is gone, and nothing it opened is still running.
  await expect(page.locator('#spa-slot .colab-route > *')).toHaveCount(0);
  await expect
    .poll(() => page.evaluate(async (fixture) => (await import(fixture)).leaks(), fixture))
    .toMatchObject({
      openSockets: 0,
      intervals: 0,
      workers: 0,
      channels: 0,
      mountedChildren: 0,
    });
});
