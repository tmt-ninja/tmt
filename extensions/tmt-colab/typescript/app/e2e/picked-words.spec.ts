import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';

const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const ground = {
  light: { page: '#fdfbf5', ink: '#2b2b2b' },
  dark: { page: '#12161c', ink: '#dfe6ee' },
};
const authored = (paint: keyof typeof ground) => `<style>
  body{margin:0;padding:32px;background:${ground[paint].page};color:${ground[paint].ink};font:17px/1.6 sans-serif}
  .card{margin:16px 0;padding:12px 20px;border-radius:10px}
</style><h2>Harbor plan</h2><div id="pick"><p>Closed for repair until March.</p>
<p class="card" style="background:#fff4d6;color:#3a2f12">A light card.</p>
<p class="card" style="background:#10243f;color:#e8f0fb">A dark card.</p>
<p class="card" style="background:#2563eb;color:#fff">A blue card.</p></div>`;

// While a comment is written the keyboard is outside the frame. The words it is about must stay
// readable on whatever the author painted under them, and so must the passage of the open thread.
for (const layout of ['freeform', 'column'] as const)
  for (const paint of ['light', 'dark'] as const)
    for (const theme of ['light', 'dark'] as const)
      test(`picked words read on a ${paint} ${layout} page in the ${theme} theme`, async ({
        page,
      }) => {
        await page.setViewportSize({ width: 1440, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await page.addInitScript((value) => {
          document.documentElement.dataset.theme = value;
        }, theme);
        await page.goto('/');
        await run(page, 'mount', { creator: true, layout });
        await run(page, 'authored', authored(paint));
        const frame = page.frameLocator('#ask-page-fixture iframe');
        await expect(frame.locator('#pick')).toBeVisible();
        await page.keyboard.press('c');
        await frame.locator('#pick').click({ position: { x: 4, y: 40 } });
        await expect(page.getByTestId('annotation-window').getByRole('combobox')).toBeFocused();
        const looks = await frame.locator('#pick').evaluate((node) => {
          // One pixel of canvas turns any CSS color into its channels.
          const context = document.createElement('canvas').getContext('2d', {
            willReadFrequently: true,
          })!;
          const channels = (color: string) => {
            context.clearRect(0, 0, 1, 1);
            context.fillStyle = color;
            context.fillRect(0, 0, 1, 1);
            return [...context.getImageData(0, 0, 1, 1).data];
          };
          const light = (color: number[]) => {
            const [r, g, b] = color
              .slice(0, 3)
              .map((value) => value / 255)
              .map((value) =>
                value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4,
              );
            return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
          };
          return [...node.children].flatMap((child) =>
            ['::selection', '::highlight(colab-selected)'].map((part) => {
              const style = getComputedStyle(child, part);
              const [ink, under] = [channels(style.color), channels(style.backgroundColor)];
              const [high, low] = [light(ink), light(under)].sort((a, b) => b - a);
              return { part, opaque: under[3] === 255, contrast: (high! + 0.05) / (low! + 0.05) };
            }),
          );
        });
        await page.screenshot({
          path: await capturePath(`9003-picked-${layout}-${paint}-page-${theme}.png`),
        });
        expect(looks).toHaveLength(8);
        for (const look of looks) {
          expect(look, look.part).toMatchObject({ opaque: true });
          expect(look.contrast, look.part).toBeGreaterThanOrEqual(4.5);
        }
      });
