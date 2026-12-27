import { expect, test, type Page } from '@playwright/test';
import { workLanding } from '../test/home-list.js';
import { expectStableLayout, layoutShift, watchLayout } from '../test/layout-shift.js';
import { text } from '../src/strings.js';
import { chatAction, pageAction } from '../test/page-actions.js';
import { createPage, freePort, openPage, run } from './harness/ask.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { awaitCreation } from './harness/design-system.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const phone = { width: 390, height: 844 };
const desktop = { width: 1440, height: 900 };
const canvasTop = (page: Page) =>
  page.locator('.canvas').evaluate((node) => node.getBoundingClientRect().top);

for (const { width, height } of [desktop, phone])
  test(`a slow opening draws one kind of ring from its first frame at ${width} (#9336)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const owner = await pairBrowser(world, 'reader');
      const created = createPage(world, 'Review', '<p id="quote">First version</p>');
      const page = await owner.context.newPage();
      await page.setViewportSize({ width, height });
      await page.route('**/x/colab/**', async (route) => {
        await new Promise((resolve) => setTimeout(resolve, 250));
        await route.continue();
      });
      await page.addInitScript(() => {
        const rings = ((window as unknown as { rings: string[] }).rings = []) as string[];
        const look = () => {
          for (const mark of document.querySelectorAll<HTMLElement>(
            '.tmt-ui-shell-loading > .tmt-ui-busy-mark, .page-opening .tmt-ui-busy-mark',
          )) {
            if (!mark.checkVisibility({ visibilityProperty: true })) continue;
            const arc = getComputedStyle(mark.querySelector('svg')!).display !== 'none';
            const ring = `${arc ? 'arc' : 'steps'} ${Math.round(mark.getBoundingClientRect().width)}`;
            if (rings.at(-1) !== ring) rings.push(ring);
          }
          requestAnimationFrame(look);
        };
        requestAnimationFrame(look);
      });
      await page.goto(new URL(created.path, door.origin).href);
      // Every request waits, so the page itself takes long.
      await expect(page.frameLocator('iframe').locator('#quote')).toHaveText('First version', {
        timeout: 30_000,
      });
      const rings = await page.evaluate(() => (window as unknown as { rings: string[] }).rings);
      expect(rings).toEqual(['steps 44']);
    });
  });

test('late work status keeps the unassigned HTML page in place on a phone', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'reader');
    const created = createPage(world, 'Review', '<p id="quote">First version</p>');
    const page = await owner.context.newPage();
    await page.setViewportSize(phone);
    await watchLayout(page);
    for (const width of [390, 387, 417, 418]) {
      await page.setViewportSize({ width, height: phone.height });
      await page.goto(new URL(created.path, door.origin).href);
      await expect(page.frameLocator('iframe').locator('#quote')).toHaveText('First version');
      await expect(page.locator('.page-meta-state')).toHaveText('Discussing');
      await expectStableLayout(page, 'status at ' + width);
    }
  });
});

test('a structured page keeps the first block still through disconnect and recovery', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'writer');
    world.linkExtensions();
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli('page', 'create', '--title', 'Connection', '--structured', '--no-open');
    const id = cli('block', 'insert', created.pageId, '--type', 'paragraph', '--text', 'One two')
      .blockIds[0];
    const page = await owner.context.newPage();
    await page.setViewportSize(phone);
    await watchLayout(page);
    await page.goto(new URL(created.path, door.origin).href);
    const label = page.locator('.page-connection .status-label');
    const block = page.locator('[data-block-id="' + id + '"]');
    await expect(block).toHaveText('One two');
    await expect(label).toHaveText('Live');
    await expect(page.locator('.page-meta-state')).toBeVisible();
    await layoutShift(page);
    const top = await canvasTop(page);
    let navigations = 0;
    page.on('framenavigated', (frame) => {
      if (frame === page.mainFrame()) navigations++;
    });
    await restartColab(world, door, async () => {
      await expect(page.locator('.page-attention[data-attention="reconnecting"]')).toContainText(
        'what you type is kept',
        { timeout: 15000 },
      );
      await expectStableLayout(page, 'disconnect');
      expect(await canvasTop(page)).toBe(top);
      await block.click();
      const editor = block.locator('[contenteditable=true]');
      await editor.press(textEnd);
      await page.keyboard.type(' later');
      await expect(editor).toContainText('later');
      await editor.press('Home');
      await editor.press('ArrowRight');
      await editor.press('Enter');
      const toast = page.locator('[data-slot="block-toast"]');
      await expect(toast).toContainText('The page is reconnecting, so that change was not made.');
      const rail = await page.locator('.tmt-side-rail').boundingBox();
      await expect(toast).toBeInViewport({ ratio: 0.99 });
      expect(await toast.evaluate((node) => node.getBoundingClientRect().bottom)).toBeLessThan(
        rail!.y,
      );
    });
    await expect(label).toHaveText('Live', { timeout: 15000 });
    await expect
      .poll(() => cli('block', 'get', created.pageId, id).block.base)
      .toBe('One two later');
    await expectStableLayout(page, 'recovery');
    expect(await canvasTop(page)).toBe(top);
    expect(navigations).toBe(0);
  });
});

// On the real build: it writes the tokens' times in another unit than the dev server (#9128).
test('the side panel is seen on its way in and out', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'reader');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli('page', 'create', '--title', 'Panel', '--structured', '--no-open');
    cli('block', 'insert', created.pageId, '--type', 'paragraph', '--text', 'Some words');
    const page = await owner.context.newPage();
    await page.setViewportSize(desktop);
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await page.goto(new URL(created.path, door.origin).href);
    await expect(page.locator('[data-block-id]').first()).toHaveText('Some words');
    /** Presses Chat and notes how long the slide is to take, and in how many frames the panel stands
     * between out of sight and its place. */
    const press = async () => {
      const seen = await page.evaluateHandle(() => {
        const seen = { ended: false, duration: undefined as unknown, between: 0 };
        const lefts = new Set<number>();
        new MutationObserver((_, observer) => {
          observer.disconnect();
          const panel = [...document.querySelectorAll<HTMLElement>('.tmt-side-panel')].find(
            (node) => node.getAnimations().length > 0,
          );
          if (!panel) return;
          seen.duration = panel.getAnimations()[0]!.effect!.getTiming().duration;
          const place = panel.offsetLeft;
          const frame = () => {
            if (!document.querySelector('[data-side-panel-moving]')) {
              seen.ended = true;
              return;
            }
            const { left } = panel.getBoundingClientRect();
            if (left > place && left < innerWidth) lefts.add(left);
            seen.between = lefts.size;
            requestAnimationFrame(frame);
          };
          frame();
        }).observe(document, { subtree: true, attributeFilter: ['data-side-panel-moving'] });
        return seen;
      });
      await chatAction(page).click();
      await expect.poll(() => seen.evaluate(({ ended }) => ended)).toBe(true);
      return seen.jsonValue();
    };
    for (const way of ['in', 'out']) {
      const { duration, between } = await press();
      expect(duration, way).toBe(180);
      expect(between, way).toBeGreaterThan(1);
    }
    await expect(page.locator('.tmt-side-panel:not([hidden])')).toHaveCount(0);

    // Turned round while the page is busy, it goes back from where the screen shows it.
    const slides = await page.evaluateHandle(() => {
      const durations: number[] = [];
      const animate = Element.prototype.animate;
      Element.prototype.animate = function (frames, options) {
        if (this.matches('.tmt-side-panel'))
          durations.push((options as KeyframeAnimationOptions).duration as number);
        return animate.call(this, frames, options);
      };
      let presses = 0;
      const busy = () => {
        if (++presses !== 2) return;
        for (const until = performance.now() + 90; performance.now() < until;);
      };
      addEventListener('click', busy, true);
      addEventListener('keydown', busy, true);
      return durations;
    });
    const chat = (await chatAction(page).boundingBox())!;
    const pressChat = () => page.mouse.click(chat.x + chat.width / 2, chat.y + chat.height / 2);
    await pressChat();
    // On its way: the first frame starts it.
    await page.evaluate(() => new Promise(requestAnimationFrame));
    // Chat replaces the launcher as it opens. Escape can reverse it on any frame.
    await page.keyboard.press('Escape');
    await expect.poll(() => slides.evaluate((durations) => durations.length)).toBe(2);
    expect((await slides.jsonValue())[1]).toBeGreaterThan(60);
    await expect(page.locator('.tmt-side-panel:not([hidden])')).toHaveCount(0);
  });
});

test('typing at the end of a long paragraph stays above the phone toolbar', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'typing');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const doc = cli('page', 'create', '--title', 'Notes', '--structured', '--no-open');
    const start =
      'Alpha ' + Array.from({ length: 215 }, (_, n) => 'Section ' + (n + 1) + ' reads.').join(' ');
    const id = cli('block', 'insert', doc.pageId, '--type', 'paragraph', '--text', start)
      .blockIds[0];
    const page = await owner.context.newPage();
    await page.setViewportSize(phone);
    await page.goto(new URL(doc.path, door.origin).href);
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    const block = page.locator('[data-block-id="' + id + '"]');
    await block.click();
    await block.locator('[contenteditable=true]').press(textEnd);
    const added =
      ' The new paragraph is going to cover the meetings from this week. Follow up with the team on Friday. Confirm the changes to plans. End of the update.';
    for (let n = 0; n < added.length; n += 36) {
      await page.keyboard.type(added.slice(n, n + 36));
      await expect
        .poll(() =>
          page.locator('.tmt-side-rail').evaluate((rail) => {
            const caret = window.getSelection()!.getRangeAt(0).getBoundingClientRect();
            return (
              caret.height > 0 && caret.top > 0 && caret.bottom < rail.getBoundingClientRect().top
            );
          }),
        )
        .toBe(true);
    }
    await expect(block).toHaveText(start + added);
    await expect.poll(() => cli('block', 'get', doc.pageId, id).block.base).toBe(start + added);
  });
});

test('file removal shows the version and extension before confirmation', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'files');
    const doc = createPage(world, 'Attachments', '<p>Review</p>');
    const page = await openPage(door, owner, doc, (tab) => tab.setViewportSize(phone));
    await (await pageAction(page, 'Files')).click();
    const files = page.getByTestId('files-panel');
    const choice = page.waitForEvent('filechooser');
    await files.getByLabel(text.filesChoose, { exact: true }).click();
    const name = 'review' + 'DesktopMockup'.repeat(7) + 'v1.txt';
    await (
      await choice
    ).setFiles({ name, mimeType: 'text/plain', buffer: Buffer.from('Meeting notes') });
    await files.getByRole('button', { name: text.filesAdd, exact: true }).click();
    const row = files.getByTestId('file-row');
    await expect(row).toContainText(name);
    const remove = row.getByRole('button', { name: text.attachRemove, exact: true });
    await remove.click();
    const dialog = page.getByRole('dialog', { name: text.filesRemoveTitle(name), exact: true });
    await expect(dialog).toBeVisible();
    for (const size of [phone, desktop]) {
      await page.setViewportSize(size);
      expect(await dialog.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
      await expect(dialog.getByRole('heading')).toBeInViewport({ ratio: 0.99 });
    }
    await dialog.getByRole('button', { name: text.filesCancel, exact: true }).click();
    await expect(remove).toBeFocused();
    await expect(row).toContainText(name);
  });
});

test('Work overview and list reserve their headers during a held catalog read', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'catalog');
    const created = createPage(world, 'Release notes', '<p>Ready</p>');
    for (const path of ['/colab/', '/colab/work/list']) {
      const page = await owner.context.newPage();
      await page.setViewportSize(phone);
      await watchLayout(page);
      let resolve!: () => void;
      const promise = new Promise<void>((done) => {
        resolve = done;
      });
      let reads = 0;
      await page.route('**/x/colab/api/pages', async (route) => {
        if (route.request().method() === 'GET' && ++reads > 1) await promise;
        await route.continue();
      });
      const header = page.getByRole('heading', { name: 'Work', exact: true });
      const top = () => header.evaluate((node) => node.getBoundingClientRect().top);
      let before;
      try {
        await page.goto(door.origin + path, { waitUntil: 'domcontentloaded' });
        await expect(page.getByLabel('Loading pages')).toBeVisible();
        expect(reads).toBeGreaterThan(1);
        await expect(header).toBeVisible();
        await layoutShift(page);
        before = await top();
      } finally {
        resolve();
      }
      await expect(
        path.endsWith('list')
          ? page.locator('.page-list-table [data-page-id="' + created.pageId + '"]')
          : workLanding(page),
      ).toBeVisible();
      await expectStableLayout(page, path);
      expect(await top()).toBe(before);
      await page.close();
    }
  });
});

for (const viewport of [phone, desktop]) {
  test(
    'creating a design system keeps dialog and overview stable at ' + viewport.width,
    async () => {
      await withWorld(async (world) => {
        const door = await startDoor(world, await freePort());
        run(world, world.binaries.colab, [
          'page',
          'create',
          '--title',
          'Workspace',
          '--structured',
          '--no-open',
          '--json',
        ]);
        const owner = await pairBrowser(world, 'design');
        const page = await owner.context.newPage();
        await page.setViewportSize(viewport);
        await watchLayout(page);
        await page.goto(door.origin + '/design/');
        await expect(page.locator('.design-workspace')).toBeVisible();
        await page.locator('.tmt-ui-shell-open:visible').click();
        await page
          .locator('.tmt-ui-rail-current-menu')
          .getByRole('button', { name: 'New design system', exact: true })
          .click();
        const dialog = page.getByRole('dialog', { name: 'New design system', exact: true });
        await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Brio');
        await dialog.getByRole('textbox', { name: 'Tag prefix', exact: true }).fill('brio');
        await layoutShift(page);
        await dialog.getByRole('button', { name: 'Create', exact: true }).click();
        await awaitCreation(dialog, 24000);
        await expect(page).toHaveURL(/\/design\/systems\/[0-9a-f-]+$/);
        const frame = page.locator('.design-workspace iframe').first().contentFrame();
        const link = frame.getByRole('link', { name: 'Button', exact: true });
        await expect(link).toBeVisible();
        await expectStableLayout(page, 'creation');
        await link.click();
        await expect(
          frame
            .locator('[data-ds-example="button:secondary"]')
            .getByRole('button', { name: 'Draft', exact: true }),
        ).toBeVisible();
      });
    },
  );

  test('first open of thirty dual-theme previews at ' + viewport.width, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const owner = await pairBrowser(world, 'mockups');
      const created = JSON.parse(
        run(world, world.binaries.colab, [
          'page',
          'create',
          '--title',
          'Thirty mockups',
          '--structured',
          '--no-open',
          '--json',
        ]),
      );
      for (let n = 1; n <= 30; n++)
        run(world, world.binaries.colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'mockup',
          '--props',
          JSON.stringify({
            preset: n % 2 ? '390' : 'auto',
            theme: 'both',
            markup: `<main><h1>Mockup ${n}</h1><p>A stage with the system's parts.</p><tmt-ui-button>Action ${n}</tmt-ui-button></main>`,
          }),
          '--json',
        ]);
      const page = await owner.context.newPage();
      await page.setViewportSize(viewport);
      await watchLayout(page);
      await page.goto(new URL(created.path, door.origin).href);
      const slots = page.locator('.tmt-block-mockup-frame');
      await expect(slots).toHaveCount(60);
      await expect
        .poll(() =>
          slots.evaluateAll((nodes) => {
            const visible = nodes.filter((node) => {
              const box = node.closest('.tmt-block-mockup-viewport')!.getBoundingClientRect();
              return box.bottom > 0 && box.top < innerHeight;
            });
            return (
              visible.length >= 2 &&
              visible.every(
                (node) => !node.hasAttribute('aria-busy') && node.querySelector('iframe'),
              )
            );
          }),
        )
        .toBe(true);
      // The sandbox binds before its design-system elements have upgraded.
      // Include the two rendered buttons, not just the initial iframe boxes.
      for (const index of [0, 1]) {
        const preview = slots.nth(index).frameLocator('iframe');
        await expect(preview.getByRole('button', { name: 'Action 1', exact: true })).toBeVisible();
      }
      await expectStableLayout(page, 'first draw');
    });
  });
}
