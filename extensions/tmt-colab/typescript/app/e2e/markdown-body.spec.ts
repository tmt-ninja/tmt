import { expect, test, type BrowserContext, type Page } from '@playwright/test';
import { pageAction } from '../test/page-actions.js';
import { capturePath } from './captures.js';
import { expectOutsideLinkPlacement, longOutsidePath } from './outside-link.js';
import { sheetMarkers } from './sheet-markers.js';

/**
 * Comment and Chat bodies render a safe Markdown subset (#4112): structure for the supported syntax,
 * literal text for everything else, and never markup or a navigable unsafe link.
 */
const fixture = '/test/ask-page-browser.tsx';
const longUrl = `https://example.com/${longOutsidePath}`;
const reply = [
  '## Plan',
  '',
  '**Done.** The plan is below, and `npm test` passes:',
  '',
  '- first step with *emphasis*',
  '- second step: ask **@Atlas**',
  '',
  '> a quoted note',
  '',
  '| Step | State |',
  '|---|---|',
  '| Build | **done** |',
  '',
  '```sh',
  'echo "<b>kept</b>" # a long line that scrolls inside its own block rather than widening the window ......................',
  '```',
  '',
  `[the page](/page/deadbeef) · [outside](${longUrl}) · [bad](javascript:alert(1)) <script>alert(1)</script>`,
].join('\n');
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
async function open(
  page: Page,
  surface: 'chat' | 'thread',
  width: number,
  theme: 'light' | 'dark',
  replyText = reply,
  message?: string,
) {
  await page.setViewportSize({ width, height: 900 });
  await page.emulateMedia({ colorScheme: theme });
  if (page.url() === 'about:blank') {
    await page.addInitScript((value) => {
      document.documentElement.dataset.theme = value;
    }, theme);
    await page.goto('/');
  } else {
    // A later mount replaces the fixture's root and Remote double, with a new tab's storage,
    // selection and hover.
    await page.mouse.move(0, 0);
    await page.evaluate(async () => {
      localStorage.clear();
      sessionStorage.clear();
      await new Promise<void>((resolve, reject) => {
        const request = indexedDB.deleteDatabase('tmt-colab');
        request.onsuccess = () => resolve();
        request.onerror = () => reject(request.error);
      });
      getSelection()?.removeAllRanges();
    });
  }
  await run(page, 'mount');
  await run(page, 'conversation', { surface, state: 'replied', reply: replyText, message });
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('.status')).toContainText('Live');
  if (surface === 'thread') {
    await sheetMarkers(page).click();
    await expect(page.getByTestId('comment-thread')).toHaveAttribute('data-layout', 'discussion');
    return page.getByTestId('comment-thread');
  }
  await (await pageAction(host, 'Chat')).click();
  return page.getByTestId('chat-panel');
}

async function rendersSafely(
  page: Page,
  surface: 'chat' | 'thread',
  width: number,
  theme: 'light' | 'dark',
) {
  const window = await open(page, surface, width, theme);
  const body = window.locator('[data-turn-role="agent"]').getByTestId('ask-reply');
  await expect(body.locator('strong').first()).toHaveText('Done.');
  await expect(body.locator('code').first()).toHaveText('npm test');
  await expect(body.locator('ul > li')).toHaveCount(2);
  await expect(body.locator('li em')).toHaveText('emphasis');
  await expect(body.locator('blockquote')).toHaveText('a quoted note');
  // Headings and tables wear the page's block parts (#7113).
  await expect(body.locator('h2.tmt-block-heading')).toHaveText('Plan');
  const table = body.getByRole('table', { name: 'Table in the message' });
  await expect(table.locator('thead th')).toHaveText(['Step', 'State']);
  await expect(table.locator('tbody strong')).toHaveText('done');
  // A table sits in a sheet with a rule round it, as a code box does (the approved mockup).
  const frame = body.locator('.tmt-block-table');
  const sheet = await body.evaluate((node) => {
    const probe = node.appendChild(document.createElement('span'));
    probe.style.backgroundColor = 'var(--tmt-ui-surface-sheet)';
    const value = getComputedStyle(probe).backgroundColor;
    probe.remove();
    return value;
  });
  await expect(frame).toHaveCSS('background-color', sheet);
  await expect(frame).toHaveCSS('border-top-style', 'solid');
  await expect(frame).toHaveCSS('border-bottom-style', 'solid');
  expect(sheet).not.toBe('rgba(0, 0, 0, 0)');
  // Every word is the primary text colour, the quote included.
  const textColour = await body.evaluate((node) => getComputedStyle(node).color);
  await expect(body.locator('blockquote')).toHaveCSS('color', textColour);
  await expect(body.locator('h2')).toHaveCSS('color', textColour);
  await expect(table.locator('thead th').first()).toHaveCSS('color', textColour);
  // Only the person's own turn is a bubble; an agent's text sits on the panel.
  if (surface === 'chat')
    await expect(window.locator('.tmt-chat-bubble[data-side="agent"]').first()).toHaveCSS(
      'background-color',
      'rgba(0, 0, 0, 0)',
    );
  // Fenced code is literal text and scrolls inside its own block.
  const code = body.locator('.tmt-block-code pre.tmt-block-code-body');
  await expect(code).toContainText('echo "<b>kept</b>"');
  await expect(code.locator('b')).toHaveCount(0);
  await expect(code).toHaveCSS('overflow-x', 'auto');
  // The code box is on the sheet surface too, and a long line is cut a clear space inside
  // the box rather than at its rule.
  await expect(code).toHaveCSS('background-color', sheet);
  expect(
    await code.evaluate((node) => {
      const box = node.getBoundingClientRect();
      return box.right - box.left - node.clientLeft - node.clientWidth;
    }),
  ).toBeGreaterThanOrEqual(8);
  // A focused Comments field shows one edge in the focus colour, as Chat's does: no ring.
  if (surface === 'thread') {
    const field = window.locator('.tmt-chat-composer-field');
    const input = window.getByRole('combobox', { name: 'Message', exact: true });
    await input.focus();
    await expect(input).toBeFocused();
    await expect(field).toHaveCSS('box-shadow', 'none');
  }
  // A mention still becomes the agent chip, inside the bold text.
  await expect(body.locator('strong .agent-chip')).toHaveCount(1);
  // One link, to a page of this space; the outside URL asks the page's link bar (no href to
  // follow), the unsafe one is text.
  await expect(body.locator('a')).toHaveCount(1);
  await expect(body.locator('a')).toHaveAttribute('href', '/page/deadbeef');
  await expect(body.locator('button.tmt-block-link')).toHaveText('outside');
  await expect(body).not.toContainText(longUrl);
  await expect(body).toContainText('[bad](javascript:alert(1))');
  await expect(body).toContainText('<script>alert(1)</script>');
  await expect(window.locator('script, img, [href^="javascript"]')).toHaveCount(0);
  // The body never widens its window, and no block runs past the window's edge, where the
  // panel would cut it off.
  expect(
    await window.evaluate((node) => {
      const edge = node.getBoundingClientRect().right;
      return [...node.querySelectorAll('.markdown-body > *')].every(
        (block) => block.getBoundingClientRect().right <= edge + 1,
      );
    }),
  ).toBe(true);
  expect(await window.evaluate((node) => node.scrollWidth <= node.clientWidth + 1)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  // On a phone the thread follows its newest reply, so its start scrolls up under the caption:
  // the caption then has a rule to cut it at, and none at the top.
  if (surface === 'thread' && width === 390) {
    const region = page
      .locator('.discussion-region[data-panel="comments"]')
      .filter({ has: window });
    const caption = page
      .locator('.tmt-side-panel-caption:visible')
      .filter({ has: page.getByRole('button', { name: 'Back to comments', exact: true }) });
    const rule = await caption.evaluate((node) => {
      const probe = node.appendChild(document.createElement('span'));
      probe.style.color = 'var(--tmt-ui-surface-rule)';
      const value = getComputedStyle(probe).color;
      probe.remove();
      return value;
    });
    expect(await region.evaluate((node) => node.scrollTop)).toBeGreaterThan(0);
    await expect(caption).toHaveCSS('box-shadow', new RegExp(`^${rule.replace(/[()]/g, '\\$&')} `));
    await region.evaluate((node) => node.scrollTo(0, 0));
    await expect(caption).toHaveCSS('box-shadow', /^rgba\(0, 0, 0, 0\) /);
    await region.evaluate((node) => node.scrollTo(0, node.scrollHeight));
    await expect(caption).toHaveCSS('box-shadow', new RegExp(`^${rule.replace(/[()]/g, '\\$&')} `));
  }
  if (process.env.COLAB_CAPTURE_DIR)
    await page.screenshot({ path: capturePath(`markdown-${surface}-${width}-${theme}.png`) });
}

const wideCommand = `tmt colab block batch ${'long-page-id-'.repeat(8)} --file ops.json`;
const mixedBlocks = [
  '- Bullet root',
  '  1. Ordered child',
  '     - Bullet grandchild',
  '  7. Ordered sibling',
  '',
  '1. Ordered root',
  '   - Bullet child',
  '     12. Ordered grandchild',
  '   - Bullet sibling',
  '',
  '> Quoted note',
  '',
  '| Column |',
  '| --- |',
  '| A value |',
  '',
  '```sh',
  wideCommand,
  '```',
  '',
  '---',
  'Paragraph immediately after the divider',
].join('\n');

async function mixedBlocksInChat(page: Page, width: number, theme: 'light' | 'dark') {
  const message =
    'First line\nSupported:\n1. Desktop\n2. Mobile\n\nAlso supported:\n\n1. Light\n2. Dark';
  const chat = await open(page, 'chat', width, theme, mixedBlocks, message);
  const body = chat.locator('[data-turn-role="agent"]').getByTestId('ask-reply');
  const unordered = body.locator(':scope > ul');
  const ordered = body.locator(':scope > ol');
  await expect(unordered.locator(':scope > li > .tmt-block-list-text > ol > li')).toHaveCount(2);
  await expect(ordered.locator(':scope > li > .tmt-block-list-text > ul > li')).toHaveCount(2);
  await expect(unordered.locator('ol li ul li .tmt-block-text')).toHaveText('Bullet grandchild');
  await expect(ordered.locator('ul li ol li .tmt-block-text')).toHaveText('Ordered grandchild');
  await expect(body.locator('ol > li > .tmt-block-list-marker')).toHaveText([
    '1.',
    '7.',
    '1.',
    '12.',
  ]);
  await expect(body.locator('li')).toHaveCount(8);
  await expect(body.locator('li > .tmt-block-list-marker')).toHaveCount(8);

  const markerPaint = await body.locator('li > .tmt-block-list-marker').evaluateAll((nodes) =>
    nodes.map((marker) => {
      const item = marker.parentElement!;
      const range = document.createRange();
      range.selectNodeContents(marker);
      const pseudo = getComputedStyle(marker, '::before');
      return {
        ordered: item.matches('[data-marker="number"]'),
        nativeMarker: getComputedStyle(item).display === 'list-item',
        bullet: pseudo.content === '""' && pseudo.display !== 'none',
        lines: range.getClientRects().length,
      };
    }),
  );
  for (const marker of markerPaint) {
    expect(marker.nativeMarker).toBe(false);
    expect(marker.bullet).toBe(!marker.ordered);
    if (marker.ordered) expect(marker.lines).toBe(1);
  }

  const divider = body.getByRole('separator');
  await expect(divider).toHaveCount(1);
  await expect(divider).toHaveCSS('border-block-start-style', 'solid');
  await expect(divider).toHaveCSS('border-block-start-width', '1px');
  await expect(body).not.toContainText('---');

  await expect(divider.locator('xpath=following-sibling::*[1]')).toHaveText(
    'Paragraph immediately after the divider',
  );
  expect(
    await body.evaluate((node) =>
      ['blockquote', '.tmt-block-table', '.tmt-block-code'].map((selector) => {
        const block = node.querySelector(selector)!;
        const previous = block.previousElementSibling!;
        return block.getBoundingClientRect().top - previous.getBoundingClientRect().bottom;
      }),
    ),
  ).toEqual([8, 8, 8]);

  const box = body.locator('.tmt-block-code');
  const code = box.locator('pre.tmt-block-code-body');
  await expect(code).toHaveText(wideCommand);
  await expect(code).toHaveCSS('overflow-x', 'auto');
  await expect(box).toHaveAttribute('data-edge-end', '');
  await expect(box).not.toHaveAttribute('data-edge-start', '');
  const shade = (edge: 'before' | 'after') =>
    box.evaluate((node, pseudo) => getComputedStyle(node, `::${pseudo}`).backgroundImage, edge);
  expect(await shade('after')).toMatch(/^linear-gradient/);
  expect(await shade('before')).toBe('none');
  if (process.env.COLAB_CAPTURE_DIR)
    await box.screenshot({ path: capturePath(`markdown-overflow-${width}-${theme}.png`) });
  const overflow = await code.evaluate((node) => node.scrollWidth - node.clientWidth);
  await code.hover();
  await page.mouse.wheel(overflow * 2, 0);
  await expect.poll(() => code.evaluate((node) => node.scrollLeft)).toBe(overflow);
  await expect(box).toHaveAttribute('data-edge-start', '');
  await expect(box).not.toHaveAttribute('data-edge-end', '');
  expect(await shade('before')).toMatch(/^linear-gradient/);
  expect(await shade('after')).toBe('none');
  expect(
    await code.evaluate((node) => {
      const text = node.querySelector('code')!.firstChild!;
      const lastCharacter = document.createRange();
      lastCharacter.setStart(text, text.textContent!.length - 1);
      lastCharacter.setEnd(text, text.textContent!.length);
      const clip = node.getBoundingClientRect().left + node.clientLeft + node.clientWidth;
      return Math.floor(lastCharacter.getBoundingClientRect().right) <= Math.floor(clip);
    }),
  ).toBe(true);

  // A person's Chat bubble keeps interior newlines but uses one block gap before either list (#7829).
  const bubble = chat.locator('.tmt-chat-bubble[data-side="own"]');
  const own = bubble.locator('.markdown-body');
  await expect(own.locator('ol')).toHaveCount(2);
  if (process.env.COLAB_CAPTURE_DIR)
    await bubble.screenshot({ path: capturePath(`markdown-lists-${width}-${theme}.png`) });
  const spacing = await own.evaluate((node) => {
    const first = node.querySelector('p')!;
    const style = getComputedStyle(first);
    return {
      gap: parseFloat(style.getPropertyValue('--tmt-ui-space-s')),
      lines: first.getBoundingClientRect().height / parseFloat(style.lineHeight),
      gaps: [...node.querySelectorAll('ol')].map(
        (list) =>
          list.getBoundingClientRect().top -
          list.previousElementSibling!.getBoundingClientRect().bottom,
      ),
    };
  });
  expect(spacing.lines).toBe(2);
  expect(spacing.gaps).toEqual([spacing.gap, spacing.gap]);
}

async function outsideLinkInChat(
  page: Page,
  context: BrowserContext,
  width: number,
  theme: 'light' | 'dark',
) {
  const requests: string[] = [];
  await context.route('https://example.com/**', async (route) => {
    requests.push(route.request().url());
    await route.fulfill({ body: '<h1>Destination</h1>', contentType: 'text/html' });
  });
  const window = await open(page, 'chat', width, theme);
  await window.getByTestId('ask-reply').getByRole('button', { name: 'outside' }).click();
  const bar = page.getByRole('dialog', { name: 'Open this link in a new tab?' });
  await expect(bar.locator('.page-link-url')).toHaveText(longUrl);
  await expectOutsideLinkPlacement(
    bar,
    page.locator('.tmt-side-panel:not([hidden]) .tmt-side-panel-body:visible'),
  );
  await page.screenshot({ path: capturePath(`outside-link-chat-${width}-${theme}.png`) });
  expect(requests).toEqual([]);
  expect(context.pages()).toHaveLength(1);
  const opened = context.waitForEvent('page');
  await bar.getByRole('button', { name: 'Open', exact: true }).click();
  const destination = await opened;
  try {
    await expect(destination).toHaveURL(longUrl);
    expect(await destination.evaluate(() => opener === null)).toBe(true);
    await expect(bar).toHaveCount(0);
  } finally {
    await destination.close();
  }
}

// One load per width and theme: each case mounts the fixture again, as the cases did before.
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Markdown replies in Chat and threads at ${width} ${theme}`, async ({ page, context }) => {
      // Four former cases, each with the default 30 s budget.
      test.setTimeout(4 * 30_000);
      for (const surface of ['chat', 'thread'] as const)
        await test.step(`a Markdown reply renders safely in ${surface}`, () =>
          rendersSafely(page, surface, width, theme));
      await test.step('mixed list markers, divider and wide code in Chat', () =>
        mixedBlocksInChat(page, width, theme));
      await test.step('an outside link confirms inside Chat', () =>
        outsideLinkInChat(page, context, width, theme));
    });

test('a page link opens in the app without reloading; a modified click stays the browser’s', async ({
  page,
}) => {
  const window = await open(page, 'chat', 1440, 'light');
  const link = window.getByTestId('ask-reply').locator('a.tmt-block-link');
  await expect(link).toHaveAttribute('href', '/page/deadbeef');
  await page.evaluate(() => {
    Object.assign(globalThis, { appMarker: 'still here' });
    // A click the app handled is already prevented when it bubbles to the document. The listener
    // records that, then cancels the browser's own action so a modified click opens nothing.
    document.addEventListener('click', (event) => {
      Object.assign(globalThis, { clickPrevented: event.defaultPrevented });
      event.preventDefault();
    });
  });
  await link.click({ modifiers: ['Shift'] });
  expect(
    await page.evaluate(() => (globalThis as { clickPrevented?: boolean }).clickPrevented),
  ).toBe(false);
  await link.click();
  expect(
    await page.evaluate(() => (globalThis as { clickPrevented?: boolean }).clickPrevented),
  ).toBe(true);
  // The document was not replaced: the marker survives and the route moved to the short link.
  await expect
    .poll(() => page.evaluate(() => (globalThis as { appMarker?: string }).appMarker))
    .toBe('still here');
  await expect
    .poll(() => page.evaluate(() => location.pathname + location.hash))
    .toContain('deadbeef');
});
