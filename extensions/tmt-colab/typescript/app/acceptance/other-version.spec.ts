import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { expectLive, freePort, run } from './harness/ask.js';
import { publishedProgram } from './harness/published.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

// Colab's page and Remote's shell come from two packages, and a machine can have either one older.
// A page that gave the shell a word it did not know opened no page at all (#9299).
for (const older of ['tmt-remote', 'tmt-colab'] as const)
  test(`pages open, take an edit and show their agent at work with the published ${older} beside this build`, async () => {
    test.setTimeout(180_000);
    const program = await publishedProgram(older, test.info().outputPath('published'));
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const agent = await world.startAgent('works', { driver: 'codex', gated: true });
        const text = 'The body of a page of blocks';
        // The published Colab CLI still groups both kinds of creation under page.
        const create = (title: string, html?: string) =>
          JSON.parse(
            run(
              world,
              world.binaries.colab,
              [
                ...(older === 'tmt-colab' ? ['page'] : []),
                'create',
                '--title',
                title,
                ...(html === undefined
                  ? []
                  : [
                      '--html',
                      '--reason',
                      'Exercise the HTML source path',
                      '--layout',
                      'column',
                      '--file',
                      '-',
                    ]),
                '--no-open',
                '--json',
              ],
              html,
              agent.pane,
            ),
          ) as { pageId: string; path: string };
        world.linkExtensions();
        const blocks = create('Blocks');
        run(world, world.binaries.colab, [
          'block',
          'insert',
          blocks.pageId,
          '--type',
          'paragraph',
          '--text',
          text,
          '--json',
        ]);
        const html = create('Written', '<h1>An HTML page</h1>');
        // The agent takes a request and stays on it.
        run(world, world.binaries.tmt, ['talk', 'works', 'Take your time', '--detach']);
        await expect.poll(() => agent.received().length).toBe(1);

        const browser = await pairBrowser(world, 'person', { talk: true });
        const page = await browser.context.newPage();
        const errors: string[] = [];
        page.on('pageerror', (error) => errors.push(error.message));
        const url = new URL(blocks.path, door.origin);
        url.searchParams.set('tabs', `-,${html.pageId}`);
        await page.goto(url.href);
        const pill = page.locator('.tmt-ui-shell-open');
        const opened = {
          [blocks.pageId]: page.getByText(text, { exact: true }),
          [html.pageId]: page
            .frameLocator('.frame-host iframe')
            .getByRole('heading', { name: 'An HTML page' }),
        };
        for (const id of [blocks.pageId, html.pageId, blocks.pageId, html.pageId]) {
          await page.locator(`[data-document-tab="${id}"]`).click();
          await expect(opened[id]!).toBeVisible();
          await expectLive(page);
          await expect(pill).toHaveAccessibleName(/works is working/);
          await expect(pill.locator('.tmt-ui-busy-mark')).toBeVisible();
        }
        // What a person types is stored, and is there when the page is opened again.
        await page.locator(`[data-document-tab="${blocks.pageId}"]`).click();
        await opened[blocks.pageId]!.click();
        await page.keyboard.press(textEnd);
        await page.keyboard.type(' and more');
        const stored = () =>
          run(world, world.binaries.colab, ['block', 'ls', blocks.pageId, '--json']);
        await expect.poll(stored).toContain(`${text} and more`);
        await page.reload();
        await expect(page.getByText(`${text} and more`, { exact: true })).toBeVisible();
        await expectLive(page);
        expect(errors).toEqual([]);
      },
      undefined,
      older === 'tmt-remote' ? { remote: program } : { colab: program },
    );
  });
