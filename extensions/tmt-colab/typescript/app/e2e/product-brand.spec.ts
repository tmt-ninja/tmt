import { expect, test } from '@playwright/test';
import { mkdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { servePageRuntime } from './page-runtime.js';

const selected = readFileSync(
  new URL('../../../../../design/browser-ui/src/brand/light-24.svg', import.meta.url),
  'utf8',
);
const shape = selected.match(/<path[^>]* d="([^"]+)"/)![1]!;
const captures = process.env.COLAB_BRAND_CAPTURE_DIR;

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    // Colab's bare address is Work; the brand is checked on its page list.
    for (const path of ['/colab/work/list', '/design/ds/gui', '/design/ds/gui/tokens/brand'])
      test(`selected mark: ${path} ${width} ${theme}`, async ({ page }) => {
        await page.setViewportSize({ width, height: 1000 });
        await page.emulateMedia({ colorScheme: theme });
        await page.addInitScript((theme) => {
          document.addEventListener('DOMContentLoaded', () => {
            document.documentElement.dataset.theme = theme;
          });
        }, theme);
        // The existing private in-memory space mounts the real router and shell, with no host data.
        // Design draws the built-in tmt GUI's pages in its page frame (#6060).
        await page.route('**/colab/renderer.html', async (route) =>
          route.fulfill({
            response: await route.fetch({
              url: new URL('/renderer.html', route.request().url()).href,
            }),
          }),
        );
        await servePageRuntime(page);
        await page.route('**/src/main.tsx', (route) =>
          route.fulfill({
            contentType: 'text/javascript',
            body: `import {mountDesign} from '/test/design-route-browser.tsx'; void mountDesign('${path}', true);`,
          }),
        );
        await page.goto(path);
        const current = page.locator('.tmt-ui-rail [aria-current="page"]');
        await expect(current).toHaveCount(1);
        if (path.startsWith('/design')) {
          // Design marks the system it shows (#7229): its row is the page, and the Design module
          // stays the current module, as design-route.spec reads once the menu lands.
          await expect(current).toHaveText('tmt GUI');
          await expect(page.locator('.tmt-ui-rail [data-module-current]')).toHaveText('Design');
        } else await expect(current).toHaveAttribute('data-id', 'colab');
        const frame = page.locator('.design-workspace iframe').first().contentFrame();
        if (path === '/design/ds/gui')
          // The system's root is its overview (#7113): the cards draw in its frame.
          await expect(frame.locator('.docs-overview-card').first()).toBeVisible();
        else if (path.startsWith('/design'))
          await expect(frame.locator('.docs-article h1').first()).toBeVisible();
        else {
          await expect(page.locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
          await expect(page.locator('.colab-catalog-title')).toHaveText('Work');
          await expect(
            page
              .getByRole('navigation', { name: 'Work views', exact: true })
              .getByRole('link', { name: /^All pages/ }),
          ).toHaveAttribute('aria-current', 'page');
        }
        if (path.endsWith('/brand')) {
          await expect(frame.locator('.docs-article h1').first()).toHaveText('Brand');
          await expect(frame.locator('.docs-canvas svg.tmt-brand-mark')).toHaveCount(4);
        }
        const pill = page.locator('.tmt-ui-shell-open').first();
        await expect(pill).toHaveCSS('padding-left', '12px');
        await expect(pill).toHaveCSS('padding-right', '12px');
        const pillIcon = pill.locator('.tmt-ui-shell-open-mark > svg');
        await expect(pillIcon).toHaveCSS('width', '24px');
        await expect(pillIcon).toHaveCSS('height', '24px');
        await expect(pillIcon).toHaveCSS('border-radius', '0px');
        const mark = page.locator('.tmt-ui-shell-brand > svg');
        expect(await mark.locator('path').first().getAttribute('d')).toBe(shape);
        const marks = [page.locator('svg.tmt-brand-mark')];
        if (path.endsWith('/brand')) marks.push(frame.locator('svg.tmt-brand-mark'));
        for (const marked of marks) {
          const paints = await marked.evaluateAll((elements) =>
            elements.map((element) => ({
              ink: getComputedStyle(element.querySelector('.tmt-brand-mark-ink')!).fill,
              detail: getComputedStyle(element.querySelector('.tmt-brand-mark-detail')!).fill,
              terminal: getComputedStyle(element.querySelector('rect[fill="#f23b24"]')!).fill,
              ids: element.querySelectorAll('[id]').length,
            })),
          );
          for (const paint of paints)
            expect(paint).toEqual({
              ink: theme === 'light' ? 'rgb(22, 25, 27)' : 'rgb(255, 254, 248)',
              detail: theme === 'light' ? 'rgb(255, 254, 248)' : 'rgb(22, 25, 27)',
              terminal: 'rgb(242, 59, 36)',
              ids: 0,
            });
        }
        await page.evaluate(() => document.fonts.ready);
        if (captures) {
          mkdirSync(captures, { recursive: true });
          const routeName = path.endsWith('/brand')
            ? 'brand'
            : path.startsWith('/design')
              ? 'design'
              : 'colab';
          const name = `${routeName}-${width}-${theme}`;
          await page.screenshot({ path: join(captures, `${name}.png`), fullPage: true });
          // The pill opens the menu, whose head carries the mark at every width (#7026).
          await page.locator('.tmt-ui-shell-open').click();
          await expect(mark).toBeVisible();
          await page
            .locator('.tmt-ui-rail')
            .screenshot({ path: join(captures, `${name}-rail.png`) });
        }
      });
