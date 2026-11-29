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

for (const renderer of ['react', 'native', 'hosted'])
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      test(`${renderer} common top bar ${width} ${theme}: order, modal and search focus`, async ({
        page,
      }) => {
        await page.setViewportSize({ width, height: 992 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await page.goto(`/?frame=topbar&renderer=${renderer}&theme=${theme}`);
        const bar = page.locator('.tmt-ui-topbar');
        await expect(bar).toHaveCount(1);
        await expect(bar).toHaveCSS('height', width === 390 ? '56px' : '62px');
        const themeControl = bar.getByRole('button', { name: /^Theme:/ });
        const remote = bar.getByRole('button', { name: 'Remote: 6 live sessions', exact: true });
        const action = bar.getByRole('button', { name: 'Module action', exact: true });
        const status = bar.getByText('Live', { exact: true });
        const boxes = await Promise.all(
          [status, themeControl, remote, action].map((item) => item.boundingBox()),
        );
        for (let i = 1; i < boxes.length; i++)
          expect(boxes[i]!.x).toBeGreaterThanOrEqual(boxes[i - 1]!.x + boxes[i - 1]!.width);
        await expect(remote.locator('.tmt-ui-count')).toHaveText('6');
        await remote.click();
        const remoteDialog = page.getByRole('dialog', { name: 'Remote', exact: true });
        await expect(remoteDialog).toBeVisible();
        await expect(remoteDialog).toContainText('Remote: 6 live sessions');
        await remoteDialog.dispatchEvent('keydown', { key: 'Escape' });
        await expect(remoteDialog).toBeVisible();
        await expect(remoteDialog.getByRole('link', { name: 'Remote settings' })).toHaveAttribute(
          'href',
          '/settings',
        );
        await page.keyboard.press('Escape');
        await expect(remoteDialog).toBeHidden();
        await expect(remote).toBeFocused();
        await observe(page, 'zero');
        const zero = bar.getByRole('button', { name: 'Remote: no live sessions', exact: true });
        await expect(zero).toBeFocused();
        await expect(zero.locator('.tmt-ui-count')).toBeHidden();
        await observe(page, 'unknown');
        const unknown = bar.getByRole('button', {
          name: 'Remote: session count unconfirmed',
          exact: true,
        });
        await expect(unknown).toBeFocused();
        await expect(unknown.locator('.tmt-ui-count')).toBeHidden();
        await unknown.click();
        await expect(remoteDialog).toContainText('session count unconfirmed');
        await remoteDialog.getByRole('button', { name: 'Close' }).click();
        const search =
          width === 390
            ? bar.getByRole('button', { name: 'Search TMT', exact: true })
            : page
                .locator('nav.tmt-ui-rail')
                .getByRole('button', { name: 'Search TMT', exact: true });
        await expect(search).toHaveAttribute('aria-haspopup', 'dialog');
        await search.click();
        const dialog = page.getByRole('dialog', { name: 'Search TMT', exact: true });
        await expect(dialog).toBeVisible();
        // The root reports its dialog's state; both Search buttons mirror it (#5253).
        const searchButtons = page.getByRole('button', { name: 'Search TMT', exact: true });
        for (const button of await searchButtons.all())
          await expect(button).toHaveAttribute('aria-expanded', 'true');
        await expect(
          dialog.getByRole('button', { name: 'Colab pages', exact: true }),
        ).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(search).toBeFocused();
        await expect(search).toHaveAttribute('aria-expanded', 'false');
        await page.keyboard.press(await shortcut(page));
        await expect(search).toHaveAttribute('aria-expanded', 'true');
        await dialog.getByLabel('Search', { exact: true }).fill('digest');
        await expect(dialog.getByRole('button', { name: 'Digest', exact: true })).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(search).toBeFocused();
        await expect(search).toHaveAttribute('aria-expanded', 'false');
        const frames = await focusFrames(page, '.tmt-ui-topbar');
        expect(frames.checked).toBeGreaterThan(2);
        expect(frames.clipped).toEqual([]);
        expect(frames.doubled).toEqual([]);
        expect(await textAtSurfaceEdge(page, '.tmt-ui-topbar')).toEqual([]);
        expect((await controlRadii(page, '.tmt-ui-topbar')).off).toEqual([]);
      });

for (const renderer of ['react', 'native', 'hosted']) {
  test(`${renderer}: theme uses the existing preference and System follows the device`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' });
    await page.goto(`/?frame=topbar&renderer=${renderer}&theme=light`);
    const menu = page.getByRole('menu', { name: /^Theme:/ });
    await page.getByRole('button', { name: /^Theme:/ }).click();
    await menu.getByRole('menuitemradio', { name: 'Dark', exact: true }).click();
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
    expect(await page.evaluate(() => localStorage.getItem('tmt-ui-theme'))).toBe('dark');
    await page.getByRole('button', { name: 'Theme: dark', exact: true }).click();
    await expect(menu.getByRole('menuitemradio', { name: 'Dark', exact: true })).toHaveAttribute(
      'aria-checked',
      'true',
    );
    await menu.getByRole('menuitemradio', { name: 'System', exact: true }).click();
    await expect(page.locator('html')).not.toHaveAttribute('data-theme');
    expect(await page.evaluate(() => localStorage.getItem('tmt-ui-theme'))).toBe(null);
    await expect(page.getByRole('button', { name: 'Theme: system', exact: true })).toBeFocused();
  });

  test(`${renderer}: closed root releases common listeners and active menu`, async ({ page }) => {
    await page.goto(`/?frame=topbar&renderer=${renderer}`);
    await page.getByRole('button', { name: /^Theme:/ }).click();
    await expect(page.getByRole('menu', { name: /^Theme:/ })).toBeVisible();
    await page.evaluate(() => window.dispatchEvent(new Event('topbar-fixture-hide')));
    await expect(page.locator('.tmt-ui-topbar')).toHaveCount(0);
    await expect(page.locator('.tmt-ui-menu-surface[open]')).toHaveCount(0);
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
  const search = page.getByRole('button', { name: 'Search TMT', exact: true });
  await search.evaluate((node) => (node as HTMLButtonElement).click());
  await expect(page.getByTestId('search-requests')).toHaveText('0');
  await page.getByRole('button', { name: /^Theme:/ }).click();
  await page.getByRole('menuitemradio', { name: 'Dark', exact: true }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await expect(page.getByRole('button', { name: 'Theme: dark', exact: true })).toBeVisible();
  // The side menu needs no storage: a wide screen shows the collapsed rail (#6833, #6997).
  await expect(page.locator('.tmt-ui-shell')).toHaveAttribute('data-rail', 'collapsed');
});

test('host route transition releases the old module action and installs one common bar', async ({
  page,
}) => {
  await page.goto('/?frame=topbar&renderer=hosted');
  await page.getByRole('button', { name: 'Module action', exact: true }).click();
  await expect(page.getByTestId('module-actions')).toHaveText('1');
  await page.getByRole('button', { name: 'Search TMT', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Search TMT', exact: true })
    .getByRole('button', { name: 'Digest', exact: true })
    .click();
  await expect(page.getByRole('heading', { level: 1, name: 'Digest', exact: true })).toBeVisible();
  await expect(page.locator('.tmt-ui-topbar')).toHaveCount(1);
  await expect(page.getByRole('button', { name: 'Module action', exact: true })).toHaveCount(1);
  await page.getByRole('button', { name: 'Module action', exact: true }).click();
  await expect(page.getByTestId('module-actions')).toHaveText('2');
  await expect(
    page.getByRole('button', { name: 'Remote: 6 live sessions', exact: true }),
  ).toHaveCount(1);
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

test('global search lives above Home and remains beside navigation on phones', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/?frame=topbar&renderer=native');
  const rail = page.locator('nav.tmt-ui-rail');
  const search = rail.getByRole('button', { name: 'Search TMT', exact: true });
  const home = rail.locator('a[data-id="home"]');
  await expect(search).toBeVisible();
  const [searchBox, homeBox] = await Promise.all([search.boundingBox(), home.boundingBox()]);
  expect(searchBox!.y + searchBox!.height).toBeLessThan(homeBox!.y);
  await search.click();
  await expect(page.getByRole('dialog', { name: 'Search TMT', exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(search).toBeFocused();
  await page.setViewportSize({ width: 390, height: 900 });
  const bar = page.locator('.tmt-ui-topbar');
  const navigation = bar.getByRole('button', { name: 'Open navigation', exact: true });
  const mobileSearch = bar.getByRole('button', { name: 'Search TMT', exact: true });
  await expect(mobileSearch).toBeVisible();
  const [navBox, mobileBox] = await Promise.all([
    navigation.boundingBox(),
    mobileSearch.boundingBox(),
  ]);
  expect(mobileBox!.x).toBeGreaterThanOrEqual(navBox!.x + navBox!.width);
  expect(mobileBox!.x - navBox!.x - navBox!.width).toBeLessThanOrEqual(16);
});

const railShortcut = (page: Page) =>
  page
    .evaluate(() => /Mac|iPhone|iPad|iPod/.test(navigator.platform))
    .then((command) => (command ? 'Meta+Backslash' : 'Control+Backslash'));
const railWidths = (page: Page) =>
  page.evaluate(() => (window as unknown as { railWidths: number[] }).railWidths);

// A wide screen's side menu is always the collapsed rail (#6833, #6997): the pill reserves a lane
// from the first frame, and its head floats the whole menu over the page, which never moves.
for (const renderer of ['react', 'native', 'hosted'])
  test(`${renderer}: the side menu is the pill, and its head floats the whole menu`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.addInitScript(() => {
      // A choice an earlier build stored is ignored.
      localStorage.setItem('tmt-shell-rail', 'expanded');
      const widths: number[] = [];
      (window as unknown as { railWidths: number[] }).railWidths = widths;
      const frame = () => {
        const node = document.querySelector('nav.tmt-ui-rail');
        if (node) widths.push(node.getBoundingClientRect().width);
        if (widths.length < 30) requestAnimationFrame(frame);
      };
      requestAnimationFrame(frame);
    });
    await page.goto(`/?frame=topbar&renderer=${renderer}`);
    const shell = page.locator('.tmt-ui-shell[data-rail]');
    const rail = page.locator('nav.tmt-ui-rail');
    const bar = page.locator('.tmt-ui-topbar');
    const main = shell.locator('.tmt-ui-shell-main');
    const toggle = rail.locator('.tmt-ui-rail-toggle');
    const goTo = bar.getByRole('button', { name: 'Go to', exact: true });
    await expect(shell).toHaveAttribute('data-rail', 'collapsed');
    await expect(shell).toHaveAttribute('data-rail-pill', '');
    // The rail never paints expanded.
    await expect.poll(() => railWidths(page)).toHaveLength(30);
    expect(new Set(await railWidths(page))).toEqual(new Set([48]));
    const fullWidth = (await shell.boundingBox())!.width;
    expect((await main.boundingBox())!.width).toBe(fullWidth - 80);
    await expect(toggle).toHaveAccessibleName('Open side menu');
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');
    await expect(toggle).not.toHaveAttribute('aria-keyshortcuts');
    await expect(page.locator('.tmt-ui-shell-open')).toBeHidden();
    // The bar keeps the shell's whole width, and Go to lists every place the rail does.
    expect((await bar.boundingBox())!.x).toBe((await shell.boundingBox())!.x);
    const railPlaces = await rail
      .locator('a.tmt-ui-rail-item .tmt-ui-rail-label')
      .allTextContents();
    expect(railPlaces).toContain('TMT settings');
    const [toggleBox, goToBox, themeBox] = await Promise.all([
      toggle.boundingBox(),
      goTo.boundingBox(),
      bar.getByRole('button', { name: /^Theme:/ }).boundingBox(),
    ]);
    expect(toggleBox!.x + toggleBox!.width + 16).toBeLessThanOrEqual((await main.boundingBox())!.x);
    expect(goToBox!.x + goToBox!.width).toBeLessThanOrEqual(themeBox!.x);
    await goTo.click();
    await expect(page.getByRole('menu', { name: 'Go to' }).getByRole('menuitem')).toHaveText(
      railPlaces,
    );
    await page.keyboard.press('Escape');
    await expect(goTo).toBeFocused();

    // The head floats the whole rail, its labels shown, over a page that does not move.
    const before = await main.boundingBox();
    await toggle.click();
    await expect(shell).toHaveAttribute('data-rail-peek', '');
    await expect(toggle).toHaveAccessibleName('Close side menu');
    await expect(toggle).toHaveAttribute('aria-expanded', 'true');
    await expect(rail).toHaveCSS('position', 'fixed');
    const floated = (await rail.boundingBox())!;
    expect(floated.x).toBe(0);
    expect(floated.width).toBeGreaterThan(200);
    await expect(
      rail.locator('.tmt-ui-rail-label').filter({ hasText: 'TMT settings' }),
    ).toBeVisible();
    expect(await main.boundingBox()).toEqual(before);
    expect(await rail.evaluate((node) => node.contains(document.activeElement))).toBe(true);
    // A pointer past its edge closes it after a click.
    await page.mouse.move(floated.x + floated.width + 40, 450);
    await expect(shell).not.toHaveAttribute('data-rail-peek');
    await expect(toggle).toHaveAccessibleName('Open side menu');
    expect(await main.boundingBox()).toEqual(before);
    // From the keyboard, focus shows on the current place and stays while the pointer moves away;
    // Escape closes it and returns focus to the head.
    await toggle.press('Enter');
    await expect(shell).toHaveAttribute('data-rail-peek', '');
    await expect(rail.locator(':focus-visible')).toHaveCount(1);
    await page.mouse.move(floated.x + floated.width + 80, 500);
    await expect(shell).toHaveAttribute('data-rail-peek', '');
    await page.keyboard.press('Escape');
    await expect(shell).not.toHaveAttribute('data-rail-peek');
    await expect(toggle).toBeFocused();
    // Cmd/Ctrl+Backslash no longer changes it, and nothing is stored.
    await page.keyboard.press(await railShortcut(page));
    await expect(shell).toHaveAttribute('data-rail', 'collapsed');
    await expect(shell).not.toHaveAttribute('data-rail-peek');
    expect(await page.evaluate(() => localStorage.getItem('tmt-shell-rail'))).toBe('expanded');
  });

test('the pill sits in a wide gutter, keeps its lane at 1000px and gives way to the drawer', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/?frame=topbar&renderer=native');
  const shell = page.locator('.tmt-ui-shell[data-rail]');
  const bar = page.locator('.tmt-ui-topbar');
  const rail = shell.locator('nav.tmt-ui-rail');
  const main = shell.locator('.tmt-ui-shell-main');
  const column = main.locator('[data-shell-content-column]');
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
  await expect(shell).toHaveAttribute('data-rail-pill', '');
  // A centred column leaves the pill its gutter, so no lane is reserved.
  expect(await measure()).toEqual({ left: 0, width: (await shell.boundingBox())!.width });
  const [pill, content, header] = await Promise.all([
    rail.boundingBox(),
    column.boundingBox(),
    bar.boundingBox(),
  ]);
  expect(pill!.x).toBeGreaterThanOrEqual(16);
  expect(pill!.x + pill!.width + 16).toBeLessThanOrEqual(content!.x);
  expect(pill!.y).toBeGreaterThanOrEqual(header!.y + header!.height);
  expect(pill!.y + pill!.height / 2).toBeCloseTo((900 + header!.height) / 2, 0);
  const search = rail.getByRole('button', { name: 'Search TMT' });
  await search.hover();
  await expect(page.getByRole('tooltip').filter({ hasText: /^Search$/ })).toBeVisible();
  // Narrower, the column fills the page, so the pill reserves its lane.
  await page.setViewportSize({ width: 1000, height: 900 });
  const compactWidth = (await shell.boundingBox())!.width;
  await expect.poll(measure).toEqual({ left: 80, width: compactWidth - 80 });
  await expect(rail.locator('.tmt-ui-rail-toggle')).toBeVisible();
  await page.setViewportSize({ width: 900, height: 900 });
  await expect(bar.getByRole('button', { name: 'Open navigation', exact: true })).toBeVisible();
  await expect(rail).toBeHidden();
  await expect(page.locator('.tmt-ui-shell')).not.toHaveAttribute('data-rail');
});

test('a phone keeps its drawer, whatever an earlier build stored', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(() => localStorage.setItem('tmt-shell-rail', 'collapsed'));
  await page.goto('/?frame=topbar&renderer=native');
  const shell = page.locator('.tmt-ui-shell');
  const bar = page.locator('.tmt-ui-topbar');
  await expect(shell).not.toHaveAttribute('data-rail');
  await expect(bar.getByRole('button', { name: 'Go to', exact: true })).toBeHidden();
  await page.keyboard.press(await railShortcut(page));
  await expect(shell).not.toHaveAttribute('data-rail');
  const navigation = bar.getByRole('button', { name: 'Open navigation', exact: true });
  await navigation.click();
  const rail = page.locator('nav.tmt-ui-rail');
  await expect(rail).toBeVisible();
  await expect(navigation).toHaveAttribute('aria-expanded', 'true');
  // The drawer has no head button of its own.
  await expect(rail.locator('.tmt-ui-rail-toggle')).toBeHidden();
  await page.keyboard.press('Escape');
  await expect(navigation).toBeFocused();
  // Wide again, the pill applies at once.
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(shell).toHaveAttribute('data-rail', 'collapsed');
  await expect(rail.getByRole('button', { name: 'Open side menu', exact: true })).toBeVisible();
});

// #6833: collapsed, Go to also carries the current module's own menu, from the view the rail draws:
// the rows in the rail's order under its headings, links that select as the rail's do, and the
// group commands.
for (const renderer of ['react', 'native'])
  test(`${renderer}: a collapsed side menu's Go to carries the module's own rows`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/?frame=rail&renderer=${renderer}`);
    await page.mouse.move(720, 450);
    const rail = page.locator('nav.tmt-ui-rail');
    const goTo = page.locator('.tmt-ui-topbar').getByRole('button', { name: 'Go to', exact: true });
    const menu = page.getByRole('menu', { name: 'Go to' });
    const status = page.locator('[data-host-status]');
    await expect(page.locator('.tmt-ui-shell[data-rail]')).toHaveAttribute(
      'data-rail',
      'collapsed',
    );
    const places = await rail.locator('a.tmt-ui-rail-item .tmt-ui-rail-label').allTextContents();
    await expect(rail.locator('.tmt-ui-rail-sub .tmt-ui-module-menu-label')).toHaveText([
      'All pages',
      'Release planning and coordination',
      'Empty project',
      'Colab settings',
    ]);
    await goTo.click();
    await expect(menu.getByRole('menuitem')).toHaveText([
      ...places,
      'All pages',
      'Release planning and coordination',
      'Empty project',
      'Manage projects',
      'New project',
      'Colab settings',
    ]);
    await expect(menu.locator('.tmt-ui-menu-heading')).toHaveText([
      'Colab sample pages',
      'Projects',
    ]);
    const choose = async (name: string) => {
      if (!(await menu.isVisible())) await goTo.click();
      await menu.getByRole('menuitem', { name, exact: true }).click();
      await expect(menu).toBeHidden();
    };
    await choose('Empty project');
    await expect(rail.locator('[aria-current="page"]')).toHaveAttribute('data-id', 'empty');
    await choose('Colab settings');
    await expect(rail.locator('[aria-current="page"]')).toHaveAttribute(
      'data-id',
      'colab-settings',
    );
    await choose('Manage projects');
    await expect(status).toHaveAttribute('data-command-calls', '1');
    await choose('New project');
    await expect(status).toHaveAttribute('data-add-calls', '1');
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
          if (width <= 900) {
            const navigation = left.getByRole('button', { name: 'Open navigation', exact: true });
            const search = left.getByRole('button', { name: 'Search TMT', exact: true });
            const [navBox, searchBox] = await Promise.all([
              navigation.boundingBox(),
              search.boundingBox(),
            ]);
            expect(searchBox!.x).toBeGreaterThanOrEqual(navBox!.x + navBox!.width);
            expect(headingBox!.x).toBeGreaterThanOrEqual(searchBox!.x + searchBox!.width);
          }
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
