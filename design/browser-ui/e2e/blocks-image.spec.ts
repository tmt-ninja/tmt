import { expect, test } from '@playwright/test';

test('viewer traps focus, changes images and zoom, and restores focus', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountImages();
  });
  const open = page.getByRole('button', { name: 'Image 1: open viewer' });
  await open.click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText('First image');
  await dialog.press('ArrowRight');
  await expect(dialog).toContainText('Second image');
  await dialog.getByRole('button', { name: 'Zoom in' }).click();
  await expect(dialog).toContainText('125%');
  for (let i = 0; i < 6; i++) {
    await page.keyboard.press('Tab');
    expect(await dialog.evaluate((node) => node.contains(document.activeElement))).toBe(true);
  }
  await expect(dialog.getByRole('link', { name: 'Download image' })).toHaveAttribute(
    'download',
    'image',
  );
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(open).toBeFocused();
});

test('a scoped image viewer leaves controls outside its stage usable', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountScopedImages();
  });
  await page.getByRole('button', { name: 'Image 1: open viewer' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await expect
    .poll(async () => (await dialog.boundingBox())?.width ?? 0)
    .toBeGreaterThanOrEqual(389);
  await expect
    .poll(async () => (await dialog.boundingBox())?.height ?? 0)
    .toBeGreaterThanOrEqual(359);
  await page.getByRole('button', { name: 'Outside', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Outside clicked' })).toBeVisible();
  await expect(dialog).toBeVisible();
  expect(await dialog.evaluate((node) => !!node.closest('[data-tmt-ds-scope]'))).toBe(true);
});

test('the viewer fills a phone viewport and offers its close control', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountImages();
  });
  await page.getByRole('button', { name: 'Image 1: open viewer' }).click();
  const dialog = page.getByRole('dialog');
  await expect
    .poll(async () => (await dialog.boundingBox())?.width ?? 0)
    .toBeGreaterThanOrEqual(389);
  await expect
    .poll(async () => (await dialog.boundingBox())?.height ?? 0)
    .toBeGreaterThanOrEqual(843);
  expect((await dialog.boundingBox())!.x).toBeCloseTo(0, 0);
  expect((await dialog.boundingBox())!.y).toBeCloseTo(0, 0);
  await dialog.getByRole('button', { name: 'Close' }).click();
  await expect(dialog).toHaveCount(0);
});

test('single layout returns focus to the opened image after navigating the viewer', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountImages('single');
  });
  const first = page.getByRole('button', { name: 'Image 1: open viewer' });
  await expect(page.getByRole('button', { name: 'Image 2: open viewer' })).toBeHidden();
  await first.click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('button', { name: 'Next image' }).click();
  await expect(dialog).toContainText('Second image');
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(first).toBeFocused();
});

// #6969: a wide image opens fitted to the window, shows its own pixels on request and then pans.
test('a wide image opens fitted, shows 1:1, pans by drag, wheel and keys, and zooms about the pointer', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  // Geometry is read at rest, not during the dialog's entrance.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountWideImages();
  });
  const open = page.getByRole('button', { name: 'Image 1: open viewer' });
  await open.click();
  const dialog = page.getByRole('dialog', { name: 'Wide first' });
  const canvas = dialog.locator('.tmt-block-image-viewer-canvas');
  const image = dialog.getByAltText('Wide one');
  await expect(image).toBeVisible();
  // The viewer takes the window, less the layer gutter (8px a side).
  const frame = (await dialog.boundingBox())!;
  expect(frame.width).toBeCloseTo(1280 - 16, 0);
  expect(frame.height).toBeCloseTo(800 - 16, 0);
  const area = (await canvas.boundingBox())!;
  const box = async () => (await image.boundingBox())!;
  // Fitted: all of it inside the canvas, as wide or as tall as the canvas.
  const fitted = await box();
  expect(fitted.x).toBeGreaterThanOrEqual(area.x - 0.5);
  expect(fitted.y).toBeGreaterThanOrEqual(area.y - 0.5);
  expect(fitted.x + fitted.width).toBeLessThanOrEqual(area.x + area.width + 0.5);
  expect(fitted.y + fitted.height).toBeLessThanOrEqual(area.y + area.height + 0.5);
  expect(
    Math.min(Math.abs(fitted.width - area.width), Math.abs(fitted.height - area.height)),
  ).toBeLessThan(1);
  await expect(dialog.getByRole('button', { name: 'Zoom out' })).toBeDisabled();

  await dialog.getByRole('button', { name: 'Actual size' }).click();
  await expect(dialog.getByText('100%', { exact: true })).toBeVisible();
  expect((await box()).width).toBeCloseTo(2400, 0);
  // A real drag moves the image with the pointer.
  const start = await box();
  const middle = { x: area.x + area.width / 2, y: area.y + area.height / 2 };
  await page.mouse.move(middle.x, middle.y);
  await page.mouse.down();
  await page.mouse.move(middle.x - 300, middle.y - 200, { steps: 6 });
  await page.mouse.up();
  const dragged = await box();
  expect(dragged.x - start.x).toBeCloseTo(-300, 0);
  expect(dragged.y - start.y).toBeCloseTo(-200, 0);
  // A wheel or two-finger trackpad scroll pans it too.
  await page.mouse.wheel(150, 100);
  await expect.poll(async () => Math.round((await box()).x - dragged.x)).toBe(-150);
  expect((await box()).y - dragged.y).toBeCloseTo(-100, 0);
  // While the image is larger than the canvas, an arrow pans it and keeps the image.
  const keyed = await box();
  await page.keyboard.press('ArrowLeft');
  expect((await box()).x - keyed.x).toBeCloseTo(48, 0);
  await expect(dialog).toBeVisible();
  // It cannot be dragged off its edge: its left edge stops at the canvas's.
  await page.mouse.move(middle.x, middle.y);
  await page.mouse.down();
  await page.mouse.move(middle.x + 600, middle.y, { steps: 4 });
  await page.mouse.move(middle.x + 1200, middle.y, { steps: 4 });
  await page.mouse.up();
  expect((await box()).x).toBeCloseTo(area.x, 0);
  // Ctrl+wheel (a trackpad pinch) zooms about the pointer: the pixel under it stays put.
  const point = { x: area.x + 200, y: area.y + 150 };
  await page.mouse.move(point.x, point.y);
  const before = await box();
  const u = (point.x - before.x) / before.width;
  const v = (point.y - before.y) / before.height;
  await page.keyboard.down('Control');
  await page.mouse.wheel(0, -100);
  await page.keyboard.up('Control');
  await expect.poll(async () => (await box()).width).toBeGreaterThan(before.width * 1.3);
  const after = await box();
  expect(after.x + u * after.width).toBeCloseTo(point.x, 0);
  expect(after.y + v * after.height).toBeCloseTo(point.y, 0);
  // A double-click fits it again; at fit the arrows change image.
  await canvas.dblclick();
  await expect(dialog.getByRole('button', { name: 'Actual size' })).toBeVisible();
  expect((await box()).width).toBeCloseTo(fitted.width, 0);
  await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('dialog', { name: 'Wide second' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(open).toBeFocused();
});

test.describe('on a touch screen', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 } });
  test('a swipe at fit changes image, a pinch zooms and one finger then pans', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.goto('/');
    await page.evaluate(async () => {
      const fixture = '/blocks-harness.tsx';
      (await import(fixture)).mountWideImages();
    });
    await page.getByRole('button', { name: 'Image 1: open viewer' }).tap();
    await expect(page.getByRole('dialog', { name: 'Wide first' })).toBeVisible();
    const canvas = page.locator('.tmt-block-image-viewer-canvas');
    const area = (await canvas.boundingBox())!;
    const c = { x: area.x + area.width / 2, y: area.y + area.height / 2 };
    const cdp = await page.context().newCDPSession(page);
    const touch = (type: string, points: [number, number][]) =>
      cdp.send('Input.dispatchTouchEvent', {
        type: type as 'touchStart' | 'touchMove' | 'touchEnd',
        touchPoints: points.map(([x, y], id) => ({ x, y, id })),
      });
    const gesture = async (from: [number, number][], to: [number, number][]) => {
      await touch('touchStart', from);
      for (let step = 1; step <= 6; step++)
        await touch(
          'touchMove',
          from.map(([x, y], at) => [
            x + ((to[at]![0] - x) * step) / 6,
            y + ((to[at]![1] - y) * step) / 6,
          ]),
        );
      await touch('touchEnd', []);
    };
    await gesture([[c.x + 90, c.y]], [[c.x - 90, c.y]]);
    const dialog = page.getByRole('dialog', { name: 'Wide second' });
    await expect(dialog).toBeVisible();
    const image = dialog.getByAltText('Wide two');
    const fit = Number(await canvas.getAttribute('data-scale'));
    await gesture(
      [
        [c.x - 40, c.y],
        [c.x + 40, c.y],
      ],
      [
        [c.x - 140, c.y],
        [c.x + 140, c.y],
      ],
    );
    await expect
      .poll(async () => Number(await canvas.getAttribute('data-scale')))
      .toBeCloseTo(fit * 3.5, 2);
    const pinched = (await image.boundingBox())!;
    await gesture([[c.x, c.y]], [[c.x + 60, c.y + 20]]);
    const panned = (await image.boundingBox())!;
    expect(panned.x - pinched.x).toBeCloseTo(60, 0);
    await expect(dialog).toBeVisible();
  });
});

test('a preview fits until the exact original resolves and never becomes the download', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto('/');
  const harness = await page.evaluateHandle(async () => {
    const fixture = '/blocks-harness.tsx';
    return (await import(fixture)).mountWideImages(true);
  });
  await page.getByRole('button', { name: 'Image 1: open viewer' }).click();
  const dialog = page.getByRole('dialog');
  const canvas = dialog.locator('.tmt-block-image-viewer-canvas');
  const originalSize = dialog.getByRole('button', { name: 'Actual size' });
  const image = dialog.getByRole('img');
  await expect.poll(() => harness.evaluate((fixture) => fixture.requested(0))).toBe(true);
  await expect.poll(() => image.evaluate((node) => (node as HTMLImageElement).naturalWidth)).toBe(300);
  await expect(originalSize).toBeDisabled();
  await expect(canvas).not.toHaveAttribute('data-scale', /.+/);
  await expect(dialog.getByRole('link', { name: /Download/ })).toHaveCount(0);
  await dialog.getByRole('button', { name: 'Next image' }).click();
  await expect.poll(() => harness.evaluate((fixture) => fixture.requested(1))).toBe(true);
  expect(await harness.evaluate((fixture) => fixture.cancelled(0))).toBe(true);
  await harness.evaluate((fixture) => fixture.resolve(0));
  await expect(image).toHaveAttribute('alt', 'Wide two');
  const preview = await image.getAttribute('src');
  await expect(originalSize).toBeDisabled();
  await harness.evaluate((fixture) => fixture.resolve(1));
  await expect.poll(() => image.evaluate((node) => (node as HTMLImageElement).naturalWidth)).toBe(2400);
  await expect(originalSize).toBeEnabled();
  expect(Number(await canvas.getAttribute('data-scale'))).toBeLessThan(1);
  await originalSize.click();
  await expect(canvas).toHaveAttribute('data-scale', '1.000');
  const download = dialog.getByRole('link', { name: /Download/ });
  await expect(download).toHaveAttribute('href', (await image.getAttribute('src'))!);
  expect(await download.getAttribute('href')).not.toBe(preview);
});
