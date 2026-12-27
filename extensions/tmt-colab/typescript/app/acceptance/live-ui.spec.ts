import { expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { pairBrowser, startDoor } from './harness/browser.js';
import { annotationInput, freePort, openChat, pageAddress, run } from './harness/ask.js';
import { withWorld, disposeActiveWorlds } from './harness/with-world.js';
import { textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);

test('live UI updates in one private window and saves to the original service', async () => {
  const { startUI, compatible } = await import(
    pathToFileURL(path.resolve('../../scripts/live-ui.mjs')).href
  );
  const root = path.resolve(process.env.TMT_LIVE_UI_ROOT ?? '../../../..');
  expect(() => compatible(root, 'invalid')).toThrow('Unknown Colab release');
  expect(() => compatible(root, '0.1.0-alpha.999999999')).toThrow('does not match');
  // CI builds the isolated binaries from this checkout, without release tags.
  // A tagged fixture must pass the same check as the interactive command.
  const sourceVersion = readFileSync(
    path.join(root, 'go/internal/colabcmd/VERSION'),
    'utf8',
  ).trim();
  const verifyFixture = (checkout: string, running: string) => {
    if (running !== sourceVersion) return compatible(checkout, running);
    expect(checkout).toBe(root);
  };
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli('page', 'create', '--title', 'Island', '--no-open');
    cli('block', 'insert', created.pageId, '--type', 'heading', '--text', 'First heading');
    const id = cli('block', 'insert', created.pageId, '--type', 'paragraph', '--text', 'Sample')
      .blockIds[0];
    expect(cli('backup', path.join(world.root, 'safety')).pages).toBe(1);
    const { context } = await pairBrowser(world, 'live-ui-test');
    const source = path.join(root, 'extensions/tmt-colab/typescript/app/src');
    let changed = false;
    const ui = await startUI(
      root,
      [
        {
          name: 'probe-live-changes',
          enforce: 'pre',
          transform(code: string, file: string) {
            if (file === path.join(source, 'style.css'))
              return code + '\n:root{--live-example:' + (changed ? 'after' : 'before') + '}';
            if (file === path.join(source, 'page-outline.tsx'))
              return code.replaceAll(
                'aria-label={text.pageOutline}',
                changed ? 'aria-label="Edited outline"' : 'aria-label="Initial outline"',
              );
          },
        },
      ],
      verifyFixture,
    );
    const page = await context.newPage();
    try {
      const failedModules: string[] = [];
      page.on('requestfailed', (request) => {
        const path = new URL(request.url()).pathname;
        if (
          path.startsWith('/__colab_ui__/') &&
          request.failure()?.errorText !== 'net::ERR_ABORTED'
        )
          failedModules.push(path.split('/').at(-1)!);
      });
      await expect(ui.attach(page, 'https://example.invalid')).rejects.toThrow('loopback');
      const blocked = await fetch(
        new URL('/__colab_ui__/src/style.css', ui.server.resolvedUrls.local[0]),
        { signal: AbortSignal.timeout(5000) },
      );
      expect(blocked.status).toBe(404);
      await ui.attach(page, door.origin);
      const url = door.origin + pageAddress(created);
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.goto(url);
      const block = page.locator('[data-block-id="' + id + '"]');
      await expect(block).toHaveText('Sample', { timeout: 30000 });
      expect(await page.evaluate(() => getComputedStyle(document.body, '::after').content)).toBe(
        '"development UI"',
      );
      await expect(page.getByRole('navigation', { name: 'Initial outline' })).toBeVisible();
      const css = () =>
        page.evaluate(() =>
          getComputedStyle(document.documentElement).getPropertyValue('--live-example').trim(),
        );
      expect(await css()).toBe('before');
      const time = await page.evaluate(() => performance.timeOrigin);
      changed = true;
      for (const file of ['style.css', 'page-outline.tsx']) {
        const mods = ui.server.moduleGraph.getModulesByFile(path.join(source, file));
        expect(mods.size).toBeGreaterThan(0);
        for (const mod of mods) await ui.server.reloadModule(mod);
      }
      await expect.poll(css).toBe('after');
      await expect(page.getByRole('navigation', { name: 'Edited outline' })).toBeVisible();
      expect(await page.evaluate(() => performance.timeOrigin)).toBe(time);
      await block.click();
      await block.locator('[contenteditable=true]').press(textEnd);
      await page.keyboard.insertText(' saved');
      await page.keyboard.press('Escape');
      await expect
        .poll(() => cli('block', 'get', created.pageId, id).block.base)
        .toBe('Sample saved');
      await openChat(page);
      const input = await annotationInput(page.getByTestId('chat-panel'));
      await input.fill('A stored comment');
      await input.press('Enter');
      await expect(
        page.getByTestId('comment-entry').filter({ hasText: 'A stored comment' }),
      ).toBeVisible();
      const original = await context.newPage();
      await original.goto(url);
      const savedBlock = original.locator('[data-block-id="' + id + '"]');
      await expect(savedBlock.locator('[data-slot="text-block"]')).toHaveText('Sample saved');
      await openChat(original);
      await expect(
        original.getByTestId('comment-entry').filter({ hasText: 'A stored comment' }),
      ).toBeVisible();
      expect(
        await original.evaluate(() =>
          getComputedStyle(document.documentElement).getPropertyValue('--live-example'),
        ),
      ).toBe('');
      expect(failedModules).toEqual([]);
    } catch (error) {
      if (!page.isClosed())
        await page
          .screenshot({ path: test.info().outputPath('failure.png'), timeout: 4000 })
          .catch(() => {});
      throw error;
    } finally {
      await page.close().finally(() => ui.close());
    }
  });
});
