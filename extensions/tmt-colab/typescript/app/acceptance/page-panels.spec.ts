import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { annotationInput, freePort, openChat, pageAddress, run } from './harness/ask.js';
import { withWorld, disposeActiveWorlds } from './harness/with-world.js';
import { textEnd } from './harness/structured-page.js';
import { pageAction } from '../test/page-actions.js';

test.afterEach(disposeActiveWorlds);

test('the outline moves independently of Chat and keeps drafts and the reading position', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli('page', 'create', '--title', 'Island', '--no-open');
    cli('block', 'insert', created.pageId, '--type', 'heading', '--text', 'First heading');
    const id = cli('block', 'insert', created.pageId, '--type', 'paragraph', '--text', 'Sample')
      .blockIds[0];
    for (const heading of [
      'Planning and scope',
      'Review notes',
      'Open questions',
      'Ready for review',
      'Follow-up work',
    ])
      cli('block', 'insert', created.pageId, '--type', 'heading', '--text', heading);
    const { context } = await pairBrowser(world, 'page-panels');
    const page = await context.newPage();
    const titleTop = () =>
      page.locator('.page-title-row').evaluate((node) => node.getBoundingClientRect().top);
    let desktopTop: number;
    const showTheme = async (colorScheme: 'light' | 'dark') => {
      await page.emulateMedia({ colorScheme });
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, colorScheme);
    };
    const url = door.origin + pageAddress(created);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(url);
    const block = page.locator('[data-block-id="' + id + '"]');
    await expect(block).toHaveText('Sample', { timeout: 30000 });
    await block.click();
    await block.locator('[contenteditable=true]').press(textEnd);
    await page.keyboard.insertText(' saved');
    await page.keyboard.press('Escape');
    await expect
      .poll(() => cli('block', 'get', created.pageId, id).block.base)
      .toBe('Sample saved');
    await test.step('Pin and unpin the tab, then open the outline independently', async () => {
      const header = page.locator('.page-title-row');
      for (const width of [390, 1440]) {
        await page.setViewportSize({ width, height: 900 });
        await expect(header).toBeVisible();
        if (width === 390) {
          const trigger = '.page-meta-tags .page-meta-add[data-slot="sheet-trigger"]';
          const add = page.locator('.page-mobile-title').locator(trigger);
          await expect(add).toBeVisible();
          // The phone picker replaces the desktop popover. Read both edges from the
          // same layout, once the phone's enabled trigger is in place.
          await expect(add).toBeEnabled();
          await expect
            .poll(() =>
              page.evaluate((selector) => {
                const title = document.querySelector('.page-mobile-title');
                const row = title?.querySelector('.page-title-row');
                const button = title?.querySelector(selector);
                if (!row?.getClientRects().length || !button?.getClientRects().length)
                  return Infinity;
                return button.getBoundingClientRect().left - row.getBoundingClientRect().left;
              }, trigger + ':enabled'),
            )
            .toBeCloseTo(0, 0);
        } else {
          desktopTop = await titleTop();
          const size = await page.evaluate(() => ({
            viewport: innerHeight,
            page: document.documentElement.scrollHeight,
            overflow: [
              ...document.querySelectorAll(
                '.page, .workspace, .canvas, .page-main, .tmt-ui-shell-main',
              ),
            ].flatMap((element) => {
              const { top, bottom } = element.getBoundingClientRect();
              return bottom > innerHeight + 1 ? [{ element: element.className, top, bottom }] : [];
            }),
          }));
          expect(size.page, JSON.stringify(size.overflow)).toBe(size.viewport);
        }
        await expect(page.getByTestId('chat-panel')).toBeHidden();
        for (const theme of ['dark', 'light'] as const) {
          await showTheme(theme);
          await page.screenshot({
            path: test.info().outputPath(`initial-${width}${theme === 'dark' ? '-dark' : ''}.png`),
            animations: 'disabled',
          });
        }
      }
      const keep = header.getByRole('button', { name: 'Pin tab' });
      await expect(keep).toHaveAttribute('aria-pressed', 'false');
      await keep.click();
      await expect(keep).toHaveAttribute('aria-pressed', 'true');
      await expect
        .poll(() =>
          keep.evaluate((node) => {
            const css = getComputedStyle(node);
            return css.color !== css.backgroundColor;
          }),
        )
        .toBe(true);
      await expect(header.getByRole('button', { name: 'Share' })).toBeVisible();
      await expect(page.locator('.tmt-side-rail [data-id]')).toHaveCount(1);
      await header.getByRole('button', { name: 'More', exact: true }).click();
      await expect(page.getByRole('menuitem', { name: /Comments/ })).toBeVisible();
      await page.screenshot({ path: test.info().outputPath('menu.png'), animations: 'disabled' });
      await page.keyboard.press('Escape');
      await (await pageAction(page, 'Export page')).click();
      const downloads = page.getByRole('region', { name: 'Export page' });
      await expect(downloads.getByRole('button', { name: 'Download page.html' })).toBeEnabled();
      await page.keyboard.press('Escape');
      await expect(downloads).toBeHidden();
      const standalone = page.locator('.tmt-side-rail .page-outline[data-inline-pinned]');
      await page.getByRole('button', { name: 'Open outline column' }).click();
      await expect(standalone).toBeVisible();
      expect(await titleTop(), 'outline').toBe(desktopTop);
      await expect(page.getByTestId('chat-panel')).toBeHidden();
      await page.screenshot({
        path: test.info().outputPath('outline-alone.png'),
        animations: 'disabled',
      });
      await standalone.getByRole('button', { name: 'Collapse outline column' }).click();
      await page.locator('.tmt-side-rail .page-outline-strip').hover();
      await expect(page.locator('.tmt-side-rail .page-outline-float')).toBeVisible();
      expect(await titleTop(), 'preview').toBe(desktopTop);
      await openChat(page);
      expect(await titleTop(), 'chat').toBe(desktopTop);
      const chatHeading = page.locator('.page-chat-heading');
      await expect(chatHeading.getByRole('button', { name: 'Pin tab' })).toHaveCount(0);
      await expect(keep).toHaveAttribute('aria-pressed', 'true');
      await keep.click();
      await expect(keep).toHaveAttribute('aria-pressed', 'false');
    });
    await test.step('Keep the same editor through an animated outline expansion and collapse', async () => {
      const chatHeading = page.locator('.page-chat-heading');
      const composer = await annotationInput(page.getByTestId('chat-panel'));
      await composer.fill('Keep this draft');
      expect(await titleTop(), 'draft').toBe(desktopTop);
      const originalField = await composer.elementHandle();
      const strip = page.locator('.page-outline-slot .page-outline-strip');
      await expect
        .poll(() =>
          strip.evaluate((node) => {
            const center = (el: Element) => {
              const box = el.getBoundingClientRect();
              return box.left + box.width / 2;
            };
            const rail = center(node.closest('.chat-outline-dock')!);
            return Math.max(
              ...Array.from(node.querySelectorAll('.page-outline-bar'), (bar) =>
                Math.abs(center(bar) - rail),
              ),
            );
          }),
        )
        .toBeLessThanOrEqual(1);
      await strip.hover();
      await expect(page.locator('.tmt-side-rail')).toBeHidden();
      const preview = page.locator('.chat-outline-dock .page-outline-float');
      await expect(preview).toBeVisible();
      expect(await titleTop(), 'preview in chat').toBe(desktopTop);
      await expect
        .poll(() => preview.evaluate((node) => node.clientHeight / innerHeight))
        .toBeGreaterThan(0.9);
      await preview.getByText('First heading').hover();
      await expect(preview).toBeVisible();
      const chatLeft = await chatHeading.evaluate((node) => node.getBoundingClientRect().left);
      const pinOutline = page.getByRole('button', { name: 'Open outline column', exact: true });
      await expect(pinOutline).toBeVisible();
      await page.screenshot({
        path: test.info().outputPath('hover.png'),
        animations: 'disabled',
      });
      const movement = await chatHeading.evaluateHandle((heading) => {
        const positions: number[] = [];
        const widths: number[] = [];
        const panel = heading.closest('.tmt-side-panel')!;
        const sample = () => {
          positions.push(heading.getBoundingClientRect().left);
          widths.push(panel.getBoundingClientRect().width);
        };
        sample();
        const observer = new ResizeObserver(sample);
        observer.observe(panel);
        return { positions, widths, observer };
      });
      await pinOutline.click();
      const dock = page.locator('.chat-outline-dock');
      await expect(dock.getByText('First heading')).toBeVisible();
      await expect
        .poll(() =>
          dock.evaluate((node) => {
            const outline = node.getBoundingClientRect();
            const panel = node.closest('.tmt-side-panel')!;
            const heading = panel.querySelector('.page-chat-heading')!.getBoundingClientRect();
            return (
              outline.width >= 210 &&
              outline.right <= heading.left + 1 &&
              Math.abs(heading.top - outline.top) < 2 &&
              outline.height >= panel.clientHeight - 2
            );
          }),
        )
        .toBe(true);
      await expect(dock.locator('.lucide-pin')).toHaveCount(0);
      await expect(strip).toHaveCount(0);
      const motion = await movement.evaluate(async ({ positions, widths, observer }) => {
        await Promise.all(
          document
            .getAnimations()
            .filter((a) => a instanceof CSSTransition && a.transitionProperty === 'width')
            .map((a) => a.finished),
        );
        await new Promise(requestAnimationFrame);
        observer.disconnect();
        return { positions, widths };
      });
      expect(Math.max(...motion.positions) - Math.min(...motion.positions)).toBeLessThanOrEqual(1);
      expect(new Set(motion.widths).size).toBeGreaterThan(2);
      expect(motion.widths.every((width, i) => !i || width >= motion.widths[i - 1]!)).toBe(true);
      await expect
        .poll(() =>
          chatHeading.evaluate(
            (node, left) => Math.abs(node.getBoundingClientRect().left - left),
            chatLeft,
          ),
        )
        .toBeLessThanOrEqual(1);
      await expect(composer).toHaveText('Keep this draft');
      expect(await titleTop(), 'docked').toBe(desktopTop);
      expect(await composer.evaluate((node, first) => node === first, originalField)).toBe(true);
      await page.screenshot({
        path: test.info().outputPath('docked.png'),
        animations: 'disabled',
      });
      await dock.getByRole('button', { name: 'Collapse outline column' }).click();
      await expect(strip).toBeVisible();
      await strip.hover();
      await expect(preview).toBeVisible();
      await chatHeading.hover();
      await expect(preview).toBeHidden();
      expect(await composer.evaluate((node, first) => node === first, originalField)).toBe(true);
      await composer.fill('');
      await page.emulateMedia({ reducedMotion: 'reduce' });
      for (const width of [1440, 1280, 1024, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const colorScheme of ['light', 'dark'] as const) {
          await showTheme(colorScheme);
          await expect(chatHeading).toBeVisible();
          if (width === 390) {
            await expect(page.locator('.tmt-ui-shell-bar')).toBeHidden();
            await expect(page.locator('.tmt-side-rail')).toBeHidden();
            await expect
              .poll(() =>
                chatHeading.evaluate((node) => {
                  const panel = node.closest('.tmt-side-panel')!;
                  return [
                    [48, 26],
                    [innerWidth - 32, innerHeight - 36],
                  ].every(([x, y]) => panel.contains(document.elementFromPoint(x!, y!)));
                }),
              )
              .toBe(true);
          }
          await page.screenshot({
            path: test.info().outputPath(width + '-' + colorScheme + '.png'),
            animations: 'disabled',
          });
        }
      }
      await page.locator('.page-chat-back').click();
      await expect(page.getByTestId('chat-panel')).toBeHidden();
      await expect
        .poll(() =>
          page
            .locator('.tmt-side-rail')
            .evaluate(
              (node) =>
                node.getBoundingClientRect().top > innerHeight * 0.7 &&
                document.documentElement.scrollWidth <= innerWidth,
            ),
        )
        .toBe(true);
      await page.screenshot({ path: test.info().outputPath('phone.png') });
    });
    await test.step('Reopen an inline reply and verify the saved discussion from another tab', async () => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await showTheme('light');
      expect(await titleTop(), 'back to desktop').toBe(desktopTop);
      await block.hover();
      await block.getByRole('button', { name: 'Comment on block', exact: true }).click();
      const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
      await annotation.getByRole('combobox', { name: 'Message' }).fill('A note on this paragraph');
      await annotation.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/ }).click();
      const marker = block.getByRole('button', { name: 'Open comment 1' });
      await expect(marker).toBeAttached();
      await page.keyboard.press('Escape');
      expect(await titleTop(), 'before inline').toBe(desktopTop);
      await marker.click();
      const inline = page.locator('.inline-discussion');
      await expect(inline.getByTestId('comment-entry')).toContainText('A note on this paragraph');
      const reply = await annotationInput(inline);
      await expect(reply).toBeFocused();
      await reply.fill('Reply draft');
      expect(await titleTop(), 'inline').toBe(desktopTop);
      await expect(marker).toHaveText('1');
      await expect(marker).toHaveAttribute('data-colab-selected', '');
      await marker.hover();
      await expect(marker).toHaveCSS('background-clip', 'content-box');
      expect(
        await marker.evaluate((node) => {
          const style = getComputedStyle(node);
          return style.color !== style.backgroundColor;
        }),
      ).toBe(true);
      await expect(inline.locator('.tmt-chat-composer-send')).toHaveCSS('border-top-width', '0px');
      const gap = await inline.evaluate(
        (node) =>
          node.querySelector('.comment-main')!.getBoundingClientRect().top -
          node.querySelector('.inline-discussion-actions')!.getBoundingClientRect().bottom,
      );
      expect(gap).toBeGreaterThanOrEqual(0);
      expect(gap).toBeLessThan(16);
      await page.screenshot({ path: test.info().outputPath('inline.png') });
      await reply.press('Escape');
      await expect(marker).toBeFocused();
      await expect(marker).not.toHaveAttribute('data-colab-selected', '');
      await marker.click();
      await expect(reply).toHaveText('Reply draft');
      await reply.press('Escape');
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
      await expect(savedBlock.locator('[data-structured-marker]')).toHaveText('1');
      await openChat(original);
      await expect(
        original.getByTestId('comment-entry').filter({ hasText: 'A stored comment' }),
      ).toBeVisible();
      await original.close();
    });
    await test.step('Hold the panel in place while the next page loads', async () => {
      const other = cli(
        'page',
        'create',
        '--title',
        'Slow opening · Outline and conversation review',
        '--no-open',
      );
      cli('block', 'insert', other.pageId, '--type', 'heading', '--text', 'Second outline');
      for (let i = 1; i <= 24; i++)
        cli(
          'block',
          'insert',
          other.pageId,
          '--type',
          'heading',
          '--text',
          `Section ${i} · Project decisions and open questions`,
        );
      const next = new URL(url);
      next.searchParams.set('tabs', `-,${other.pageId}`);
      await page.goto(next.href);
      const nextTab = page.locator(`[data-document-tab="${other.pageId}"]`);
      await expect(nextTab).toBeVisible({ timeout: 30000 });
      await expect(page.getByTestId('chat-panel')).toBeVisible();
      const heading = page.locator('.page-chat-heading:visible');
      const left = async () => {
        await expect(heading).toHaveCount(1);
        return heading.evaluate((node) => node.getBoundingClientRect().left);
      };
      const before = await left();
      let release!: () => void;
      const gate = new Promise<void>((resolve) => {
        release = resolve;
      });
      const reads = /\/api\/(pages|session)$/;
      await page.route(reads, async (route) => {
        await gate;
        await route.fallback();
      });
      try {
        await nextTab.click();
        const loading = page.locator('[data-page-frame]');
        await expect(loading.locator('.page-chat-heading')).toBeVisible();
        await expect(loading.locator('.tmt-ui-tabs-header:visible')).toHaveCount(0);
        expect(Math.abs((await left()) - before)).toBeLessThanOrEqual(1);
        await page.screenshot({ path: test.info().outputPath('loading.png') });
      } finally {
        release();
        await page.unroute(reads);
      }
      await expect(page.locator('[data-page-frame]')).toHaveCount(0);
      await expect(page.locator('.page-title-row:visible')).toContainText('Slow opening');
      await expect(page.getByTestId('chat-panel')).toBeVisible();
      expect(Math.abs((await left()) - before)).toBeLessThanOrEqual(1);
      await page.screenshot({ path: test.info().outputPath('loaded.png') });
      await page.locator('.chat-outline-dock .page-outline-bar').nth(20).hover();
      const longPreview = page.locator('.chat-outline-dock .page-outline-float');
      await expect(longPreview.locator('[data-pointed]')).toContainText('Section 20');
      await expect(longPreview.locator('[data-pointed]')).toBeInViewport({ ratio: 0.95 });
      await page.screenshot({
        path: test.info().outputPath('long-hover.png'),
        animations: 'disabled',
      });
      const twentieth = longPreview.getByRole('button', { name: /Section 20 ·/ });
      const rect = (await twentieth.boundingBox())!;
      await page.mouse.move(rect.x + rect.width / 2, rect.y + rect.height / 2);
      await expect(twentieth).toBeInViewport({ ratio: 0.95 });
      await expect.poll(() => twentieth.evaluate((button) => button.matches(':hover'))).toBe(true);
      await page.locator('.page-chat-back').click();
      await expect(page.getByTestId('chat-panel')).toBeHidden();
    });
    await test.step('Read and jump through a long phone outline without moving the article on open', async () => {
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(page.locator('.page-outline-toggle:visible')).toBeVisible();
      await page.screenshot({
        path: test.info().outputPath('phone-title.png'),
        animations: 'disabled',
      });
      // Moving More from the title to the sticky bar must not push the phone's status sideways.
      const controls = page.locator('.tmt-ui-topbar-controls:visible');
      const beforeMore = await controls.boundingBox();
      expect(beforeMore).not.toBeNull();
      const phoneOutline = page.locator('.structured-layout > nav.page-outline:visible');
      const phoneToggle = phoneOutline.locator('.page-outline-toggle');
      const phoneHeading = phoneOutline.locator('.page-outline-phone');
      // Check the synchronous paint too. A later scroll callback used to fill in
      // the background only after the first text had passed through the outline.
      const firstPaint = await phoneOutline.evaluate((nav) => {
        const paper = getComputedStyle(nav.closest('.tmt-ui-shell')!).backgroundColor;
        const before = getComputedStyle(nav).backgroundColor;
        window.scrollTo({ top: 720, behavior: 'instant' });
        const box = nav.getBoundingClientRect();
        return {
          opaque: before === paper && getComputedStyle(nav).backgroundColor === paper,
          covered: document.elementFromPoint(innerWidth / 2, box.top - 3) === nav.parentElement,
          aboveText: nav.contains(
            document.elementFromPoint(box.width / 2, box.top + box.height / 2),
          ),
        };
      });
      expect(firstPaint).toEqual({ opaque: true, covered: true, aboveText: true });
      await page.screenshot({ path: test.info().outputPath('phone-scroll-start.png') });
      await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(500);
      await expect(phoneHeading).toContainText('Section ');
      await expect(controls.getByRole('button', { name: 'More', exact: true })).toBeVisible();
      expect(await controls.boundingBox()).toEqual(beforeMore);
      await page.screenshot({
        path: test.info().outputPath('phone-scroll.png'),
        animations: 'disabled',
      });
      const reading = page.locator('.structured-page-stage:visible');
      const readTop = () => reading.evaluate((node) => node.getBoundingClientRect().top);
      const top = await readTop();
      const currentHeading = await phoneHeading.innerText();
      await phoneToggle.click();
      const phoneList = phoneOutline.locator('.page-outline-list');
      await expect(phoneList.locator('[aria-current]')).toContainText(currentHeading);
      await expect(phoneList.locator('[aria-current]')).toBeInViewport({ ratio: 0.95 });
      expect(Math.abs((await readTop()) - top)).toBeLessThanOrEqual(1);
      await page.screenshot({
        path: test.info().outputPath('phone-list.png'),
        animations: 'disabled',
      });
      await page.keyboard.press('Escape');
      await expect(phoneToggle).toBeFocused();
      expect(Math.abs((await readTop()) - top)).toBeLessThanOrEqual(1);
      await phoneToggle.click();
      await phoneList.getByRole('button', { name: /Section 14 ·/ }).click();
      await page.mouse.move(1, 1);
      await expect(phoneToggle).toHaveAttribute('aria-expanded', 'false');
      await expect(phoneHeading).toContainText('Section 14 ·');
      await expect(reading.getByRole('heading', { name: /Section 14 ·/ })).toBeInViewport({
        ratio: 0.95,
      });
      await page.screenshot({
        path: test.info().outputPath('phone-jump.png'),
        animations: 'disabled',
      });
      await showTheme('dark');
      await phoneToggle.click();
      await expect(phoneList.locator('[aria-current]')).toContainText('Section 14 ·');
      await expect(phoneList.locator('[aria-current]')).toBeInViewport({ ratio: 0.95 });
      await page.screenshot({
        path: test.info().outputPath('phone-list-dark.png'),
        animations: 'disabled',
      });
      await page.mouse.click(14, 660);
      await expect(phoneToggle).toHaveAttribute('aria-expanded', 'false');
      await expect(phoneHeading).toContainText('Section 14 ·');
    });
  });
});
