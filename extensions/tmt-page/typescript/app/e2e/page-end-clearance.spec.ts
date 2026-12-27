import { expect, test, type Page } from '@playwright/test';

/**
 * The page tools' rail (Chat, Comments, Selection mode) sits at the window's end, or along the
 * bottom on a phone. It never covers a control of the page chrome: at a phone's width the expanded
 * work band ends with its Add row, which the group used to sit over (#4588).
 */
const views = [
  { width: 390, height: 898 },
  { width: 1440, height: 900 },
] as const;

async function openWorkBand(page: Page) {
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/work-page-browser.tsx';
    (await import(path)).mountWorkPage(true, 'tree');
  });
  // The band is in the status details its chip opens (#6652); the chip is on the title's meta line,
  // as on a page of blocks (#7305).
  await page.locator('.page-mobile-title:visible .page-meta-state').click();
  const band = page
    .locator('.page-status-details:visible')
    .getByRole('region', { name: 'Work on this page' });
  await band.locator('.work-toggle').click();
  await band.getByRole('button', { name: 'Expand Remote pages v2' }).click();
  await expect(
    band.locator('.work-add-row').getByRole('button', { name: 'Add', exact: true }),
  ).toBeVisible();
  await expect(page.locator('.tmt-side-rail button:visible').first()).toBeVisible();
}

/** The controls of the page chrome that the floating group covers right now. */
const covered = (page: Page) =>
  page.evaluate(() => {
    // A group hidden for lack of room covers nothing.
    const group = [...document.querySelectorAll('.tmt-side-rail')]
      .filter((node) => getComputedStyle(node.parentElement!).visibility !== 'hidden')
      .map((node) => node.getBoundingClientRect())
      .find((box) => box.width > 0);
    if (!group) return [];
    const controls = document.querySelectorAll<HTMLElement>(
      'button, a[href], input, select, textarea, summary, [tabindex]:not([tabindex="-1"])',
    );
    return [...controls]
      .filter(
        (node) =>
          !node.closest('.tmt-side-rail, .tmt-ui-visually-hidden') &&
          node.getClientRects().length > 0 &&
          getComputedStyle(node).visibility !== 'hidden',
      )
      .filter((node) => {
        const box = node.getBoundingClientRect();
        if (
          !(
            box.width > 0 &&
            box.height > 0 &&
            box.left < group.right &&
            box.right > group.left &&
            box.top < group.bottom &&
            box.bottom > group.top
          )
        )
          return false;
        // Covered means the group paints over the control where they meet; a layer the control is
        // in, such as the status popover or sheet, may lie over the group (#7026).
        const x = (Math.max(box.left, group.left) + Math.min(box.right, group.right)) / 2;
        const y = (Math.max(box.top, group.top) + Math.min(box.bottom, group.bottom)) / 2;
        return !!document.elementFromPoint(x, y)?.closest('.tmt-side-rail');
      })
      .map((node) => (node.getAttribute('aria-label') ?? node.textContent ?? node.tagName).trim());
  });

for (const { width, height } of views) {
  test(`the floating actions stay off the work band's controls at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await openWorkBand(page);
    await expect.poll(() => covered(page)).toEqual([]);
    // The group moved up and stayed in view, rather than being hidden to avoid the row.
    const group = page.locator('.tmt-side-rail:visible').first();
    await expect(group).toBeVisible();
    const box = await group.boundingBox();
    expect(box!.y).toBeGreaterThanOrEqual(0);
    expect(box!.y + box!.height).toBeLessThanOrEqual(height);
  });

  test(`wider controls do not bring the group back over them at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    // A wider font or label makes a row's last button reach the group's column.
    await page.addInitScript(() => {
      addEventListener('DOMContentLoaded', () => {
        const style = document.createElement('style');
        style.textContent =
          '.work-band :is(.tmt-ui-action, .tmt-ui-menu-trigger, .work-add-text) { padding-inline: 14px; }';
        document.head.append(style);
      });
    });
    await openWorkBand(page);
    await expect.poll(() => covered(page)).toEqual([]);
  });
}
