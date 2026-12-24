import { expect, test, type Page } from '@playwright/test';
import { controlRadii, focusFrames, textAtSurfaceEdge } from './audits.js';

const shortcut = (page: Page) =>
  page
    .evaluate(() => /Mac|iPhone|iPad|iPod/.test(navigator.platform))
    .then((command) => (command ? 'Meta+k' : 'Control+k'));
const observe = (page: Page, value: string) =>
  page.evaluate((detail) => {
    window.dispatchEvent(new CustomEvent('topbar-fixture-status', { detail }));
  }, value);

const pill = (page: Page) => page.getByRole('button', { name: /^tmt · / });
const menu = (page: Page) => page.locator('nav.tmt-ui-rail');
const openMenu = async (page: Page) => {
  if ((await pill(page).getAttribute('aria-expanded')) !== 'true') await pill(page).click();
  await expect(menu(page)).toBeVisible();
};

// The bar keeps the route's own controls; Search, the theme and Remote's status live in the menu
// the pill opens (#7026).
for (const renderer of ['react', 'native', 'hosted'])
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      test(`${renderer} common top bar ${width} ${theme}: order, the menu's foot and search focus`, async ({
        page,
      }) => {
        await page.setViewportSize({ width, height: 992 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await page.goto(`/?frame=topbar&renderer=${renderer}&theme=${theme}`);
        const bar = page.locator('.tmt-ui-topbar');
        await expect(bar).toHaveCount(1);
        await expect(bar).toHaveCSS('height', width === 390 ? '56px' : '62px');
        const opener = pill(page);
        const action = bar.getByRole('button', { name: 'Module action', exact: true });
        const status = bar.getByText('Live', { exact: true });
        await expect(opener).toHaveAccessibleName('tmt · Home');
        const boxes = await Promise.all([opener, status, action].map((item) => item.boundingBox()));
        for (let i = 1; i < boxes.length; i++)
          expect(boxes[i]!.x).toBeGreaterThanOrEqual(boxes[i - 1]!.x + boxes[i - 1]!.width);
        for (const name of [/^Search/, /^Theme/, /^Remote/])
          await expect(bar.getByRole('button', { name })).toHaveCount(0);
        // The foot: TMT settings, the theme and this browser's pairing with Remote's live sessions.
        await openMenu(page);
        const pairing = menu(page).locator('.tmt-ui-rail-pairing');
        await expect(pairing).toHaveText('Paired · 6 live sessions');
        await expect(pairing).toHaveAttribute('href', '/settings');
        await observe(page, 'zero');
        await expect(pairing).toHaveText('Paired');
        // Unconfirmed, only the owner's answer says paired; the hosted fixture has none.
        // Remote's own sheet takes the room of everything that is `hidden`.
        await page.addStyleTag({ content: '[hidden] { display: none !important; }' });
        const paired = await opener.boundingBox();
        await observe(page, 'unknown');
        await expect(pairing).toHaveText(renderer === 'hosted' ? 'Not paired' : 'Paired');
        // The pairing is known after the first frame: the dot comes without moving the bar.
        if (renderer === 'hosted')
          await expect(opener.locator('.tmt-ui-shell-open-dot')).toBeHidden();
        expect(await opener.boundingBox()).toEqual(paired);
        // Hidden with the menu once search opens; it still mirrors the dialog's state.
        const search = menu(page).getByRole('button', {
          name: 'Search TMT',
          exact: true,
          includeHidden: true,
        });
        await expect(search).toHaveAttribute('aria-haspopup', 'dialog');
        await search.click();
        const dialog = page.getByRole('dialog', { name: 'Search TMT', exact: true });
        await expect(dialog).toBeVisible();
        // The root reports its dialog's state, and the field mirrors it (#5253). The menu closes as
        // the dialog takes focus, so focus comes back to the pill.
        await expect(search).toHaveAttribute('aria-expanded', 'true');
        await expect(
          dialog.getByRole('button', { name: 'Colab pages', exact: true }),
        ).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(opener).toBeFocused();
        await expect(opener).toHaveAttribute('aria-expanded', 'false');
        await expect(search).toHaveAttribute('aria-expanded', 'false');
        await page.keyboard.press(await shortcut(page));
        await expect(dialog).toBeVisible();
        await dialog.getByLabel('Search', { exact: true }).fill('digest');
        await expect(dialog.getByRole('button', { name: 'Digest', exact: true })).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(opener).toBeFocused();
        // The closed bar's focus stops are the pill and the route's own action, in that order: the
        // menu's controls are hidden with it, and the bar holds no Search, Theme or Remote (#7026).
        const stops = await bar.evaluate((node) =>
          Array.from(
            node.querySelectorAll<HTMLElement>(':is(button, a[href], input, select, textarea)'),
          )
            .filter((element) => element.getBoundingClientRect().width > 0)
            .map((element) => element.getAttribute('aria-label') ?? element.textContent?.trim()),
        );
        expect(stops).toEqual(['tmt · Home', 'Module action']);
        const frames = await focusFrames(page, '.tmt-ui-topbar');
        expect(frames.checked).toBe(2);
        expect(frames.clipped).toEqual([]);
        expect(frames.doubled).toEqual([]);
        expect(await textAtSurfaceEdge(page, '.tmt-ui-topbar')).toEqual([]);
        expect((await controlRadii(page, '.tmt-ui-topbar')).off).toEqual([]);
      });

for (const renderer of ['react', 'native', 'hosted']) {
  test(`${renderer}: the menu's theme uses the existing preference and Auto follows the device`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' });
    await page.goto(`/?frame=topbar&renderer=${renderer}&theme=light`);
    await openMenu(page);
    const themes = menu(page).getByRole('group', { name: 'Theme', exact: true });
    const choice = (name: string) => themes.getByRole('button', { name, exact: true });
    await expect(choice('Light')).toHaveAttribute('aria-pressed', 'true');
    await choice('Dark').click();
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
    expect(await page.evaluate(() => localStorage.getItem('tmt-ui-theme'))).toBe('dark');
    await expect(choice('Dark')).toHaveAttribute('aria-pressed', 'true');
    await expect(choice('Light')).toHaveAttribute('aria-pressed', 'false');
    await choice('Auto').click();
    await expect(page.locator('html')).not.toHaveAttribute('data-theme');
    expect(await page.evaluate(() => localStorage.getItem('tmt-ui-theme'))).toBe(null);
    await expect(choice('Auto')).toHaveAttribute('aria-pressed', 'true');
    // Choosing keeps the menu open.
    await expect(menu(page)).toBeVisible();
  });

  test(`${renderer}: closed root releases common listeners and the open menu`, async ({ page }) => {
    const errors: Error[] = [];
    page.on('pageerror', (error) => errors.push(error));
    await page.goto(`/?frame=topbar&renderer=${renderer}`);
    await openMenu(page);
    await expect(page.locator('.tmt-ui-shell')).toHaveAttribute('data-nav-open', '');
    await page.evaluate(() => window.dispatchEvent(new Event('topbar-fixture-hide')));
    await expect(page.locator('.tmt-ui-topbar')).toHaveCount(0);
    // The open menu goes with its root: no element keeps the open state, and no menu, scrim or
    // pill tip is left behind.
    await expect(page.locator('[data-nav-open]')).toHaveCount(0);
    await expect(page.locator('nav.tmt-ui-rail')).toHaveCount(0);
    await expect(page.locator('.tmt-ui-shell, .tmt-ui-rail-tip')).toHaveCount(0);
    // Its document listeners are gone too: Escape and a press reach nothing that throws.
    await page.keyboard.press('Escape');
    await page.mouse.click(5, 5);
    expect(errors).toEqual([]);
    await page.keyboard.press(await shortcut(page));
    await expect(page.getByRole('dialog', { name: 'Search TMT', exact: true })).toBeHidden();
    await expect(page.getByTestId('search-requests')).toHaveText('0');
  });
}

test('blocked storage preserves the current choice; untrusted Search opens nothing', async ({
  page,
}) => {
  await page.addInitScript(() =>
    Object.defineProperty(window, 'localStorage', {
      get() {
        throw new DOMException('Blocked', 'SecurityError');
      },
    }),
  );
  await page.goto('/?frame=topbar&renderer=native');
  await openMenu(page);
  const search = menu(page).getByRole('button', { name: 'Search TMT', exact: true });
  await search.evaluate((node) => (node as HTMLButtonElement).click());
  await expect(page.getByTestId('search-requests')).toHaveText('0');
  const dark = menu(page).getByRole('button', { name: 'Dark', exact: true });
  await dark.click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await expect(dark).toHaveAttribute('aria-pressed', 'true');
});

test('host route transition releases the old module action and installs one common bar', async ({
  page,
}) => {
  await page.goto('/?frame=topbar&renderer=hosted');
  await page.getByRole('button', { name: 'Module action', exact: true }).click();
  await expect(page.getByTestId('module-actions')).toHaveText('1');
  await page.keyboard.press(await shortcut(page));
  await page
    .getByRole('dialog', { name: 'Search TMT', exact: true })
    .getByRole('button', { name: 'Digest', exact: true })
    .click();
  await expect(page.getByRole('heading', { level: 1, name: 'Digest', exact: true })).toBeVisible();
  await expect(page.locator('.tmt-ui-topbar')).toHaveCount(1);
  await expect(page.getByRole('button', { name: 'Module action', exact: true })).toHaveCount(1);
  await page.getByRole('button', { name: 'Module action', exact: true }).click();
  await expect(page.getByTestId('module-actions')).toHaveText('2');
  await expect(pill(page)).toHaveCount(1);
  await openMenu(page);
  await expect(menu(page).locator('.tmt-ui-rail-pairing')).toHaveText('Paired · 6 live sessions');
});

test('a route load settling after root disposal cannot install a header or Search listener', async ({
  page,
}) => {
  await page.goto('/?frame=topbar&renderer=hosted&delay=true');
  await expect(page.locator('[data-native-topbar]')).toBeVisible();
  await expect(page.getByTestId('module-mounts')).toHaveText('0');
  await page.evaluate(() => window.dispatchEvent(new Event('topbar-fixture-hide')));
  await expect(page.locator('[data-native-topbar]')).toHaveCount(0);
  await page.evaluate(async () => {
    window.dispatchEvent(new Event('topbar-fixture-release'));
    await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
  });
  await expect(page.getByTestId('module-mounts')).toHaveText('0');
  await page.keyboard.press(await shortcut(page));
  await expect(page.getByTestId('search-requests')).toHaveText('0');
  await expect(page.locator('.tmt-ui-topbar')).toHaveCount(0);
});

test('the menu searches above Home, and the pill leads the bar on phones', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/?frame=topbar&renderer=native');
  await openMenu(page);
  const search = menu(page).getByRole('button', { name: 'Search TMT', exact: true });
  const home = menu(page).locator('a[data-id="home"]');
  const [searchBox, homeBox] = await Promise.all([search.boundingBox(), home.boundingBox()]);
  expect(searchBox!.y + searchBox!.height).toBeLessThan(homeBox!.y);
  await page.keyboard.press('Escape');
  await page.setViewportSize({ width: 390, height: 900 });
  const bar = page.locator('.tmt-ui-topbar');
  const opener = pill(page);
  // The pill names the module alone; `tmt · ` stays in its name.
  await expect(opener).toHaveAccessibleName('tmt · Home');
  await expect(opener.locator('.tmt-ui-shell-open-word')).toHaveCSS('position', 'absolute');
  const [barBox, pillBox] = await Promise.all([bar.boundingBox(), opener.boundingBox()]);
  const inset = await bar.evaluate((node) => parseFloat(getComputedStyle(node).paddingLeft));
  expect(pillBox!.x - barBox!.x).toBe(inset);
  await expect(bar.getByRole('button', { name: 'Search TMT' })).toHaveCount(0);
});

const railShortcut = (page: Page) =>
  page
    .evaluate(() => /Mac|iPhone|iPad|iPod/.test(navigator.platform))
    .then((command) => (command ? 'Meta+Backslash' : 'Control+Backslash'));

// The pill opens the whole menu over a page that never moves (#7026): nothing is drawn beside the
// page at rest, so the page takes the shell's whole width at every size.
for (const renderer of ['react', 'native', 'hosted'])
  test(`${renderer}: the pill floats the whole menu over a page that never moves`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    // A choice an earlier build stored is ignored.
    await page.addInitScript(() => localStorage.setItem('tmt-shell-rail', 'expanded'));
    await page.goto(`/?frame=topbar&renderer=${renderer}`);
    const shell = page.locator('.tmt-ui-shell');
    const rail = menu(page);
    const main = shell.locator('.tmt-ui-shell-main');
    const opener = pill(page);
    await expect(rail).toBeHidden();
    await expect(opener).toHaveAttribute('aria-expanded', 'false');
    await expect(opener).toHaveAttribute('aria-controls', (await rail.getAttribute('id'))!);
    await expect(opener).toHaveAttribute('aria-description', 'Paired');
    await expect(opener.locator('.tmt-ui-shell-open-dot')).toBeVisible();
    const fullWidth = (await shell.boundingBox())!.width;
    expect((await main.boundingBox())!.width).toBe(fullWidth);
    const before = await main.boundingBox();
    await opener.click();
    await expect(shell).toHaveAttribute('data-nav-open', '');
    await expect(opener).toHaveAttribute('aria-expanded', 'true');
    await expect(rail).toHaveCSS('position', 'fixed');
    const floated = (await rail.boundingBox())!;
    expect(floated.x).toBe(12);
    expect(floated.y).toBe(8);
    expect(floated.width).toBe(288);
    expect(floated.y + floated.height).toBe(900 - 12);
    // A light scrim dims the page behind it; the page does not move.
    expect(
      await shell.evaluate((node) => getComputedStyle(node, '::before').backgroundColor),
    ).not.toBe('rgba(0, 0, 0, 0)');
    expect(await main.boundingBox()).toEqual(before);
    await expect(
      rail.locator('.tmt-ui-rail-label').filter({ hasText: 'TMT settings' }),
    ).toBeVisible();
    expect(await rail.evaluate((node) => node.contains(document.activeElement))).toBe(true);
    // A press beside it closes it.
    await page.mouse.click(floated.x + floated.width + 200, 450);
    await expect(shell).not.toHaveAttribute('data-nav-open');
    await expect(rail).toBeHidden();
    expect(await main.boundingBox()).toEqual(before);
    // From the keyboard, focus shows on the current place; Escape returns it to the pill.
    await opener.press('Enter');
    await expect(rail.locator(':focus-visible')).toHaveCount(1);
    await page.keyboard.press('Escape');
    await expect(shell).not.toHaveAttribute('data-nav-open');
    await expect(opener).toBeFocused();
    // The head's close button closes it too and returns focus to the pill.
    await opener.click();
    await rail.getByRole('button', { name: 'Close menu', exact: true }).click();
    await expect(rail).toBeHidden();
    await expect(opener).toBeFocused();
    // Cmd/Ctrl+Backslash changes nothing, and nothing is stored.
    await page.keyboard.press(await railShortcut(page));
    await expect(rail).toBeHidden();
    expect(await page.evaluate(() => localStorage.getItem('tmt-shell-rail'))).toBe('expanded');
  });

test('the page keeps the whole width beside a centred column and on a narrower window', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/?frame=topbar&renderer=native');
  const shell = page.locator('.tmt-ui-shell');
  const main = shell.locator('.tmt-ui-shell-main');
  await main.evaluate((main) => {
    const column = document.createElement('div');
    column.setAttribute('data-shell-content-column', '');
    column.style.cssText = 'width:min(100%, 960px);margin-inline:auto';
    column.textContent = 'This line is the route content.';
    main.append(column);
  });
  const measure = () =>
    main.evaluate((node) => {
      const { left, width } = node.getBoundingClientRect();
      const rootLeft = node.closest('.tmt-ui-shell')!.getBoundingClientRect().left;
      return { left: left - rootLeft, width };
    });
  for (const width of [1440, 1000, 900]) {
    await page.setViewportSize({ width, height: 900 });
    await expect.poll(measure).toEqual({ left: 0, width: (await shell.boundingBox())!.width });
  }
});

test('a phone opens the same menu over the whole window', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(() => localStorage.setItem('tmt-shell-rail', 'collapsed'));
  await page.goto('/?frame=topbar&renderer=native');
  const shell = page.locator('.tmt-ui-shell');
  const opener = pill(page);
  await opener.click();
  const rail = menu(page);
  await expect(rail).toBeVisible();
  await expect(opener).toHaveAttribute('aria-expanded', 'true');
  expect(await rail.boundingBox()).toEqual({ x: 8, y: 8, width: 390 - 16, height: 844 - 16 });
  await expect(rail.getByRole('group', { name: 'Theme', exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(opener).toBeFocused();
  await expect(shell).not.toHaveAttribute('data-nav-open');
  // Wide again, the same pill opens the floating menu.
  await page.setViewportSize({ width: 1440, height: 900 });
  await opener.click();
  expect((await rail.boundingBox())!.width).toBe(288);
});

for (const renderer of ['react', 'native', 'hosted'])
  test(`${renderer}: route title belongs to the top bar left group`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 900 });
    await page.goto(`/?frame=topbar&renderer=${renderer}`);
    await expect(
      page.locator('.tmt-ui-topbar-navigation').getByRole('heading', { level: 1 }),
    ).toHaveText('Shared top bar');
  });

// These are shared-slot examples of the approved route identities, not product-route adoption.
const routeTitles = [
  ['home', 'Home'],
  ['colab-list', 'pm'],
  ['colab-page', 'Night design: editor hints and history cleanup'],
  ['colab-settings', 'Settings'],
  ['remote', 'Remote'],
  ['remote-members', 'Members'],
  ['digest', 'Digest'],
  ['settings', 'General'],
  ['reader', 'Weekly plan'],
  ['pair', 'tmt'],
] as const;
for (const renderer of ['react', 'native', 'hosted'])
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      for (const [identity, title] of routeTitles)
        test(`${renderer} route identity ${identity} ${width} ${theme}`, async ({ page }, info) => {
          await page.setViewportSize({ width, height: 992 });
          await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
          await page.goto(
            `/?frame=topbar&renderer=${renderer}&identity=${identity}&theme=${theme}`,
          );
          const bar = page.locator('.tmt-ui-topbar');
          const left = bar.locator('.tmt-ui-topbar-navigation');
          const heading = left.getByRole('heading', { level: 1 });
          await expect(heading).toBeVisible();
          await expect(page.getByRole('heading', { level: 1 })).toHaveCount(1);
          const current = heading.locator('.tmt-ui-topbar-title-current');
          await expect(current).toHaveText(title);
          await expect(current).toHaveCSS('font-weight', '600');
          await expect(current).toHaveCSS('text-overflow', 'ellipsis');
          const right = bar.locator('.tmt-ui-topbar-controls');
          const [leftBox, headingBox, rightBox] = await Promise.all([
            left.boundingBox(),
            heading.boundingBox(),
            right.boundingBox(),
          ]);
          expect(headingBox!.x).toBeGreaterThanOrEqual(leftBox!.x);
          expect(headingBox!.x + headingBox!.width).toBeLessThanOrEqual(rightBox!.x);
          for (const prefix of await heading.locator('.tmt-ui-topbar-title-prefix').all()) {
            if (width <= 900) await expect(prefix).toBeHidden();
            else {
              await expect(prefix).toBeVisible();
              await expect(prefix).toHaveCSS('font-weight', '400');
            }
          }
          if (identity === 'colab-page') {
            const chips = left.locator('.tmt-ui-topbar-title-chips');
            if (width <= 900) {
              await expect(chips).toBeHidden();
              expect(await current.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(
                true,
              );
            } else await expect(chips).toBeVisible();
          }
          if (identity === 'colab-page' || identity === 'reader') {
            const author = left.getByText('by Ben', { exact: true });
            if (width <= 900) await expect(author).toBeHidden();
            else {
              await expect(author).toBeVisible();
              await expect(author).toHaveCSS(
                'color',
                await heading
                  .locator('.tmt-ui-topbar-title-prefix')
                  .evaluate((node) => getComputedStyle(node).color),
              );
              if (identity === 'colab-page') {
                const pin = left.getByRole('button', { name: 'Pin page', exact: true });
                expect((await author.boundingBox())!.x).toBeGreaterThan(
                  (await pin.boundingBox())!.x,
                );
              }
            }
          }
          // The pill leads the left group, then the heading (#7026).
          const navBox = (await left.getByRole('button', { name: /^tmt · / }).boundingBox())!;
          expect(headingBox!.x).toBeGreaterThanOrEqual(navBox.x + navBox.width);
          await bar.screenshot({
            path: info.outputPath(`title-${identity}-${renderer}-${width}-${theme}.png`),
          });
        });

for (const width of [900, 901])
  test(`route title compact boundary ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 992 });
    await page.goto('/?frame=topbar&renderer=react&identity=colab-page');
    const bar = page.locator('.tmt-ui-topbar');
    const prefix = bar.locator('.tmt-ui-topbar-title-prefix');
    const chips = bar.locator('.tmt-ui-topbar-title-chips');
    if (width === 900) {
      await expect(prefix).toBeHidden();
      await expect(chips).toBeHidden();
    } else {
      await expect(prefix).toBeVisible();
      await expect(chips).toBeVisible();
    }
  });
