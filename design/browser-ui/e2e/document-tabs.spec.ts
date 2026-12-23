import { expect, test } from '@playwright/test';

// Document tabs (#7522 tabs v2): nine pages open, six on a desktop row beside "+3", and a phone's
// count button with its sheet. The isolated frame sizes one strip to the available width.
for (const theme of ['light', 'dark'])
  for (const width of [1440, 390])
    test(`document tabs ${theme} ${width}`, async ({ page }, testInfo) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await page.goto(`/?frame=document-tabs&theme=${theme}`);
      await expect(page.locator('html')).toHaveAttribute('data-theme', theme);
      const strip = page.locator('.tmt-ui-document-tabs');
      await expect(strip).toHaveCount(1);
      const capture = async (state: string) =>
        testInfo.attach(`document-tabs-${theme}-${width}-${state}`, {
          body: await page.screenshot(),
          contentType: 'image/png',
        });
      if (width === 1440) {
        const tabs = strip.getByRole('tab');
        await expect(tabs).toHaveCount(6);
        await expect(tabs.first()).toHaveAttribute('aria-selected', 'true');
        // The row never wraps: every tab shares one line.
        const tops = await tabs.evaluateAll((nodes) =>
          nodes.map((node) => node.getBoundingClientRect().top),
        );
        expect(new Set(tops).size).toBe(1);
        const more = strip.getByRole('button', { name: '3 more tabs' });
        await expect(more).toBeInViewport({ ratio: 1 });
        await expect(more).toHaveText('+3');
        // A page behind "+3" needs the reader, so the button carries the dot.
        await expect(more.locator('.tmt-ui-attention-dot')).toHaveCount(1);
        const activeClose = tabs.first().getByRole('button');
        const inactiveClose = tabs.nth(1).locator('.tmt-ui-document-tab-close');
        await expect(activeClose).toBeVisible();
        await expect(inactiveClose).toHaveCSS('visibility', 'hidden');
        await capture('row');
        await tabs.nth(1).hover();
        await expect(inactiveClose).toBeVisible();
        await expect(activeClose).toBeVisible();
        await capture('hover');
        await more.hover();
        await expect(inactiveClose).toHaveCSS('visibility', 'hidden');
        await tabs.nth(1).focus();
        await expect(inactiveClose).toBeVisible();
        await more.click();
        const list = strip.getByRole('list', { name: '3 more tabs' });
        await expect(list.getByRole('button')).toHaveText([
          'TUI: polish and fixes',
          '',
          'tmt-mkt tracking',
          '',
          'Settings notes',
          '',
          'Close others',
        ]);
        await expect(list.locator('.tmt-ui-document-tab-close')).toHaveCount(3);
        await capture('more');
        // Opening one puts it in the row's last place.
        await list.getByRole('button', { name: 'tmt-mkt tracking', exact: true }).click();
        await expect(tabs.last()).toHaveAttribute('aria-selected', 'true');
        // The selected tab keeps its attention label alongside the visible title.
        await expect(tabs.last().locator('.tmt-ui-document-tab-title')).toHaveText(
          'tmt-mkt tracking',
        );
        await expect(tabs.last().locator('.tmt-ui-visually-hidden')).toHaveText('needs you');
        await expect(tabs.last()).toHaveText('tmt-mkt trackingneeds you');
        // The keyboard: Home, then Delete closes the focused tab.
        await tabs.last().focus();
        await page.keyboard.press('Home');
        await expect(tabs.first()).toBeFocused();
        await page.keyboard.press('Delete');
        await expect(strip.getByRole('tab', { name: /GUI discussion board/ })).toHaveCount(0);
        await strip.getByRole('button', { name: '2 more tabs' }).click();
        await strip.getByRole('button', { name: 'Close Settings notes' }).click();
        await expect(strip.getByRole('button', { name: '1 more tab' })).toBeVisible();
        await expect(strip.getByText('Settings notes')).toHaveCount(0);
        await strip.getByRole('button', { name: 'Close others' }).click();
        await expect(tabs).toHaveCount(1);
        await expect(tabs.first()).toHaveAttribute('title', 'tmt-mkt tracking');
        await expect(tabs.first()).toHaveAttribute('aria-selected', 'true');
      } else {
        await expect(strip.getByRole('tab')).toHaveCount(0);
        const count = strip.getByRole('button', { name: '9 tabs' });
        await expect(count).toBeInViewport({ ratio: 1 });
        await expect(count).toHaveText('9');
        await expect(count.locator('.tmt-ui-attention-dot')).toHaveCount(1);
        await expect(count).toHaveCSS('border-top-style', 'solid');
        await expect(count).toHaveCSS('border-top-width', '1px');
        await expect(count).not.toHaveCSS('border-top-color', 'rgba(0, 0, 0, 0)');
        await capture('count');
        await count.click();
        const sheet = strip.getByRole('dialog');
        await expect(sheet).toHaveAccessibleName('9 tabs');
        // "+" first, then a row for each tab.
        await expect(sheet.locator('li')).toHaveCount(10);
        await expect(sheet.locator('li').first()).toHaveText('Open a page in a new tab');
        const rows = sheet.locator('li[data-document-row]');
        await expect(rows).toHaveCount(9);
        await expect(sheet.locator('li[aria-current="page"]')).toHaveText('GUI discussion board');
        const centers = await rows.locator('> :last-child').evaluateAll((nodes) =>
          nodes.map((node) => {
            const rect = node.getBoundingClientRect();
            return rect.x + rect.width / 2;
          }),
        );
        expect(centers).toHaveLength(9);
        expect(new Set(centers).size).toBe(1);
        expect(centers[0]).toBeGreaterThan(width - 32);
        // Titles start on one edge, beside an icon or an agent's mark.
        const starts = await sheet
          .locator('li > button:first-child > span:not([aria-hidden])')
          .evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().left));
        expect(starts.length).toBeGreaterThanOrEqual(9);
        expect(new Set(starts.map(Math.round)).size).toBe(1);
        const dots = await sheet
          .locator('.tmt-ui-attention-dot')
          .evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().right));
        expect(dots).toHaveLength(2);
        expect(dots[0]).toBe(dots[1]);
        expect(dots[0]).toBeGreaterThan(width - 56);
        // The sheet stays inside the window.
        const box = (await sheet.boundingBox())!;
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(width);
        await capture('sheet');
        await sheet.getByRole('button', { name: 'Close Settings notes' }).click();
        await expect(rows).toHaveCount(8);
        await expect(sheet.getByText('Settings notes')).toHaveCount(0);
        await expect(sheet.locator('li[aria-current="page"]')).toHaveText('GUI discussion board');
        await sheet.getByRole('button', { name: 'Close others' }).click();
        await expect(sheet.locator('li')).toHaveCount(1);
      }
    });
