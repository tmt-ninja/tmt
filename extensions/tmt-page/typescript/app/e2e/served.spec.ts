import { createHash } from 'node:crypto';
import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
import { existsSync, readFileSync } from 'node:fs';
import { mkdtemp, readFile, readdir, rm, writeFile, access, mkdir } from 'node:fs/promises';
import { createServer, request, type Server } from 'node:http';
import { type AddressInfo } from 'node:net';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { deriveSpaceId } from '@tmt/colab-client';
import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
import { rgb, tokens } from './tokens.js';
import { writeExecutable } from '../../../../../typescript/test/support/executable-fixture.mjs';

const checkout = fileURLToPath(new URL('../dist/', import.meta.url));
const app = process.env.COLAB_SERVE_APP_DIR ?? checkout;
const embedded = process.env.COLAB_SERVE_EMBEDDED === '1';
const binary =
  process.env.COLAB_SERVE_EXECUTABLE ??
  fileURLToPath(new URL('../../../../../go/bin/tmt-page', import.meta.url));
const mount = '/r/abcd/x/colab/';
// Component-only hosts may skip; the PR-selected native lane must fail if its binary is missing.
test.beforeEach(() => {
  if (process.env.COLAB_SERVE_REQUIRED === '1')
    expect(existsSync(binary), 'COLAB_SERVE_REQUIRED needs the native serve executable').toBe(true);
  test.skip(
    !existsSync(binary),
    'Needs the native serve executable: build Go Colab or set COLAB_SERVE_EXECUTABLE',
  );
});
/** The served build's runtime chunk files (#6085), named by content hash. */
async function runtimeChunkFiles() {
  return (await readdir(app + '/assets')).filter((name) =>
    /^colab-runtime-.+-[0-9a-f]{16}\.js$/.test(name),
  );
}
/** Bind one page that opted in to the bundled runtime into a renderer frame, as the app does:
 * the served base chunk and theme travel in the bind message's `runtime` field. */
async function bindRuntimePage(page: Page, base: string, id: string, source: string) {
  // A React + Tailwind page's parent sends base, tailwind, then React (#6077, #8064), as the renderer does.
  const files = await runtimeChunkFiles();
  const chunks = ['base', 'tailwind', 'react'].map((name) =>
    files.find((file) => file.startsWith(`colab-runtime-${name}-`))!,
  );
  await page.evaluate(
    async ({ base, id, source, chunks }) => {
      const scripts = await Promise.all(
        chunks.map(async (chunk) => (await fetch(base + 'assets/' + chunk)).text()),
      );
      const style = await (await fetch(base + 'assets/colab-runtime.css')).text();
      const frame = document.createElement('iframe');
      frame.id = id;
      frame.setAttribute('sandbox', 'allow-scripts');
      frame.src = base + 'renderer.html';
      await new Promise<void>((resolve) => {
        frame.onload = () => resolve();
        document.body.append(frame);
      });
      const digest = 'd'.repeat(64);
      frame.contentWindow!.postMessage(
        {
          type: 'colab.render.bind',
          renderId: `00000000-0000-4000-8000-000000000004:${digest}`,
          sourceDigest: digest,
          source,
          theme: 'light',
          runtime: { scripts, style },
        },
        '*',
        [new MessageChannel().port2],
      );
    },
    { base, id, source, chunks },
  );
}
/** The full interactive sample in the skill's runtime reference: its last `html` block. */
function runtimeSkillSample(): string {
  const reference = readFileSync(
    fileURLToPath(new URL('../../../guides/runtime.md', import.meta.url)),
    'utf8',
  );
  const blocks = reference.split('```html\n').slice(1);
  expect(blocks.length).toBeGreaterThanOrEqual(2);
  return blocks[blocks.length - 1].split('```')[0];
}
const owner = JSON.stringify({
  owner: true,
  deviceId: '00000000-0000-4000-8000-000000000004',
  name: 'Chromium fixture',
});

/** Only test forwarding and core storage-root discovery are simulated. All app
 * HTML/JS/CSS responses come from the foreground executable's real Unix socket. */
async function serve(explicit: boolean) {
  await access(binary);
  const root = await mkdtemp('/tmp/tmt-1253-browser-');
  let child: ChildProcess | undefined,
    door: Server | undefined,
    exited: Promise<unknown> | undefined,
    socket = '';
  const stopChild = async () => {
    if (child?.pid) {
      const pid = child.pid;
      if (child.exitCode === null && child.signalCode === null) {
        const stopped = once(child, 'exit', { signal: AbortSignal.timeout(3000) });
        child.kill('SIGTERM');
        try {
          await stopped;
        } catch (error) {
          child.kill('SIGKILL');
          await exited;
          throw error;
        }
      }
      await exited;
      expect(child.exitCode).toBe(0);
      expect(() => process.kill(pid, 0)).toThrow();
      child = undefined;
    }
  };
  const close = async () => {
    try {
      try {
        if (door) {
          const closed = once(door, 'close');
          door.close();
          door.closeAllConnections();
          await closed;
          door = undefined;
        }
      } finally {
        await stopChild();
      }
      if (socket) await expect(access(socket)).rejects.toThrow();
    } finally {
      await rm(root, { recursive: true, force: true });
    }
  };
  try {
    // Use the existing Node executable as the fixture, avoiding freshly written
    // executable scripts and their ETXTBSY publication race.
    await writeFile(
      `${root}/api`,
      `const fs = require('node:fs');
const request = JSON.parse(fs.readFileSync(0, 'utf8'));
if (request.version !== 1 || request.operation !== 'storage.root') process.exit(9);
console.log(JSON.stringify({dataRoot: ${JSON.stringify(root)}}));`,
    );
    let executable = binary;
    if (embedded) {
      // The existing isolated publisher closes all writable handles before exec.
      await mkdir(`${root}/install`);
      executable = `${root}/install/tmt-page`;
      writeExecutable(executable, await readFile(binary));
      await expect(access(`${root}/install/colab-app`)).rejects.toThrow();
      if (!explicit) await expect(access(checkout)).rejects.toThrow();
    }
    child = spawn(executable, ['serve', '--json', ...(explicit ? ['--app-dir', app] : [])], {
      cwd: root,
      env: { ...process.env, TMT_EXECUTABLE: process.execPath },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let stderr = '';
    child.stderr!.on('data', (bytes: Buffer) => {
      stderr = (stderr + bytes.toString()).slice(-8192);
    });
    exited = once(child, 'exit');
    const lines = createInterface({ input: child.stdout! });
    try {
      const [line] = await Promise.race([
        once(lines, 'line', { signal: AbortSignal.timeout(5000) }),
        exited.then(() => {
          throw new Error(`Colab quit before readiness: ${stderr}`);
        }),
      ]);
      const descriptor = JSON.parse(String(line)) as { socket: string; state: string };
      expect(descriptor.state).toBe('mounted');
      socket = descriptor.socket;
      await access(socket);
    } finally {
      lines.close();
    }
    door = createServer((incoming, outgoing) => {
      const path = incoming.url ?? '/';
      const below = path.startsWith(mount) ? '/' + path.slice(mount.length) : path;
      const forward = request(
        {
          socketPath: socket,
          path: below,
          method: incoming.method,
          headers: incoming.headers.cookie === 'owner=1' ? { 'tmt-device-context': owner } : {},
        },
        (reply) => {
          outgoing.writeHead(reply.statusCode!, reply.headers);
          reply.pipe(outgoing);
        },
      );
      forward.on('error', (error) => outgoing.destroy(error));
      incoming.pipe(forward);
    });
    door.listen(0, '127.0.0.1');
    await once(door, 'listening');
    const origin = `http://127.0.0.1:${(door.address() as AddressInfo).port}`;
    return { origin, close };
  } catch (error) {
    await close();
    throw error;
  }
}

/** Finish status-only reads before the next request. An unread finite response can leave
 * Node's HTTP parser paused when this one-response socket closes. */
async function responseStatus(url: string) {
  const response = await fetch(url);
  await response.arrayBuffer();
  return response.status;
}

/** The same bytes. `toEqual` walks a buffer byte by byte: over all assets that took five seconds. */
function expectBytes(actual: Buffer, expected: Buffer) {
  expect(actual.length).toBe(expected.length);
  expect(actual.equals(expected)).toBe(true);
}

async function expectSharedFavicon(page: Page) {
  const canonical = await readFile(
    new URL('../../../../../design/browser-ui/generated/favicon.svg', import.meta.url),
  );
  await expect(page.locator('link[rel="icon"]')).toHaveAttribute(
    'href',
    `data:image/svg+xml;base64,${canonical.toString('base64')}`,
  );
  // Chromium must admit the inline image under the served policy, not only parse its link.
  expect(
    await page.evaluate(async () => {
      const image = new Image();
      image.src = document.querySelector<HTMLLinkElement>('link[rel="icon"]')!.href;
      await image.decode();
      return [image.naturalWidth, image.naturalHeight];
    }),
  ).toEqual([32, 32]);
}

async function captureDesign(page: Page, name: string) {
  const directory = process.env.COLAB_DESIGN_CAPTURE_DIR;
  if (!directory) return;
  await mkdir(directory, { recursive: true });
  for (const theme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: theme });
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      await page.screenshot({ path: `${directory}/${name}-${theme}-${width}.png`, fullPage: true });
    }
  }
}

for (let run = 1; run <= 2; run++) {
  test(`built app through the real socket: nested mount, CSP, bytes and cleanup (${run})`, async ({
    page,
    context,
  }) => {
    // Prove override plus checkout default, or relocated embedded default when selected.
    const server = await serve(run === 1);
    let capture: Server | undefined;
    const requests: string[] = [];
    page.on('request', (request) => requests.push(request.url()));
    try {
      await context.addCookies([{ name: 'owner', value: '1', url: server.origin }]);
      const response = await page.goto(server.origin + mount);
      expect(response!.status()).toBe(200);
      // The asset version covers every /assets/ file and the renderer shells (#7449, #8064), routes
      // in byte order, as the native server hashes them.
      const files = (await readdir(app + '/assets')).sort();
      const routes = [
        ...files.map((name) => `/assets/${name}`),
        '/renderer.html',
        '/mockup-renderer.html',
      ].sort();
      const digest = createHash('sha256');
      const size = Buffer.alloc(8);
      for (const name of routes) {
        const route = Buffer.from(name);
        const bytes = await readFile(app + name);
        size.writeBigUInt64BE(BigInt(route.length));
        digest.update(size).update(route);
        size.writeBigUInt64BE(BigInt(bytes.length));
        digest.update(size).update(bytes);
      }
      const assetRoot = `assets/${digest.digest('hex')}/`;
      const template = await readFile(app + '/index.html', 'utf8');
      expectBytes(
        await response!.body(),
        Buffer.from(template.replaceAll('"./assets/', `"./${assetRoot}`)),
      );
      expect(response!.headers()['cache-control']).toBe('no-store');
      const script = await page.locator('script[type="module"][src]').getAttribute('src');
      expect(script).toMatch(new RegExp(`^\\./${assetRoot}[^/]+\\.js$`));
      const entry = await context.request.get(new URL(script!, server.origin + mount).href);
      expect(entry.headers()['cache-control']).toBe('private, max-age=31536000, immutable');
      expectBytes(await entry.body(), await readFile(app + '/assets/' + script!.split('/').at(-1)));
      const appPolicy = response!.headers()['content-security-policy'];
      expect(appPolicy).toContain("script-src 'self'; style-src 'self'");
      expect(appPolicy).not.toContain('unsafe-inline');
      expect(appPolicy).toContain("img-src 'self' data: blob:");
      await expectSharedFavicon(page);
      const renderer = await context.request.get(server.origin + mount + 'renderer.html');
      expect(renderer.status()).toBe(200);
      expectBytes(await renderer.body(), await readFile(app + '/renderer.html'));
      expect(await renderer.text()).not.toContain('rel="icon"');
      expect(renderer.headers()['content-security-policy']).toContain('sandbox allow-scripts');
      expect(renderer.headers()['content-security-policy']).toContain("connect-src 'none'");
      // The renderer is public static bytes: the read-only entry frames pages with it too.
      const anonymousRenderer = await fetch(server.origin + mount + 'renderer.html');
      expect(anonymousRenderer.status).toBe(200);
      expect(anonymousRenderer.headers.get('content-security-policy')).toContain(
        'sandbox allow-scripts',
      );
      await anonymousRenderer.arrayBuffer();
      // The test door does not serve Remote's SDK. Its visible blocking state
      // proves the actual compiled mounted entry ran, rather than a preview.
      await expect(page.getByRole('alert')).toContainText('Could not open this paired space');
      await expect(page.getByRole('button', { name: 'Reload' })).toBeVisible();
      if (run === 1)
        await page.screenshot({ path: capturePath('colab-mounted.png'), fullPage: true });
      if (run === 1) await captureDesign(page, 'mounted-failure');
      // An inline handler injected into trusted chrome must not execute, while
      // a normal addEventListener is a valid positive control on the same button.
      const injected = await page.evaluate(async () => {
        const button = document.createElement('button');
        button.setAttribute('onclick', "document.body.dataset.inlineExecuted = 'yes'");
        button.addEventListener('click', () => {
          button.dataset.control = 'yes';
        });
        document.body.append(button);
        button.click();
        const result = {
          inline: document.body.dataset.inlineExecuted,
          control: button.dataset.control,
        };
        button.remove();
        return result;
      });
      expect(injected).toEqual({ inline: undefined, control: 'yes' });
      const style = await page.evaluate(() => getComputedStyle(document.body).fontSize);
      expect(style).toBe('14px');
      expect(requests.some((url) => url.startsWith(server.origin + mount + 'assets/'))).toBe(true);
      expect(files.some((name) => name.endsWith('.css'))).toBe(true);
      expect(files.some((name) => name.endsWith('.js'))).toBe(true);
      for (const name of files) {
        const asset = await context.request.get(server.origin + mount + 'assets/' + name);
        expect(asset.status()).toBe(200);
        expectBytes(await asset.body(), await readFile(app + '/assets/' + name));
        if (name.endsWith('.js'))
          expect(asset.headers()['content-type']).toBe('text/javascript; charset=utf-8');
        if (name.endsWith('.css'))
          expect(asset.headers()['content-type']).toBe('text/css; charset=utf-8');
      }
      const roots = await readdir(app);
      for (const name of ['THIRD-PARTY-NOTICES.txt', 'renderer.html', 'mockup-renderer.html']) {
        if (!roots.includes(name)) continue;
        const asset = await context.request.get(server.origin + mount + name);
        expect(asset.status()).toBe(200);
        expectBytes(await asset.body(), await readFile(app + '/' + name));
        expect(asset.headers()['content-type']).toBe(
          name.endsWith('.html') ? 'text/html; charset=utf-8' : 'text/plain; charset=utf-8',
        );
      }
      expect(requests.every((url) => new URL(url).origin === server.origin)).toBe(true);
      // Owner files stay owner-only; only the exact public allowlist is anonymous.
      const publicFiles = [
        'reader.js',
        'reader.css',
        'reader-fold.js',
        'recovery.js',
        'colab-runtime.css',
        ...(await runtimeChunkFiles()),
      ];
      const anonymous = await fetch(
        server.origin + mount + 'assets/' + files.find((name) => !publicFiles.includes(name)),
      );
      expect(anonymous.status).toBe(403);
      await anonymous.arrayBuffer();
      expect(await responseStatus(server.origin + mount + 'index.html')).toBe(403);
      expect(await responseStatus(server.origin + mount + 'reader.html')).toBe(403);
      const publicRecovery = await fetch(server.origin + mount + 'assets/recovery.js');
      expect(publicRecovery.status).toBe(200);
      expectBytes(
        Buffer.from(await publicRecovery.arrayBuffer()),
        await readFile(app + '/assets/recovery.js'),
      );
      const privatePage = await fetch(server.origin + mount);
      const privateHtml = await privatePage.text();
      expect(privateHtml).toContain('Reopen the page to try again.');
      expect(privateHtml).toContain('<h2 class="tmt-ui-notice-heading">Opening Work</h2>');
      expect(privateHtml).not.toContain('tmt remote pair');
      expect(privateHtml).toContain('<link rel="stylesheet" href="./assets/chrome.css">');
      expect(privateHtml).toContain('<main class="guidance-main">');
      expect(privatePage.headers.get('content-security-policy')).toContain("style-src 'self'");

      // The compiled public entry really executes under native private-guidance
      // CSP. This door has no SDK/key: failure reveals guidance, and reload
      // retains the marker instead of repeatedly loading the SDK/reopening.
      await context.clearCookies();
      await page.goto(server.origin + mount);
      await expect(page.locator('#colab-guidance')).toBeVisible();
      await expect(page.getByRole('heading', { name: 'Could not reconnect' })).toBeVisible();
      await expect(page.locator('.guidance-mark circle')).toHaveAttribute('r', '10');
      await expect(page.locator('.tmt-ui-notice-mark')).toContainText('not connected');
      await expect(page.locator('#colab-guidance')).toContainText('Reopen the page to try again.');
      await expect(page.locator('.tmt-ui-command .tmt-ui-command-text')).toHaveCount(0);
      expect(
        await page
          .locator('.guidance-card')
          .evaluate((element) => getComputedStyle(element).boxShadow),
      ).toBe('none');
      expect(requests).toContain(server.origin + mount + 'assets/chrome.css');
      if (run === 1) await captureDesign(page, 'guidance');
      const recoverySdkRequests = requests.filter(
        (url) => new URL(url).pathname === '/sdk/remote-v1.js',
      ).length;
      await page.reload();
      await expect(page.locator('#colab-guidance')).toBeVisible();
      expect(requests.filter((url) => new URL(url).pathname === '/sdk/remote-v1.js')).toHaveLength(
        recoverySdkRequests,
      );
      expect(
        await page.evaluate((path) => sessionStorage.getItem(`colab-recovery:${path}`), mount),
      ).toBe('attempted');
      if (run === 1)
        await page.screenshot({
          path: capturePath('colab-guidance.png'),
          fullPage: true,
        });
      await context.addCookies([{ name: 'owner', value: '1', url: server.origin }]);

      // CSP sandbox also protects top-level renderers, without an iframe attribute.
      for (const shell of ['renderer.html', 'mockup-renderer.html']) {
        await page.goto(server.origin + mount + shell);
        const isolation = await page.evaluate(() => {
          const denied = (read: () => unknown) => {
            try {
              read();
              return false;
            } catch {
              return true;
            }
          };
          return {
            storage: denied(() => localStorage.getItem('secret')),
            cookie: denied(() => document.cookie),
            indexedDB: denied(() => indexedDB.open('keys')),
          };
        });
        expect(isolation, shell).toEqual({ storage: true, cookie: true, indexedDB: true });
      }

      // The real bundled runtime (#1693) runs in the opaque frame under the production CSP:
      // `window.tmt` exists before the page script, and Tailwind styles the page without eval.
      await page.goto(server.origin + '/');
      await bindRuntimePage(
        page,
        mount,
        'runtime-probe',
        '<meta name="tmt-colab-runtime" content="react tailwind"><div id="t" class="p-4 bg-paper"></div>' +
          '<script>document.getElementById("t").dataset.react = window.tmt.React.version</script>',
      );
      const probed = page.frameLocator('#runtime-probe').locator('#t');
      await expect(probed).toHaveAttribute('data-react', /^19\./);
      await expect
        .poll(() => probed.evaluate((element) => getComputedStyle(element).paddingTop))
        .toBe('16px');
      // The theme's colour names resolve too (`bg-paper` is the page colour, never transparent).
      expect(
        await probed.evaluate((element) => getComputedStyle(element).backgroundColor),
      ).not.toBe('rgba(0, 0, 0, 0)');

      // The skill's own sample (#1693) renders and works in the same frame: React draws it, the
      // theme colours and Lucide icon appear, and typing filters the list.
      await bindRuntimePage(page, mount, 'runtime-sample', runtimeSkillSample());
      const sample = page.frameLocator('#runtime-sample');
      await expect(sample.getByRole('listitem')).toHaveCount(3);
      await expect(sample.getByRole('img', { name: 'Search' })).toBeVisible();
      await sample.getByPlaceholder('Filter').fill('rev');
      await expect(sample.getByRole('listitem')).toHaveCount(1);
      await expect(sample.getByRole('listitem')).toContainText('Review');
      expect(
        await sample
          .locator('.text-waiting')
          .evaluate((element) => getComputedStyle(element).color),
      ).toBe(rgb(tokens.browser.color.waiting.light));

      // The same served build at the test door's root selects its sample adapter,
      // exercising the opaque renderer beneath the production response CSP.
      await page.goto(server.origin + '/');
      await page.getByRole('link', { name: /A shared page/ }).click();
      const frame = page.frameLocator('iframe');
      await expect(frame.getByRole('button', { name: 'Try the page: 0' })).toBeVisible();
      await frame.getByRole('button', { name: 'Try the page: 0' }).click();
      await expect(frame.getByRole('button', { name: 'Try the page: 1' })).toBeVisible();
      expect(
        await frame.getByRole('heading').evaluate((heading) => getComputedStyle(heading).fontSize),
      ).toBe('34px');
      await expect(page.locator('iframe')).toHaveAttribute('sandbox', 'allow-scripts');
      if (run === 1)
        await page.screenshot({ path: capturePath('colab-renderer.png'), fullPage: true });
      expect(requests.every((url) => new URL(url).origin === server.origin)).toBe(true);

      const captured: string[] = [];
      capture = createServer((incoming, outgoing) => {
        captured.push(incoming.url!);
        outgoing.setHeader('Access-Control-Allow-Origin', '*');
        outgoing.end('capture control');
      });
      capture.listen(0, '127.0.0.1');
      await once(capture, 'listening');
      const external = `http://127.0.0.1:${(capture.address() as AddressInfo).port}`;
      // The same browser reaches the capture from the dev page. Only the native
      // app's response CSP changes for the negative; a blind server cannot pass.
      await page.goto('/');
      await page.evaluate((url) => fetch(url + '/positive-control'), external);
      expect(captured).toEqual(['/positive-control']);
      await page.goto(server.origin + mount);
      await expect(page.getByRole('alert')).toContainText('Could not open this paired space');
      const denied = await page.evaluate(async (url) => {
        try {
          await fetch(url + '/blocked', { signal: AbortSignal.timeout(2000) });
          return false;
        } catch {
          return true;
        }
      }, external);
      expect(denied).toBe(true);
      expect(captured).toEqual(['/positive-control']);
    } finally {
      try {
        await page.goto('about:blank');
      } finally {
        try {
          await server.close();
        } finally {
          if (capture) {
            const closed = once(capture, 'close');
            capture.close();
            capture.closeAllConnections();
            await closed;
          }
        }
      }
    }
  });
}

// #1545: the public read-only entry is served to an unpaired browser as static bytes only. The
// real executable answers; the test door forwards without owner context.
test('public reader serves the shared favicon under its unchanged CSP', async ({ page }) => {
  const server = await serve(false);
  const requests: string[] = [];
  page.on('request', (request) => requests.push(request.url()));
  try {
    const entry = await page.goto(server.origin + mount + 'read');
    expect(entry!.status()).toBe(200);
    expectBytes(await entry!.body(), await readFile(app + '/reader.html'));
    expect(entry!.headers()['content-security-policy']).toContain("img-src 'self' data: blob:");
    await expectSharedFavicon(page);
    expect(requests.every((url) => new URL(url).origin === server.origin)).toBe(true);
  } finally {
    await server.close();
  }
});

test('public reader entry: exact static bytes, link fragment removed, and no access without a grant', async ({
  page,
  context,
}) => {
  const server = await serve(false);
  try {
    const entry = await fetch(server.origin + mount + 'read');
    expect(entry.status).toBe(200);
    expectBytes(Buffer.from(await entry.arrayBuffer()), await readFile(app + '/reader.html'));
    expect(entry.headers.get('content-security-policy')).toContain("script-src 'self'");
    expect(entry.headers.get('cache-control')).toBe('no-store');
    const chunks = await runtimeChunkFiles();
    expect(chunks.length).toBeGreaterThan(1);
    for (const name of [
      'reader.js',
      'reader.css',
      'reader-fold.js',
      'colab-runtime.css',
      ...chunks,
    ]) {
      const asset = await fetch(server.origin + mount + 'assets/' + name);
      expect(asset.status).toBe(200);
      expectBytes(Buffer.from(await asset.arrayBuffer()), await readFile(app + '/assets/' + name));
      // A chunk's name carries its content hash, so it is immutable; nothing else is cached.
      expect(asset.headers.get('cache-control')).toBe(
        chunks.includes(name) ? 'public, max-age=31536000, immutable' : 'no-store',
      );
    }
    expect(await responseStatus(server.origin + mount + 'renderer.html')).toBe(200);
    // Nothing else of the owner surface opens without owner context.
    for (const path of ['index.html', 'api/pages', 'api/session', 'THIRD-PARTY-NOTICES.txt'])
      expect(await responseStatus(server.origin + mount + path)).toBe(403);

    const requests: { url: string; body: string | null }[] = [];
    page.on('request', (request) =>
      requests.push({ url: request.url(), body: request.postData() }),
    );
    // A malformed link explains itself, and its fragment leaves the address bar first.
    await page.goto(server.origin + mount + 'read#v=1&seed=not-a-seed');
    await expect(page.getByRole('alert')).toContainText('incomplete or malformed');
    await expect(page.getByRole('alert').locator('.tmt-ui-notice-mark .lucide-x')).toBeVisible();
    expect(await page.evaluate(() => location.hash)).toBe('');
    // A well-formed link for a space this server does not hold has no grant: access ended. It
    // names the owner's root, which derives the space, and the role the link carries.
    const seed = Buffer.alloc(32, 7).toString('base64url');
    const statement = Buffer.alloc(32, 9).toString('base64url');
    const owner = (await crypto.subtle.generateKey('Ed25519', false, [
      'sign',
      'verify',
    ])) as CryptoKeyPair;
    const root = new Uint8Array(await crypto.subtle.exportKey('raw', owner.publicKey));
    const link = [
      'v=1',
      'space=' + (await deriveSpaceId(root)),
      'page=10000000-0000-4000-8000-000000000001',
      'link=20000000-0000-4000-8000-000000000001',
      'rev=4',
      'st=' + statement,
      'seed=' + seed,
      'root=' + Buffer.from(root).toString('base64url'),
      'role=viewer',
    ].join('&');
    await page.goto('about:blank'); // A hash-only change would not reload the entry.
    await page.goto(server.origin + mount + 'read#' + link);
    await expect(
      page.getByRole('alert').getByRole('heading', { name: 'Access ended' }),
    ).toBeVisible();
    await expect(
      page.getByRole('alert').locator('.tmt-ui-notice-mark .lucide-circle'),
    ).toBeVisible();
    await captureDesign(page, 'reader-access-ended');
    expect(await page.evaluate(() => location.hash)).toBe('');
    // The seed is in no request, and the reader stored nothing in the browser.
    expect(requests.filter((r) => r.url.includes(seed) || (r.body ?? '').includes(seed))).toEqual(
      [],
    );
    expect(
      await page.evaluate(async () => ({
        local: localStorage.length,
        session: sessionStorage.length,
        databases: (await indexedDB.databases()).length,
        cookie: document.cookie,
      })),
    ).toEqual({ local: 0, session: 0, databases: 0, cookie: '' });
    await context.clearCookies();
  } finally {
    await page.goto('about:blank');
    await server.close();
  }
});
