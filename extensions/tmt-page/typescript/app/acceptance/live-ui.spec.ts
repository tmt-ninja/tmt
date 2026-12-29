import { expect, test, type Page } from '@playwright/test';
import { randomUUID } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { pairBrowser, startDoor } from './harness/browser.js';
import { annotationInput, freePort, openChat, pageAddress, run } from './harness/ask.js';
import { withWorld, disposeActiveWorlds } from './harness/with-world.js';
import { plainPicture } from './harness/board-page.js';
import { textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);

test('live UI updates in one private window and saves to the original service', async () => {
  const { startUI, compatible } = await import(
    pathToFileURL(path.resolve('../../scripts/live-ui.mjs')).href
  );
  const root = path.resolve(process.env.TMT_LIVE_UI_ROOT ?? '../../../..');
  expect(() => compatible(root, 'invalid')).toThrow('Unknown Pages release');
  expect(() => compatible(root, '0.1.0-alpha.999999999')).toThrow('does not match');
  // CI builds the isolated binaries from this checkout, without release tags.
  // A tagged fixture must pass the same check as the interactive command.
  const sourceVersion = readFileSync(path.join(root, 'go/internal/pagecmd/VERSION'), 'utf8').trim();
  const verifyFixture = (checkout: string, running: string) => {
    if (running !== sourceVersion) return compatible(checkout, running);
    expect(checkout).toBe(root);
  };
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli('create', '--title', 'Island', '--no-open');
    cli('block', 'insert', created.pageId, '--type', 'heading', '--text', 'First heading');
    const id = cli('block', 'insert', created.pageId, '--type', 'paragraph', '--text', 'Sample')
      .blockIds[0];
    expect(cli('backup', path.join(world.root, 'safety')).pages).toBe(1);
    const { context } = await pairBrowser(world, 'live-ui-test');
    const source = path.join(root, 'extensions/tmt-page/typescript/app/src');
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

/** What decides how an element is drawn and how much room it takes. */
const drawn = `font-family font-size font-weight font-style line-height letter-spacing color
  background-color opacity text-align text-decoration-line white-space display position width height
  gap overflow-x overflow-y border-top-left-radius box-shadow`
  .split(/\s+/)
  .concat(
    ['top', 'right', 'bottom', 'left'].flatMap((side) => [
      `margin-${side}`,
      `padding-${side}`,
      `border-${side}-width`,
      `border-${side}-color`,
    ]),
  );
/** Every element of each block, by its place in it, with those values and its box in the block. */
const drawing = (page: Page) =>
  page.evaluate((drawn) => {
    const all: Record<string, Record<string, string>> = {};
    for (const block of document.querySelectorAll('[data-block-id]')) {
      const name = block.getAttribute('data-block-id');
      const from = block.getBoundingClientRect();
      [block, ...block.querySelectorAll('*')].forEach((node, at) => {
        const style = getComputedStyle(node);
        const box = node.getBoundingClientRect();
        all[`${name} ${at} ${node.localName}.${node.getAttribute('class') ?? ''}`] = {
          ...Object.fromEntries(drawn.map((key) => [key, style.getPropertyValue(key)])),
          box: [box.x - from.x, box.y - from.y, box.width, box.height].map(Math.round).join(' '),
        };
      });
    }
    return all;
  }, drawn);

test('the live window draws each kind of block as the built app does, and says why it cannot', async () => {
  const { startUI } = await import(pathToFileURL(path.resolve('../../scripts/live-ui.mjs')).href);
  const root = path.resolve(process.env.TMT_LIVE_UI_ROOT ?? '../../../..');
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const { pageId, ...made } = cli('create', '--title', 'Every block', '--no-open');
    const picture = path.join(world.root, 'picture.png');
    writeFileSync(picture, plainPicture(600, 300));
    const { attachment } = cli('attachment', 'attach', pageId, picture);
    type Kind = { type: string; example: { text?: string; props?: object } };
    const kinds: Kind[] = cli('block', 'types').types;
    const own: Record<string, object> = {
      image: { images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt: 'Picture' }] },
      'work-bundle': { page: pageId },
    };
    let after: string | undefined;
    const ops = [
      ...kinds.map(({ type, example }) => ({
        type,
        text: example.text,
        props: own[type] ?? example.props,
      })),
      { type: 'heading', text: 'A smaller heading', props: { level: 3 } },
    ].map((block) => {
      const id = randomUUID();
      const op = { op: 'insert', id, ...(after && { after }), ...block };
      after = id;
      return op;
    });
    const file = path.join(world.root, 'every-block.json');
    writeFileSync(file, JSON.stringify(ops));
    cli('block', 'batch', pageId, '--file', file);

    const { context } = await pairBrowser(world, 'live-ui-look');
    let refused = '';
    const ui = await startUI(
      root,
      [],
      () => {
        if (refused) throw Error(refused);
      },
      await freePort(),
    );
    try {
      const url = door.origin + pageAddress({ pageId, ...made });
      const built = await context.newPage();
      const live = await context.newPage();
      await ui.attach(live, door.origin);
      const shown = async (page: Page) => {
        await page.setViewportSize({ width: 1440, height: 900 });
        await page.goto(url);
        await expect(page.locator('[data-block-id]')).toHaveCount(ops.length, { timeout: 30_000 });
        let last = '';
        // Later parts (a mockup, a diagram, a picture) are in place once nothing changes any more.
        await expect
          .poll(
            async () => {
              const now = JSON.stringify(await drawing(page));
              const same = now === last;
              last = now;
              return same;
            },
            { timeout: 30_000, intervals: [1000] },
          )
          .toBe(true);
        return drawing(page);
      };
      const [asBuilt, asLive] = [await shown(built), await shown(live)];
      const label = (page: Page) =>
        page.evaluate(() => getComputedStyle(document.body, '::after').content);
      expect([await label(built), await label(live)]).toEqual(['none', '"development UI"']);
      if (process.env.COLAB_CAPTURE_DIR)
        for (const [name, page] of Object.entries({ built, live }))
          await page.screenshot({
            path: path.join(process.env.COLAB_CAPTURE_DIR, `live-ui-${name}-1440.png`),
          });
      // Every kind is on the page, each named by its own type.
      const different = ops.flatMap(({ id, type }) => {
        const names = (all: object) => Object.keys(all).filter((name) => name.startsWith(id));
        expect(names(asBuilt).length, type).toBeGreaterThan(0);
        expect(names(asLive), type).toEqual(names(asBuilt));
        return names(asBuilt).flatMap((name) =>
          Object.entries(asBuilt[name]!)
            .filter(([key, value]) => asLive[name]![key] !== value)
            .map(
              ([key, value]) =>
                `${type}${name.slice(id.length)} ${key}: built ${value}, window ${asLive[name]![key]}`,
            ),
        );
      });
      expect(different).toEqual([]);

      refused = 'Pages 0.1.0-alpha.1 does not match this checkout or its local tag is missing.';
      await live.reload();
      await expect(live.getByRole('alert').filter({ hasText: refused })).toContainText(
        'The Pages service still runs.',
      );
      await expect(live.getByText('could not start here')).toHaveCount(0);
      refused = '';
      await live.reload();
      await expect(live.locator('[data-block-id]')).toHaveCount(ops.length, { timeout: 30_000 });
    } finally {
      await ui.close();
    }
  });
});
