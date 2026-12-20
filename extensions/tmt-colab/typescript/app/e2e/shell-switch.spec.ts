import { expect, test, type Page } from '@playwright/test';
import { backToPageList } from '../test/home-list.js';

// #5911: a switch from the Colab side menu draws its header with its own content, frame by frame:
// one title at a time, and never the next page's title over the previous page's content.
const fixture = (page: Page, method: string, ...args: unknown[]) =>
  page.evaluate(
    async ({ method, args }) => {
      const path = '/test/page-list-browser.tsx';
      return (await import(path))[method](...args);
    },
    { method, args },
  );
async function mount(page: Page) {
  await page.goto('/');
  // Settings first, so the list's first load is one the router waits on.
  await fixture(
    page,
    'mountPageList',
    'shells',
    '/colab/settings',
    undefined,
    true,
    undefined,
    true,
  );
  return page.locator('#list-fixture');
}
interface Sample {
  headings: number;
  titles: string[];
  settings: boolean;
  list: boolean;
}
for (const width of [1440, 390])
  test(`a side menu switch keeps one title, belonging to the content, ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 992 });
    const app = await mount(page);
    const rail = app.locator('nav.tmt-ui-rail');
    const open = app.getByRole('button', { name: /^tmt · / });
    const work = rail
      .getByRole('link', { name: 'Work', exact: true })
      .and(rail.locator('a.tmt-ui-rail-item[data-id="colab"]'));
    await expect(app.getByRole('region', { name: 'Machine settings' })).toBeVisible();
    await page.evaluate(() => {
      const samples: Sample[] = [];
      Object.defineProperty(window, 'samples', { value: samples });
      const root = document.querySelector('#list-fixture')!;
      const tick = () => {
        samples.push({
          headings: [...root.querySelectorAll('h1')].filter(
            (node) => (node as HTMLElement).getClientRects().length > 0,
          ).length,
          titles: [...root.querySelectorAll('.tmt-ui-topbar-title-current, .colab-catalog-title')]
            .filter((node) => (node as HTMLElement).getClientRects().length > 0)
            .map((node) => node.textContent?.trim() ?? '')
            .filter(Boolean),
          settings: root.querySelector('[aria-labelledby="colab-settings-values"]') !== null,
          list: root.querySelector('[data-page-list], .page-list, table') !== null,
        });
        requestAnimationFrame(tick);
      };
      requestAnimationFrame(tick);
    });
    // Work loads slowly: its skeleton and title replace Settings together.
    await fixture(page, 'holdHome');
    await open.click();
    await work.click();
    await page.waitForTimeout(400);
    await expect(app.getByLabel('Loading pages')).toBeVisible();
    await expect(app.getByRole('region', { name: 'Machine settings' })).toHaveCount(0);
    await fixture(page, 'releaseHome');
    await expect(app.getByRole('navigation', { name: 'Work views', exact: true })).toBeVisible();
    await backToPageList(page);
    await expect(app.locator('[data-page-list]')).toBeVisible();
    await expect(app.getByRole('region', { name: 'Machine settings' })).toHaveCount(0);
    await page.waitForTimeout(300);
    const samples = await page.evaluate(() => (window as unknown as { samples: Sample[] }).samples);
    expect(samples.length).toBeGreaterThan(10);
    // The bar is never left without a title while the next screen loads.
    const untitled = samples.filter((sample) => sample.titles.length === 0);
    expect(untitled, JSON.stringify(untitled.slice(0, 3))).toEqual([]);
    const doubled = samples.filter((sample) => sample.headings > 1 || sample.titles.length > 1);
    expect(doubled, JSON.stringify(doubled.slice(0, 3))).toEqual([]);
    // Settings content is never shown under another title, nor the Settings title over other content.
    const mismatched = samples.filter(
      (sample) =>
        (sample.titles.includes('Settings') && sample.list) ||
        (sample.settings && !sample.titles.includes('Settings')),
    );
    expect(mismatched, JSON.stringify(mismatched.slice(0, 3))).toEqual([]);
  });
