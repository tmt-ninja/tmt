import { expect, test } from '@playwright/test';
import { fileURLToPath } from 'node:url';

const fixturePath = `/@fs${fileURLToPath(new URL('../test/fixtures/topbar-ready', import.meta.url))}`;

for (const scenario of ['nativeReadiness', 'hostedReadiness', 'reactReadiness'] as const)
  test(`top bar readiness: ${scenario}`, async ({ page }) => {
    const errors: string[] = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await page.goto(`${fixturePath}.html`);
    const result = await page.evaluate(
      async ({ name, path }) => {
        const fixture = await import(/* @vite-ignore */ path);
        return fixture[name]();
      },
      { name: scenario, path: `${fixturePath}.tsx` },
    );
    if (scenario === 'nativeReadiness')
      expect(result).toEqual({
        states: [false, true, true, false, true, false, false],
        railSearchRows: [0, 1, 0],
        barsBeforeAdoption: 0,
        action: 'Native action',
        missingRefused: true,
        clearedRefused: true,
        disposedRefused: true,
      });
    else if (scenario === 'hostedReadiness')
      expect(result).toEqual({
        before: false,
        barAtFirstPaint: 1,
        installed: true,
        stale: false,
        cleared: false,
        disposed: false,
        readings: [false, true, false, true, false, false],
        disposalReadings: [false],
        action: 'Second action',
        clearedRefused: true,
      });
    else
      expect(result).toEqual({
        outside: false,
        absent: false,
        legacy: 'Legacy header',
        installed: true,
        action: 'React action',
        cleared: false,
        barsAfterClear: 0,
      });
    expect(errors).toEqual([]);
    expect(await page.locator('.tmt-ui-shell').count()).toBe(0);
  });

test("a module's notices row stays under a top bar drawn late, leaves with its suspended module and has no box while empty", async ({
  page,
}) => {
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${fixturePath}.html`);
  const result = await page.evaluate(async (path) => {
    const fixture = await import(/* @vite-ignore */ path);
    return fixture.noticeRow();
  }, `${fixturePath}.tsx`);
  const shown = { parts: ['top bar', 'notices'], underHeader: true, insideBar: true };
  const elsewhere = { parts: ['top bar'], said: false };
  expect(result).toEqual({
    before: ['placeholder', 'notices'],
    late: shown,
    mountedElsewhere: elsewhere,
    back: shown,
    resumedElsewhere: elsewhere,
    empty: { parts: ['top bar', 'notices'], rowHeight: 0, barAsWithoutARow: true },
  });
  expect(errors).toEqual([]);
});

test('the open leading menu keeps focus when a refresh changes its shape', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${fixturePath}.html`);
  const result = await page.evaluate(async (path) => {
    const fixture = await import(/* @vite-ignore */ path);
    return fixture.leadingMenuFocusDuringRefresh();
  }, `${fixturePath}.tsx`);
  expect(result).toEqual({
    focusedAtOpen: true,
    replaced: true,
    focusedAfterRefresh: true,
    stillOpen: true,
  });
});
