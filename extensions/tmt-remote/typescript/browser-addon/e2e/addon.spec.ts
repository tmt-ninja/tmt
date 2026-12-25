import { expect, test, chromium } from '@playwright/test';
import { accessJournal } from './journal.js';
import { CAPTURE_KEY, INTENT_KEY } from '../src/journal.js';
import type { BrowserContext, Page } from '@playwright/test';
import { mkdtemp, rm, readFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { resolve, join } from 'node:path';
import { createHash } from 'node:crypto';
import { createServer } from 'node:http';
let context: BrowserContext, popup: Page, source: Page, profile: string;
let server: ReturnType<typeof createServer>;
let extensionId: string, tabId: number;
async function extensionWorker() {
  return context.serviceWorkers()[0] ?? (await context.waitForEvent('serviceworker'));
}
test.beforeEach(async () => {
  profile = await mkdtemp(join(tmpdir(), 'tmt-addon-'));
  server = createServer((_request, response) => {
    response.setHeader('Content-Type', 'text/html; charset=utf-8');
    response.end(
      '<!doctype html><title>Fixture title</title><p id="selected">exact &lt;script&gt;\t\u202E\u200B bytes</p>',
    );
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('Fixture did not bind.');
  const url = `http://127.0.0.1:${address.port}/selection?literal=%0A`;
  context = await chromium.launchPersistentContext(profile, {
    channel: 'chromium',
    viewport: { width: 390, height: 600 },
    headless: true,
    args: [
      `--disable-extensions-except=${resolve('dist')}`,
      `--load-extension=${resolve('dist')}`,
      '--enable-unsafe-extension-debugging',
    ],
  });
  const worker = await extensionWorker();
  extensionId = new URL(worker.url()).host;
  source = context.pages()[0] ?? (await context.newPage());
  await source.goto(url);
  await source.evaluate(() => {
    const range = document.createRange();
    range.selectNodeContents(document.getElementById('selected')!);
    window.getSelection()!.removeAllRanges();
    window.getSelection()!.addRange(range);
  });
  popup = await context.newPage();
  await popup.goto(`chrome-extension://${extensionId}/popup.html`);
  tabId = await popup.evaluate(
    async (url) => (await chrome.tabs.query({})).find((tab) => tab.url === url)?.id ?? -1,
    url,
  );
  // Only the fixture page and our extension page exist; the fixture URL is hidden before activeTab.
  if (tabId === -1)
    tabId = await popup.evaluate(
      async () =>
        (await chrome.tabs.query({})).filter((tab) => tab.id !== undefined && !tab.url)[0]?.id ??
        -1,
    );
});
test.afterEach(async () => {
  try {
    const browser = context?.browser();
    await context?.close();
    expect(browser?.isConnected()).toBe(false);
  } finally {
    await new Promise<void>((resolve, reject) =>
      server?.close((error) => (error ? reject(error) : resolve())),
    );
    expect(server.listening).toBe(false);
    await rm(profile, { recursive: true, force: true });
  }
});
async function grantThroughBrowserAction(): Promise<void> {
  await source.bringToFront();
  const browserSession = await context.browser()!.newBrowserCDPSession();
  const { targetInfos } = await browserSession.send('Target.getTargets', {
    filter: [{ type: 'tab', exclude: false }],
  });
  const target = targetInfos.find((info) => info.url === source.url());
  if (!target) throw new Error(`No tab target for fixture: ${JSON.stringify(targetInfos)}`);
  await browserSession.send('Extensions.triggerAction', {
    id: extensionId,
    targetId: target.targetId,
  });
  await browserSession.detach();
}
test('packaged permissions and no-gesture/page-message paths cannot capture or send', async () => {
  const manifest = JSON.parse(await readFile('dist/manifest.json', 'utf8'));
  expect(manifest.icons).toEqual({
    16: 'icons/icon-16.png',
    32: 'icons/icon-32.png',
    48: 'icons/icon-48.png',
    128: 'icons/icon-128.png',
  });
  expect(manifest.action.default_icon).toEqual({
    16: 'icons/icon-16.png',
    24: 'icons/icon-24.png',
    32: 'icons/icon-32.png',
  });
  const worker = await extensionWorker();
  expect(await worker.evaluate(() => chrome.runtime.getManifest())).toMatchObject({
    icons: manifest.icons,
    action: { default_icon: manifest.action.default_icon },
  });
  const provenance = JSON.parse(await readFile('dist/icons/source.json', 'utf8'));
  expect(provenance).toEqual(
    await Promise.all(
      (
        [
          ['addon-icon-16', [16]],
          ['addon-icon-small', [24, 32]],
          ['addon-icon', [48, 128]],
        ] as const
      ).map(async ([name, sizes]) => {
        const source = `design/browser-ui/generated/${name}.svg`;
        const svg = await readFile(new URL(`../../../../../${source}`, import.meta.url));
        return { source, sizes, sha256: createHash('sha256').update(svg).digest('hex') };
      }),
    ),
  );
  const sizes = [16, 24, 32, 48, 128];
  const paths = sizes.map((size) => `icons/icon-${size}.png`);
  for (const path of paths) {
    const png = await readFile(join('dist', path));
    expect(png.subarray(0, 8)).toEqual(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]));
  }
  const decoded = await popup.evaluate(
    async (paths) =>
      Promise.all(
        paths.map(async (path) => {
          const image = new Image();
          image.src = chrome.runtime.getURL(path);
          await image.decode();
          return { path, width: image.naturalWidth, height: image.naturalHeight };
        }),
      ),
    paths,
  );
  expect(decoded).toEqual(
    sizes.map((size) => ({ path: `icons/icon-${size}.png`, width: size, height: size })),
  );
  expect(manifest.permissions).toEqual(['activeTab', 'scripting', 'contextMenus']);
  for (const key of [
    'host_permissions',
    'optional_host_permissions',
    'externally_connectable',
    'content_scripts',
  ])
    expect(manifest[key]).toBeUndefined();
  expect(manifest.content_security_policy.extension_pages).toContain("connect-src 'none'");
  await expect(popup.locator('#send')).toBeDisabled();
  await source.evaluate(() =>
    window.postMessage({ type: 'tmt-send', message: 'page request' }, '*'),
  );
  await popup.evaluate(() => {
    document.getElementById('capture')!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    (document.getElementById('composer') as HTMLFormElement).requestSubmit();
    document.getElementById('send')!.click();
  });
  await expect(popup.locator('#preview')).toHaveText('Capture a selection to begin.');
  const denied = await popup.evaluate(async (tabId) => {
    try {
      await chrome.scripting.executeScript({ target: { tabId }, func: () => 'denied' });
      return 'allowed';
    } catch {
      return 'denied';
    }
  }, tabId);
  expect(tabId).toBeGreaterThan(0);
  expect(denied).toBe('denied');
  await grantThroughBrowserAction();
  const capture = await popup.evaluate(
    async (tabId) =>
      chrome.scripting.executeScript({
        target: { tabId },
        func: () => window.getSelection()?.toString(),
      }),
    tabId,
  );
  expect(capture[0].result).toContain('exact <script>');
});
test('explicit capture, exact preview/send, restart recovery and inert reply', async () => {
  await grantThroughBrowserAction();
  await popup.locator('#capture').click();
  await expect(popup.locator('#preview')).toContainText('exact <script>');
  await popup.locator('#note').fill('note\u202E');
  const exact = await popup.locator('#preview').textContent();
  await popup.evaluate(() => {
    (document.getElementById('composer') as HTMLFormElement).requestSubmit();
    document.getElementById('send')!.click();
  });
  await expect(popup.locator('#status')).toHaveText('Review the exact message, then Send.');
  await expect(popup.locator('#send')).toBeEnabled();
  await expect(popup.locator('#escaped')).toContainText('\\u{202E}');
  await expect(popup.locator('#escaped')).toContainText('\\u{200B}');
  await popup.locator('#send').click();
  await expect(popup.locator('#status')).toContainText('Held');
  await expect(popup.locator('#agent')).toBeDisabled();
  const workerSession = await context.newCDPSession(source);
  await workerSession.send('ServiceWorker.enable');
  const stopped = new Promise<void>((resolve, reject) => {
    const deadline = setTimeout(() => reject(new Error('Extension worker did not stop.')), 5000);
    workerSession.on('ServiceWorker.workerVersionUpdated', ({ versions }) => {
      if (
        versions.some(
          (version) =>
            version.scriptURL === `chrome-extension://${extensionId}/background.js` &&
            version.runningStatus === 'stopped',
        )
      ) {
        clearTimeout(deadline);
        resolve();
      }
    });
  });
  await workerSession.send('ServiceWorker.stopAllWorkers');
  await stopped;
  await workerSession.detach();
  await popup.reload();
  await expect(popup.locator('#preview')).toHaveText(exact!);
  await expect(popup.locator('#status')).toContainText('Uncertain');
  await popup.locator('#recover').click();
  await expect(popup.locator('#status')).toHaveText('Replied');
  await expect(popup.locator('#reply')).toHaveText(
    '<demo reply> Selection received. Nothing was sent to TMT.',
  );
  expect(await popup.locator('#reply').locator('*').count()).toBe(0);
  await popup.screenshot({ path: test.info().outputPath('reply.png'), fullPage: true });
});
test('uncertain recovery, empty reply and unavailable result stay distinct', async () => {
  await grantThroughBrowserAction();
  await popup.locator('#capture').click();
  await popup.locator('#agent').selectOption('demo-uncertain');
  await popup.locator('#send').click();
  await expect(popup.locator('#status')).toContainText('Uncertain');
  await popup.locator('#recover').click();
  await expect(popup.locator('#reply')).toHaveText('(Empty reply)');
  popup.once('dialog', (dialog) => dialog.accept());
  await popup.locator('#reset').click();
  await source.bringToFront();
  await popup.locator('#capture').click();
  await popup.locator('#agent').selectOption('demo-unavailable');
  await popup.locator('#send').click();
  await popup.locator('#recover').click();
  await expect(popup.locator('#status')).toContainText('Result unavailable');
  await expect(popup.locator('#retry')).toBeHidden();
});

test('restored credentialed menu capture never enters preview or frozen intent', async () => {
  // The initial popup must not consume the fixture while its asynchronous start is pending.
  await popup.close();
  const worker = await extensionWorker();
  const capture = {
    selection: 'secret selection',
    title: 'title',
    url: 'https://user:password@example.test/',
  };
  // Exercise a genuinely new database after the only popup consumer has closed.
  await accessJournal(worker, { kind: 'reset' });
  await accessJournal(worker, { kind: 'put', key: CAPTURE_KEY, value: capture });
  const stored = await accessJournal(worker, { kind: 'get', key: CAPTURE_KEY });
  expect(stored).toEqual(capture);
  popup = await context.newPage();
  await popup.goto(`chrome-extension://${extensionId}/popup.html`);
  await expect(popup.locator('#status')).toContainText('unavailable');
  await expect(popup.locator('#preview')).toHaveText('Capture a selection to begin.');
  await expect(popup.locator('#send')).toBeDisabled();
  expect(await accessJournal(popup, { kind: 'get', key: INTENT_KEY })).toBeUndefined();
});

test('startup restoration settles before capture becomes actionable', async () => {
  await popup.close();
  popup = await context.newPage();
  await popup.addInitScript(() => {
    const held = new WeakSet<IDBTransaction>();
    const get = IDBObjectStore.prototype.get;
    IDBObjectStore.prototype.get = function (key) {
      if (key === 'capture') held.add(this.transaction);
      return get.call(this, key);
    };
    const complete = Object.getOwnPropertyDescriptor(IDBTransaction.prototype, 'oncomplete')!;
    Object.defineProperty(IDBTransaction.prototype, 'oncomplete', {
      ...complete,
      set(listener) {
        complete.set!.call(this, function (this: IDBTransaction, event: Event) {
          if (held.has(this)) {
            (window as unknown as { releaseCaptureRead: () => void }).releaseCaptureRead = () =>
              listener.call(this, event);
          } else listener.call(this, event);
        });
      },
    });
  });
  await popup.goto(`chrome-extension://${extensionId}/popup.html`);
  await expect
    .poll(() =>
      popup.evaluate(
        () => typeof (window as unknown as { releaseCaptureRead?: unknown }).releaseCaptureRead,
      ),
    )
    .toBe('function');
  await expect(popup.locator('#capture')).toBeDisabled();
  await expect(popup.locator('#agent')).toBeDisabled();
  await expect(popup.locator('#note')).toBeDisabled();
  await expect(popup.locator('#send')).toBeDisabled();
  await popup.screenshot({ path: test.info().outputPath('startup-pending.png'), fullPage: true });
  await popup.evaluate(() =>
    (window as unknown as { releaseCaptureRead: () => void }).releaseCaptureRead(),
  );
  await expect(popup.locator('#capture')).toBeEnabled();
  await grantThroughBrowserAction();
  await popup.locator('#capture').click();
  await popup.locator('#note').fill('A retained note');
  await expect(popup.locator('#preview')).toContainText('exact <script>');
  await expect(popup.locator('#preview')).toContainText('A retained note');
  await expect(popup.locator('#send')).toBeEnabled();
  await popup.screenshot({ path: test.info().outputPath('startup-ready.png'), fullPage: true });
});

test('failed startup leaves capture and sending unavailable', async () => {
  await popup.close();
  popup = await context.newPage();
  await popup.addInitScript(() => {
    indexedDB.open = () => {
      throw new DOMException('Fixture storage denied', 'SecurityError');
    };
  });
  await popup.goto(`chrome-extension://${extensionId}/popup.html`);
  await expect(popup.locator('#status')).toContainText('unavailable');
  for (const selector of ['#capture', '#agent', '#note', '#send', '#recover'])
    await expect(popup.locator(selector)).toBeDisabled();
  await expect(popup.locator('#preview')).toHaveText('Capture a selection to begin.');
  await popup.screenshot({
    path: test.info().outputPath('startup-unavailable.png'),
    fullPage: true,
  });
});
