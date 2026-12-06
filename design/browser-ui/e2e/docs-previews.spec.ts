import { expect, test, type Page } from '@playwright/test';

// #5821: every width preview on a /docs page stays inside its cell, shows all of its own scaled
// viewport and never covers a neighbour, at a desktop and a phone viewport. The docs site is the
// second web server in playwright.config.ts.
const docs = `http://127.0.0.1:${Number(process.env.BROWSER_UI_TEST_PORT ?? 5184) + 1}`;

/** Every docs page of both design systems, from each system's own nav (mocks excluded). */
async function docsPages(page: Page) {
  await page.setViewportSize({ width: 1440, height: 900 });
  const paths: string[] = [];
  for (const root of ['/ds/gui', '/ds/tui']) {
    await page.goto(`${docs}${root}`);
    const hrefs = await page
      .locator('nav.docs-nav a')
      .evaluateAll((links) => links.map((link) => link.getAttribute('href')!));
    paths.push(root, ...hrefs.filter((href) => !href.includes('/mocks/')));
  }
  return [...new Set(paths)];
}

/** The layout faults of one page's previews, as readable lines; empty when the page is sound. */
const previewFaults = (page: Page) =>
  page.evaluate(async () => {
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    const slack = 0.5;
    const frames = [...document.querySelectorAll<HTMLElement>('[data-preview-frame]')];
    const faults: string[] = [];
    const name = (frame: HTMLElement) => frame.dataset.previewTitle ?? '(untitled)';
    const boxes = frames.map((frame) => frame.getBoundingClientRect());
    frames.forEach((frame, index) => {
      const box = boxes[index]!;
      const cell = frame.parentElement!.getBoundingClientRect();
      const view = frame.querySelector('[data-tmt-ds-scope]')!.getBoundingClientRect();
      if (box.left < cell.left - slack || box.right > cell.right + slack)
        faults.push(
          `${name(frame)}: box ${box.left}-${box.right} leaves cell ${cell.left}-${cell.right}`,
        );
      if (box.right > innerWidth + slack)
        faults.push(`${name(frame)}: box ends at ${box.right}, past the ${innerWidth}px viewport`);
      if (view.right > box.right + slack || view.bottom > box.bottom + slack)
        faults.push(
          `${name(frame)}: viewport ${view.width}x${view.height} clipped by box ${box.width}x${box.height}`,
        );
      boxes.slice(index + 1).forEach((other, offset) => {
        const width = Math.min(box.right, other.right) - Math.max(box.left, other.left);
        const height = Math.min(box.bottom, other.bottom) - Math.max(box.top, other.top);
        if (width > slack && height > slack)
          faults.push(`${name(frame)} overlaps ${name(frames[index + 1 + offset]!)}`);
      });
    });
    return { count: frames.length, faults };
  });

// The sweep is split so each group gets its own timeout; together they cover every page.
const groups: [name: string, owns: (path: string) => boolean][] = [
  ['GUI components', (path) => path.startsWith('/ds/gui/components/')],
  ['GUI patterns', (path) => path.startsWith('/ds/gui/patterns/')],
  [
    'GUI other pages',
    (path) =>
      path.startsWith('/ds/gui') &&
      !path.startsWith('/ds/gui/components/') &&
      !path.startsWith('/ds/gui/patterns/'),
  ],
  ['TUI', (path) => path.startsWith('/ds/tui')],
];

for (const width of [1440, 390])
  for (const [group, owns] of groups)
    test(`docs previews keep to their cells at ${width}: ${group}`, async ({ page }) => {
      test.setTimeout(300_000);
      const all = await docsPages(page);
      expect(all.length).toBeGreaterThan(20);
      const paths = all.filter(owns);
      expect(paths.length).toBeGreaterThan(0);
      await page.setViewportSize({ width, height: 900 });
      const faults: string[] = [];
      let previews = 0;
      for (const path of paths) {
        await page.goto(`${docs}${path}`);
        await page.locator('main').first().waitFor();
        await expect(page.locator('[data-scene-loading]')).toHaveCount(0);
        const result = await previewFaults(page);
        previews += result.count;
        faults.push(...result.faults.map((fault) => `${path}: ${fault}`));
      }
      // The pattern sweep reached the pattern and frame previews, not only pages without any.
      if (group === 'GUI patterns') expect(previews).toBeGreaterThan(40);
      expect(faults).toEqual([]);
    });

test('the preview check catches a frame that keeps its full width', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${docs}/ds/gui/patterns/tabs-row`);
  await page.locator('[data-preview-frame]').first().waitFor();
  // The #5821 fault: the old two-column grid with a fixed 720px box for the 1440 frame, which spills
  // out of its column over the 390 frame next to it.
  const seed = await page.addStyleTag({
    content: `.pattern-viewports { grid-template-columns: minmax(0, 720px) 390px !important; }
      .pattern-viewport[data-width='1440'] .scaled-frame { max-width: none !important; width: 720px !important; }`,
  });
  const spill = (await previewFaults(page)).faults;
  expect(spill.some((fault) => fault.includes('leaves cell'))).toBe(true);
  expect(spill.some((fault) => fault.includes(' overlaps '))).toBe(true);
  await seed.evaluate((style) => (style as Element).remove());
  // A box shorter than its scaled viewport clips the preview's own content.
  await page.addStyleTag({ content: '.scaled-frame { height: 40px !important; }' });
  expect((await previewFaults(page)).faults.some((fault) => fault.includes('clipped by box'))).toBe(
    true,
  );
});

test('the 390 tabs-row preview shows the phone row', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${docs}/ds/gui/patterns/tabs-row`);
  const phone = page.locator('[data-preview-title="Tabs row with actions Default 390 dark"]');
  const actions = phone.locator('[data-slot="button"]');
  await expect(actions).toHaveCount(2);
  const [first, second] = [await actions.nth(0).boundingBox(), await actions.nth(1).boundingBox()];
  expect(first!.width).toBeCloseTo(first!.height, 0);
  expect(second!.width).toBeCloseTo(first!.width, 0);
  await expect(phone.getByRole('tab', { name: /All/ })).toBeVisible();
  await expect(phone.getByRole('button', { name: 'New page' })).toBeVisible();
});

for (const viewport of [390, 1440]) {
  test(`page-list previews use their scope width at viewport ${viewport}`, async ({ page }) => {
    await page.setViewportSize({ width: viewport, height: 900 });
    await page.goto(`${docs}/ds/gui/components/page-list`);
    await expect(page.locator('iframe')).toHaveCount(0);
    for (const [stage, expectedColumns] of [
      [390, 1],
      [1440, 3],
    ] as const) {
      const preview = page.locator(`[data-preview-title="Page list ${stage} light"]`);
      const pins = preview.locator('.tmt-page-list-pins');
      await expect(pins).toBeVisible();
      expect(
        await pins.evaluate((node) => getComputedStyle(node).gridTemplateColumns.split(' ').length),
      ).toBe(expectedColumns);
    }
  });
}

test('dense pattern scenes become ready on a constrained CPU', async ({ page, context }) => {
  test.setTimeout(120_000);
  const cdp = await context.newCDPSession(page);
  await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 });
  await page.goto(`${docs}/ds/gui/patterns/dense-table`);
  await expect(page.locator('[data-preview-frame]')).toHaveCount(16, { timeout: 90_000 });
  await expect(page.locator('[data-scene-loading]')).toHaveCount(0);
  await expect(page.locator('[data-preview-frame] .pattern-frame')).toHaveCount(16, {
    timeout: 30_000,
  });
});

test('an interactive pattern opens inside its scope without locking the docs', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${docs}/ds/gui/patterns/add-dialog`);
  await expect(page.locator('iframe')).toHaveCount(0);
  const stage = page.locator('[data-preview-frame]').first();
  const outside = page.locator('nav.docs-nav a').first();
  await expect(stage.getByRole('dialog')).toHaveCount(0);
  await stage.getByRole('button', { name: 'Add a sub-page' }).click();
  const dialog = stage.getByRole('dialog', { name: /Add a sub-page/ });
  await expect(dialog).toBeVisible();
  expect(await dialog.evaluate((node) => node.matches(':modal'))).toBe(false);
  expect(
    await page.locator('body').evaluate((node) => ({
      inert: node.hasAttribute('inert'),
      hidden: node.hasAttribute('aria-hidden'),
      overflow: node.style.overflow,
    })),
  ).toEqual({ inert: false, hidden: false, overflow: '' });
  await expect(outside).toBeEnabled();
  await dialog.getByRole('button', { name: 'Close' }).click();
  await expect(dialog).toHaveCount(0);
});

for (const width of [390, 1440]) {
  for (const [slug, selector] of [
    ['data-table', '.tmt-data-table'],
    ['rich-input', '.tmt-rich-input'],
  ]) {
    test(`the ${slug} hero fills its canvas at ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(`${docs}/ds/gui/components/${slug}`);
      const canvas = page.locator('.docs-canvas-hero');
      const control = canvas.locator(selector);
      await expect(control).toBeVisible();
      const [container, content] = await Promise.all([canvas.boundingBox(), control.boundingBox()]);
      expect(content!.width).toBeGreaterThan(container!.width * 0.7);
      expect(content!.x + content!.width).toBeLessThanOrEqual(container!.x + container!.width + 1);
    });
  }
}

test('a long header suffix stays on one line clear of its status', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${docs}/ds/gui/browser/header`);
  const heading = page.locator('.tmt-ui-heading-suffix').last();
  await expect(heading).toBeVisible();
  await expect(heading).toHaveText('· draft');
  const geometry = await heading.evaluate((node) => {
    const text = node.querySelector('span')!;
    const status = node.closest('.tmt-ui-header')!.querySelector('.tmt-ui-status')!;
    const a = text.getBoundingClientRect();
    const b = status.getBoundingClientRect();
    return { lines: text.getClientRects().length, right: a.right, statusLeft: b.left };
  });
  expect(geometry.lines).toBe(1);
  expect(geometry.right).toBeLessThanOrEqual(geometry.statusLeft);
});

test('captures the affected docs pages at both widths and themes', async ({ page }, testInfo) => {
  test.setTimeout(180_000);
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  const routes = [
    'components/data-table',
    'components/rich-input',
    'browser/dialog-drawer-panel',
    'browser/header',
    'browser/notifications',
  ];
  await page.goto(`${docs}/ds/gui`);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate((value) => localStorage.setItem('tmt-ui-theme', value), theme);
      for (const route of routes) {
        await page.goto(`${docs}/ds/gui/${route}`);
        await page.locator('main').first().waitFor();
        await page.evaluate(() => document.fonts.ready);
        await expect(page.locator('iframe')).toHaveCount(0);
        await expect(page.locator('[data-scene-loading]')).toHaveCount(0);
        await page.screenshot({
          path: testInfo.outputPath(`${route.replace('/', '-')}-${width}-${theme}.png`),
          fullPage: true,
        });
      }
    }
  expect(errors).toEqual([]);
});

test('a phone shell preview uses its own width and opens its drawer locally', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${docs}/ds/gui/browser/shell`);
  const pair = page
    .locator('.gallery-pair')
    .filter({ has: page.getByRole('heading', { name: 'Phone (390 px, ≤900 px layout)' }) });
  const stage = pair.locator('[data-preview-frame]').first();
  const opener = stage.locator('.tmt-ui-shell-open');
  await expect(opener).toBeVisible();
  // The stage's bar is the shared top bar (#7026), at its phone height.
  expect(
    await stage
      .locator('.tmt-ui-topbar')
      .first()
      .evaluate((node) => getComputedStyle(node).height),
  ).toBe('56px');
  await expect(opener).toHaveAttribute('aria-expanded', 'false');
  await opener.click();
  await expect(opener).toHaveAttribute('aria-expanded', 'true');
  await expect(stage.getByRole('navigation', { name: 'TMT' })).toBeVisible();
});

test('the phone drawer preview opens its own drawer and no other', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${docs}/ds/gui/browser/shell`);
  // Mount every lazy scene first: a scene that opened the page's first shell, not its own, would
  // pass while it happened to mount first.
  for (const pair of await page.locator('.gallery-pair').all()) {
    await pair.scrollIntoViewIfNeeded();
    await expect(pair.locator('[data-scene-loading]')).toHaveCount(0);
  }
  const drawer = page
    .locator('.gallery-pair')
    .filter({ has: page.getByRole('heading', { name: 'Phone menu, open' }) });
  const openers = page.locator('.tmt-ui-shell-open');
  await expect(drawer.locator('.tmt-ui-shell-open')).toHaveCount(2);
  for (const stage of await drawer.locator('[data-preview-frame]').all()) {
    await expect(stage.locator('.tmt-ui-shell-open')).toHaveAttribute('aria-expanded', 'true');
    await expect(stage.getByRole('navigation', { name: 'TMT' })).toBeVisible();
  }
  // Every other phone scene keeps its drawer shut.
  await expect(openers.and(page.locator('[aria-expanded="true"]'))).toHaveCount(2);
});

test('the Shell example can opt into a flat top bar in both themes', async ({ page }) => {
  await page.goto(`${docs}/ds/gui/browser/shell`);
  const pair = (name: string) =>
    page.locator('.gallery-pair').filter({ has: page.getByRole('heading', { name, exact: true }) });
  const flat = pair('Shared common top bar · flat surface').locator('.tmt-ui-shell-bar');
  const standard = pair('Shared common top bar · React adapter').locator('.tmt-ui-shell-bar');
  await expect(flat).toHaveCount(2);
  await expect(standard).toHaveCount(2);
  for (let i = 0; i < 2; i++) {
    const bar = flat.nth(i);
    const defaultBar = standard.nth(i);
    await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    await expect(bar.locator('.tmt-ui-topbar')).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    expect(await bar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe('none');
    expect(await defaultBar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe(
      'none',
    );
    expect((await bar.boundingBox())?.height).toBe((await defaultBar.boundingBox())?.height);
    await expect(bar.getByRole('button', { name: 'Module action' })).toBeVisible();
  }
});

test('a wide shell preview stays wide inside a phone viewport', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await page.goto(`${docs}/ds/gui/browser/shell`);
  const pair = page.locator('.gallery-pair').filter({
    has: page.getByRole('heading', { name: 'BrowserShell · the pill and the bar' }),
  });
  const stage = pair.locator('[data-preview-frame]').first();
  // The wide stage's pill names `tmt · <module>`; the menu stays closed until it is opened.
  await expect(stage.locator('.tmt-ui-shell-open-word')).toHaveCSS('position', 'static');
  await expect(stage.getByRole('navigation', { name: 'TMT' })).toBeHidden();
  expect(
    await stage
      .locator('.tmt-ui-topbar')
      .first()
      .evaluate((node) => getComputedStyle(node).height),
  ).toBe('62px');
});

for (const [width, theme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const) {
  test(`Chat examples preserve content, contrast and sending at ${width} in ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
    await page.goto(`${docs}/ds/gui/components/chat`);

    const examples = page.getByRole('region', { name: 'Chat example' });
    await expect(page.locator('html')).toHaveAttribute('data-theme', theme);
    await expect(examples).toHaveCount(3);
    const conversation = examples.first();
    const own = conversation.locator('.tmt-chat-bubble[data-side="own"]');
    const agent = conversation.locator('.tmt-chat-bubble[data-side="agent"]');
    await expect(agent.locator('time')).toHaveAttribute('datetime', '15:30');
    const ownByline = own.locator('.tmt-ui-visually-hidden');
    await expect(ownByline).toHaveCSS('position', 'absolute');
    await expect(ownByline).toContainText('You');
    await expect(ownByline.locator('time')).toHaveAttribute('datetime', '15:29');
    // The bubble wraps its words with its own padding and nothing more: no prose margin under them.
    expect(
      await own.first().evaluate((bubble) => {
        const style = getComputedStyle(bubble);
        const body = bubble.querySelector('.tmt-chat-bubble-body')!.getBoundingClientRect();
        const box = bubble.getBoundingClientRect();
        return Math.round(box.bottom - body.bottom) === Math.round(parseFloat(style.paddingBottom));
      }),
    ).toBe(true);
    const accessible = await own.ariaSnapshot();
    expect(accessible).toMatch(/You[\s\S]*15:29[\s\S]*Keep the/);
    await expect(conversation.locator('.tmt-chat-message-footer')).toHaveCount(0);
    const [ownBox, agentBox] = await Promise.all([own.boundingBox(), agent.boundingBox()]);
    expect(ownBox!.x).toBeGreaterThan(agentBox!.x);
    const link = own.getByRole('link', { name: 'outline markers' });
    await page.keyboard.press('Tab');
    await link.focus();
    expect(
      await link.evaluate((element) => {
        const style = getComputedStyle(element);
        const bubble = getComputedStyle(element.closest('.tmt-chat-bubble')!);
        // The own bubble is the neutral command surface: its link is the page's underlined text
        // link, and focus is the app's own ring.
        const probe = document.createElement('span');
        probe.style.outlineColor = 'var(--tmt-ui-color-focus)';
        element.append(probe);
        const focus = getComputedStyle(probe).outlineColor;
        probe.remove();
        return (
          style.color === bubble.color &&
          style.color !== bubble.backgroundColor &&
          style.outlineStyle === 'solid' &&
          style.outlineColor === focus &&
          style.textDecorationLine.includes('underline')
        );
      }),
    ).toBe(true);
    await expect(own).toHaveCSS('user-select', 'text');
    expect(
      await link.evaluate(
        (element) => document.getElementById(element.getAttribute('href')!.slice(1))?.textContent,
      ),
    ).toContain('Updated the outline');

    const status = examples.nth(1).getByRole('status');
    await expect(status).toHaveAttribute('aria-live', 'polite');
    await expect(status).toContainText('Received. Updating the mockup.');
    const dots = status.locator('[aria-hidden="true"] > span');
    await expect(dots).toHaveCount(3);
    await expect(dots.first()).toHaveCSS('animation-name', 'none');
    const filled = examples.last();
    await expect(filled.getByRole('button', { name: 'Remove outline.png' })).toBeVisible();

    const reference = filled.getByRole('link', { name: '↳ Outline' });
    const attachment = filled.locator('.tmt-chat-composer-attachments .tmt-ui-chip');
    await expect(reference).toHaveCSS('text-decoration-line', 'none');
    await expect(reference).toHaveCSS('font-weight', '500');
    await expect(attachment.locator('.tmt-ui-chip-label svg')).toBeVisible();
    expect((await reference.boundingBox())!.height).toBe((await attachment.boundingBox())!.height);
    const [referenceRadius, attachmentRadius] = await Promise.all(
      [reference, attachment].map((chip) =>
        chip.evaluate((node) => getComputedStyle(node).borderRadius),
      ),
    );
    expect(referenceRadius).toBe(attachmentRadius);

    const filledBubble = filled.locator('.tmt-chat-bubble[data-side="agent"]');
    await expect(filledBubble.locator('pre')).toBeVisible();
    expect(await filledBubble.evaluate((node) => node.scrollWidth <= node.clientWidth + 1)).toBe(
      true,
    );

    if (process.env.BROWSER_UI_CHAT_CAPTURE_DIR) {
      // The focused link's ring on its own, then the page at rest.
      await link.focus();
      await own.first().screenshot({
        path: `${process.env.BROWSER_UI_CHAT_CAPTURE_DIR}/chat-link-focus-${width}-${theme}.png`,
      });
      await link.blur();
      await page.screenshot({
        path: `${process.env.BROWSER_UI_CHAT_CAPTURE_DIR}/chat-${width}-${theme}.png`,
        fullPage: true,
      });
    }

    await reference.hover();
    await expect(reference).toHaveCSS('text-decoration-line', 'underline');

    const send = conversation.getByRole('button', { name: 'Send message' });
    await expect(send).toBeDisabled();
    const editor = conversation.getByRole('textbox', { name: 'Message' });
    const longUrl = `https://example.com/${'outline-marker'.repeat(35)}`;
    await editor.fill(longUrl);
    await expect(send).toBeEnabled();
    await editor.press('Enter');
    const sent = conversation.getByText(longUrl, { exact: true });
    await expect(sent).toHaveCount(1);
    const sentByline = sent.locator('..').locator('.tmt-ui-visually-hidden');
    await expect(sentByline).toHaveText('You');
    await expect(sentByline.locator('time')).toHaveCount(0);
    expect(
      await sent.evaluate((element) => {
        const bubble = element.closest('.tmt-chat-bubble')!;
        return bubble.scrollWidth <= bubble.clientWidth + 1;
      }),
    ).toBe(true);
    await expect(send).toBeDisabled();
  });
}
