import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';

/** Busy-mark centring and the chip remove segment, measured on the real design-system CSS. */
async function mount(page: Page) {
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/design-geometry-browser.tsx';
    await (await import(path)).mountDesignGeometry();
  });
  // A busy mark shows only after the busy delay.
  await expect(page.locator('#geometry-fixture .tmt-ui-action-mark[data-busy="true"]')).toHaveCount(
    8,
  );
}

/** Each chip's remove control against the chip's inner box (inside its border). */
async function removeInsets(page: Page, selector: string) {
  return page.$$eval(selector, (chips) =>
    chips.map((chip) => {
      const outer = chip.getBoundingClientRect();
      const inner = {
        top: outer.top + chip.clientTop,
        right: outer.left + chip.clientLeft + chip.clientWidth,
        bottom: outer.top + chip.clientTop + chip.clientHeight,
      };
      const remove = chip.querySelector('button')!.getBoundingClientRect();
      return {
        name: chip.textContent,
        top: remove.top - inner.top,
        right: inner.right - remove.right,
        bottom: inner.bottom - remove.bottom,
        width: remove.width,
        height: remove.height,
      };
    }),
  );
}

test('busy marks and chip targets on the same design sheet', async ({ page }) => {
  await mount(page);
  await test.step('a busy action centres its mark on the label for every variant and theme', async () => {
    const offsets = await page.$$eval('#geometry-fixture section > .tmt-ui-action', (actions) =>
      actions.map((action) => {
        const centre = (element: Element) => {
          const box = element.getBoundingClientRect();
          return box.top + box.height / 2;
        };
        const mark = action.querySelector('.tmt-ui-action-mark > .tmt-ui-busy-mark')!;
        const label = action.querySelector('.tmt-ui-action-label')!;
        return {
          name: action.textContent,
          variant: action.getAttribute('data-variant'),
          offset: Math.abs(centre(mark) - centre(label)),
        };
      }),
    );
    expect(offsets.map((entry) => entry.variant).sort()).toEqual([
      'destructive',
      'destructive',
      'primary',
      'primary',
      'secondary',
      'secondary',
      'text',
      'text',
    ]);
    for (const entry of offsets) expect(entry.offset, entry.name ?? '').toBeLessThanOrEqual(0.5);
  });

  await test.step('a browser chip remove control is a segment flush with the chip inner edges', async () => {
    const chips = await removeInsets(page, '#geometry-fixture .tmt-ui-chip');
    expect(chips).toHaveLength(2);
    for (const chip of chips) {
      expect(Math.abs(chip.top), `${chip.name} top`).toBeLessThanOrEqual(0.5);
      expect(Math.abs(chip.right), `${chip.name} right`).toBeLessThanOrEqual(0.5);
      expect(Math.abs(chip.bottom), `${chip.name} bottom`).toBeLessThanOrEqual(0.5);
    }
  });

  // The size-owning pill chip (#5821 A5c): a round remove control, centred, inset equally on its
  // three edges.
  await test.step('a pill chip remove control is round and inset equally from the chip edges', async () => {
    const chips = await removeInsets(page, '#geometry-fixture [data-slot="chip"]');
    expect(chips).toHaveLength(2);
    for (const chip of chips) {
      expect(Math.abs(chip.width - chip.height), `${chip.name} round`).toBeLessThanOrEqual(0.5);
      expect(Math.abs(chip.top - chip.bottom), `${chip.name} centred`).toBeLessThanOrEqual(0.5);
      expect(Math.abs(chip.right - chip.top), `${chip.name} inset`).toBeLessThanOrEqual(0.5);
      expect(chip.top, `${chip.name} inside`).toBeGreaterThan(0);
    }
  });
});

/** The tab icon at 16/24/32 px and the app icons at 256 px, drawn from the generated files. The
 * favicon follows the scheme; a pixel counts as dark, pale or red only where it is solid. */
for (const scheme of ['light', 'dark'] as const)
  test(`the favicon and the app icon keep the cat and its terminal clear, ${scheme}`, async ({
    page,
  }) => {
    const read = (name: string) =>
      `data:image/svg+xml;base64,${readFileSync(
        new URL(`../../../../../design/browser-ui/${name}.svg`, import.meta.url),
      ).toString('base64')}`;
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto('/');
    const renders = await page.evaluate(
      async ({ favicon, tiny, app, whole }) => {
        const draw = async (src: string, size: number) => {
          const image = new Image();
          image.src = src;
          await image.decode();
          const canvas = document.createElement('canvas');
          canvas.width = canvas.height = size;
          const context = canvas.getContext('2d')!;
          context.drawImage(image, 0, 0, size, size);
          const data = context.getImageData(0, 0, size, size).data;
          return data;
        };
        const results = [];
        for (const size of [16, 24, 32, 256]) {
          const large = size === 256;
          const data = await draw(large ? app : favicon, size);
          // The terminal occupies more of this silhouette than the previous scarf. Compare
          // every pixel to the chosen scheme's independent drawing, including both eyes.
          const reference = await draw(large ? whole : tiny, size);
          const exact = data.every((channel, i) => channel === reference[i]);
          const count = { dark: 0, pale: 0, red: 0 };
          for (let i = 0; i < data.length; i += 4) {
            const [r, g, b, a] = [data[i]!, data[i + 1]!, data[i + 2]!, data[i + 3]!];
            if (a < 200) continue;
            if (Math.max(r, g, b) < 60) count.dark++;
            else if (Math.min(r, g, b) > 220) count.pale++;
            else if (r > 200 && g < 100 && b < 90) count.red++;
          }
          results.push({ size, exact, ...count });
        }
        return results;
      },
      {
        favicon: read('generated/favicon'),
        tiny: read(`src/brand/${scheme}-16`),
        app: read(`generated/app-icon-${scheme}`),
        whole: read(`src/brand/${scheme}`),
      },
    );
    for (const { size, exact, dark, pale, red } of renders) {
      const name = `${scheme} ${size}px`;
      expect(exact, name).toBe(true);
      const area = size ** 2;
      const [cat, eyes] = scheme === 'light' ? [dark, pale] : [pale, dark];
      expect(cat, name).toBeGreaterThan(eyes);
      if (size === 256) expect(cat, name).toBeGreaterThan(area * 0.23);
      expect(red, name).toBeGreaterThan(area * 0.25);
      expect(eyes, name).toBeGreaterThan(0);
    }
  });
