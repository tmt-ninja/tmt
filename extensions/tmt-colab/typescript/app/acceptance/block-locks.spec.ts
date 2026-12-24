import { execFile } from 'node:child_process';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { layoutShift, watchLayout } from '../test/layout-shift.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const frames = (page: Page) => page.getByTestId('block-lock');
const working = (page: Page) => page.locator('[data-testid="block-lock"]:not([data-updated])');

// #8722 on real binaries: an agent in its own pane locks and changes blocks; the page is open in a
// browser, at both widths and in both themes.
test('a person sees where an agent works, from the lock to the change', async ({
  browserName,
}, info) => {
  expect(browserName).toBe('chromium');
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner');
    const agent = await world.startAgent('gui-claude');
    const second = await world.startAgent('gui-codex');
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (env: NodeJS.ProcessEnv, ...args: string[]) => {
      const done = await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env });
      return JSON.parse(done.stdout);
    };
    /** The refusal's text; fails when the command succeeds. */
    const refused = (env: NodeJS.ProcessEnv, ...args: string[]) =>
      promisify(execFile)(world.binaries.colab, args, { env }).then(
        () => Promise.reject(new Error(`not refused: ${args.join(' ')}`)),
        (error: { stderr: string }) => error.stderr,
      );
    const claude = world.env(agent.pane);
    const codex = world.env(second.pane);

    const created = await colab(person, 'page', 'create', '--title', 'Document tabs', '--no-open');
    const id: string = created.pageId;
    const add = async (type: string, ...rest: string[]): Promise<string> =>
      (await colab(person, 'block', 'insert', id, '--type', type, ...rest)).blockIds[0];
    await add('heading', '--props', '{"level":2}', '--text', 'Several documents in tabs');
    const intro = await add(
      'paragraph',
      '--text',
      'A row of document tabs above the page. Open one with Cmd or Ctrl and a click on any link.',
    );
    const kept = await add(
      'list',
      '--text',
      'Tabs are kept in the address, so a reload keeps them',
    );
    const live = await add('list', '--text', 'Only the open tab stays connected');
    const todo = await add('todo', '--text', 'Measure how fast twenty tabs switch');
    const table = await add(
      'table',
      '--props',
      '{"columns":[{"id":"a","name":"Tabs"},{"id":"b","name":"Time"}]}',
    );
    await colab(
      person,
      'block',
      'table',
      id,
      table,
      'add-row',
      '--cell',
      'a=20',
      '--cell',
      'b=80 ms',
    );
    const mockup = await add(
      'mockup',
      '--props',
      JSON.stringify({ markup: '<p style="padding:24px">Tabs</p>', preset: '390' }),
    );
    const drawing = await owner.context.newPage();
    await drawing.setContent('<body style="background:#cfe3d6;font:40px sans-serif">Tabs, drawn');
    const file = join(world.workspace, 'tabs.png');
    await drawing.screenshot({ path: file, clip: { x: 0, y: 0, width: 600, height: 160 } });
    await drawing.close();
    const { attachment } = await colab(person, 'attachment', 'attach', id, file);
    const image = await add(
      'image',
      '--props',
      JSON.stringify({
        images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt: 'Tabs' }],
      }),
    );
    for (let n = 0; n < 12; n++) await add('paragraph', '--text', `Later note ${n}. `.repeat(20));

    const views: { page: Page; name: string }[] = [];
    for (const theme of ['light', 'dark'] as const)
      for (const [width, height] of [
        [1440, 900],
        [390, 844],
      ] as const) {
        const page = await owner.context.newPage();
        await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
        await page.emulateMedia({ colorScheme: theme });
        await page.setViewportSize({ width, height });
        await watchLayout(page);
        await page.goto(new URL(created.path, door.origin).href);
        await expect(page.locator(`[data-block-id="${todo}"]`)).toBeVisible();
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
        await expect(page.locator(`[data-block-id="${mockup}"] iframe`)).toBeAttached();
        await page.locator(`[data-block-id="${image}"]`).scrollIntoViewIfNeeded();
        await expect
          .poll(() =>
            page
              .locator(`[data-block-id="${image}"] img`)
              .evaluate((node) => (node as HTMLImageElement).naturalWidth),
          )
          .toBeGreaterThan(0);
        await page.evaluate(() => window.scrollTo(0, 0));
        await layoutShift(page);
        views.push({ page, name: `${width}-${theme}` });
      }
    const each = (step: (view: { page: Page; name: string }) => Promise<void>) =>
      Promise.all(views.map(step));
    const shot = (step: string) =>
      each(async ({ page, name }) => {
        await page.screenshot({ path: info.outputPath(`${step}-${name}.png`) });
      });
    const still = (phase: string) =>
      each(async ({ page, name }) => expect(await layoutShift(page), `${phase} ${name}`).toBe(0));

    // 5: without a lock the change is refused, and the message is the command to run.
    const change = ['block', 'text', id, kept, '--find', 'a reload keeps them'];
    const refusal = await refused(claude, ...change, '--replace', 'Back keeps them too');
    expect(refusal).toContain(`COLAB_LOCK_REQUIRED`);
    expect(refusal).toContain(`tmt colab block lock ${id} ${kept}`);
    await info.attach('refusal', { body: refusal, contentType: 'text/plain' });

    // 1: the lock is on the page before the change. Neighbours share a frame.
    expect(await colab(claude, 'block', 'lock', id, intro, kept, live)).toMatchObject({
      blocks: 3,
      places: 1,
      holder: 'gui-claude',
    });
    await each(async ({ page }) => {
      await expect(working(page)).toHaveCount(1);
      // The region in sight names the agent, so there is no label (#8818).
      await expect(page.locator('.block-lock-chip:visible')).toHaveCount(1);
      await expect(page.locator('.block-lock-chip:visible')).toContainText('gui-claude');
      await expect(page.locator('.block-lock-who')).toHaveCount(0);
    });
    await still('lock');
    await shot('1-locked');

    // A frame leaves the colours of the pictures in it alone.
    const pictures =
      (step: string) =>
      async ({ page, name }: { page: Page; name: string }) => {
        const shots: string[] = [];
        for (const picture of [
          `[data-block-id="${image}"] img`,
          `[data-block-id="${mockup}"] iframe`,
        ]) {
          // Only the part inside the block, without the 2px at its edge: a wide picture goes on behind
          // the edge, where a phone draws the frame's line.
          const clip = await page.locator(picture).evaluate((node) => {
            node.scrollIntoView({ block: 'center' });
            const own = node.getBoundingClientRect();
            const block = node.closest('[data-block-id]')!.getBoundingClientRect();
            const [x, y] = [Math.max(own.left, block.left), Math.max(own.top, block.top)];
            return {
              x,
              y,
              width: Math.min(own.right, block.right - 2) - x,
              height: Math.min(own.bottom, block.bottom) - y,
            };
          });
          expect(Math.min(clip.width, clip.height)).toBeGreaterThan(20);
          const path = info.outputPath(`${step}-picture-${shots.length}-${name}.png`);
          shots.push((await page.screenshot({ path, clip })).toString('base64'));
        }
        return shots;
      };
    const plain = await Promise.all(views.map(pictures('plain')));
    await each(({ page }) => page.evaluate(() => window.scrollTo(0, 0)));

    // Two agents at once; the second one cannot take the first one's blocks.
    expect(await refused(codex, 'block', 'lock', id, live)).toContain('COLAB_REGION_LOCKED');
    await colab(codex, 'block', 'lock', id, table, mockup, image);
    await each(({ page }) => expect(working(page)).toHaveCount(2));
    await still('second agent');
    await shot('2-two-agents');
    expect(await Promise.all(views.map(pictures('framed')))).toEqual(plain);
    await shot('2-pictures');
    await each(({ page }) => page.evaluate(() => window.scrollTo(0, 0)));
    await colab(codex, 'block', 'unlock', id);
    await each(({ page }) => expect(working(page)).toHaveCount(1));

    // 3: a click asks once; typing goes on.
    const { page: desk } = views[0]!;
    await desk.locator(`[data-block-id="${intro}"]`).click({ position: { x: 300, y: 12 } });
    const question = desk.getByRole('group', { name: 'gui-claude is changing this' });
    await expect(question).toBeVisible();
    await desk.screenshot({ path: info.outputPath('3-question-1440-light.png') });
    await desk.keyboard.type('Mine. ');
    await expect(desk.locator(`[data-block-id="${intro}"]`)).toContainText('Mine. ');
    await question.getByRole('button', { name: 'Wait until it is done' }).click();

    // 4: the change releases the lock, says what is new, and tells who waited.
    await each(async ({ page }) => void (await layoutShift(page)));
    const done = await colab(claude, ...change, '--replace', 'Back keeps them too');
    expect(done.lockRelease.confirmed).toBe(true);
    await each(async ({ page }) => {
      await expect(page.locator(`[data-block-id="${kept}"]`)).toContainText('Back keeps them too');
      await expect(frames(page).filter({ hasText: 'Updated just now · gui-claude' })).toBeVisible();
      await expect(working(page)).toHaveCount(0);
    });
    await shot('4-updated');
    await expect(
      desk.getByText('gui-claude is done with the blocks you waited for.'),
    ).toBeVisible();
    await each(({ page }) => expect(frames(page)).toHaveCount(0));
    await still('change and release');
  });
});

// Ten single commands, each with its own lock, as an agent sends them.
test('ten quick commands read as one calm change', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner');
    const agent = await world.startAgent('gui-claude');
    const colab = async (...args: string[]) =>
      JSON.parse(
        (
          await promisify(execFile)(world.binaries.colab, [...args, '--json'], {
            env: world.env(agent.pane),
          })
        ).stdout,
      );
    const created = await colab('page', 'create', '--title', 'Quick edits', '--no-open');
    const id: string = created.pageId;
    const blocks: string[] = [];
    for (let n = 0; n < 5; n++) {
      if (n) await colab('block', 'lock', id, blocks[n - 1]!);
      const more = n ? ['--after', blocks[n - 1]!] : [];
      const text = `Line ${n} old`;
      blocks.push(
        (await colab('block', 'insert', id, '--type', 'paragraph', '--text', text, ...more))
          .blockIds[0],
      );
    }
    const page = await owner.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(new URL(created.path, door.origin).href);
    await expect(page.locator(`[data-block-id="${blocks[4]}"]`)).toBeVisible();
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    await page.evaluate(() => {
      const seen: { at: number; state: string }[] = [];
      Object.assign(window, { seen });
      const note = () => {
        const state = [
          ...new Set(
            [...document.querySelectorAll<HTMLElement>('[data-testid="block-lock"]')].map((node) =>
              node.dataset.updated ? 'updated' : 'working',
            ),
          ),
        ].join(' ');
        if (state !== seen.at(-1)?.state) seen.push({ at: Math.round(performance.now()), state });
        requestAnimationFrame(note);
      };
      note();
    });
    for (let n = 0; n < 10; n++) {
      const block = blocks[n % 5]!;
      await colab('block', 'lock', id, block);
      await colab(
        'block',
        'text',
        id,
        block,
        '--find',
        n < 5 ? 'old' : 'new',
        '--replace',
        n < 5 ? 'new' : 'newer',
      );
    }
    await expect(frames(page).filter({ hasText: 'Updated just now' })).toBeVisible();
    await expect(frames(page)).toHaveCount(0);
    const seen = await page.evaluate(
      () => (window as unknown as { seen: { at: number; state: string }[] }).seen,
    );
    console.log(JSON.stringify(seen));
    // A first command that takes over a second shows its lock; from the first result on the mark says
    // "updated" until it goes, however long a later command takes.
    expect(['updated', 'working updated']).toContain(
      seen
        .map((row) => row.state)
        .join(' ')
        .trim(),
    );
  });
});

// Eight document tabs fill the bar (#7522): the names stay under it.
test("an agent's name never meets the document tabs", async ({ browserName }, info) => {
  expect(browserName).toBe('chromium');
  test.setTimeout(90_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner');
    const agent = await world.startAgent('gui-claude');
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (env: NodeJS.ProcessEnv, ...args: string[]) =>
      JSON.parse(
        (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env })).stdout,
      );
    const pages: { pageId: string; path: string }[] = [];
    for (let n = 1; n <= 8; n++)
      pages.push(
        await colab(person, 'page', 'create', '--title', `Plan ${n} for the tabs`, '--no-open'),
      );
    const id = pages[0]!.pageId;
    const blocks: string[] = [];
    for (let n = 0; n < 9; n++)
      blocks.push(
        (
          await colab(
            person,
            'block',
            'insert',
            id,
            '--type',
            'paragraph',
            '--text',
            `Note ${n}. `.repeat(140),
          )
        ).blockIds[0],
      );
    await colab(world.env(agent.pane), 'block', 'lock', id, blocks[4]!);
    const url = new URL(pages[0]!.path, door.origin);
    url.searchParams.set('tabs', ['-', ...pages.slice(1).map((page) => page.pageId)].join(','));
    const count = (page: Page) => page.locator('.colab-document-tabs:visible');
    const views: { page: Page; theme: string }[] = [];
    // One after the other: the pages share the stored theme.
    for (const theme of ['light', 'dark'] as const) {
      const page = await owner.context.newPage();
      await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
      await page.emulateMedia({ colorScheme: theme });
      await page.setViewportSize({ width: 1440, height: 800 });
      await page.goto(url.href);
      await expect(working(page)).toHaveCount(1);
      views.push({ page, theme });
    }
    await Promise.all(
      views.map(async ({ page, theme }) => {
        for (const width of [1440, 980, 390]) {
          await page.setViewportSize({ width, height: 800 });
          await expect(count(page)).toHaveCount(1);
          const block = page.locator(`[data-block-id="${blocks[4]}"]`);
          for (const [place, offset] of [
            ['rest', -9999],
            ['above', -500],
            ['inside', 100],
          ] as const) {
            // The column has its new width and the frame is on its block.
            const settled = () =>
              page.evaluate((id) => {
                const block = document.querySelector(`[data-block-id="${id}"]`)!;
                const [a, b] = [block, document.querySelector('.block-lock-frame')!].map((node) =>
                  node.getBoundingClientRect(),
                );
                return Math.abs(a!.top - b!.top) < 15 && Math.abs(a!.bottom - b!.bottom) < 15;
              }, blocks[4]!);
            await expect.poll(settled).toBe(true);
            await block.evaluate(
              (node, by) => window.scrollTo(0, scrollY + node.getBoundingClientRect().top + by),
              offset,
            );
            const name = page.locator('.block-lock-who:visible, .block-lock-chip:visible').first();
            // A phone names the agent only on the frame, and none is in sight at the top.
            if (width > 640 || place === 'inside') await expect(name).toBeInViewport({ ratio: 1 });
            // At 'above' the region's top is in sight, and the name is on its edge.
            if (width === 1440 && place !== 'above')
              await expect
                .poll(
                  async () => {
                    const frame = (await working(page).boundingBox())!;
                    return (await name.boundingBox())!.x - frame.x - frame.width;
                  },
                  { message: `beside the column, ${place} ${theme}` },
                )
                .toBeGreaterThan(0);
            // Every name in sight at once: a phone's label can go while the page scrolls.
            await expect
              .poll(
                () =>
                  page.evaluate(() => {
                    const boxes = (selector: string) =>
                      [...document.querySelectorAll(selector)]
                        .map((node) => node.getBoundingClientRect())
                        .filter(({ width }) => width > 0);
                    const [strip] = boxes('.colab-document-tabs');
                    return boxes('.block-lock-who, .block-lock-chip').every(
                      ({ top, bottom }) => bottom <= 0 || top > strip!.bottom,
                    );
                  }),
                { message: `under the tabs, ${place} ${width} ${theme}` },
              )
              .toBe(true);
            await page.screenshot({
              path: info.outputPath(`5-tabs-${place}-${width}-${theme}.png`),
            });
          }
        }
      }),
    );
  });
});
