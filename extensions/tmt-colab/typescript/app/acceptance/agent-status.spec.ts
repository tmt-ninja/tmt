import { pageAction } from '../test/page-actions.js';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createHash } from 'node:crypto';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { createPage, openPage, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

test('document tabs share recent presence and Recheck sees agent changes', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'switcher');
    const article = createPage(
      world,
      'Article',
      '<meta name="tmt-ds" content="tmt-gui"><h1>Article body</h1>',
    );
    const notes = JSON.parse(
      run(world, world.binaries.colab, [
        'page',
        'create',
        '--title',
        'Notes',
        '--structured',
        '--no-open',
        '--json',
      ]),
    ) as { pageId: string };
    run(world, world.binaries.colab, [
      'block',
      'insert',
      notes.pageId,
      '--type',
      'paragraph',
      '--text',
      'Notes body',
      '--json',
    ]);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    const url = new URL(article.path, door.origin);
    url.searchParams.set('tabs', `-,${notes.pageId}`);
    const reads: number[] = [];
    page.on('request', (request) => {
      if (
        new URL(request.url()).pathname.endsWith('/append') &&
        request.postDataJSON()?.operation === 'agents.list'
      )
        reads.push(performance.now());
    });
    await page.goto(url.href);
    const heading = page
      .frameLocator('.frame-host iframe')
      .getByRole('heading', { name: 'Article body' });
    await expect(heading).toBeVisible();
    await expect.poll(() => reads.length).toBe(1);
    for (let i = 0; i < 3; i++) {
      await page.locator(`[data-document-tab="${notes.pageId}"]`).click();
      await expect(page.getByText('Notes body', { exact: true })).toBeVisible();
      await page.locator(`[data-document-tab="${article.pageId}"]`).click();
      await expect(heading).toBeVisible();
    }
    // Allow a new read for each complete freshness interval on a slower runner.
    expect(reads.length).toBeLessThanOrEqual(
      1 + Math.floor((performance.now() - reads[0]!) / 3000),
    );

    const agent = await world.startAgent('tab-agent');
    await (await pageAction(page, 'Agents')).click();
    const panel = page.locator('.tmt-ui-drawer[data-panel=agents]');
    const row = panel.locator('.agent-status-list li').filter({ hasText: agent.id });
    await expect(row).toHaveAttribute('data-presence', 'active');
    world.tmux(['kill-pane', '-t', agent.pane]);
    await panel.getByRole('button', { name: 'Recheck status' }).click();
    await expect(row).toHaveAttribute('data-presence', 'offline');
  });
});

test('the served Agents view reads the admitted directory without sending or reopening', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world);
    const agent = await world.startAgent('status-agent');
    const created = createPage(
      world,
      'Admitted agent status',
      '<h1>Admitted agent status</h1>',
      agent.pane,
    );
    const browser = await pairBrowser(world, 'status-viewer');
    const operations: string[] = [];
    browser.context.on('request', (request) => {
      if (
        request.method() !== 'POST' ||
        !new URL(request.url()).pathname.endsWith('/append') ||
        !request.headers()['content-type']?.includes('application/json')
      )
        return;
      // Retain only the public operation name, never credentials or signed payloads.
      const body = request.postDataJSON() as { operation?: string };
      if (typeof body.operation === 'string') operations.push(body.operation);
    });
    const page = await openPage(door, browser, created);
    const content = page
      .frameLocator('iframe')
      .getByRole('heading', { name: 'Admitted agent status' });
    await expect(content).toBeVisible();
    const response = await browser.context.request.get(page.url());
    expect(response.status()).toBe(200);
    const policy = response.headers()['content-security-policy'];
    expect(policy).toContain("script-src 'self'; style-src 'self'");
    expect(policy).not.toContain('unsafe-inline');
    expect(policy).not.toContain('unsafe-eval');
    const manifestPath = process.env.COLAB_STATUS_ASSET_MANIFEST;
    // The ordinary suite checks its current build; specialized frozen runs may
    // supply an independently retained manifest for relocated embedded binaries.
    const dist = fileURLToPath(new URL('../dist/', import.meta.url));
    const manifest: { distAssets: { path: string; sha256: string }[] } = manifestPath
      ? JSON.parse(fs.readFileSync(manifestPath, 'utf8'))
      : {
          distAssets: fs
            .readdirSync(dist, { recursive: true, withFileTypes: true })
            .filter((entry) => entry.isFile())
            .map((entry) => {
              const file = path.join(entry.parentPath, entry.name);
              return {
                path: path.relative(dist, file),
                sha256: createHash('sha256').update(fs.readFileSync(file)).digest('hex'),
              };
            }),
        };
    const paths = manifest.distAssets.map((asset) => asset.path);
    expect(new Set(paths).size).toBe(paths.length);
    expect(paths).toEqual(
      expect.arrayContaining([
        'index.html',
        'renderer.html',
        'reader.html',
        'THIRD-PARTY-NOTICES.txt',
        'assets/colab-module.js',
        'assets/colab-runtime.css',
        expect.stringMatching(/^assets\/colab-runtime-base-[0-9a-f]{16}\.js$/),
      ]),
    );
    const mount = new URL(`${door.mounts}colab/`);
    for (const asset of manifest.distAssets) {
      const served = await browser.context.request.get(new URL(asset.path, mount).href);
      expect(served.status(), asset.path).toBe(200);
      let bytes = await served.body();
      if (asset.path === 'index.html') {
        // Undo the two native entry rewrites before comparing with the packaged template.
        const marker = `<meta name="tmt-colab-mount" content="${mount.pathname}">`;
        const html = bytes.toString('utf8');
        expect(html.split(marker), asset.path).toHaveLength(2);
        const digests = [
          ...new Set([...html.matchAll(/"\.\/assets\/([a-f0-9]{64})\//g)].map((match) => match[1])),
        ];
        expect(digests, asset.path).toHaveLength(1);
        bytes = Buffer.from(
          html.replace(marker, '').replaceAll(`"./assets/${digests[0]}/`, '"./assets/'),
        );
      }
      expect(createHash('sha256').update(bytes).digest('hex'), asset.path).toBe(asset.sha256);
    }
    const opened = operations.filter((value) => value === 'session.open').length;
    await (await pageAction(page, 'Agents')).click();
    const panel = page.locator('.tmt-ui-drawer[data-panel=agents]');
    const row = panel.locator('.agent-status-list li').filter({ hasText: agent.id });
    await expect(row).toContainText(agent.name);
    await expect(row).toHaveAttribute('data-presence', /^(active|offline|unknown)$/);
    await expect(panel.getByText('Read', { exact: true })).toHaveCount(2);
    await panel.getByRole('button', { name: 'Recheck status' }).click();
    await expect(panel.getByRole('button', { name: 'Recheck status' })).toBeEnabled();
    await expect(row).toBeVisible();
    const captures = process.env.COLAB_STATUS_NATIVE_CAPTURE_DIR;
    if (captures) {
      fs.mkdirSync(captures, { recursive: true });
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 844 });
        for (const theme of ['light', 'dark']) {
          await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
          await page.screenshot({ path: `${captures}/${width}-${theme}-ready.png` });
        }
      }
    }
    // Deliberately refuse just the Colab context GET. This is a labelled injected
    // read failure, not evidence about Ben's existing tab or #1822's root cause.
    await page.route('**/api/session', (route) =>
      route.fulfill({ status: 403, contentType: 'application/json', body: '{}' }),
    );
    await panel.getByRole('button', { name: 'Recheck status' }).click();
    await expect(panel.locator('.agent-status-list li')).toHaveCount(0);
    await expect(panel.getByText('No successful directory read yet.')).toBeVisible();
    await expect(panel.getByText('Read unavailable', { exact: true })).toHaveCount(2);
    await expect(content).toBeVisible();
    await page.unroute('**/api/session');
    await panel.getByRole('button', { name: 'Recheck status' }).click();
    await expect(row).toBeVisible();
    expect(operations.filter((value) => value === 'session.open')).toHaveLength(opened);
    expect(agent.received()).toHaveLength(0);
    expect(world.coreCalls().filter((value) => value.operation === 'dispatch.create')).toHaveLength(
      0,
    );
  });
});
