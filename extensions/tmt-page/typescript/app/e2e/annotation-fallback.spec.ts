import { mkdirSync } from 'node:fs';
import { expect, test } from '@playwright/test';
import { captureDirectory } from './captures.js';
import { slowFrame } from './slow-frame.js';

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`opaque fallback preserves authored text and range-end numbering ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      // Force matching across slices where the mobile fallback once had no overlay (#7563).
      if (width === 390 && theme === 'light') await slowFrame(page, 10);
      await page.goto('/');
      await page.evaluate(async () => {
        document.getElementById('root')?.setAttribute('hidden', '');
        const path = '/src/renderer.ts';
        const { mountRenderer } = await import(path);
        const host = document.createElement('div');
        host.id = 'fallback-fixture';
        document.body.append(host);
        const handle = await mountRenderer(
          host,
          '<style>body{margin:40px;background:white;color:#343434;font:24px/1.6 sans-serif;max-width:700px}html[data-theme="dark"] body{background:#080808;color:#ddd}</style><p id="quote"><strong>Check the mobile layout before release.</strong></p><p id="wrapped">Keep this long range wrapped over several lines on mobile, with its number placed on the final line.</p><script>window.Highlight=undefined;</script>',
          {
            signal: new AbortController().signal,
            onState: (state: string) => (host.dataset.state = state),
            onAnchors: (ids: string[]) => (host.dataset.anchors = JSON.stringify(ids)),
            onOpenThread: (id: string) => (host.dataset.opened = id),
            onOpenList: () =>
              (host.dataset.listOpened = String(Number(host.dataset.listOpened ?? 0) + 1)),
          },
        );
        const frame = host.querySelector('iframe')!;
        frame.style.width = '100%';
        frame.style.border = '0';
        Object.assign(window, { fallbackHandle: handle });
      });
      const host = page.locator('#fallback-fixture');
      await expect(host).toHaveAttribute('data-state', 'ready');
      const frame = page.frameLocator('#fallback-fixture iframe');
      const before = await frame.locator('body').evaluate((body) => ({
        html: body.innerHTML,
        color: getComputedStyle(body.querySelector('strong')!).color,
        weight: getComputedStyle(body.querySelector('strong')!).fontWeight,
      }));
      await page.evaluate(() =>
        (
          window as unknown as { fallbackHandle: { highlight(anchors: unknown[]): void } }
        ).fallbackHandle.highlight([
          {
            id: 'one',
            ordinal: 1,
            selector: { exact: 'Check the mobile layout before release.', prefix: '', suffix: '' },
          },
          {
            id: 'two',
            ordinal: 2,
            selector: {
              exact:
                'Keep this long range wrapped over several lines on mobile, with its number placed on the final line.',
              prefix: '',
              suffix: '',
            },
          },
        ]),
      );
      await expect(host).toHaveAttribute('data-anchors', JSON.stringify(['one', 'two']));
      await expect(frame.locator('[data-colab-highlight]:not([data-colab-markers])')).toHaveCount(
        1,
      );
      await expect(frame.locator('[data-colab-thread]')).toHaveText(['1', '2']);
      const after = await frame.locator('body').evaluate((body) => {
        const clone = body.cloneNode(true) as HTMLElement;
        clone.querySelectorAll('[data-colab-highlight]').forEach((node) => node.remove());
        return {
          html: clone.innerHTML,
          color: getComputedStyle(body.querySelector('strong')!).color,
          weight: getComputedStyle(body.querySelector('strong')!).fontWeight,
        };
      });
      expect(after).toEqual(before);
      // Compare rendered pixels in this run. The author's computed text color
      // alone cannot detect repeated translucent fills below the letters.
      const quote = frame.locator('#quote strong');
      const single = await quote.screenshot();
      mkdirSync(captureDirectory(), { recursive: true });
      await page.screenshot({
        path: `${captureDirectory()}/annotation-fallback-${width}-${theme}.png`,
      });
      await page.evaluate(() =>
        (
          window as unknown as { fallbackHandle: { highlight(anchors: unknown[]): void } }
        ).fallbackHandle.highlight(
          Array.from({ length: 12 }, (_, index) => ({
            id: `collision-${index + 1}`,
            ordinal: index + 1,
            selector: { exact: 'Check the mobile layout before release.', prefix: '', suffix: '' },
          })),
        ),
      );
      // Twelve notes on one line share the right lane as one `+12` marker that opens the list.
      const markers = frame.locator('.annotation-number');
      await expect(markers).toHaveCount(1);
      await expect(markers).toHaveText('+12');
      await expect(host).toHaveAttribute(
        'data-anchors',
        JSON.stringify(Array.from({ length: 12 }, (_, index) => `collision-${index + 1}`)),
      );
      // The marker is placed in a later frame than its text, and a layout pass can draw it again:
      // measure until the settled box shows the `+12` pill, 24 px tall and wider than it is tall.
      await expect
        .poll(() =>
          markers.evaluate((node) => {
            const { height, width } = node.getBoundingClientRect();
            return { height, wide: width > 24 };
          }),
        )
        .toEqual({ height: 24, wide: true });
      await markers.click();
      await expect(host).toHaveAttribute('data-list-opened', '1');
      await expect(host).not.toHaveAttribute('data-opened');
      await page.screenshot({
        path: `${captureDirectory()}/annotation-collisions-${width}-${theme}.png`,
      });
      expect((await quote.screenshot()).equals(single), 'one tint for all twelve notes').toBe(true);
      // Selecting a thread other than the first still emphasizes the shared passage.
      const select = (id: string | null) =>
        page.evaluate((id) => {
          const { fallbackHandle } = window as unknown as {
            fallbackHandle: { select(id: string | null): void };
          };
          fallbackHandle.select(id);
        }, id);
      await select('collision-12');
      await expect(markers).toHaveAttribute('data-colab-selected');
      await expect.poll(async () => (await quote.screenshot()).equals(single)).toBe(false);
      await select(null);
      await expect(markers).not.toHaveAttribute('data-colab-selected');
      expect((await quote.screenshot()).equals(single)).toBe(true);
    });
  }
