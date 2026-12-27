import { expect, test, chromium, type Browser, type Page, type Request } from '@playwright/test';
import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { mockDocument } from '../src/digest-mock.js';
import type { UsageRange } from '../src/digest-source.js';

/**
 * The one TMT web app as a host (#3937): conditions the door and the shell must keep, against a
 * real `tmt remote serve` and Chromium. Run it with the binary built by
 * `go build -tags nativecompat -o bin/tmt-remote ./cmd/tmt-remote` in go/, or set TMT_REMOTE_BINARY.
 *
 * Tests whose reason is a door or shell gap name it in a TODO and start expected-to-fail.
 */
const BINARY =
  process.env.TMT_REMOTE_BINARY ??
  fileURLToPath(new URL('../../../../../go/bin/tmt-remote', import.meta.url));

let root: string;
let serve: ChildProcessWithoutNullStreams;
let origin: string;
let address: string;
let browser: Browser;

test.beforeAll(async () => {
  // Short root: Unix socket paths are limited to about 100 bytes. The door runs in this private
  // HOME with the fixture core; it never touches the owner's TMT data or tmux.
  root = await mkdtemp('/tmp/tmt-e2e-');
  await writeFile(
    join(root, 'core.mjs'),
    await readFile(new URL('./core-fixture.mjs', import.meta.url)),
    { mode: 0o700 },
  );
  serve = spawn(BINARY, ['serve', '--json'], {
    env: {
      PATH: process.env.PATH,
      HOME: root,
      TMT_AGENT: '1',
      BROWSER: 'true',
      TMT_EXECUTABLE: join(root, 'core.mjs'),
      TMT_FIXTURE_ROOT: root,
    },
  });
  const line = await new Promise<string>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('No descriptor within 30 s.')), 30000);
    createInterface({ input: serve.stdout }).once('line', (value) => {
      clearTimeout(timer);
      resolve(value);
    });
  });
  address = (JSON.parse(line) as { address: string }).address;
  origin = new URL(address).origin;
  browser = await chromium.launch();
});
test.afterAll(async () => {
  const failures: unknown[] = [];
  const step = async (release: () => unknown) => {
    try {
      await release();
    } catch (error) {
      failures.push(error);
    }
  };
  await step(() => browser?.close());
  await step(async () => {
    if (!serve || serve.exitCode !== null || serve.signalCode !== null) return;
    const exited = new Promise((resolve) => serve.once('exit', resolve));
    serve.kill('SIGTERM');
    await exited;
  });
  await step(() => root && rm(root, { recursive: true, force: true }));
  if (failures.length) throw new AggregateError(failures, 'SPA host teardown failed');
});

const get = (path: string, init: RequestInit = {}) =>
  fetch(`${origin}${path}`, { redirect: 'manual', ...init });

/** Routes the door answers with the one shell document. */
const APP_ROUTES = [
  '/',
  '/settings',
  '/settings/',
  '/remote',
  '/remote/',
  '/remote/overview',
  '/remote/members',
  '/remote/my-devices',
  '/remote/settings',
  '/digest',
  '/digest/',
  '/page',
  '/page/',
  '/page/abc123',
  '/page/a/b',
];
/** Near misses and neighbours the shell must not claim. */
const NOT_APP_ROUTES = [
  '/nope',
  '/remote/other',
  '/ops',
  '/ops/',
  '/ops/x',
  '/digest/x',
  '/settings/x',
  '/page/a.b',
  `/page/${'a'.repeat(161)}`,
  '/read',
  '/read/x',
  '/x',
  '/x/colab/',
  '/pair/x',
];

test.describe('the door', () => {
  test('answers GET and HEAD of the explicit route list with the one shell', async () => {
    const shell = await (await get('/')).text();
    expect(shell).toContain('/sdk/shell.js');
    for (const path of APP_ROUTES) {
      const full = await get(path);
      expect(full.status, `GET ${path}`).toBe(200);
      expect(full.headers.get('content-type'), `GET ${path}`).toBe('text/html; charset=utf-8');
      expect(await full.text(), `GET ${path} is the same document`).toBe(shell);
      const head = await get(path, { method: 'HEAD' });
      expect(head.status, `HEAD ${path}`).toBe(200);
      for (const name of ['content-type', 'content-security-policy', 'cache-control']) {
        expect(head.headers.get(name), `HEAD ${path} ${name}`).toBe(full.headers.get(name));
      }
      expect(await head.text(), `HEAD ${path} has no body`).toBe('');
    }
    // A cross-origin load is refused.
    expect((await get('/', { headers: { Origin: 'http://evil.example' } })).status).toBe(403);
  });

  test('answers 404 for every path off the list and for any other method', async () => {
    for (const path of NOT_APP_ROUTES)
      for (const method of ['GET', 'HEAD'])
        expect((await get(path, { method })).status, `${method} ${path}`).toBe(404);
    for (const path of ['/', '/page/abc123', '/settings', '/remote/settings'])
      for (const method of ['POST', 'PUT', 'DELETE', 'PATCH'])
        expect((await get(path, { method, body: '{}' })).status, `${method} ${path}`).toBe(404);
  });

  test('keeps SDK, mount and reader paths separate from pairing and page redirects', async () => {
    const shell = await (await get('/')).text();
    // The SDK and its assets are served by name, not by the fallback.
    for (const [path, type] of [
      ['/sdk/remote-v1.js', 'text/javascript; charset=utf-8'],
      ['/sdk/shell.js', 'text/javascript; charset=utf-8'],
      ['/sdk/pages.css', 'text/css; charset=utf-8'],
    ] as const) {
      const response = await get(path);
      expect(response.status, path).toBe(200);
      expect(response.headers.get('content-type'), path).toBe(type);
      expect(await response.text(), path).not.toBe(shell);
    }
    expect((await get('/sdk/nope')).status).toBe(404);
    // The legacy pairing link and the owner's short page link redirect, for GET and HEAD.
    for (const method of ['GET', 'HEAD']) {
      const pair = await get('/pair', { method });
      expect([pair.status, pair.headers.get('location')], `${method} /pair`).toEqual([
        308,
        '/remote/pair',
      ]);
      const short = await get('/p/abcd1234', { method });
      expect([short.status, short.headers.get('location')], `${method} /p`).toEqual([
        308,
        '/page/abcd1234',
      ]);
    }
    expect((await get('/pair', { headers: { 'Sec-Fetch-Site': 'cross-site' } })).status).toBe(403);
    // The pairing page keeps its own document and its own script hash.
    const pairing = await get('/remote/pair');
    expect(pairing.status).toBe(200);
    expect(await pairing.text()).not.toBe(shell);
    expect(pairing.headers.get('content-security-policy')).toMatch(/script-src 'self' 'sha256-/);
    // /read and an unprefixed /x are not the app's; module mounts live under the machine prefix.
    for (const path of ['/read', '/read/x', '/x', '/x/colab/', '/x/-/shell'])
      expect((await get(path)).status, path).toBe(404);
  });

  test('keeps the strict request-target grammar in front of the fallback', async () => {
    // A path escape, empty inner segment or malformed/escaped query key is a malformed
    // target (400), never the shell; the fallback stays an explicit list.
    for (const path of [
      '/settings?section=%G1',
      '/colab/pages/abcd?read=a/b',
      '/colab/p/abcd?tmt-session=x',
      '/colab/a%2Fb',
      '/colab//x',
      '/page/abcd?read=a/b',
      '/page/abcd?tmt-session=x',
      '/page/a%2Fb',
      '/page//x',
    ])
      for (const method of ['GET', 'HEAD'])
        expect((await get(path, { method })).status, `${method} ${path}`).toBe(400);
    // The app writes its own keys and opaque values onto its routes, so a
    // reload of such an address is the shell.
    for (const path of ['/page/abcd?read=x', '/page/abcd?open=1&a=b'])
      expect((await get(path)).status, path).toBe(200);
  });

  test('redirects a short page link and preserves its opaque query bytes', async () => {
    for (const method of ['GET', 'HEAD']) {
      const short = await get('/p/abcd1234?open=1&a=b', { method });
      expect([short.status, short.headers.get('location')], method).toEqual([
        308,
        '/page/abcd1234?open=1&a=b',
      ]);
    }
    for (const method of ['GET', 'HEAD']) {
      for (const query of ['project=%5B%22blog%22%5D', 'project=%E6%96%87&read=%2f%2F']) {
        for (const path of ['/p/abcd1234', '/colab/p/abcd1234', '/colab/pages/abcd1234']) {
          const short = await get(`${path}?${query}`, { method });
          expect([short.status, short.headers.get('location')], `${method} ${path}`).toEqual([
            308,
            `/page/abcd1234?${query}`,
          ]);
        }
      }
    }
    for (const path of [
      '/p/abcd1234?a=%G1',
      '/p/abcd1234?a=%4',
      '/p/abcd1234?a=%',
      '/p/abcd1234?%61=b',
      '/p/abcd1234?a=/../x',
      '/p/abcd1234?a=b;c',
    ])
      expect((await get(path)).status, path).toBe(400);
  });

  test('app routes keep well-formed escaped query values opaque without widening paths or handoff', async () => {
    const shell = await (await get('/')).text();
    // Colab's locked TanStack serializer uses URLSearchParams over JSON search values.
    const projectQuery = new URLSearchParams({
      project: JSON.stringify(['Q4 plan*(a)!~', '文']),
    }).toString();
    expect(projectQuery).toBe('project=%5B%22Q4+plan*%28a%29%21%7E%22%2C%22%E6%96%87%22%5D');
    const spacedName = new URLSearchParams({ project: JSON.stringify(['Q4 plan']) }).toString();
    for (const method of ['GET', 'HEAD']) {
      for (const path of ['/', '/page/', '/page/abcd', '/remote/']) {
        for (const query of [
          'project=%5B%22blog%22%5D',
          projectQuery,
          spacedName,
          'project=%E6%96%87',
          'read=%20',
          'read=%2F%26tmt-session%3Dopaque',
        ]) {
          const reply = await get(`${path}?${query}`, { method });
          expect(reply.status, `${method} ${path}?${query}`).toBe(200);
          expect(reply.headers.get('set-cookie')).toBeNull();
          if (method === 'GET') expect(await reply.text()).toBe(shell);
        }
      }
      for (const query of [
        'a=%G1',
        'a=%4',
        'a=%',
        'tmt%2Dsession=x',
        '%61=b',
        'a+b=x',
        'a*b=x',
        'tmt-session=x',
        'tmt-session=11111111-1111-4111-8111-111111111111',
        'a=b=c',
      ])
        expect((await get(`/page/?${query}`, { method })).status, `${method} ${query}`).toBe(400);
      expect((await get('/page/a%2Fb?project=%5B%5D', { method })).status).toBe(400);
    }
  });

  test('serves shell.html public and static', async () => {
    const plain = await get('/');
    const body = await plain.text();
    // The same bytes with or without a cookie or a device header, on every route and request.
    for (const init of <RequestInit[]>[
      {},
      { headers: { Cookie: 'tmt-session=a; tmt-device=b' } },
      { headers: { 'tmt-device-context': 'x' } },
    ]) {
      const again = await get('/page/xyz', init);
      expect(await again.text()).toBe(body);
      expect(again.headers.get('set-cookie')).toBeNull();
      expect(again.headers.get('cache-control')).toBe('no-store');
    }
    expect(plain.headers.get('set-cookie')).toBeNull();
    // Nothing per machine or per request is embedded: no route prefix, no inline script.
    expect(body).not.toContain(new URL(address).pathname);
    expect(body).not.toMatch(/<script(?![^>]*\bsrc=)/);
    expect(body).not.toMatch(/\son\w+\s*=/);
    expect([...body.matchAll(/<script[^>]*\bsrc="([^"]+)"/g)].map((match) => match[1])).toEqual([
      '/sdk/shell.js',
    ]);
  });

  test('gives the shell a strict CSP', async () => {
    const policy = (await get('/')).headers.get('content-security-policy')!;
    const directives = parsePolicy(policy);
    expect(directives.get('default-src')).toEqual(["'none'"]);
    expect(directives.get('script-src')).toEqual(["'self'"]);
    for (const name of ['base-uri', 'form-action', 'object-src', 'frame-ancestors'])
      expect(directives.get(name), name).toEqual(["'none'"]);
    expect(policy).not.toMatch(/unsafe-|\*|https?:/);
  });

  test('pins the shell CSP: the page policy plus only what the Colab route needs', async () => {
    // The shell adds same-origin images, workers and frames for the Colab module (#3937).
    // Page-local raster blob URLs are admitted only by the trusted shells (#6970).
    const page =
      "default-src 'none'; script-src 'self'; style-src 'self'; img-src data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";
    const shell =
      "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; worker-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; object-src 'none'; frame-ancestors 'none'";
    for (const path of ['/', '/remote/', '/settings', '/page/', '/page/x'])
      expect((await get(path)).headers.get('content-security-policy'), path).toBe(shell);
    // Pairing keeps its own document and the page policy, with its bootstrap's hash only.
    const pairing = (await get('/remote/pair')).headers.get('content-security-policy')!;
    expect(pairing.replace(/ 'sha256-[^']+'/, '')).toBe(page);
    // No wider than Colab's app document policy.
    const source = await readFile(
      fileURLToPath(
        new URL('../../../../../go/internal/adapters/colab/serve/assets.go', import.meta.url),
      ),
      'utf8',
    );
    const policy = source.match(/^const policy = "([^"]+)"$/m)?.[1];
    if (!policy) throw new Error('Missing Colab app document policy in assets.go');
    const colab = parsePolicy(policy);
    for (const [name, sources] of parsePolicy(shell)) {
      const allowed = new Set(colab.get(name) ?? colab.get('default-src') ?? ["'none'"]);
      for (const value of sources) expect(allowed, `${name} ${value}`).toContain(value);
    }
  });
});

/** `name -> sources`; a hash source stands for any per-page script hash. */
function parsePolicy(policy: string): Map<string, string[]> {
  return new Map(
    policy
      .split(';')
      .map((part) => part.trim().split(/\s+/))
      .filter((parts) => parts[0])
      .map(([name, ...sources]) => [
        name!,
        sources.map((source) => (source.startsWith("'sha256-") ? "'sha256-*'" : source)),
      ]),
  );
}

/** Open an app route in a fresh page and watch its requests. */
async function openApp(path: string, prepare?: (page: Page) => Promise<void>) {
  const page = await browser.newPage();
  const requests: Request[] = [];
  page.on('request', (request) => requests.push(request));
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  await prepare?.(page);
  await page.goto(`${origin}${path}`, { waitUntil: 'load' });
  await page.locator('.tmt-ui-shell-main[data-route]').waitFor({ timeout: 10000 });
  expect(errors).toEqual([]);
  return { page, requests, url: (request: Request) => new URL(request.url()) };
}

/** The same nested module tree is visible in the open phone drawer or the menu a wide screen
 * floats from the pill's head (#6997). */
const modulePages = (page: Page) => page.locator('.tmt-ui-rail-sub:visible');
/** Opens that menu; a pick or a press outside closes it again. */
async function openModulePages(page: Page): Promise<void> {
  // The bar's `tmt · <module>` pill opens the menu at every width (#7026).
  const open = page.getByRole('button', { name: /^tmt · / });
  if ((await open.getAttribute('aria-expanded')) !== 'true') await open.click();
  await expect(open).toHaveAttribute('aria-expanded', 'true');
}

/** Requests that are not the document or the door's own static SDK files. */
const beyondAssets = (requests: Request[]) =>
  requests
    .filter((request) => !request.isNavigationRequest())
    .map((request) => `${request.method()} ${new URL(request.url()).pathname}`)
    .filter(
      (entry) =>
        !/^GET \/sdk\/(pages\.css|settings\.css|shell\.js|remote-v1\.js|settings-v1\.js)$/.test(
          entry,
        ),
    );

test.describe('route identities in the shared top bar', () => {
  for (const width of [1440, 390])
    for (const colorScheme of ['light', 'dark'] as const)
      test(`route title ownership at ${width} ${colorScheme}`, async ({ page }, testInfo) => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme });
        await page.addInitScript(
          (theme) => localStorage.setItem('tmt-ui-theme', theme),
          colorScheme,
        );
        await page.goto(`${origin}/`);
        const cases = [
          '/',
          '/remote/',
          '/remote/overview',
          '/remote/members',
          '/remote/my-devices',
          '/remote/settings',
          '/digest',
          '/settings#general',
          '/settings#identities',
          '/settings#modules',
          '/settings#drivers',
        ] as const;
        try {
          await page.evaluate(() => {
            (window as unknown as { titleDocument: number }).titleDocument = 1;
          });
          // Nothing clips the pill's mark: its ears and the terminal corners stay visible (#9267).
          for (const box of [
            '.tmt-ui-shell-open-mark',
            '.tmt-ui-shell-open-mark > .tmt-brand-mark',
          ])
            await expect(page.locator(box).first()).toHaveCSS('border-radius', '0px');
          // The top bar stays flat (no hairline) at rest on every route (#7113).
          const barAfter = await page
            .locator('.tmt-ui-shell-bar')
            .first()
            .evaluate((node) => getComputedStyle(node, '::after').content);
          expect(barAfter).toBe('none');
          for (const path of cases) {
            await page.evaluate((path) => {
              history.pushState(null, '', path);
              window.dispatchEvent(new PopStateEvent('popstate'));
              window.dispatchEvent(new HashChangeEvent('hashchange'));
            }, path);
            const digest = path === '/digest';
            const main = page.locator('.tmt-ui-shell-main');
            const barTitle = page.locator('.tmt-ui-topbar-navigation h1');
            const title = digest ? main.locator('[data-shell-head-row] h1') : barTitle;
            await expect(page.locator('h1'), path).toHaveCount(1);
            await expect(page.locator('.root-title-row'), path).toHaveCount(0);
            if (digest) {
              await expect(title, path).toHaveText('Digest');
              await expect(main.locator('h1'), path).toHaveCount(1);
              await expect(barTitle, path).toHaveCount(0);
            } else {
              await expect(main.locator('h1'), path).toHaveCount(0);
              await expect(title.locator('.tmt-ui-topbar-title-current'), path).toHaveCount(0);
              await expect(title.locator('.tmt-ui-topbar-title-prefix'), path).toHaveCount(0);
              await expect(title, path).toHaveClass(/\btmt-ui-visually-hidden\b/);
            }
            if (path.startsWith('/remote')) await expect(main).toHaveAttribute('data-remote-view');
            else await expect(main).not.toHaveAttribute('data-remote-view');
            await expect(page.locator('.tmt-ui-shell-bar'), path).toHaveCSS(
              'background-color',
              'rgba(0, 0, 0, 0)',
            );
            await expect(page.locator('.tmt-ui-topbar'), path).toHaveCSS(
              'background-color',
              'rgba(0, 0, 0, 0)',
            );
            if (digest) {
              const heading = (await title.boundingBox())!;
              const pill = (await page.locator('.tmt-ui-topbar .tmt-ui-shell-open').boundingBox())!;
              const bar = (await page.locator('.tmt-ui-topbar').boundingBox())!;
              expect(heading.y, path).toBe(
                width === 1440 ? pill.y + pill.height + 24 : bar.y + bar.height,
              );
              expect(heading.x, path).toBe((await main.locator('main.digest').boundingBox())!.x);
              if (width === 390)
                expect(heading.y - pill.y - pill.height, path).toBeGreaterThanOrEqual(8);
              expect(
                await page.evaluate(() => document.documentElement.scrollWidth > innerWidth),
                path,
              ).toBe(false);
            } else {
              const geometry = await title.evaluate((node) => {
                const bar = node.closest('.tmt-ui-topbar')!.getBoundingClientRect();
                const box = node.getBoundingClientRect();
                return {
                  inside: box.top >= bar.top && box.bottom <= bar.bottom,
                  overflow: document.documentElement.scrollWidth > innerWidth,
                };
              });
              expect(geometry, path).toEqual({ inside: true, overflow: false });
            }
            if (process.env.TMT_REMOTE_CAPTURE_DIR && path === '/digest') {
              await page.screenshot({
                path: join(
                  process.env.TMT_REMOTE_CAPTURE_DIR,
                  `digest-${width}-${colorScheme}.png`,
                ),
              });
            }
            if (path === '/remote/overview') {
              await expect(page.locator('#remote-overview-head')).toBeVisible();
              await expect(page.locator('#remote-overview-head h2')).toHaveText('Remote');
              await expect(page.locator('#remote-overview-subtitle')).not.toBeEmpty();
              const stateBox = (await page.locator('#state-label').boundingBox())!;
              const headingBox = (await page.locator('#heading').boundingBox())!;
              expect(Math.abs(stateBox.x - headingBox.x)).toBeLessThanOrEqual(1);
            }
            if (path === '/remote/') {
              await expect(page.locator('.tmt-ui-topbar-actions .remote-head-actions')).toHaveCount(
                0,
              );
              await expect(page.locator('#remote-head .remote-head-actions')).toBeVisible();
              const actions = page.locator('#remote-head .remote-head-actions');
              await expect(actions.locator(':scope > *').first()).toHaveAttribute(
                'data-variant',
                'primary',
              );
              await expect(
                actions.getByRole('button', { name: 'Remember a Remote', exact: true }),
              ).toBeVisible();
            }
            await page.mouse.move(0, 0);
            await page.screenshot({
              path: testInfo.outputPath(
                `route-${path.replace(/[^a-z0-9]/gi, '-') || 'home'}-${width}-${colorScheme}.png`,
              ),
            });
          }
          expect(
            await page.evaluate(
              () => (window as unknown as { titleDocument: number }).titleDocument,
            ),
          ).toBe(1);
          await page.goBack();
          await expect(page.locator('.tmt-settings-sections [aria-current="page"]')).toHaveText(
            'Modules',
          );
          await page.goForward();
          await expect(page.locator('.tmt-settings-sections [aria-current="page"]')).toHaveText(
            'Drivers & hooks',
          );
        } finally {
          await page.close();
        }
      });
});

test.describe('the app in a browser', () => {
  test('makes no session reads from an unpaired /remote', async () => {
    const { page, requests } = await openApp('/remote');
    await expect(page.locator('.tmt-ui-shell-main[data-route="remote"]')).toContainText(
      'Not paired',
    );
    await page.waitForTimeout(1500);
    // The composed list loads only its static assets; no session or management reads.
    expect(beyondAssets(requests)).toEqual([]);
    await page.close();
  });

  test('loads no Colab chunk on the Colab route unpaired', async () => {
    for (const path of ['/page', '/page/abc123']) {
      const { page, requests } = await openApp(path);
      await expect(page.locator('.tmt-ui-shell-main[data-route="colab"]')).toContainText(
        'Pair this browser with Remote to open Work',
      );
      await page.waitForTimeout(500);
      // Only the page's own mount and the composed-shell read may be asked; no module under a
      // mount, and no Colab asset, is fetched.
      for (const entry of beyondAssets(requests))
        expect(entry, path).toMatch(/^(POST \/sdk\/mount|GET \/r\/[a-z0-9]+\/x\/-\/shell)$/);
      expect(requests.map((request) => request.url()).join('\n')).not.toMatch(
        /\/x\/colab\/|\/(?:colab|page)\/assets\//,
      );
      await page.close();
    }
  });

  test('every focusable on every route shows its one focus frame (#3998 tab walk)', async () => {
    const { page } = await openApp('/');
    await page.setViewportSize({ width: 1440, height: 900 });
    const problems: string[] = [];
    for (const scheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      for (const path of ['/', '/remote/', '/remote/settings', '/settings', '/digest']) {
        await page.goto(`${origin}${path}`);
        // The route's own markup is in place and no first read is still painting.
        await expect(page.locator('.tmt-ui-shell-main > :not([hidden])').first()).toBeVisible();
        await expect(page.locator('.tmt-page-loading')).toHaveCount(0);
        // Two laps (#7026): the closed shell exposes the pill first and then only the route's own
        // controls; the menu the pill opens from the keyboard (its focus starts inside, and it closes
        // when focus leaves) exposes Search, the modules, TMT settings, the theme and pairing.
        const seen = new Set<string>();
        const reached: { menu: boolean; name: string; key: string; pill: boolean }[][] = [[], []];
        const inMenu = () =>
          page.evaluate(() => !!document.activeElement?.closest('nav.tmt-ui-rail'));
        const lap = async (menu: boolean) => {
          let first = '';
          for (let step = 0; step < 60; step++) {
            if (step || !menu) await page.keyboard.press('Tab');
            if (menu && !(await inMenu())) break;
            const focus = await page.evaluate(() => {
              const element = document.activeElement as HTMLElement | null;
              if (!element || element === document.body) return undefined;
              const style = getComputedStyle(element);
              const width = Number.parseFloat(style.outlineWidth);
              const outline = style.outlineStyle !== 'none' && width > 0;
              const wrong: string[] = [];
              if (style.outlineStyle === 'auto') wrong.push('a browser default ring');
              const primary = element.matches(
                '.tmt-ui-action[data-variant="primary"], [data-slot="button"][data-variant="default"]',
              );
              const offset = Number.parseFloat(style.outlineOffset);
              if (primary) {
                if (style.outlineStyle !== 'solid' || width !== 2 || offset !== 2)
                  wrong.push('expected a solid 2px primary outline with 2px separation');
                const box = element.getBoundingClientRect();
                const outer = width + offset;
                for (let parent = element.parentElement; parent; parent = parent.parentElement) {
                  const { overflowX, overflowY } = getComputedStyle(parent);
                  const bounds = parent.getBoundingClientRect();
                  if (
                    (['hidden', 'clip', 'auto', 'scroll'].includes(overflowX) &&
                      (box.left - outer < bounds.left || box.right + outer > bounds.right)) ||
                    (['hidden', 'clip', 'auto', 'scroll'].includes(overflowY) &&
                      (box.top - outer < bounds.top || box.bottom + outer > bounds.bottom))
                  ) {
                    wrong.push('the primary outline is clipped');
                    break;
                  }
                }
              } else if (outline && offset > -width) {
                wrong.push(`an outline outside its border (offset ${style.outlineOffset})`);
              }
              if (
                style.boxShadow !== 'none' &&
                style.boxShadow.split(/,(?![^(]*\))/).some((shadow) => !/inset/.test(shadow))
              )
                wrong.push('an outer glow');
              const name =
                element.getAttribute('aria-label') ??
                element.textContent?.trim().slice(0, 24) ??
                '';
              const key = `${element.tagName.toLowerCase()}.${element.className} ${name}`;
              return {
                key,
                wrong,
                name,
                menu: !!element.closest('nav.tmt-ui-rail'),
                pill: element.classList.contains('tmt-ui-shell-open'),
              };
            });
            if (!focus) continue;
            // One lap: stop when focus comes back to the first control.
            if (focus.key === first) break;
            first ||= focus.key;
            reached[menu ? 1 : 0]!.push(focus);
            if (seen.has(focus.key)) continue;
            seen.add(focus.key);
            if (focus.wrong.length)
              problems.push(`${scheme} ${path} ${focus.key}: ${focus.wrong.join(', ')}`);
          }
        };
        await page.locator('body').focus();
        await lap(false);
        const [closed] = reached;
        expect(closed![0]?.pill, `${scheme} ${path}: the pill leads`).toBe(true);
        expect(closed!.filter((item) => item.pill).length, `${scheme} ${path}: one pill`).toBe(1);
        expect(
          closed!.filter((item) => item.menu).map((item) => item.key),
          `${scheme} ${path}: a closed menu exposes nothing`,
        ).toEqual([]);
        await page.getByRole('button', { name: /^tmt · / }).focus();
        await page.keyboard.press('Enter');
        await expect(page.locator('nav.tmt-ui-rail')).toBeVisible();
        // The keyboard opens it on the current row; the lap starts from its first control.
        await page.evaluate(() =>
          document
            .querySelector('nav.tmt-ui-rail')!
            .querySelector<HTMLElement>('a[href], button:not([disabled])')!
            .focus(),
        );
        await lap(true);
        const names = reached[1]!.map((item) => item.name);
        for (const expected of [
          /^Search TMT$/,
          /^Home/,
          /^Work/,
          /^Design/,
          /^Remote/,
          /^Digest/,
          /^TMT settings/,
          /^Light$/,
          /^Auto$/,
          /^Dark$/,
          /^(Paired|Not paired)/,
        ])
          expect(
            names.some((name) => expected.test(name)),
            `${scheme} ${path}: the menu reaches ${expected}`,
          ).toBe(true);
        expect(seen.size, `${scheme} ${path} reached focusables`).toBeGreaterThan(3);
      }
    }
    expect(problems).toEqual([]);
    await page.close();
  });

  /** Remote's rows: the path, the menu row, the page heading, a heading that shows and one that
   * does not (the views share one document, so a hidden one is in the page but not shown). */
  const REMOTE_VIEWS = [
    {
      path: '/remote/',
      id: 'remotes',
      h1: 'My Remotes',
      shown: '#remotes',
      hidden: '#remote-context',
    },
    {
      path: '/remote/overview',
      id: 'overview',
      h1: 'Overview',
      shown: '#heading',
      hidden: '#remotes',
    },
    {
      path: '/remote/members',
      id: 'members',
      h1: 'People',
      shown: '#people-content',
      hidden: '#opening-title',
    },
    {
      path: '/remote/my-devices',
      id: 'my-devices',
      h1: 'My devices',
      shown: '#devices-title',
      hidden: '#opening-title',
    },
    {
      path: '/remote/settings',
      id: 'settings',
      h1: 'Settings',
      shown: '#opening-title',
      hidden: '#remotes',
    },
  ] as const;
  const litRow = (page: Page) =>
    page
      .locator('nav.tmt-ui-rail [aria-current="page"]')
      .evaluateAll((items) => items.map((item) => item.getAttribute('data-id')));
  const expectView = async (page: Page, view: (typeof REMOTE_VIEWS)[number]) => {
    expect(new URL(page.url()).pathname, view.id).toBe(view.path);
    expect(new URL(page.url()).hash, view.id).toBe('');
    await expect.poll(() => litRow(page), view.id).toEqual([view.id]);
    await expect(page.locator(`.tmt-ui-rail-leading a[data-id="${view.id}"]`)).toHaveAttribute(
      'aria-current',
      'page',
    );
    await expect(page.getByRole('tablist', { name: 'This Remote' })).toHaveCount(0);
    await expect(page.locator('.tmt-ui-topbar-title-current'), view.id).toHaveCount(0);
    await expect(page.locator('.tmt-ui-topbar-navigation h1'), view.id).toHaveClass(
      /\btmt-ui-visually-hidden\b/,
    );
    await expect(page.locator(view.shown), view.id).toBeVisible();
    await expect(page.locator(view.hidden), view.id).toBeHidden();
    await expect(page, view.id).toHaveTitle(`${view.h1} · TMT`);
  };

  async function selectView(page: Page, view: (typeof REMOTE_VIEWS)[number]): Promise<void> {
    await openModulePages(page);
    await page.locator(`.tmt-ui-rail-leading a[data-id="${view.id}"]`).click();
  }

  test('each Remote row is its own route and selection follows the URL', async () => {
    for (const view of REMOTE_VIEWS) {
      // A direct load, and a reload, land on the row the path names.
      const { page } = await openApp(view.path);
      await expectView(page, view);
      await page.reload({ waitUntil: 'load' });
      await expectView(page, view);
      await page.close();
    }
  });

  test('switching between Remote rows only swaps the content: no remount, no storage', async () => {
    const { page } = await openApp('/remote/');
    // Marks on what must survive a switch: the document, the shell's header slot and content slot,
    // the rail and the module menu element. Mutations of the slots' own children are counted.
    await page.evaluate(() => {
      const w = window as unknown as { __kept: unknown; __swaps: number };
      const bar = document.querySelector('.tmt-ui-shell-bar')!;
      const main = document.querySelector('.tmt-ui-shell-main')!;
      w.__kept = {
        bar: bar.firstElementChild,
        main: [...main.children],
        rail: document.querySelector('nav.tmt-ui-rail'),
        mark: 1,
      };
      w.__swaps = 0;
      const watch = new MutationObserver((records) => {
        for (const record of records) if (record.type === 'childList') w.__swaps++;
      });
      watch.observe(bar, { childList: true });
      watch.observe(main, { childList: true });
    });
    for (const view of REMOTE_VIEWS.slice(1).concat(REMOTE_VIEWS[0])) {
      await selectView(page, view);
      await expectView(page, view);
    }
    const kept = await page.evaluate(() => {
      const w = window as unknown as {
        __kept: { bar: Element; main: Element[]; rail: Element; mark: number };
        __swaps: number;
      };
      const bar = document.querySelector('.tmt-ui-shell-bar')!;
      const main = document.querySelector('.tmt-ui-shell-main')!;
      return {
        sameDocument: w.__kept.mark === 1,
        bar: bar.firstElementChild === w.__kept.bar,
        main:
          main.children.length === w.__kept.main.length &&
          [...main.children].every((child, index) => child === w.__kept.main[index]),
        rail: document.querySelector('nav.tmt-ui-rail') === w.__kept.rail,
        swaps: w.__swaps,
        stored: Object.keys(sessionStorage).filter((key) => key.startsWith('tmt.remote.menu')),
      };
    });
    expect(kept).toEqual({
      sameDocument: true,
      bar: true,
      main: true,
      rail: true,
      swaps: 0,
      stored: [],
    });
    await page.close();
  });

  test('Back and forward land on the same row, selected', async () => {
    const { page } = await openApp('/remote/');
    const order = [REMOTE_VIEWS[1]!, REMOTE_VIEWS[3]!, REMOTE_VIEWS[4]!, REMOTE_VIEWS[2]!];
    for (const view of order) {
      await selectView(page, view);
      await expectView(page, view);
    }
    for (const view of [...order.slice(0, -1).reverse(), REMOTE_VIEWS[0]!]) {
      await page.goBack();
      await expectView(page, view);
    }
    for (const view of order) {
      await page.goForward();
      await expectView(page, view);
    }
    await page.close();
  });

  test('captures every Remote row at 1440 and 390, light and dark', async () => {
    // Evidence for review, written only when a directory is named (TMT_REMOTE_CAPTURE_DIR).
    const directory = process.env.TMT_REMOTE_CAPTURE_DIR;
    test.skip(!directory, 'TMT_REMOTE_CAPTURE_DIR is not set');
    await mkdir(directory!, { recursive: true });
    for (const colorScheme of ['light', 'dark'] as const)
      for (const width of [1440, 390]) {
        const context = await browser.newContext({ colorScheme, viewport: { width, height: 900 } });
        const page = await context.newPage();
        await page.goto(`${origin}/remote/`, { waitUntil: 'load' });
        await page.locator('.tmt-ui-shell-main[data-route="remote"]').waitFor();
        for (const view of REMOTE_VIEWS) {
          // Narrow screens keep the menu behind its button; the path is what is being shown.
          await page.evaluate((path) => window.history.pushState(null, '', path), view.path);
          await page.evaluate(() => window.dispatchEvent(new PopStateEvent('popstate')));
          await expectView(page, view);
          await page.screenshot({
            path: join(directory!, `remote-${view.id}-${width}-${colorScheme}.png`),
          });
        }
        await context.close();
      }
  });

  test('the retired Remote invitation route refuses without exposing the invitation', async () => {
    const page = await browser.newPage();
    try {
      const retired = await page.goto(`${origin}/remote/join`);
      expect(retired?.status()).toBe(404);
      const withQuery = await page.goto(
        `${origin}/remote/join?token=private-query#private-fragment`,
      );
      expect(withQuery?.status()).toBe(400);
      expect(await withQuery!.text()).not.toMatch(/private-query|private-fragment/);
    } finally {
      await page.close();
    }
  });

  test('the rail returns to the last Remote location and My Remotes remains explicit', async () => {
    const { page } = await openApp('/remote/settings');
    await openModulePages(page);
    await page.locator('nav.tmt-ui-rail a[data-id="digest"]').click();
    await expect(page.locator('.tmt-ui-shell-main')).toHaveAttribute('data-route', 'digest');
    await openModulePages(page);
    await page.locator('nav.tmt-ui-rail a[data-id="remote"]').click();
    await expectView(
      page,
      REMOTE_VIEWS.find((view) => view.id === 'settings')!,
    );
    await openModulePages(page);
    await modulePages(page).locator('a[data-id="remotes"]').click();
    await expectView(page, REMOTE_VIEWS[0]!);
    await openModulePages(page);
    // The Remote sections lead the shared menu, under one heading.
    await expect(modulePages(page).locator('.tmt-ui-rail-sub-group')).not.toContainText([
      'Remotes',
    ]);
    await expect(page.locator('.tmt-ui-rail-leading')).toContainText('This Remote');
    await expect(modulePages(page).locator('a[data-id="remotes"]')).toContainText('My Remotes');
    await page.close();
  });

  test("loads a page's own stylesheet with its route and drops it on leaving", async () => {
    const { page } = await openApp('/remote/settings');
    const sheet = page.locator('head link[rel="stylesheet"][href="/sdk/settings.css"]');
    await expect(sheet).toHaveCount(1);
    // Its rules apply before the markup shows: the page's choice control keeps its arrow room.
    await expect(page.locator('.tmt-ui-shell-main')).toHaveAttribute('data-route', 'remote');
    await openModulePages(page);
    await page.locator('nav.tmt-ui-rail a[data-id="digest"]').click();
    await expect(page.locator('.tmt-ui-shell-main')).toHaveAttribute('data-route', 'digest');
    await expect(sheet).toHaveCount(0);
    await page.goBack();
    await expect(page.locator('.tmt-ui-shell-main')).toHaveAttribute('data-route', 'remote');
    await expect(sheet).toHaveCount(1);
    await page.close();
  });

  test('the overview reserves the status line until the shell answers (#8168)', async () => {
    for (const width of [1440, 390]) {
      for (const colorScheme of ['light', 'dark'] as const) {
        let release!: () => void;
        const held = new Promise<void>((resolve) => (release = resolve));
        // A fresh unpaired Remote route makes no shell request. Start it on Home, then
        // navigate within that shell while its description is still in flight.
        const { page } = await openApp('/', async (page) => {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme });
          await page.addInitScript(
            (theme) => localStorage.setItem('tmt-ui-theme', theme),
            colorScheme,
          );
          await page.route('**/sdk/mount', (route) =>
            route.fulfill({ json: { address: `${origin}${PREFIX}` } }),
          );
          await page.route(`**${PREFIX}/x/-/shell`, async (route) => {
            await held;
            await route.fulfill({
              json: {
                version: 1,
                modules: [
                  {
                    extension: 'remote',
                    rail: {
                      label: 'Remote',
                      icon: 'monitor-smartphone',
                      path: '/remote/',
                      order: 200,
                    },
                    menu: [],
                    settings: [],
                    needsYou: 0,
                  },
                ],
              },
            });
          });
        });
        try {
          await page.evaluate(() => {
            history.pushState(null, '', '/remote/overview');
            window.dispatchEvent(new PopStateEvent('popstate'));
          });
          const status = page.locator('#remote-needs-you');
          const notice = page.locator('#notice');
          await expect(notice).toBeVisible();
          await expect(status).toBeHidden();
          await page.evaluate(() => document.fonts.ready);
          const top = () => notice.evaluate((node) => node.getBoundingClientRect().top);
          const before = await top();
          release();
          await expect(status).toHaveText('Nothing needs you.');
          await expect(status).toBeVisible();
          expect.soft(await top(), `${width} ${colorScheme}`).toBe(before);
        } finally {
          release();
          await page.close();
        }
      }
    }
  });

  test("draws a Remote route's head row before the settings sheet arrives (#7343)", async () => {
    // The connection check paints at once; the settings sheet loads after it. Until then the
    // overview's head row starts below the pill, with the notice beneath the head.
    for (const width of [1440, 1000]) {
      let release!: () => void;
      const held = new Promise<void>((resolve) => (release = resolve));
      const { page } = await openApp('/remote/overview', async (page) => {
        await page.setViewportSize({ width, height: 900 });
        await page.route('**/sdk/settings.css', async (route) => {
          await held;
          await route.continue();
        });
      });
      const sheet = page.locator('head link[rel="stylesheet"][href="/sdk/settings.css"]');
      const main = page.locator('.tmt-ui-shell-main');
      const head = main.locator('#remote-overview-head');
      const placed = async () => {
        const pill = (await page.locator('.tmt-ui-topbar .tmt-ui-shell-open').boundingBox())!;
        const row = (await head.boundingBox())!;
        const title = (await head.locator('h2').boundingBox())!;
        const notice = (await main.locator('#notice').boundingBox())!;
        return {
          rows: await main.locator('[data-shell-head-row]:visible').count(),
          gap: row.y - pill.y - pill.height,
          titleInset: title.x - row.x,
          noticeBelow: notice.y >= row.y + row.height,
        };
      };
      const expected = { rows: 1, gap: 24, titleInset: 0, noticeBelow: true };
      await expect(head).toBeVisible();
      await expect(main.locator('#notice')).toBeVisible();
      // The sheet is still held: its link is in place, its rules are not.
      await expect(sheet).toHaveCount(1);
      expect(await sheet.evaluate((link: HTMLLinkElement) => !!link.sheet)).toBe(false);
      expect(await placed(), `${width} held`).toEqual(expected);
      release();
      await expect.poll(() => sheet.evaluate((link: HTMLLinkElement) => !!link.sheet)).toBe(true);
      expect(await placed(), `${width} loaded`).toEqual(expected);
      await page.close();
    }
    // A settings view takes its places from that sheet, so until the sheet has loaded it draws
    // nothing and the shell's busy mark holds its place; then its head row starts below the pill.
    let release!: () => void;
    const held = new Promise<void>((resolve) => (release = resolve));
    const { page } = await openApp('/remote/members', async (page) => {
      await page.setViewportSize({ width: 1000, height: 900 });
      await page.route('**/sdk/settings.css', async (route) => {
        await held;
        await route.continue();
      });
    });
    const main = page.locator('.tmt-ui-shell-main');
    await expect(main).toHaveAttribute('data-remote-view', 'members');
    await expect(main.locator('#people')).toBeAttached();
    await expect(main.getByText('People', { exact: true }).first()).toBeHidden();
    await expect(main.locator(':scope > *:visible')).toHaveCount(0);
    const busy = page.locator('.tmt-ui-shell-main + .tmt-ui-shell-loading');
    await expect(busy).toBeVisible();
    release();
    await expect(busy).toBeHidden();
    const head = main.locator('[data-shell-head-row]:visible');
    await expect(head).toHaveCount(1);
    await expect(head).toHaveText(/^People/);
    const pill = (await page.locator('.tmt-ui-topbar .tmt-ui-shell-open').boundingBox())!;
    expect((await head.boundingBox())!.y - pill.y - pill.height).toBe(24);
    await page.close();
  });

  test('shows the identical rail on every route with one document load', async () => {
    const { page, requests } = await openApp('/');
    await page.evaluate(() => ((window as unknown as { __spa: number }).__spa = 1));
    const rail = () =>
      page.locator('nav.tmt-ui-rail a.tmt-ui-rail-item').evaluateAll((items) =>
        items.map((item) => ({
          id: item.getAttribute('data-id'),
          label: item.textContent?.trim(),
          href: item.getAttribute('href'),
          disabled: item.getAttribute('aria-disabled'),
          current: item.hasAttribute('data-module-current'),
        })),
      );
    const first = await rail();
    expect(first.filter((item) => item.id !== 'ops').map((item) => item.id)).toEqual([
      'home',
      'colab',
      'design',
      'remote',
      'digest',
      'settings',
    ]);
    const stable = (items: typeof first) => items.map(({ current: _current, ...item }) => item);
    expect(first.filter((item) => item.current).map((item) => item.id)).toEqual(['home']);
    // Follow the rail through every route this app serves itself, then walk back.
    for (const id of ['remote', 'digest', 'settings', 'home']) {
      await openModulePages(page);
      await page.locator(`nav.tmt-ui-rail a[data-id="${id}"]`).click();
      const route = id === 'settings' ? 'settings' : id;
      await expect(page.locator('.tmt-ui-shell-main')).toHaveAttribute('data-route', route);
      const items = await rail();
      expect(stable(items), id).toEqual(stable(first));
      expect(
        items.filter((item) => item.current).map((item) => item.id),
        id,
      ).toEqual([id]);
    }
    await page.goBack();
    await expect(page.locator('.tmt-ui-shell-main')).toHaveAttribute('data-route', 'settings');
    expect(stable(await rail())).toEqual(stable(first));
    // One document for all of it: the marker survived, and only the first request navigated.
    expect(await page.evaluate(() => (window as unknown as { __spa: number }).__spa)).toBe(1);
    expect(requests.filter((request) => request.isNavigationRequest()).length).toBe(1);
    await page.close();
  });

  test('keeps the menu and selected sub-page despite an old preference, wide and on a phone', async () => {
    const { page } = await openApp('/digest', async (page) => {
      await page.addInitScript(() => localStorage.setItem('tmt.shell.rail', 'collapsed'));
    });
    await page.setViewportSize({ width: 1440, height: 900 });
    const rail = page.locator('nav.tmt-ui-rail');
    const brand = rail.locator('> .tmt-ui-shell-brand');
    const header = page.getByRole('heading', { level: 1 });
    const open = page.getByRole('button', { name: /^tmt · / });
    // The pill names the module. Digest owns its single heading in the shared content row.
    await expect(page.locator('.root-title-row')).toHaveCount(0);
    await expect(header).toHaveText('Digest');
    await expect(open).toHaveAccessibleName('tmt · Digest');
    await expect(rail).toBeHidden();
    const pillBox = (await open.boundingBox())!;
    const headerBox = (await header.boundingBox())!;
    expect(headerBox.y - pillBox.y - pillBox.height).toBe(24);
    await openModulePages(page);
    await expect(brand).toContainText('tmt');
    const [railBox, brandBox] = await Promise.all(
      [rail, brand].map(async (node) => (await node.boundingBox())!),
    );
    expect(Math.round(brandBox!.x)).toBeGreaterThanOrEqual(Math.round(railBox!.x));
    expect(Math.round(brandBox!.y + brandBox!.height)).toBeLessThanOrEqual(
      Math.round(railBox!.y + railBox!.height),
    );
    await expect(header).toHaveCSS('font-size', '37px');
    // The heading has no brand or duplicate module prefix.
    await expect(header.locator('.tmt-ui-wordmark, .tmt-ui-brand')).toHaveCount(0);
    await expect(header).toHaveText('Digest');
    await expect(page.locator('.tmt-ui-module-menu-title')).toHaveCount(0);
    await expect(rail).toHaveCSS('width', '288px');
    await expect(page.getByRole('button', { name: /sidebar/i })).toHaveCount(0);
    await expect(rail.locator('.tmt-ui-rail-sub [aria-current="page"]')).toHaveCount(0);
    const home = rail.locator('a[data-id="home"]');
    const settings = rail.getByRole('link', { name: 'TMT settings', exact: true });
    const settingsBox = (await settings.boundingBox())!;
    expect(settingsBox.y).toBeGreaterThan((await home.boundingBox())!.y);
    // The foot (TMT settings, the theme and pairing) sits at the menu's bottom.
    const foot = rail.locator('.tmt-ui-rail-foot');
    const footBox = (await foot.boundingBox())!;
    expect(railBox!.y + railBox!.height - footBox.y - footBox.height).toBeLessThan(24);
    await expect(foot).toHaveCSS('border-top-style', 'solid');
    expect(
      await rail.evaluate((node) =>
        [node, ...node.querySelectorAll('*')]
          .filter((entry) => ['auto', 'scroll'].includes(getComputedStyle(entry).overflowY))
          .map((entry) => entry.className),
      ),
    ).toEqual(['tmt-ui-rail']);
    await expect(brand).toHaveCSS('position', 'sticky');
    await expect(home.locator('.tmt-ui-rail-label')).toBeVisible();
    // Normal labelled entries have no tooltip; unavailable reasons keep their existing owner.
    await home.hover();
    await expect(page.locator('.tmt-ui-rail-tip')).toBeHidden();
    await page.keyboard.press('Escape');
    await page.setViewportSize({ width: 390, height: 900 });
    await expect(rail).toBeHidden();
    await open.click();
    await expect(rail).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(rail).toBeHidden();
    await expect(open).toBeFocused();
    await expect(rail.locator('.tmt-ui-rail-sub [aria-current="page"]')).toHaveCount(0);
    await open.click();
    await expect(rail.locator('.tmt-ui-rail-sub [aria-current="page"]')).toHaveCount(0);
    await expect(rail.locator('[aria-current="page"]')).toHaveCount(1);
    await page.keyboard.press('Escape');
    expect(await page.evaluate(() => localStorage.getItem('tmt.shell.rail'))).toBe('collapsed');
    await page.close();
  });
});

/** A composed shell answer whose Colab module carries `entry`, as a paired door would send it. */
function composed(rail: string, entry?: string) {
  return {
    version: 1,
    modules: [
      {
        extension: 'colab',
        rail: { label: 'Colab', icon: 'file-text', path: rail, order: 1 },
        menu: [],
        settings: [],
        ...(entry === undefined ? {} : { entry }),
      },
    ],
  };
}
const PREFIX = '/r/abcdefghijklmnop';
const MOUNT = `${PREFIX}/x/colab/`;

/** Open /page/ as a paired browser would, with the door's mount and shell answers faked. */
async function openColab(answer: unknown) {
  const stub = `export function mount(slot) { slot.main.textContent = 'colab stub mounted'; }`;
  return openApp('/page/', async (page) => {
    await page.route('**/sdk/mount', (route) =>
      route.fulfill({ json: { address: `${origin}${PREFIX}` } }),
    );
    await page.route(`**${PREFIX}/x/-/shell`, (route) => route.fulfill({ json: answer }));
    // Anything a module entry may point at answers with the stub, so a wrongly accepted entry
    // shows up as a request and as a mounted stub.
    await page.route(/\.js$/, (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path.startsWith('/sdk/')) return route.fallback();
      return route.fulfill({ body: stub, contentType: 'text/javascript' });
    });
  });
}
const loadedEntry = (requests: Request[]) =>
  requests.find(
    (request) =>
      !request.url().startsWith(`${origin}/sdk/`) &&
      /\.js(\?|$)/.test(new URL(request.url()).pathname),
  );

test.describe('a module entry', () => {
  for (const [name, rail, entry] of [
    ['the default under its mount', MOUNT, undefined],
    ['a named file under its mount', MOUNT, 'assets/other.js'],
  ] as const)
    test(`loads ${name}`, async () => {
      const { page, requests } = await openColab(composed(rail, entry));
      await expect(page.locator('.tmt-ui-shell-main')).toContainText('colab stub mounted');
      expect(new URL(loadedEntry(requests)!.url()).pathname.startsWith(MOUNT)).toBe(true);
      await page.close();
    });

  for (const [name, rail, entry] of [
    ['a cross-origin URL', MOUNT, 'https://evil.example/colab.js'],
    ['a protocol-relative URL', MOUNT, '//evil.example/colab.js'],
    ['a same-origin path outside the prefix', MOUNT, '/evil/colab.js'],
    ['a relative path that climbs out of its mount', MOUNT, '../../colab.js'],
    ['another module under the same prefix', MOUNT, `${PREFIX}/x/other/colab.js`],
    ['the same module under another machine prefix', MOUNT, '/r/zzzzzzzzzzzzzzzz/x/colab/colab.js'],
    ['an encoded slash', MOUNT, 'assets%2f..%2fcolab.js'],
    ['a dot segment', MOUNT, 'assets/../colab.js'],
  ] as const)
    test(`refuses ${name} and loads nothing`, async () => {
      const { page, requests } = await openColab(composed(rail, entry));
      await expect(page.locator('.tmt-ui-shell-main')).toContainText('Work');
      await page.waitForTimeout(500);
      expect(requests.map((request) => request.url()).join('\n')).not.toMatch(
        /evil|colab\.js|\/zzzzzzzzzzzzzzzz\//,
      );
      await expect(page.locator('.tmt-ui-shell-main')).not.toContainText('colab stub mounted');
      await page.close();
    });

  test('shows the busy mark while the module loads, then the module in its place', async () => {
    let release!: () => void;
    const held = new Promise<void>((resolve) => (release = resolve));
    const { page } = await openApp('/page/', async (page) => {
      await page.route('**/sdk/mount', (route) =>
        route.fulfill({ json: { address: `${origin}${PREFIX}` } }),
      );
      await page.route(`**${PREFIX}/x/-/shell`, (route) =>
        route.fulfill({ json: composed(MOUNT) }),
      );
      await page.route(/\.js$/, async (route) => {
        if (new URL(route.request().url()).pathname.startsWith('/sdk/')) return route.fallback();
        await held;
        return route.fulfill({
          // Like Colab: it clears the main area for an empty root, filled a moment later.
          body: `export function mount(slot) {
            const root = document.createElement('div');
            slot.main.replaceChildren(root);
            window.fillStub = () => (root.innerHTML = '<p>colab stub mounted</p>');
          }`,
          contentType: 'text/javascript',
        });
      });
    });
    const loading = page.locator('.tmt-ui-shell-main + .tmt-ui-shell-loading');
    await expect(loading).toBeVisible();
    await expect(loading).toHaveAttribute('role', 'status');
    // The stepped ring, and not the arc under it (#9336).
    await expect(loading.locator('.tmt-ui-busy-mark')).toBeVisible();
    await expect(loading.locator('.tmt-ui-busy-mark svg')).toBeHidden();
    release();
    await page.waitForFunction(() => 'fillStub' in window);
    // Mounted but still empty: the mark stays until the module paints.
    await expect(loading).toBeVisible();
    await page.evaluate(() => (window as unknown as { fillStub: () => void }).fillStub());
    await expect(page.locator('.tmt-ui-shell-main')).toContainText('colab stub mounted');
    await expect(loading).toBeHidden();
    await page.close();
  });

  test('refuses a sibling that only shares the mount name as a prefix', async () => {
    const { page, requests } = await openColab(
      composed(`${PREFIX}/x/colab`, `${PREFIX}/x/colab-evil/colab.js`),
    );
    await page.waitForTimeout(500);
    expect(loadedEntry(requests)).toBeUndefined();
    await page.close();
  });

  test('opens an older Colab, which names no entry and has no module, by its own link', async () => {
    const { page } = await openApp('/page/', async (page) => {
      await page.route('**/sdk/mount', (route) =>
        route.fulfill({ json: { address: `${origin}${PREFIX}` } }),
      );
      await page.route(`**${PREFIX}/x/-/shell`, (route) =>
        route.fulfill({ json: composed(MOUNT, undefined) }),
      );
      await page.route(`**${MOUNT}assets/colab-module.js`, (route) =>
        route.fulfill({ status: 404 }),
      );
    });
    const main = page.locator('.tmt-ui-shell-main');
    await expect(main).toContainText('Work could not start here');
    await expect(page.locator(`.tmt-ui-shell-main a[href$="${MOUNT}"]`)).toHaveText('Open Work');
    // A module's card is not a page head: it keeps the bar's offset, where a head row would
    // start in the pill's row (#7305).
    await expect(main.locator('[data-shell-head-none]')).toHaveCount(1);
    const bar = (await page.locator('.tmt-ui-shell-bar:visible').boundingBox())!;
    await expect(main).toHaveCSS('padding-block-start', `${bar.height}px`);
    await page.close();
  });

  test('a page reloaded while Colab is stopped opens Colab in place once it is back (#6810)', async () => {
    const stub = `export function mount(slot) { slot.main.textContent = 'colab stub mounted'; }`;
    const entry = `${MOUNT}assets/colab-module.js`;
    // Stopped: the door still describes Colab, and its entry is a 404 until Colab starts.
    let up = false;
    // Then the door answers without Colab at all, as with Colab never started.
    let answer: unknown = composed(MOUNT);
    const { page, requests } = await openApp('/page/', async (page) => {
      await page.route('**/sdk/mount', (route) =>
        route.fulfill({ json: { address: `${origin}${PREFIX}` } }),
      );
      await page.route(`**${PREFIX}/x/-/shell`, (route) => route.fulfill({ json: answer }));
      await page.route(`**${entry}`, (route) =>
        up
          ? route.fulfill({ body: stub, contentType: 'text/javascript' })
          : route.fulfill({ status: 404 }),
      );
    });
    const main = page.locator('.tmt-ui-shell-main');
    await expect(main).toContainText('Work could not start here');
    await expect(main.getByRole('status')).toHaveText('Work is not answering yet. Trying again…');
    await expect(main.locator(`a[href$="${MOUNT}"]`)).toHaveText('Open Work');
    const fetched = () =>
      requests.filter((request) => new URL(request.url()).pathname === entry).length;
    const documents = () => requests.filter((request) => request.isNavigationRequest()).length;
    // Chromium keeps the failed import for its URL, so the card only fetches the entry again.
    await expect.poll(fetched, { timeout: 15_000 }).toBeGreaterThanOrEqual(2);
    expect(documents()).toBe(1);
    up = true;
    // Once it answers, one reload loads Colab anew, and the reload's mark is cleared.
    await expect(main).toContainText('colab stub mounted', { timeout: 20_000 });
    expect(documents()).toBe(2);
    expect(await page.evaluate(() => sessionStorage.getItem('tmt-module-reloaded'))).toBeNull();
    await page.close();

    // Colab not running at all: the card says so and opens Colab once the door describes it.
    up = true;
    answer = { version: 1, modules: [] };
    const second = await openApp('/page/', async (page) => {
      await page.route('**/sdk/mount', (route) =>
        route.fulfill({ json: { address: `${origin}${PREFIX}` } }),
      );
      await page.route(`**${PREFIX}/x/-/shell`, (route) => route.fulfill({ json: answer }));
      await page.route(`**${entry}`, (route) =>
        route.fulfill({
          body: `export function mount(slot) {
            const label = document.createElement('span');
            label.textContent = 'Page title';
            slot.setTopBar().title.append(label);
            slot.main.textContent = 'colab stub mounted';
          }`,
          contentType: 'text/javascript',
        }),
      );
    });
    const card = second.page.locator('.tmt-ui-shell-main');
    await expect(card).toContainText(
      'Work is not running on your machine. Run tmt colab serve there.',
    );
    await expect(card.getByRole('status')).toHaveText('Waiting for Work to start. Trying again…');
    const waitingTitle = second.page.locator('h1[aria-label="Work"]');
    await expect(waitingTitle).toBeVisible();
    answer = composed(MOUNT);
    // An entry this document never tried is imported in place: no reload.
    await expect(card).toContainText('colab stub mounted', { timeout: 20_000 });
    await expect(waitingTitle).toHaveCount(0);
    await expect(second.page.getByText('Page title', { exact: true })).toHaveCount(1);
    expect(second.requests.filter((request) => request.isNavigationRequest())).toHaveLength(1);
    await second.page.close();

    // An entry that answers but cannot start reloads once, then leaves Colab's own page.
    const broken = await openApp('/page/', async (page) => {
      await page.route('**/sdk/mount', (route) =>
        route.fulfill({ json: { address: `${origin}${PREFIX}` } }),
      );
      await page.route(`**${PREFIX}/x/-/shell`, (route) => route.fulfill({ json: answer }));
      await page.route(`**${entry}`, (route) =>
        route.fulfill({ body: "throw new Error('broken');", contentType: 'text/javascript' }),
      );
    });
    const final = broken.page.locator('.tmt-ui-shell-main');
    await expect(final.getByRole('status')).toHaveCount(0, { timeout: 20_000 });
    await expect(final.locator('p').first()).toHaveText(
      'Work could not start here, even after this page reloaded once.',
    );
    await expect(final.locator(`a[href$="${MOUNT}"]`)).toHaveText('Open Work');
    expect(broken.requests.filter((request) => request.isNavigationRequest())).toHaveLength(2);
    await broken.page.close();
  });

  test('falls back to the module link when its entry is refused', async () => {
    const { page } = await openColab(composed(MOUNT, 'https://evil.example/colab.js'));
    await expect(page.locator(`.tmt-ui-shell-main a[href$="${MOUNT}"]`)).toBeVisible();
    await page.close();
  });
});

/** The recomputed delivery report the shared vectors pass through, as
 * `x/-/digest/savings/<range>/<interval>` answers it. */
const SAVED = (
  JSON.parse(
    readFileSync(new URL('../../../../../contracts/owner-reads-v1.json', import.meta.url), 'utf8'),
  ) as { cases: { name: string; commands: Record<string, { stdout: Record<string, unknown> }> }[] }
).cases.find((vector) => vector.name.startsWith('simulation: the recomputed report passes'))!;
const savedReport = (range: UsageRange, interval: string) => {
  const report = Object.values(SAVED.commands)[0]!.stdout;
  return {
    ...report,
    since: range,
    recompute: {
      ...(report.recompute as object),
      intervalMs: Number.parseInt(interval, 10) * 60_000,
    },
  };
};

/**
 * The Digest route on the owner reads `x/-/digest/<range>`, `x/-/digest/savings/<range>/<interval>` and
 * `x/-/limits`: the page's pieces are the leaf's (card, status tile, segments, meter, badge,
 * table), not page-local copies.
 */
test.describe('the Digest route on the owner reads', () => {
  async function stub(page: Page) {
    const reads: string[] = [];
    await page.route(`${origin}/sdk/mount`, (route) =>
      route.fulfill({ json: { address: `${origin}/r/owner` } }),
    );
    await page.route(new RegExp(`${origin}/r/owner/x/-/digest/(24h|7d|30d)$`), (route) => {
      const range = route.request().url().split('/').pop() as UsageRange;
      reads.push(`digest/${range}`);
      return route.fulfill({
        json: {
          version: 1,
          state: 'ok',
          since: range,
          report: mockDocument(range),
          observedAtMs: Date.now(),
        },
      });
    });
    await page.route(
      new RegExp(`${origin}/r/owner/x/-/digest/savings/(24h|7d|30d)/(2m|5m|10m|15m)$`),
      (route) => {
        const [range, interval] = route.request().url().split('/').slice(-2) as [
          UsageRange,
          string,
        ];
        reads.push(`digest/savings/${range}/${interval}`);
        return route.fulfill({
          json: {
            version: 1,
            state: 'ok',
            since: range,
            interval,
            report: savedReport(range, interval),
            observedAtMs: Date.now(),
          },
        });
      },
    );
    await page.route(`${origin}/r/owner/x/-/limits`, (route) => {
      reads.push('limits');
      return route.fulfill({
        json: { version: 1, state: 'unavailable', reason: 'not_sampled', observedAtMs: Date.now() },
      });
    });
    return reads;
  }

  test('the collapsed lane leaves populated Digest tables usable at 1280', async () => {
    const info = test.info();
    const { page } = await openApp('/digest', async (page) => {
      await page.setViewportSize({ width: 1280, height: 900 });
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await stub(page);
    });
    try {
      const shell = page.locator('.tmt-ui-shell');
      const main = shell.locator('.tmt-ui-shell-main');
      // The menu floats, so the page starts at the window's edge (#7026).
      await expect.poll(async () => (await main.boundingBox())?.x).toBe(0);
      const column = main.locator('main.digest[data-shell-content-column]');
      await expect(column).toBeVisible();
      // Digest keeps its content inset while the closed menu leaves the shell at x=0.
      await expect.poll(async () => (await column.boundingBox())!.x).toBeGreaterThanOrEqual(32);
      const messages = page.locator('#digest-exchange-scroll');
      const ranking = page.locator('#digest-ranking-rows table');
      const chart = page
        .locator('#digest-tokens-chart')
        .getByRole('img', { name: /Tokens by seat/ });
      await expect(chart).toBeVisible();
      await expect(messages.locator('tbody tr').first()).toBeVisible();
      await expect(ranking.locator('tbody tr').first()).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(1280);
      const measures = await messages.evaluate((element) => {
        const clip = element.scrollWidth - element.clientWidth;
        element.scrollLeft = clip;
        return { clip, reached: element.scrollLeft };
      });
      expect(measures.reached).toBe(measures.clip);
      for (const theme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: theme });
        await chart.scrollIntoViewIfNeeded();
        await page.screenshot({ path: info.outputPath(`digest-chart-1280-${theme}.png`) });

        await messages.evaluate((element) => {
          element.scrollLeft = 0;
        });
        await messages.scrollIntoViewIfNeeded();
        await page.screenshot({ path: info.outputPath(`digest-messages-1280-${theme}.png`) });
        await ranking.scrollIntoViewIfNeeded();
        await page.screenshot({ path: info.outputPath(`digest-ranking-1280-${theme}.png`) });
      }
    } finally {
      await page.close();
    }
  });

  test('range switches reuse one allowance read and the minute tick obtains the next snapshot', async () => {
    let reads: string[] = [];
    const { page } = await openApp('/digest', async (page) => {
      await page.clock.install();
      reads = await stub(page);
    });
    await expect(page.locator('#digest-provider-codex > .digest-provider')).toBeVisible();
    const count = (target: string) => reads.filter((name) => name === target).length;
    expect(count('digest/7d')).toBe(1);
    expect(count('limits')).toBe(1);
    for (const range of ['7d', '30d', '24h']) {
      await page.getByRole('tab', { name: range, exact: true }).click();
      await expect(page.locator('.digest-total-label')).toContainText(range);
      expect(count('digest/7d')).toBe(1);
      expect(count('limits')).toBe(1);
      // What Digest saved follows the range: each switch reads that range's report.
      expect(count(`digest/savings/${range}/5m`)).toBeGreaterThanOrEqual(1);
    }
    await expect(page.locator('#digest-savings tbody th')).toContainText(['worker']);
    // Another simulated interval is the read of that interval (#7347).
    await page.locator('#digest-compare').getByRole('tab', { name: '10m' }).click();
    await expect(page.locator('#digest-compare tbody tr').nth(1)).toContainText('Simulated · 10m');
    expect(count('digest/savings/24h/10m')).toBe(1);
    await page.clock.fastForward(60_000);
    await expect.poll(() => count('limits')).toBe(2);
    await expect.poll(() => count('digest/7d')).toBe(2);
    await expect(page.locator('#digest-provider-codex > .digest-provider')).toBeVisible();
    await page.close();
  });

  for (const width of [1440, 390])
    test(`draws the website allowance rows, charts, tabs, meters and coverage from the leaf pieces at ${width}`, async () => {
      const { page } = await openApp('/digest', async (page) => {
        await page.setViewportSize({ width, height: 900 });
        await stub(page);
      });
      const cards = page.locator('#digest-sections .tmt-ui-card');
      await expect(cards.first()).toBeVisible();
      await expect(cards).toHaveCount(9);
      // This older report has seat usage but no provider projection; it is not zero usage.
      await expect(page.locator('#digest-provider-usage')).toContainText(
        'Provider usage is unavailable in this report.',
      );
      await expect(page.locator('#digest-activity')).toHaveCount(0);
      await expect(cards.first()).toHaveCSS('border-radius', '14px');
      const provider = page.locator('.digest-provider').first();
      await expect(provider.locator('.digest-provider-label')).toContainText('% left');
      // #6751 B: the runway's facts are in view, with no disclosure to open first.
      await expect(provider.locator('details')).toHaveCount(0);
      await expect(provider.locator('.tmt-ui-status-tile-label')).toHaveText([
        'Left',
        'Runs out',
        'Resets in',
      ]);
      const headline = page.getByRole('heading', { name: 'Digest', level: 1, exact: true });
      await expect(headline).toBeVisible();
      await expect(headline).toHaveCSS('font-family', /Inter, -apple-system, system-ui/);
      const pill = (await page
        .getByRole('button', { name: 'tmt · Digest', exact: true })
        .boundingBox())!;
      const titleBox = (await headline.boundingBox())!;
      const rangeBox = (await page.locator('#usage-ranges').boundingBox())!;
      const main = (await page.locator('main.digest').boundingBox())!;
      const bar = (await page.locator('.tmt-ui-shell-bar').boundingBox())!;
      expect(titleBox.x).toBe(main.x);
      if (width === 1440) {
        await expect(page.locator('[data-shell-head-row] #usage-ranges')).toBeVisible();
        expect(titleBox.y - pill.y - pill.height).toBe(24);
        expect(rangeBox.y).toBe(titleBox.y);
        expect(rangeBox.height).toBe(pill.height);
        expect(rangeBox.x + rangeBox.width).toBe(main.x + main.width);
      } else {
        await expect(page.locator('[data-shell-head-row] h1')).toHaveText('Digest');
        await expect(page.locator('.tmt-ui-topbar-actions #usage-ranges')).toBeVisible();
        expect(Math.round((rangeBox.y + rangeBox.height / 2) * 64)).toBe(
          (pill.y + pill.height / 2) * 64,
        );
        expect(titleBox.y).toBe(bar.y + bar.height);
        expect(titleBox.y - pill.y - pill.height).toBeGreaterThanOrEqual(8);
      }
      await expect(provider.locator('.tmt-ui-meter-fill')).toHaveCSS(
        'background-color',
        /rgb\(\d+, \d+, \d+\)/,
      );
      const left = await provider
        .locator('.tmt-ui-meter-fill')
        .evaluate((node) => (node as HTMLElement).style.getPropertyValue('--tmt-ui-meter-fill'));
      expect(Number(left)).toBeGreaterThan(0);
      // The range is the leaf's boxed tabs, one selected; choosing 7d reuses the weekly report.
      const ranges = page.locator('#usage-ranges .tmt-ui-tab');
      await expect(ranges).toHaveText(['24h', '7d', '30d']);
      await expect(ranges.first()).toHaveAttribute('aria-selected', 'true');
      await ranges.nth(1).click();
      await expect(ranges.nth(1)).toHaveAttribute('aria-selected', 'true');
      await expect(page.locator('#digest-ranking-rows')).toBeVisible();
      expect((await page.locator('#usage-ranges').boundingBox())!.width).toBeGreaterThan(80);
      // The token scale is the same tabs for the chart below it.
      const scale = page.getByRole('tablist', { name: 'Scale', exact: true }).getByRole('tab');
      await expect(scale).toHaveText(['Absolute', 'Share']);
      await expect(scale.first()).toHaveAttribute('aria-selected', 'true');
      expect(
        (await page.getByRole('tablist', { name: 'Scale', exact: true }).boundingBox())!.width,
      ).toBeGreaterThan(80);
      await expect(page.locator('#digest-missing .digest-gap dd')).toHaveText(
        Array(4).fill('Not connected'),
      );
      // The week's history stays in view across the range switch.
      await expect(page.locator('.digest-provider .tmt-ui-chart').first()).toBeVisible();
      const heading = page.locator('#digest-ranking-rows .tmt-ui-table[data-numeric] th').nth(1);
      await expect(heading).toHaveText('Tokens');
      expect((await heading.boundingBox())!.height).toBeLessThan(40);
      const style = page.getByRole('tablist', { name: 'Chart style', exact: true });
      await expect(style.getByRole('tab')).toHaveText(['Stacked', 'Lines']);
      await style.getByRole('tab', { name: 'Lines', exact: true }).click();
      await expect(style.getByRole('tab', { name: 'Lines', exact: true })).toHaveAttribute(
        'aria-selected',
        'true',
      );
      await expect(page.locator('#digest-token-plot .tmt-ui-chart-line')).toHaveCount(6);
      // Shared controls/charts stay public; Messages is the approved one-caller table.
      await expect(
        page.locator(
          '.digest-badge, .digest-segment, .digest-segments, .digest-stat, .digest-meter, .tmt-ui-segments, .tmt-ui-badge',
        ),
      ).toHaveCount(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
        width,
      );
      await page.close();
    });
});

test('Remote, Digest and TMT settings take the whole width beside the closed menu', async () => {
  const { page } = await openApp('/remote/', async (page) => {
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
  });
  try {
    const shell = page.locator('.tmt-ui-shell');
    const rail = shell.locator('nav.tmt-ui-rail');
    const main = shell.locator('.tmt-ui-shell-main');
    for (const [route, marker] of [
      ['/remote/', 'main.settings-page'],
      ['/remote/members', '.remote-context'],
      ['/digest', 'main.digest'],
      ['/settings#general', '#tmt-settings-page'],
      ['/settings#identities', '#tmt-settings-page'],
    ]) {
      await page.evaluate((route) => {
        history.pushState(null, '', route);
        window.dispatchEvent(new PopStateEvent('popstate'));
        window.dispatchEvent(new HashChangeEvent('hashchange'));
      }, route);
      await expect(main.locator(`${marker}[data-shell-content-column]:visible`)).toHaveCount(1);
      await expect(rail).toBeHidden();
      await expect(shell.getByRole('button', { name: /^tmt · / })).toBeVisible();
      await expect.poll(async () => (await main.boundingBox())?.x).toBe(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(1280);
    }
  } finally {
    await page.close();
  }
});

test.describe('Settings General website presentation', () => {
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      test(`General cards, shared inset and theme choices at ${width} ${theme}`, async () => {
        const { page, requests } = await openApp('/settings#general', async (page) => {
          await page.setViewportSize({ width, height: 1050 });
          await page.emulateMedia({ colorScheme: theme });
          await page.addInitScript((theme) => {
            if (localStorage.getItem('tmt-ui-theme') === null)
              localStorage.setItem('tmt-ui-theme', theme);
          }, theme);
        });
        try {
          const general = page.locator('#tmt-settings-page');
          await expect(general).toHaveClass(/tmt-ui-page/);
          await expect(
            page.getByRole('heading', { name: 'General', exact: true, level: 1 }),
          ).toHaveClass(/\btmt-ui-visually-hidden\b/);
          await expect(page.locator('.tmt-settings-sections [aria-current="page"]')).toHaveText(
            'General',
          );
          await expect(page.locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
          await expect(
            general.getByRole('heading', { name: 'Appearance', exact: true }),
          ).toBeVisible();
          // This host has no owner session, so the page says how to get one and shows no values.
          await expect(general.getByRole('heading', { name: 'TMT settings' })).toBeVisible();
          await expect(general).toContainText('The settings of this machine are not shown.');
          await expect(general.locator('.tmt-settings-value')).toHaveCount(0);
          await expect(general.locator('.tmt-settings-theme-radio')).toHaveCount(3);
          await expect(general.locator('.tmt-settings-theme-preview')).toHaveCount(3);
          await expect(general.locator('.tmt-ui-glyph-tile svg')).toHaveCount(1);
          const link = general.getByRole('link', { name: 'Browse modules →' });
          await expect(link).toHaveCSS('text-decoration-line', 'none');
          await expect(general).toHaveCSS('padding-left', width === 390 ? '18px' : '36px');
          const cards = general.locator('.tmt-settings-card');
          await expect(cards).toHaveCount(3);
          await expect(cards.first()).toHaveCSS('border-radius', '14px');
          await expect(general.locator('.tmt-ui-command code')).toHaveText(['tmt remote pair']);
          const gridBox = await general.locator('.tmt-settings-grid').boundingBox();
          const moduleBox = await cards.last().boundingBox();
          expect(moduleBox!.x + moduleBox!.width).toBeCloseTo(gridBox!.x + gridBox!.width, 0);
          if (width === 390) expect(moduleBox!.width).toBeCloseTo(gridBox!.width, 0);
          await expect(page.locator('html')).toHaveJSProperty('scrollWidth', width);
          if (process.env.TMT_SETTINGS_CAPTURE_DIR) {
            await page.evaluate(() => document.fonts.ready);
            await page.screenshot({
              path: join(process.env.TMT_SETTINGS_CAPTURE_DIR, `general-${width}-${theme}.png`),
              fullPage: true,
            });
          }
          await openModulePages(page);
          const menu = modulePages(page);
          await expect(menu.getByRole('link', { name: 'General', exact: true })).toHaveAttribute(
            'aria-current',
            'page',
          );
          // Choosing from the shell also updates General in place.
          const next = theme === 'light' ? 'Dark' : 'Light';
          await page
            .locator('.tmt-ui-rail-theme:visible')
            .getByRole('button', { name: next, exact: true })
            .click();
          await page.keyboard.press('Escape');
          const tabs = general.getByRole('tablist', { name: 'Theme' });
          await expect(tabs.getByRole('tab', { name: next, exact: true })).toHaveAttribute(
            'aria-selected',
            'true',
          );
          await tabs.getByRole('tab', { name: 'Dark', exact: true }).click();
          await expect(tabs.getByRole('tab', { name: 'Dark', exact: true })).toHaveAttribute(
            'aria-selected',
            'true',
          );
          expect(await page.evaluate(() => localStorage.getItem('tmt-ui-theme'))).toBe('dark');
          await page.reload();
          await expect(tabs.getByRole('tab', { name: 'Dark', exact: true })).toHaveAttribute(
            'aria-selected',
            'true',
          );
          await tabs.getByRole('tab', { name: 'Dark', exact: true }).focus();
          await page.keyboard.press('ArrowRight');
          await expect(tabs.getByRole('tab', { name: 'System', exact: true })).toBeFocused();
          await expect(tabs.getByRole('tab', { name: 'System', exact: true })).toHaveAttribute(
            'aria-selected',
            'true',
          );
          expect(await page.evaluate(() => localStorage.getItem('tmt-ui-theme'))).toBeNull();
          await link.click();
          await expect(page).toHaveURL(/#modules$/);
          // Modules has its own page and takes the inset like every settings section.
          await expect(general).toHaveClass(/tmt-ui-page/);
          await expect(page.getByRole('heading', { name: 'Modules', exact: true })).toBeVisible();
          await expect(general).not.toContainText('Make TMT feel like yours.');
          const sections = general.getByRole('navigation', { name: 'TMT settings', exact: true });
          const identities = sections.getByRole('link', { name: 'Identities' });
          await identities.focus();
          await identities.press('Enter');
          await expect(identities).toHaveAttribute('aria-current', 'page');
          await expect(identities).toBeFocused();
          await page.keyboard.press('Tab');
          await expect(sections.getByRole('link', { name: 'Modules' })).toBeFocused();
          await openModulePages(page);
          await menu.getByRole('link', { name: 'Drivers & hooks', exact: true }).click();
          await expect(general).toHaveClass(/tmt-ui-page/);
          await expect(
            page.getByRole('heading', {
              name: 'Drivers & hooks',
              exact: true,
              level: 1,
            }),
          ).toBeVisible();
          await expect(general.getByRole('button', { name: 'Copy tmt driver ls' })).toBeVisible();
          await openModulePages(page);
          await menu.getByRole('link', { name: 'General', exact: true }).click();
          await expect(
            general.getByRole('heading', { name: 'Appearance', exact: true }),
          ).toBeVisible();
          // The page reads the settings and writes nothing.
          const settings = requests.filter((request) =>
            /\/x\/.*\/(config|settings)(?:\?|$)/.test(request.url()),
          );
          expect(settings.map((request) => request.method())).toEqual(settings.map(() => 'GET'));
        } finally {
          await page.close();
        }
      });

  for (const denied of [false, true])
    test(`General Copy ${denied ? 'denied' : 'succeeds'} with exact command and no execution`, async () => {
      const { page } = await openApp('/settings#general', async (page) => {
        await page.addInitScript((denied) => {
          Object.defineProperty(navigator, 'clipboard', {
            value: {
              writeText: async (text: string) => {
                (window as unknown as { copiedCommand: string }).copiedCommand = text;
                if (denied) throw new Error('denied');
              },
            },
          });
        }, denied);
      });
      try {
        await page.getByRole('button', { name: 'Copy tmt remote pair' }).click();
        await expect(page.locator('.tmt-settings .tmt-ui-command-feedback')).toHaveText(
          denied ? 'Copy failed. Select the command and copy it manually.' : 'Copied.',
        );
        expect(
          await page.evaluate(() => (window as unknown as { copiedCommand: string }).copiedCommand),
        ).toBe('tmt remote pair');
      } finally {
        await page.close();
      }
    });
});

test.describe('Settings Identities website presentation', () => {
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'])
      test(`Identities unavailable cards at ${width} ${theme}`, async () => {
        const { page, requests } = await openApp('/settings#identities', async (page) => {
          await page.setViewportSize({ width, height: 1050 });
          await page.emulateMedia({ colorScheme: theme as 'light' | 'dark' });
          await page.addInitScript((theme) => localStorage.setItem('tmt-ui-theme', theme), theme);
        });
        try {
          const main = page.locator('#tmt-settings-page');
          await expect(main).toHaveClass(/tmt-ui-page/);
          await expect(
            page.getByRole('heading', { level: 1, name: 'Identities', exact: true }),
          ).toBeVisible();
          await expect(main).toContainText('Identity inventory unavailable');
          await expect(main.locator('code')).toHaveText('tmt ls');
          await expect(main.locator('tbody')).toHaveCount(0);
          await expect(page.locator('#tmt-settings-note')).toBeHidden();
          await expect(main).not.toContainText('core-1');
          await expect(main).toHaveCSS('padding-left', width === 390 ? '18px' : '36px');
          await expect(page.locator('html')).toHaveJSProperty('scrollWidth', width);
          const grid = await main.locator('.tmt-settings-grid').boundingBox();
          const foot = await main.locator('.tmt-settings-foot').boundingBox();
          expect(foot!.width).toBeCloseTo(grid!.width, 0);
          await openModulePages(page);
          await expect(
            modulePages(page).getByRole('link', { name: 'Identities', exact: true }),
          ).toHaveAttribute('aria-current', 'page');
          await page.keyboard.press('Escape');
          if (process.env.TMT_IDENTITIES_CAPTURE_DIR) {
            await page.evaluate(() => document.fonts.ready);
            await page.screenshot({
              path: join(
                process.env.TMT_IDENTITIES_CAPTURE_DIR,
                `identities-native-${width}-${theme}.png`,
              ),
              fullPage: true,
            });
          }
          expect(
            requests.filter((request) => /\/x\/.*\/identities(?:\?|$)/.test(request.url())),
          ).toEqual([]);
        } finally {
          await page.close();
        }
      });
  for (const denied of [false, true])
    test(`Identities Copy ${denied ? 'denied' : 'succeeds'} without command execution`, async () => {
      const { page } = await openApp('/settings#identities', async (page) => {
        await page.addInitScript((denied) => {
          Object.defineProperty(navigator, 'clipboard', {
            value: {
              writeText: async (text: string) => {
                (window as unknown as { copiedIdentityCommand: string }).copiedIdentityCommand =
                  text;
                if (denied) throw new Error('denied');
              },
            },
          });
        }, denied);
      });
      try {
        await page.getByRole('button', { name: 'Copy tmt ls' }).click();
        await expect(page.locator('.tmt-settings .tmt-ui-command-feedback')).toHaveText(
          denied ? 'Copy failed. Select the command and copy it manually.' : 'Copied.',
        );
        expect(
          await page.evaluate(
            () => (window as unknown as { copiedIdentityCommand: string }).copiedIdentityCommand,
          ),
        ).toBe('tmt ls');
      } finally {
        await page.close();
      }
    });
});
