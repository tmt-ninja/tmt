import { expect, test, type Page } from '@playwright/test';

const captures = process.env.BLOCKS_CAPTURE_DIR;

type Framed = {
  column?: number;
  size?: 'auto' | number;
  theme?: 'light' | 'dark' | 'both';
  content?: 'card' | 'full' | 'flex' | 'grid' | 'wide' | 'scoped' | 'dialog' | 'tall';
  screens?: number;
};
async function framed(page: Page, options: Framed) {
  await page.goto('/');
  await page.evaluate(async (options) => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountFramedMockup(options);
  }, options);
  await expect(page.locator('[data-probe]').first()).toBeVisible();
}
const box = async (page: Page, selector: string, index = 0) =>
  (await page.locator(selector).nth(index).boundingBox())!;

test('a 390 stage in a narrow block scales to fit, and so does 1440, in either theme', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountMockup();
  });
  const stage = page.locator('[data-tmt-ds-scope]');
  await expect(stage.getByRole('button', { name: 'Inside stage' })).toBeVisible();
  // The 300px block less its rule and the well's 16px inset leaves 266px: 390 draws at 68%.
  expect((await stage.boundingBox())!.width).toBeCloseTo(266, 0);
  await expect(page.getByLabel('Scaled 68%')).toHaveText('68%');
  await page.getByRole('button', { name: '1440' }).click();
  await expect(page.getByRole('button', { name: '1440' })).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByLabel('Scaled 18%')).toHaveText('18%');
  await page.getByRole('button', { name: 'Dark' }).click();
  await expect(page.getByRole('button', { name: 'Dark' })).toHaveAttribute('aria-pressed', 'true');
  await expect(stage.locator('[data-theme=dark]')).toHaveCount(1);
  // Dark pressed again follows the viewer once more.
  await page.getByRole('button', { name: 'Dark' }).click();
  await expect(stage.locator('[data-theme]')).toHaveCount(0);
  expect((await stage.boundingBox())!.width).toBeCloseTo(266, 0);
  await expect(page.locator('iframe')).toHaveCount(0);
});

test('the host receives system, version and stage setting changes', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountConfigurableMockup();
  });
  await page.getByLabel('Design system', { exact: true }).selectOption('brio');
  await page.getByLabel('Design system version').selectOption('2.0.0');
  await page.getByRole('button', { name: '1440' }).click();
  await page.getByRole('button', { name: 'Dark' }).click();
  await expect(page.locator('[data-setting]')).toHaveText('brio@2.0.0:1440:dark');
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a mockup is a card with its toolbar always showing, set apart from the text at ${width} ${theme} (#7244)`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await framed(page, { column: width === 1440 ? 720 : 300 });
      const card = page.locator('.tmt-block-mockup');
      // Its own surface and rule, in the theme's tokens.
      const frame = await card.evaluate((node) => {
        const style = getComputedStyle(node);
        const token = (name: string) => {
          const probe = document.createElement('span');
          probe.style.color = `var(${name})`;
          node.append(probe);
          const color = getComputedStyle(probe).color;
          probe.remove();
          return color;
        };
        return {
          border: [style.borderTopStyle, style.borderTopColor === token('--tmt-ui-surface-rule')],
          surface: style.backgroundColor === token('--tmt-ui-surface-sheet'),
          dark: getComputedStyle(document.body).colorScheme,
        };
      });
      expect(frame.border).toEqual(['solid', true]);
      expect(frame.surface).toBe(true);
      // The toolbar shows without asking: the system, the sizes, the themes and Full screen.
      const toolbar = card.getByRole('toolbar', { name: 'Mockup settings' });
      await expect(toolbar).toBeVisible();
      await expect(toolbar.getByLabel('tmt-gui@0.1.0')).toHaveText('tmt-gui');
      await expect(toolbar.getByRole('group', { name: 'Size' }).getByRole('button')).toHaveText([
        'Auto',
        '390',
        '1440',
      ]);
      await expect(toolbar.getByRole('group', { name: 'Theme' }).getByRole('button')).toHaveText([
        'Light',
        'Dark',
        'Both',
      ]);
      await expect(toolbar.getByRole('button', { name: 'Full screen' })).toBeVisible();
      await expect(toolbar.getByRole('button', { name: 'Auto' })).toHaveAttribute(
        'aria-pressed',
        'true',
      );
      // The stage sits in the well, inside the card, under the toolbar.
      const [outer, bar, well, stage] = await Promise.all([
        box(page, '.tmt-block-mockup'),
        box(page, '.tmt-block-mockup-toolbar'),
        box(page, '.tmt-block-mockup-well'),
        box(page, '.tmt-block-mockup-stage'),
      ]);
      expect(well.y).toBeGreaterThanOrEqual(bar.y + bar.height);
      expect(well.y + well.height).toBeLessThanOrEqual(outer.y + outer.height);
      expect(stage.x - well.x).toBeCloseTo(16, 0);
      expect(well.x + well.width - (stage.x + stage.width)).toBeCloseTo(16, 0);
      // 24px from the text above and below.
      const blocks = page.locator('.tmt-block');
      const [before, mockup, after] = [
        await box(page, '.tmt-block', 0),
        await box(page, '.tmt-block', 1),
        await box(page, '.tmt-block', 2),
      ];
      expect(await blocks.count()).toBe(3);
      expect(Math.round(mockup.y - (before.y + before.height))).toBe(24);
      expect(Math.round(after.y - (mockup.y + mockup.height))).toBe(24);
      if (captures)
        await page.locator('.tmt-block-doc').screenshot({
          path: `${captures}/mockup-frame-${width}-${theme}.png`,
        });
    });

test('Auto draws a card at its natural size, centred, and as tall as it is (#7244)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await framed(page, { content: 'card' });
  const fit = await page.locator('.tmt-block-mockup-stage').evaluate((stage) => {
    const probe = stage.querySelector<HTMLElement>('[data-probe]')!.getBoundingClientRect();
    const rect = stage.getBoundingClientRect();
    const content = stage.firstElementChild as HTMLElement;
    return {
      width: Math.round(probe.width),
      left: Math.round(probe.left - rect.left),
      right: Math.round(rect.right - probe.right),
      stage: Math.round(rect.height),
      content: content.offsetHeight,
      transform: getComputedStyle(stage).transform,
    };
  });
  expect(fit.width).toBe(200);
  expect(Math.abs(fit.left - fit.right)).toBeLessThanOrEqual(1);
  expect(fit.stage).toBe(fit.content);
  expect(fit.content).toBe(80);
  expect(fit.transform).toBe('none');
  await expect(page.getByLabel(/^Scaled/)).toHaveCount(0);
});

test('a screen keeps its natural size after another one was shown (#9336)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await framed(page, { content: 'card', screens: 3 });
  const probe = page.locator('[data-screen="0"] [data-probe]');
  const before = await probe.boundingBox();
  expect(before!.width).toBe(200);
  await page.getByRole('button', { name: 'Next screen' }).click();
  await expect(probe).toBeHidden();
  await page.getByRole('button', { name: 'Previous screen' }).click();
  await expect(probe).toBeVisible();
  // A measure comes with the show; two frames are past it.
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
  );
  expect(await probe.boundingBox()).toEqual(before);
});

for (const content of ['full', 'flex', 'grid'] as const)
  test(`Auto gives a ${content} root the whole width instead of collapsing it (#7244)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await framed(page, { content });
    const widths = await page.locator('.tmt-block-mockup-stage').evaluate((stage) => ({
      probe: Math.round(stage.querySelector('[data-probe]')!.getBoundingClientRect().width),
      stage: Math.round(stage.getBoundingClientRect().width),
      height: Math.round(stage.getBoundingClientRect().height),
    }));
    // The column (720) less the rule and the well's inset.
    expect(widths.stage).toBe(686);
    expect(widths.probe).toBe(686);
    expect(widths.height).toBe(content === 'full' ? 80 : 40);
  });

for (const [name, content] of [
  ['a root', 'wide'],
  ['a design-system stage', 'scoped'],
] as const)
  test(`Auto scales ${name} wider than the column down to fit, whole (#7244)`, async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await framed(page, { column: 358, content });
    const well = await box(page, '.tmt-block-mockup-well');
    // The well's inner width (its 16px inset off) for a 700px root.
    const scale = (well.width - 32) / 700;
    expect(scale).toBeLessThan(0.6);
    await expect(page.getByLabel(`Scaled ${Math.round(scale * 100)}%`)).toHaveText(
      `${Math.round(scale * 100)}%`,
    );
    const [probe, viewport] = [
      await box(page, '[data-probe]'),
      await box(page, '.tmt-block-mockup-viewport'),
    ];
    // The whole root shows inside the well, scaled with its aspect kept; nothing is cut off.
    expect(probe.x).toBeGreaterThanOrEqual(well.x + 16 - 0.5);
    expect(probe.x + probe.width).toBeLessThanOrEqual(well.x + well.width - 16 + 0.5);
    expect(probe.width).toBeCloseTo(700 * scale, 0);
    expect(probe.height).toBeCloseTo(80 * scale, 0);
    expect(viewport.height).toBeCloseTo(80 * scale, 0);
    // Each part keeps its own width: scaled, never squeezed.
    for (const part of await page.locator('[data-part]').all())
      expect(await part.evaluate((node) => (node as HTMLElement).offsetWidth)).toBe(
        Number(await part.getAttribute('data-part')),
      );
  });

test('an open dialog in a stage draws whole, at its own height (#7244)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await framed(page, { column: 720, size: 390, content: 'dialog' });
  const dialog = page.getByRole('dialog', { name: 'Probe dialog' });
  await expect(dialog).toBeVisible();
  // The content behind is one line, yet the stage grows to the dialog: nothing of it is cut off.
  await expect
    .poll(() =>
      dialog.evaluate((node) => {
        const stage = node.closest('.tmt-block-mockup-stage')!.getBoundingClientRect();
        const rect = node.getBoundingClientRect();
        return (
          rect.top >= stage.top - 0.5 &&
          rect.bottom <= stage.bottom + 0.5 &&
          node.scrollHeight <= node.clientHeight + 1 &&
          rect.height >= 300
        );
      }),
    )
    .toBe(true);
});

test('Auto measures again when a part deep in the content changes width (#7244)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await framed(page, { column: 358, content: 'scoped' });
  const label = page.getByLabel(/^Scaled \d+%$/);
  await expect(label).toBeVisible();
  const before = await label.textContent();
  // A grandchild of the stage's root grows: the root keeps its size, so only its subtree tells.
  await page.locator('[data-part="432"]').evaluate((node) => {
    (node as HTMLElement).style.width = '900px';
  });
  await expect(label).not.toHaveText(before!);
  // The whole 1168px root now scales into the well's inner width.
  const well = await box(page, '.tmt-block-mockup-well');
  await expect(label).toHaveText(`${Math.round(((well.width - 32) / (240 + 28 + 900)) * 100)}%`);
});

test('390 in a 720 column draws at its own width, centred, as tall as its content (#7244)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await framed(page, { size: 390, content: 'tall' });
  const [well, viewport] = [
    await box(page, '.tmt-block-mockup-well'),
    await box(page, '.tmt-block-mockup-viewport'),
  ];
  expect(Math.round(viewport.width)).toBe(390);
  expect(Math.abs(viewport.x - well.x - (well.x + well.width - viewport.x - viewport.width))).toBe(
    0,
  );
  expect(Math.round(viewport.height)).toBe(900);
  await expect(page.getByLabel(/^Scaled/)).toHaveCount(0);
});

test('1440 in a 720 column scales to the column, with no clipping or empty band, and opens at full size (#7244)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await framed(page, { size: 1440, content: 'tall' });
  const scaled = await page.locator('.tmt-block-mockup-viewport').evaluate((viewport) => {
    const stage = viewport.firstElementChild as HTMLElement;
    const content = stage.firstElementChild as HTMLElement;
    const rect = viewport.getBoundingClientRect();
    const drawn = stage.getBoundingClientRect();
    return {
      width: rect.width,
      height: rect.height,
      drawn: [drawn.width, drawn.height],
      content: content.offsetHeight,
    };
  });
  const scale = 686 / 1440;
  expect(scaled.width).toBeCloseTo(686, 0);
  // The viewport is the scaled stage exactly: nothing cut off, nothing empty under it.
  expect(scaled.height).toBeCloseTo(scaled.content * scale, 0);
  expect(scaled.drawn[0]).toBeCloseTo(686, 0);
  expect(scaled.drawn[1]).toBeCloseTo(scaled.height, 0);
  await expect(page.getByLabel('Scaled 48%')).toHaveText('48%');
  const open = page.getByRole('button', { name: 'Full screen' });
  // Closed, the block is no dialog; full screen lifts this same block, its content kept (#7449).
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page
    .getByRole('button', { name: 'Inside stage' })
    .evaluate((node) => ((node as HTMLElement).dataset.kept = 'yes'));
  await open.click();
  const view = page.getByRole('dialog', { name: 'tmt-gui mockup at full size' });
  const stage = view.locator('[data-tmt-ds-scope]');
  await expect(stage.getByRole('button', { name: 'Inside stage' })).toHaveAttribute(
    'data-kept',
    'yes',
  );
  // Measured once the dialog has finished opening (it scales in).
  await expect
    .poll(() => stage.evaluate((node) => Math.round(node.getBoundingClientRect().width)))
    .toBe(1440);
  expect(await stage.evaluate((node) => getComputedStyle(node).transform)).toBe('none');
  expect(await stage.evaluate((node) => node.clientHeight)).toBe(900);
  const viewport = view.locator('.tmt-block-mockup-well');
  expect(await viewport.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
  await expect(view.getByRole('button', { name: 'Close full screen' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(view).toHaveCount(0);
  await expect(open).toBeFocused();
});

for (const width of [1440, 390])
  test(`Both draws Light then Dark, ${width === 1440 ? 'side by side' : 'stacked'} at ${width} (#7244)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await framed(page, { column: width === 1440 ? 720 : 300, theme: 'both' });
    const figures = page.locator('.tmt-block-mockup-figure');
    await expect(figures).toHaveCount(2);
    await expect(figures.locator('figcaption')).toHaveText(['Light', 'Dark']);
    await expect(figures.nth(0).locator('[data-theme]')).toHaveAttribute('data-theme', 'light');
    await expect(figures.nth(1).locator('[data-theme]')).toHaveAttribute('data-theme', 'dark');
    // Each stage paints its own theme's paper, so Dark reads as dark beside Light.
    const papers = await figures
      .locator('[data-theme]')
      .evaluateAll((stages) => stages.map((stage) => getComputedStyle(stage).backgroundColor));
    expect(papers[0]).not.toBe(papers[1]);
    expect(papers.every((paper) => paper !== 'rgba(0, 0, 0, 0)')).toBe(true);
    const [light, dark] = [
      await box(page, '.tmt-block-mockup-figure', 0),
      await box(page, '.tmt-block-mockup-figure', 1),
    ];
    if (width === 1440) {
      expect(Math.round(dark.y)).toBe(Math.round(light.y));
      expect(Math.round(dark.x - (light.x + light.width))).toBe(16);
    } else {
      expect(Math.round(dark.x)).toBe(Math.round(light.x));
      expect(dark.y).toBeGreaterThan(light.y + light.height);
    }
    if (captures)
      await page.locator('.tmt-block-doc').screenshot({
        path: `${captures}/mockup-both-${width}.png`,
      });
  });
