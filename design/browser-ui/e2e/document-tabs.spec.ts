import { expect, test } from '@playwright/test';

// Document tabs (#7522 tabs v2): nine pages open, six on a desktop row beside "+3", and a phone's
// count button with its sheet. The gallery's section draws both strips.
for (const theme of ['light', 'dark'])
  for (const width of [1440, 390])
    test(`document tabs ${theme} ${width}`, async ({ page }, testInfo) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await page.goto(`/?theme=${theme}#document-tabs`);
      const section = page.locator('#document-tabs');
      const capture = async (state: string) =>
        testInfo.attach(`document-tabs-${theme}-${width}-${state}`, {
          body: await page.screenshot(),
          contentType: 'image/png',
        });
      const [row, phone] = [
        section.locator('.tmt-ui-document-tabs').nth(0),
        section.locator('.tmt-ui-document-tabs').nth(1),
      ];
      if (width === 1440) {
        await row.scrollIntoViewIfNeeded();
        const tabs = row.getByRole('tab');
        await expect(tabs).toHaveCount(6);
        await expect(tabs.first()).toHaveAttribute('aria-selected', 'true');
        // The row never wraps: every tab shares one line.
        const tops = await tabs.evaluateAll((nodes) =>
          nodes.map((node) => node.getBoundingClientRect().top),
        );
        expect(new Set(tops).size).toBe(1);
        const more = row.getByRole('button', { name: '3 more tabs' });
        await expect(more).toHaveText('+3');
        // A page behind "+3" needs the reader, so the button carries the dot.
        await expect(more.locator('.tmt-ui-attention-dot')).toHaveCount(1);
        await capture('row');
        await more.click();
        await expect(row.getByRole('list', { name: '3 more tabs' }).getByRole('button')).toHaveText(
          ['TUI: polish and fixes', 'tmt-mkt tracking', 'Settings notes'],
        );
        await capture('more');
        // Opening one puts it in the row's last place.
        await row.getByRole('button', { name: 'tmt-mkt tracking' }).click();
        await expect(tabs.last()).toHaveAttribute('aria-selected', 'true');
        await expect(tabs.last()).toHaveText('tmt-mkt tracking');
        // The keyboard: Home, then Delete closes the focused tab.
        await tabs.last().focus();
        await page.keyboard.press('Home');
        await expect(tabs.first()).toBeFocused();
        await page.keyboard.press('Delete');
        await expect(row.getByRole('tab', { name: /GUI discussion board/ })).toHaveCount(0);
      } else {
        await phone.scrollIntoViewIfNeeded();
        await expect(phone.getByRole('tab')).toHaveCount(0);
        const count = phone.getByRole('button', { name: '9 tabs' });
        await expect(count).toHaveText('9');
        await expect(count.locator('.tmt-ui-attention-dot')).toHaveCount(1);
        await capture('count');
        await count.click();
        const sheet = phone.getByRole('dialog');
        await expect(sheet).toHaveAccessibleName('9 tabs');
        await expect(sheet.locator('li')).toHaveCount(9);
        await expect(sheet.locator('li[aria-current="page"]')).toHaveText('GUI discussion board');
        // The sheet stays inside the window.
        const box = (await sheet.boundingBox())!;
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(width);
        await capture('sheet');
        await sheet.getByRole('button', { name: 'Close others' }).click();
        await expect(sheet.locator('li')).toHaveCount(1);
      }
    });
