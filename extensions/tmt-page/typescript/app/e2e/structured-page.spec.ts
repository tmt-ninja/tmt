import { destination } from '../test/ask-fixtures.js';
import { fixturePage } from './ask-fixture.js';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { servePageRuntime } from './page-runtime.js';
import { captureForReview, capturePath, captureTurn, loadingCaptures } from './captures.js';
import { text } from '../src/strings.js';
import { blockWords } from '../src/block-strings.js';

/** The platform's key to the line's end: End, and Cmd+Right on macOS, where End scrolls the
 * document as it does in any text field there. */
const lineEnd = process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End';
/** The platform's key to the end of the text, past every line: a click puts the caret where it
 * lands, so a test that types at the end goes there first. */
const textEnd = process.platform === 'darwin' ? 'Meta+ArrowDown' : 'Control+End';
const textStart = process.platform === 'darwin' ? 'Meta+ArrowUp' : 'Control+Home';

async function mountFixture(page: import('@playwright/test').Page, content = 'plan') {
  await page.goto(fixturePage);
  await page.evaluate(async (content) => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount(content);
  }, content);
  return page.locator('#structured-page-fixture');
}

async function captureEmptyState(page: import('@playwright/test').Page, name: string) {
  const directory = process.env.COLAB_CONVERSION_CAPTURE_DIR;
  if (!directory) return;
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
      await page.screenshot({
        path: `${directory}/${name}-${width}-${theme}.png`,
        animations: 'disabled',
      });
    }
}

test('an empty writer starts the first paragraph with one insert; a reader sees the empty state', async ({
  page,
}) => {
  const host = await mountFixture(page, 'empty');
  await captureEmptyState(page, 'empty-writer-fixture');
  const slot = host.getByRole('button', { name: 'Type / for blocks' });
  await slot.focus();
  await expect(slot).toBeFocused();
  await slot.press('Enter');
  expect(await page.evaluate(() => window.sent)).toHaveLength(0);
  await host.getByRole('textbox', { name: 'Empty paragraph' }).pressSequentially('A');
  await expect.poll(() => page.evaluate(() => window.sent.length)).toBe(1);
  expect((await page.evaluate(() => window.sent))[0]).toMatchObject({
    op: 'insert',
    type: 'paragraph',
    text: 'A',
  });
  await expect(host.locator('[data-block-id]')).toHaveCount(1);
  const reader = await mountFixture(page, 'empty-reader');
  await expect(reader.getByText('This page is empty.')).toBeVisible();
  await captureEmptyState(page, 'empty-reader-fixture');
  await expect(reader.getByRole('button', { name: 'Type / for blocks' })).toHaveCount(0);
});

test('the empty page insert control opens the normal block menu', async ({ page }) => {
  const host = await mountFixture(page, 'empty');
  await host.getByRole('button', { name: 'Insert block' }).click();
  const menu = host.getByRole('listbox', { name: 'Insert a block' });
  await expect(menu).toBeVisible();
  expect(await page.evaluate(() => window.sent)).toHaveLength(0);
  await page.keyboard.press('Escape');
  await expect(menu).toHaveCount(0);
  expect(await page.evaluate(() => window.sent)).toHaveLength(0);
  await host.getByRole('button', { name: 'Insert block' }).click();
  await menu.locator('#block-insert-heading').click();
  await expect.poll(() => page.evaluate(() => window.sent.length)).toBe(1);
  expect((await page.evaluate(() => window.sent))[0]).toMatchObject({
    op: 'insert',
    type: 'heading',
  });
});

for (const width of [1440, 390]) {
  test(`#7104 insert menu has the exact document groups, rows and keys at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    const host = await mountFixture(page, 'spec');
    const id = 'e0000000-0000-4000-8000-000000000004';
    await page.evaluate(
      (id) =>
        window.agentBatch([
          { op: 'insert', id, type: 'paragraph', parent: 'root', after: 'l2', text: '' },
        ]),
      id,
    );
    await host.locator(`[data-block-id="${id}"]`).click();
    const editor = host.locator(`[data-block-id="${id}"] [contenteditable="true"]`);
    await editor.press('/');
    const menu = host.getByRole('listbox', { name: 'Insert a block' });
    await expect(menu).toBeVisible();
    await expect(menu.locator('[data-slot="block-menu-group"]')).toHaveText([
      'Basic',
      'Structure',
      'Media',
    ]);
    const options = menu.getByRole('option');
    await expect(options).toHaveCount(16);
    expect(
      await options.evaluateAll((rows) =>
        rows.map((row) => [
          row.querySelector('.tmt-block-menu-label')?.firstChild?.textContent,
          row.querySelector('kbd')?.textContent,
        ]),
      ),
    ).toEqual([
      ['Text', '/text'],
      ['Heading 2', '##'],
      ['Heading 3', '###'],
      ['Bulleted list', '-'],
      ['Numbered list', '1.'],
      ['To-do', '[]'],
      ['Quote', '>'],
      ['Divider', '---'],
      ['Callout', '!!'],
      ['Toggle', '/toggle'],
      ['Table', '/table'],
      ['Code', '```'],
      ['Question', '/q'],
      ['Diagram', '/diagram'],
      ['Chart', '/chart'],
      ['Image or file', '/file'],
    ]);
    if (process.env.COLAB_CAPTURE_DIR) {
      for (const theme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        await page.screenshot({ path: capturePath(`7104-menu-${width}-${theme}.png`) });
      }
    }
  });
}

for (const [marker, kind] of [
  ['## ', 'heading'],
  ['### ', 'heading'],
  ['- ', 'list-item'],
  ['* ', 'list-item'],
  ['1. ', 'list-item'],
  ['[] ', 'todo'],
  ['> ', 'quote'],
  ['--- ', 'divider'],
  ['```', 'code'],
  ['!! ', 'callout'],
] as const) {
  test(`#7104 typing ${JSON.stringify(marker)} makes ${kind} and undo restores the literal`, async ({
    page,
  }) => {
    const host = await mountFixture(page);
    const block = host.locator('[data-block-id="e"]');
    await block.click();
    const editor = block.locator('[contenteditable="true"]');
    await editor.pressSequentially(marker);
    const converted = host.locator(`[data-block-id][data-kind="${kind}"]`);
    if (kind === 'divider') {
      await expect(converted).toHaveCount(1);
      await expect(converted.locator('hr')).toBeVisible();
      await expect(block).toHaveCount(0);
      // The caret goes on below it (#9191).
      await expect(
        host.locator('[data-kind="divider"] + [data-block-id] [contenteditable="true"]'),
      ).toBeFocused();
      await page.keyboard.press('ControlOrMeta+z');
    } else {
      await expect(block).toHaveAttribute('data-kind', kind);
      await expect(editor).toBeEmpty();
      await editor.press('ControlOrMeta+z');
    }
    await expect(block).toHaveAttribute('data-kind', 'text');
    await expect(editor).toBeFocused();
    await expect.poll(() => editor.evaluate((node) => node.textContent)).toBe(marker);
    if (kind === 'divider') {
      await editor.press('ControlOrMeta+Shift+z');
      await expect(converted).toHaveCount(1);
      await expect(block).toHaveCount(0);
    }
  });
}

test('#7834 divider undo keeps the editor through the preceding view and the restore', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="e"]');
  const editor = block.locator('[contenteditable="true"]');
  const divider = host.locator('[data-block-id][data-kind="divider"]');
  await page.evaluate(() => window.holdServe(true));
  await block.click();
  await editor.pressSequentially('--- ');
  await expect(divider).toHaveCount(1);
  await expect(block).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.keyboard.press('ControlOrMeta+z');
  await expect(editor).toBeFocused();

  // A separate view arrives while the conversion still awaits its commit. It has the old,
  // empty paragraph, while the optimistic restore should keep the visible editor's literal.
  await page.evaluate(() => window.agentReplace('p', 'Ship the stack.', 'Agent updated this.'));
  await expect(host.locator('[data-block-id="p"]')).toHaveText('Agent updated this.');
  await expect.poll(() => editor.evaluate((node) => node.textContent)).toBe('--- ');
  await expect(editor).toBeFocused();

  // Commit the conversion, then let the serve hold the queued restore separately.
  await page.evaluate(() => {
    window.holdServe(false);
    window.holdServe(true);
  });
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await expect.poll(() => editor.evaluate((node) => node.textContent)).toBe('--- ');
  await expect(editor).toBeFocused();
  await page.evaluate(() => window.holdServe(false));
  await expect.poll(() => editor.evaluate((node) => node.textContent)).toBe('--- ');
  await editor.press('ControlOrMeta+Shift+z');
  await expect(divider).toHaveCount(1);
  await expect(block).toHaveCount(0);
});

test('#7104 Toggle opens and closes with Enter and Space without replacing its child', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const id = 'e0000000-0000-4000-8000-000000000005';
  const child = 'e0000000-0000-4000-8000-000000000006';
  await page.evaluate(
    ({ id, child }) =>
      window.agentBatch([
        {
          op: 'insert',
          id,
          type: 'card',
          parent: 'root',
          after: 'e',
          props: { title: 'Details', collapsible: true, collapsed: true },
        },
        {
          op: 'insert',
          id: child,
          type: 'paragraph',
          parent: id,
          after: null,
          text: 'Nested detail',
        },
      ]),
    { id, child },
  );
  const details = host.locator(`[data-block-id="${id}"] details`);
  const summary = details.locator('summary');
  await expect(summary).toHaveText('Details');
  const chevron = summary.locator('.tmt-block-toggle-chevron');
  await expect(chevron).toBeVisible();
  await expect(chevron).toHaveCSS('transform', 'none');
  const detail = details.locator(`[data-block-id="${child}"]`);
  await expect(detail).toBeHidden();
  await summary.focus();
  await summary.press('Enter');
  await expect(summary).toHaveCSS('outline-style', 'solid');
  const focusMatchesTokens = await summary.evaluate((element) => {
    const reference = document.createElement('span');
    reference.style.outline = 'var(--tmt-ui-focus-width) solid var(--tmt-ui-color-focus)';
    reference.style.borderRadius = 'var(--tmt-ui-radius-field)';
    element.append(reference);
    const actual = getComputedStyle(element);
    const expected = getComputedStyle(reference);
    const matches =
      actual.outlineColor === expected.outlineColor &&
      actual.outlineWidth === expected.outlineWidth &&
      actual.borderRadius === expected.borderRadius;
    reference.remove();
    return matches;
  });
  expect(focusMatchesTokens).toBe(true);
  await expect(detail).toHaveText('Nested detail');
  await expect(detail).toBeVisible();
  await expect(chevron).toHaveCSS('transform', 'matrix(0, 1, -1, 0, 0, 0)');
  await summary.press('Space');
  await expect(detail).toHaveCount(1);
  await expect(detail).toBeHidden();
  await expect(summary).toBeFocused();
  await summary.evaluate((element) => element.blur());
  await summary.click();
  await expect(summary).toHaveCSS('outline-style', 'none');
  await expect(detail).toBeVisible();
});

test('#7104 keyboard selection skips a closed Toggle and Delete leaves its child intact', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const id = 'e0000000-0000-4000-8000-000000000011';
  const child = 'e0000000-0000-4000-8000-000000000012';
  await page.evaluate(
    ({ id, child }) =>
      window.agentBatch([
        {
          op: 'insert',
          id,
          type: 'card',
          parent: 'root',
          after: 'p',
          props: { title: 'Details', collapsible: true, collapsed: true },
        },
        { op: 'insert', id: child, type: 'paragraph', parent: id, after: null, text: 'Keep me' },
      ]),
    { id, child },
  );
  const before = host.locator('[data-block-id="p"]');
  const toggle = host.locator(`[data-block-id="${id}"]`);
  const detail = host.locator(`[data-block-id="${child}"]`);
  const after = host.locator('[data-block-id="e"]');
  const summary = toggle.locator('summary');
  const selectToggle = async () => {
    await before.click();
    await before.locator('[contenteditable="true"]').press('Escape');
    await page.keyboard.press('ArrowDown');
    await expect(toggle).toBeFocused();
  };
  await expect(detail).toBeHidden();
  await selectToggle();
  await page.keyboard.press('Shift+ArrowDown');
  // Several selected blocks: the editor that waits for typing over them has the focus (#9186).
  await expect(host.locator('[data-waiting] [contenteditable="true"]')).toBeFocused();
  await expect(toggle).toHaveAttribute('data-selected', '');
  await expect(after).toHaveAttribute('data-selected', '');
  await page.keyboard.press('ArrowUp');
  await expect(toggle).toBeFocused();

  // The reader's local open state, independent of the saved collapsed prop, controls the order.
  await summary.click();
  await expect(detail).toBeVisible();
  await selectToggle();
  await page.keyboard.press('ArrowDown');
  await expect(detail).toBeFocused();
  await summary.click();
  await expect(detail).toBeHidden();
  await selectToggle();
  await page.keyboard.press('ArrowDown');
  await expect(after).toBeFocused();
  await page.keyboard.press('Delete');
  await expect(after).toHaveCount(0);
  await expect
    .poll(() => page.evaluate(() => window.sent.filter((op) => op.op === 'delete')))
    .toEqual([{ op: 'delete', id: 'e' }]);
  await summary.click();
  await expect(detail).toBeVisible();
  await expect(detail).toHaveText('Keep me');
});

test('#7104 undo and redo a slash toggle insert restores the original IDs', async ({ page }) => {
  const host = await mountFixture(page);
  const original = host.locator('[data-block-id="e"]');
  await original.click();
  await original.locator('[contenteditable="true"]').pressSequentially('/toggle');
  await page.keyboard.press('Enter');

  const replacements = () => page.evaluate(() => window.sent.filter((op) => op.op === 'insert'));
  await expect.poll(async () => (await replacements()).length).toBe(2);
  const inserted = await replacements();
  const ids = inserted.map((op) => op.id);
  const block = (id: string) => host.locator(`[data-block-id="${id}"]`);
  await expect(original).toHaveCount(0);
  await expect(block(ids[0]!)).toHaveAttribute('data-kind', 'card');
  expect(inserted[1]).toMatchObject({ parent: ids[0], type: 'paragraph' });
  await expect(block(ids[0]!).locator(`[data-block-id="${ids[1]}"]`)).toBeVisible();
  await page.keyboard.press('ControlOrMeta+z');
  for (const id of ids) await expect(block(id)).toHaveCount(0);
  await expect(original).toBeVisible();
  await page.evaluate(() => window.settleEdits());
  const beforeRedo = await page.evaluate(() => window.sent.length);
  await page.keyboard.press('ControlOrMeta+Shift+z');
  await expect(original).toHaveCount(0);
  for (const id of ids) await expect(block(id)).toBeVisible();
  await expect
    .poll(() => page.evaluate((at) => window.sent.slice(at), beforeRedo))
    .toEqual([
      { op: 'restore', id: ids[0] },
      { op: 'delete', id: 'e' },
      ...ids.slice(1).map((id) => ({ op: 'restore', id })),
    ]);
});

test('a slash quote turns the empty paragraph in place, and undo and redo keep its ID (#8101)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="e"]');
  await block.click();
  const editor = block.locator('[contenteditable="true"]');
  await editor.pressSequentially('/quote', { delay: 20 });
  await editor.press('Enter');
  await expect(block).toHaveAttribute('data-kind', 'quote');
  // The editor stays in the block: the filter is gone and typing goes on.
  await expect(editor).toBeFocused();
  await expect(editor).toHaveText('');
  await page.keyboard.press('ControlOrMeta+z');
  await expect(block).toHaveAttribute('data-kind', 'text');
  await expect.poll(() => page.evaluate(() => window.serveText('e'))).toBe('');
  await page.evaluate(() => window.settleEdits());
  const beforeRedo = await page.evaluate(() => window.sent.length);
  await page.keyboard.press('ControlOrMeta+Shift+z');
  await expect(block).toHaveAttribute('data-kind', 'quote');
  await expect
    .poll(() => page.evaluate((at) => window.sent.slice(at), beforeRedo))
    .toEqual([{ op: 'retype', id: 'e', type: 'quote' }]);
  await editor.pressSequentially('Said', { delay: 20 });
  await expect.poll(() => page.evaluate(() => window.serveText('e'))).toBe('Said');
  const sent = await page.evaluate(() => window.sent.map((op) => op.op));
  expect(sent.filter((op) => op === 'insert' || op === 'delete')).toEqual([]);
});

test('#7104 Enter on a selected divider keeps selection and arrow navigation', async ({ page }) => {
  const host = await mountFixture(page);
  const empty = host.locator('[data-block-id="e"]');
  await empty.click();
  await empty.locator('[contenteditable="true"]').pressSequentially('--- ');
  const divider = host.locator('[data-block-id][data-kind="divider"]');
  await expect(divider).toHaveCount(1);
  // The caret is below it (#9191); Escape selects.
  await page.keyboard.press('Escape');
  await expect(divider).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(divider).toBeFocused();
  await expect(divider).toHaveAttribute('data-selected', '');
  await expect(host.locator('[contenteditable="true"]')).toHaveCount(0);
  await page.keyboard.press('ArrowUp');
  await expect(host.locator('[data-block-id="p"]')).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(divider).toBeFocused();
});

test('#7104 quote, divider and Toggle draw together', async ({ page }) => {
  const host = await mountFixture(page, 'empty');
  const ids = ['007', '008', '009', '010'].map(
    (last) => `e0000000-0000-4000-8000-000000000${last}`,
  );
  await page.evaluate(
    ([quote, divider, toggle, child]) =>
      window.agentBatch([
        {
          op: 'insert',
          id: quote!,
          type: 'quote',
          parent: 'root',
          after: null,
          text: 'Make the change easy to review.',
        },
        { op: 'insert', id: divider!, type: 'divider', parent: 'root', after: quote!, props: {} },
        {
          op: 'insert',
          id: toggle!,
          type: 'card',
          parent: 'root',
          after: divider!,
          props: { title: 'Additional context', collapsible: true },
        },
        {
          op: 'insert',
          id: child!,
          type: 'paragraph',
          parent: toggle!,
          after: null,
          text: 'A detail inside the toggle.',
        },
      ]),
    ids,
  );
  const quote = host.locator('blockquote');
  await expect(quote).toHaveText('Make the change easy to review.');
  const hasPrimaryColor = () =>
    quote.evaluate((element) => {
      const expected = document.createElement('span');
      expected.style.color = 'var(--tmt-ui-color-text)';
      element.append(expected);
      const equal = getComputedStyle(element).color === getComputedStyle(expected).color;
      expected.remove();
      return equal;
    });
  expect(await hasPrimaryColor()).toBe(true);
  await expect(host.getByRole('separator')).toHaveCount(1);
  await expect(host.locator('details summary')).toHaveText('Additional context');
  await expect(host.getByText('A detail inside the toggle.', { exact: true })).toBeVisible();
  if (process.env.COLAB_CAPTURE_DIR) {
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        await page.screenshot({ path: capturePath(`7104-blocks-${width}-${theme}.png`) });
      }
    }
  }
});

test('a refused first insert keeps the text for retry', async ({ page }) => {
  const host = await mountFixture(page, 'empty-failure');
  await host.getByRole('button', { name: 'Type / for blocks' }).click();
  await host.getByRole('textbox', { name: 'Empty paragraph' }).pressSequentially('A');
  await expect(host.getByRole('alert')).toContainText('could not be saved');
  await expect(host.getByRole('textbox', { name: 'Empty paragraph' })).toHaveText('A');
  await host.getByRole('button', { name: 'Retry' }).click();
  await expect(host.locator('[data-block-id]')).toHaveCount(1);
  await expect(host.locator('[data-block-id]')).toHaveText('A');
});

test('a structured page draws its blocks and edits only the focused one', async ({ page }) => {
  const host = await mountFixture(page);
  await expect(host.getByRole('heading', { name: 'Plan' })).toBeVisible();
  await expect(host.locator('[data-block-id]')).toHaveCount(4);
  // At rest no block holds an editor.
  await expect(host.locator('[contenteditable="true"]')).toHaveCount(0);
  await host.locator('[data-block-id="p"]').click();
  await expect(host.locator('[contenteditable="true"]')).toHaveCount(1);
  await expect(host.locator('[data-block-id="p"] [contenteditable="true"]')).toHaveText(
    'Ship the stack.',
  );
});

test('typing in a block while an agent edits the same block loses neither', async ({ page }) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  await editor.pressSequentially(' Today.', { delay: 40 });
  // Mid-typing, before the person's text is sent, an agent changes the start of the same block.
  await page.evaluate(() => window.agentReplace('p', 'Ship', 'Merge'));
  await editor.pressSequentially(' Then rest.', { delay: 40 });
  const merged = 'Merge the stack. Today. Then rest.';
  await expect(editor).toHaveText(merged);
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe(merged);
  // Typing went out in bursts with merge bases, never once per key.
  const sent = await page.evaluate(() => window.sent);
  expect(sent.length).toBeGreaterThan(0);
  expect(sent.length).toBeLessThan(5);
  expect(sent.every((op) => op.op === 'text' && 'overlap' in op && op.overlap === 'both')).toBe(
    true,
  );
});

test('an agent edit while the person sends lands without moving the caret back', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  await editor.pressSequentially(' A', { delay: 20 });
  // Rest long enough for the op to go out, then the agent writes while it is in flight.
  await page.waitForFunction(() => window.sent.length === 1);
  await page.evaluate(() => window.agentReplace('p', 'stack', 'whole stack'));
  await editor.pressSequentially('B', { delay: 20 });
  await expect(editor).toHaveText('Ship the whole stack. AB');
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the whole stack. AB');
});

test('typing without a pause goes out once a second, also with keys while a change is on its way', async ({
  page,
}) => {
  await page.clock.install();
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  await host.locator('[data-block-id="p"] [contenteditable="true"]').press('End');
  await page.clock.pauseAt(Date.now() + 60_000);
  const words = ' every letter of this goes out';
  for (const key of words) {
    await page.keyboard.type(key);
    await page.clock.runFor(200);
  }
  // Six seconds of typing; the serve takes 120 ms for each change.
  expect(await page.evaluate(() => window.attempts.length)).toBeLessThanOrEqual(6);
  await page.clock.runFor(1000);
  expect(await page.evaluate(() => window.serveText('p'))).toBe(`Ship the stack.${words}`);
});

test('the last letters go out at once when the block is left', async ({ page }) => {
  await page.clock.install();
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  await host.locator('[data-block-id="p"] [contenteditable="true"]').press('End');
  await page.clock.pauseAt(Date.now() + 60_000);
  // The second letter comes while the first is on its way, the third after that.
  await page.keyboard.type('A');
  await page.clock.runFor(350);
  expect(await page.evaluate(() => window.attempts.length)).toBe(1);
  await page.keyboard.type('B');
  await page.clock.runFor(100);
  await page.keyboard.type('C');
  await host.locator('[data-block-id="h"]').click();
  expect(await page.evaluate(() => window.attempts.length)).toBe(2);
  await page.clock.runFor(120);
  expect(await page.evaluate(() => window.serveText('p'))).toBe('Ship the stack.ABC');
});

test('Enter splits a block at the caret and Backspace at its start joins it back', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const first = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await first.press('End');
  // Typing not sent yet goes in the split's batch.
  await first.pressSequentially(' Now', { delay: 20 });
  for (let i = 0; i < ' the stack. Now'.length; i++) await first.press('ArrowLeft');
  await first.press('Enter');
  const blocks = host.locator('[data-block-id]');
  await expect(blocks).toHaveCount(5);
  await expect(blocks.nth(1)).toHaveText('Ship');
  // The new block holds the rest and the editor, with the caret at its start.
  const second = blocks.nth(2).locator('[contenteditable="true"]');
  await expect(second).toHaveText(' the stack. Now');
  await second.pressSequentially('X', { delay: 20 });
  await expect(second).toHaveText('X the stack. Now');
  await expect.poll(() => page.evaluate(() => window.sent.at(-1))).toMatchObject({ op: 'text' });
  await second.press('Home');
  await second.press('Backspace');
  await expect(blocks).toHaveCount(4);
  const joined = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await expect(joined).toHaveText('ShipX the stack. Now');
  // The caret sits at the join.
  await joined.pressSequentially('|', { delay: 20 });
  await expect(joined).toHaveText('Ship|X the stack. Now');
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship|X the stack. Now');
  // Each gesture went out as one batch.
  const sent = await page.evaluate(() => window.sent.map((op) => op.op));
  expect(sent.filter((op) => op === 'insert')).toHaveLength(1);
  expect(sent.filter((op) => op === 'delete')).toHaveLength(1);
});

test('Backspace then Esc while the split is still out joins the blocks and leaves no landed draft to restore (#6749)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const served = () => page.evaluate(() => window.serveText('p'));
  const drafts = () => page.evaluate(() => window.blockDrafts());
  await host.locator('[data-block-id="p"]').click();
  const first = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await first.press('Home');
  for (let i = 0; i < 'Ship'.length; i++) await first.press('ArrowRight');
  // The split stays out, and the reload store is slow, as a phone's can be.
  await page.evaluate(() => {
    window.holdServe(true);
    window.holdDraftSaves(true);
  });
  await first.press('Enter');
  const blocks = host.locator('[data-block-id]');
  await expect(blocks).toHaveCount(5);
  const second = blocks.nth(2).locator('[contenteditable="true"]');
  await expect(second).toBeFocused();
  await second.press('Backspace');
  await page.keyboard.press('Escape');
  await page.evaluate(() => window.holdServe(false));
  // The Backspace joined though Esc closed the editor before the split landed.
  await expect.poll(served).toBe('Ship the stack.');
  await expect(blocks).toHaveCount(4);
  await expect(host.locator('[data-block-id="p"]')).toHaveAttribute('data-selected', '');
  // The split's draft is saved only now, while the join's is still slow: a reload would find
  // nothing that landed to offer back.
  await page.evaluate(() => window.releaseDraftSave());
  await expect.poll(drafts).toEqual([]);
  await page.evaluate(() => window.holdDraftSaves(false));
  await expect.poll(drafts).toEqual([]);
});

test('a key the editor takes while a batch settles is never redrawn away (#6221)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  await page.evaluate(() => window.holdServe(true));
  const before = await page.evaluate(() => window.sent.length);
  await editor.pressSequentially('X', { delay: 20 });
  await expect.poll(() => page.evaluate(() => window.sent.length)).toBe(before + 1);
  // The batch reaches the serve and is held there.
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  // Every text the editor shows from here on: a key, once shown, never leaves it.
  const shown = await page.evaluate(async () => {
    const root = document.querySelector<HTMLElement>(
      '#structured-page-fixture [data-block-id="p"] [contenteditable="true"]',
    )!;
    const texts: string[] = [];
    const observer = new MutationObserver(() => texts.push(root.textContent ?? ''));
    observer.observe(root, { subtree: true, childList: true, characterData: true });
    // The batch settles, and the editor takes a key before its redraw runs.
    window.holdServe(false);
    for (let i = 0; i < 60; i++) await Promise.resolve();
    document.execCommand('insertText', false, 'Y');
    // Watch until the serve holds the key too, at most 5 s.
    for (let wait = 0; wait < 100 && !window.serveText('p')?.endsWith('XY'); wait++)
      await new Promise((resolve) => setTimeout(resolve, 50));
    observer.disconnect();
    return texts;
  });
  const typed = shown.findIndex((text) => text.endsWith('XY'));
  expect(typed).toBeGreaterThanOrEqual(0);
  expect(shown.slice(typed).filter((text) => !text.endsWith('XY'))).toEqual([]);
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toMatch(/XY$/);
});

test('a batch that has not landed after 2 s says so until it does (#6735)', async ({ page }) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  await page.evaluate(() => window.holdServe(true));
  await editor.pressSequentially('X', { delay: 20 });
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  const saving = page.getByRole('status').filter({ hasText: 'Saving your change…' });
  // Not at once: a batch that lands within 2 s draws nothing.
  await expect(saving).toHaveCount(0);
  await expect(saving).toBeVisible({ timeout: 5_000 });
  await page.evaluate(() => window.holdServe(false));
  await expect(saving).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toMatch(/X$/);
});

test('a key the editor takes while a batch settles merges with an agent edit the redraw brings (#6221)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  await page.evaluate(() => window.holdServe(true));
  const before = await page.evaluate(() => window.sent.length);
  await editor.pressSequentially('X', { delay: 20 });
  await expect.poll(() => page.evaluate(() => window.sent.length)).toBe(before + 1);
  // The batch reaches the serve and is held there; an agent changes the block's start meanwhile.
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.evaluate(() => window.agentReplace('p', 'Ship', 'SHIP'));
  // Every text the editor shows from here on: a key, once shown, never leaves it.
  const shown = await page.evaluate(async () => {
    const root = document.querySelector<HTMLElement>(
      '#structured-page-fixture [data-block-id="p"] [contenteditable="true"]',
    )!;
    const texts: string[] = [];
    const observer = new MutationObserver(() => texts.push(root.textContent ?? ''));
    observer.observe(root, { subtree: true, childList: true, characterData: true });
    // The batch settles, and the editor takes a key before its redraw runs.
    window.holdServe(false);
    for (let i = 0; i < 60; i++) await Promise.resolve();
    document.execCommand('insertText', false, 'Y');
    // Watch until the serve holds the key too, at most 5 s.
    for (let wait = 0; wait < 100 && !window.serveText('p')?.endsWith('XY'); wait++)
      await new Promise((resolve) => setTimeout(resolve, 50));
    observer.disconnect();
    return texts;
  });
  const typed = shown.findIndex((text) => text.endsWith('XY'));
  expect(typed).toBeGreaterThanOrEqual(0);
  expect(shown.slice(typed).filter((text) => !text.endsWith('XY'))).toEqual([]);
  // Both writers' changes stay, in the editor and on the serve.
  await expect(editor).toHaveText(/^SHIP.*XY$/);
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toMatch(/^SHIP.*XY$/);
});

test('a block inserted above the one being typed in keeps its editor and its keys (#6221)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  await editor.pressSequentially(' X', { delay: 20 });
  // The editor element itself: a remount would draw a new, empty one.
  await editor.evaluate((node) => ((window as unknown as { typedIn?: Element }).typedIn = node));
  // An agent inserts a block above the one being typed in, before the typing is sent.
  await page.evaluate(() =>
    window.agentBatch([
      { op: 'insert', id: 'n', type: 'paragraph', parent: 'root', after: 'h', text: 'Agent note.' },
    ]),
  );
  await expect(host.locator('[data-block-id="n"]')).toHaveText('Agent note.');
  expect(
    await editor.evaluate((node) => (window as unknown as { typedIn?: Element }).typedIn === node),
  ).toBe(true);
  await editor.pressSequentially('Y', { delay: 20 });
  await expect(editor).toHaveText(/ XY$/);
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toMatch(/ XY$/);
});

test("focus on a selected block's handle stays there while an agent edit redraws the page (#6221)", async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  // Esc selects the block, which shows its handle.
  await page.keyboard.press('Escape');
  await expect(host.locator('[data-block-id="p"]')).toBeFocused();
  // The handle is out of the tab order (tabindex -1); focus reaches it from a pointer or a script.
  const handle = host.locator('[data-block-id="p"]').getByRole('button', { name: 'Block actions' });
  await handle.focus();
  await expect(handle).toBeFocused();
  // An agent edit elsewhere redraws the page: the handle keeps focus.
  await expect(host.locator('[data-recent-update]')).toHaveCount(0);
  const before = await handle.boundingBox();
  await page.evaluate(() => window.agentReplace('h', 'Plan', 'PLAN'));
  await expect(host.locator('[data-block-id="h"]')).toContainText('PLAN');
  await expect(handle).toBeFocused();
  const hint = host.locator('[data-recent-update]');
  await expect(hint).toHaveAttribute('data-block-id', 'h');
  await expect(hint).toHaveAttribute('data-recent-update', 'Updated just now');
  expect(await handle.boundingBox()).toEqual(before);
  await expect(hint).toHaveCount(0);
  await expect(handle).toBeFocused();
});

test('a key typed right after Enter reaches the new block (#6229)', async ({ page }) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  await page.evaluate(() => window.holdServe(true));
  const before = await page.evaluate(() => window.sent.length);
  await editor.pressSequentially(' X', { delay: 20 });
  await expect.poll(() => page.evaluate(() => window.sent.length)).toBe(before + 1);
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  // Enter opens the new block at once, and the next key has no time to wait.
  await page.keyboard.press('Enter');
  await page.keyboard.insertText('Y');
  await page.evaluate(() => window.holdServe(false));
  const blocks = host.locator('[data-block-id]');
  await expect(blocks.nth(1)).toHaveText(/ X$/);
  await expect(blocks.nth(2)).toHaveText('Y');
  await expect(blocks.nth(2).locator('[contenteditable="true"]')).toBeFocused();
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toMatch(/ X$/);
});

test('/ in an empty paragraph opens the insert menu, which filters and inserts', async ({
  page,
}) => {
  const host = await mountFixture(page);
  // An empty paragraph at rest reads as space; only the focused one shows its placeholder.
  const drawn = () =>
    host
      .locator('[data-block-id="e"] [data-slot="text-block"]')
      .evaluate((node) => getComputedStyle(node, '::before').content);
  expect(['none', 'normal', '""']).toContain(await drawn());
  await host.locator('[data-block-id="e"]').click();
  await expect(host.locator('[data-block-id="e"]')).toContainText('Type / for blocks');
  const editor = host.locator('[data-block-id="e"] [contenteditable="true"]');
  await editor.press('/');
  const menu = page.getByRole('listbox', { name: 'Insert a block' });
  await expect(menu.getByRole('option')).toHaveText([
    'TextPlain text/text',
    'Heading 2Section heading##',
    'Heading 3Subsection heading###',
    'Bulleted listUnordered items-',
    'Numbered listItems in order1.',
    'To-doItems to check off[]',
    'QuoteQuoted passage>',
    'DividerSeparate sections---',
    'CalloutDraw attention to a note!!',
    'ToggleCollapsible section/toggle',
    'TableColumns and rows/table',
    'CodeA file or a command```',
    'QuestionChoices or a short answer/q',
    'DiagramDraw from Mermaid source/diagram',
    'ChartVisualize data/chart',
  ]);
  await editor.pressSequentially('to', { delay: 20 });
  await expect(menu.getByRole('option')).toHaveText([
    'To-doItems to check off[]',
    'ToggleCollapsible section/toggle',
  ]);
  // Esc closes and keeps what was typed.
  await editor.press('Escape');
  await expect(menu).toHaveCount(0);
  await expect(editor).toHaveText('/to');
  // Typing on after Esc does not reopen it; clearing and typing / again does.
  for (let i = 0; i < 3; i++) await editor.press('Backspace');
  await editor.press('/');
  await editor.pressSequentially('he', { delay: 20 });
  await expect(menu.getByRole('option', { selected: true })).toHaveText(
    'Heading 2Section heading##',
  );
  await editor.press('Enter');
  await expect(menu).toHaveCount(0);
  // The slash paragraph turned into the heading in place and keeps the editor.
  await expect(host.locator('[data-block-id="e"]')).toHaveAttribute('data-kind', 'heading');
  const typedIn = host.locator('[contenteditable="true"]');
  await typedIn.pressSequentially('Next', { delay: 20 });
  // While typing, the heading part is a div with the heading role (valid markup for the editor).
  await expect(host.getByRole('heading', { name: 'Next' })).toBeVisible();
  const sent = await page.evaluate(() => window.sent.map((op) => op.op));
  expect(sent).toContain('retype');
  expect(sent).not.toContain('insert');
  expect(sent).not.toContain('delete');
});

test('Esc selects the block, Delete removes it with an Undo line, and ⌘Z brings it back', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const blocks = host.locator('[data-block-id]');
  await host.locator('[data-block-id="p"]').click();
  await host.locator('[data-block-id="p"] [contenteditable="true"]').press('Escape');
  // Typing turned into selecting the block: no editor, the block selected and focused.
  await expect(host.locator('[contenteditable="true"]')).toHaveCount(0);
  await expect(host.locator('[data-block-id="p"]')).toHaveAttribute('data-selected', '');
  await expect(host.locator('[data-block-id="p"]')).toBeFocused();
  await page.keyboard.press('Delete');
  await expect(host.locator('[data-block-id="p"]')).toHaveCount(0);
  await expect(blocks).toHaveCount(3);
  const toast = page.getByRole('status').filter({ hasText: 'Deleted 1 block' });
  await expect(toast).toBeVisible();
  // The next block holds the selection, so the keys stay on the page.
  await expect(host.locator('[data-block-id="e"]')).toBeFocused();
  await toast.getByRole('button', { name: 'Undo' }).click();
  await expect(host.locator('[data-block-id="p"]')).toHaveText('Ship the stack.');
  await expect(toast).toHaveCount(0);
  await expect
    .poll(() => page.evaluate(() => window.sent.map((op) => op.op)))
    .toEqual(['delete', 'restore']);
  // The keyboard way: ↓ moves the selection, Delete, then ⌘Z (Ctrl+Z off macOS).
  await host.locator('[data-block-id="p"]').focus();
  await page.keyboard.press('ArrowDown');
  await expect(host.locator('[data-block-id="e"]')).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(host.locator('[data-block-id="t"]')).toHaveAttribute('data-selected', '');
  await page.keyboard.press('Backspace');
  await expect(host.locator('[data-block-id="t"]')).toHaveCount(0);
  await page.keyboard.press('ControlOrMeta+z');
  await expect(host.locator('[data-block-id="t"]')).toHaveText('Review');
});

test('typing in a block draws it pixel for pixel as at rest, in valid markup', async ({ page }) => {
  const errors: string[] = [];
  page.on('console', (message) => {
    if (message.type() === 'error') errors.push(message.text());
  });
  const host = await mountFixture(page);
  // Compare only the layout: no selection tint, caret or placeholder.
  await page.addStyleTag({
    content:
      '.tmt-block{background:none!important}[contenteditable]{caret-color:transparent}' +
      '.tmt-block-editor-placeholder{visibility:hidden}',
  });
  for (const id of ['h', 'p', 'e', 't']) {
    const block = host.locator(`[data-block-id="${id}"]`);
    const rest = await block.screenshot();
    const box = await block.boundingBox();
    await block.click();
    await expect(block.locator('[contenteditable="true"]')).toHaveCount(1);
    await page.mouse.move(0, 0);
    expect(await block.boundingBox(), id).toEqual(box);
    expect((await block.screenshot()).equals(rest), `${id} shifts while typing`).toBe(true);
    // No contenteditable root inside a phrasing element (p, h2, h3, span).
    expect(
      await block
        .locator('[contenteditable="true"]')
        .evaluate((node) => node.parentElement!.tagName),
      id,
    ).toBe('DIV');
    await block.locator('[contenteditable="true"]').press('Escape');
    await page.keyboard.press('Escape');
  }
  expect(errors.filter((error) => error.includes('cannot be a descendant'))).toEqual([]);
});

test('Copy link to block copies one canonical URL by pointer and keyboard', async ({ page }) => {
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const clipboard: string[] = [];
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (value: string) => void clipboard.push(value),
        readText: async () => clipboard.join('\n'),
      },
    });
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('plan', { copyBlockLink: true });
  });
  const block = page.locator('[data-block-id="p"]');
  const menu = page.getByRole('menu', { name: 'Block actions', exact: true });
  const copy = menu.getByRole('menuitem', { name: 'Copy link to block', exact: true });
  const href = 'https://colab.example/page/page#anchor=block-p';
  const clipboard = () => page.evaluate(() => navigator.clipboard.readText());
  await block.hover();
  await block.getByRole('button', { name: 'Block actions', exact: true }).click();
  await expect(copy).toHaveCount(1);
  await copy.click();
  await expect.poll(clipboard).toBe(href);
  await expect(menu).toHaveCount(0);
  await block.focus();
  await page.keyboard.press('Shift+F10');
  await expect(copy).toBeVisible();
  await page.keyboard.press('Home');
  await expect(menu).toHaveAttribute('aria-activedescendant', 'block-action-copy-link');
  await page.keyboard.press('Enter');
  await expect.poll(clipboard).toBe(`${href}\n${href}`);
  await expect(menu).toHaveCount(0);
  expect(await page.evaluate(() => window.sent)).toEqual([]);
});

test("the code in the head of a topic's menu copies the topic's link, on a phone too (#9479)", async ({
  page,
}) => {
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await page.evaluate(async () => {
      const copied: string[] = [];
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: {
          writeText: async (value: string) => void copied.push(value),
          readText: async () => copied.join('\n'),
        },
      });
      const path = '/test/structured-page-browser.tsx';
      (await import(path)).mount('topic-blocks', { copyBlockLink: true });
    });
    const topic = page.locator('[data-block-id="billing"]');
    await topic.getByRole('heading', { name: 'Billing' }).hover();
    await topic.getByRole('button', { name: 'Topic actions' }).click();
    const menu = page.getByRole('menu', { name: 'Block actions', exact: true });
    const code = menu.getByRole('menuitem', { name: 'Copy link to T-8F4A', exact: true });
    // The code and the agent are on one line, and the link is the first action.
    const middle = async (at: Locator) => {
      const box = (await at.boundingBox())!;
      return box.y + box.height / 2;
    };
    expect(
      Math.abs((await middle(code)) - (await middle(menu.locator('.structured-topic-owner')))),
    ).toBeLessThan(2);
    const names = await menu.locator('[id^="block-action-"]').allInnerTexts();
    expect(names[0]).toBe('Copy link');
    expect(names.slice(-2).map((name) => name.split('\n')[0])).toEqual([
      'Turn into a heading',
      'Delete',
    ]);
    await code.click();
    await expect
      .poll(() => page.evaluate(() => navigator.clipboard.readText()))
      .toBe('https://colab.example/page/page#anchor=block-billing');
    await expect(menu).toHaveCount(0);
  }
});

/** The colour the page paints at one point, read from a screenshot: what shows, not a token. */
async function paintedAt(page: import('@playwright/test').Page, x: number, y: number) {
  const png = (
    await page.screenshot({ clip: { x: Math.round(x), y: Math.round(y), width: 1, height: 1 } })
  ).toString('base64');
  return page.evaluate(async (png) => {
    const image = new Image();
    image.src = `data:image/png;base64,${png}`;
    await image.decode();
    const canvas = document.createElement('canvas');
    canvas.width = canvas.height = 1;
    const context = canvas.getContext('2d')!;
    context.drawImage(image, 0, 0);
    return Array.from(context.getImageData(0, 0, 1, 1).data.subarray(0, 3));
  }, png);
}
/** A computed `rgb()` colour as its channels. */
const channels = (colour: string) => colour.match(/\d+/g)!.slice(0, 3).map(Number);
// Within one step a channel: the topic tint is only 3 steps from the selection in the light theme.
const near = (a: number[], b: number[]) => a.every((value, at) => Math.abs(value - b[at]!) <= 1);

test('an H2 becomes a topic at once, ⌘Z takes it back, and Remove topic asks nothing (#7243)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'topics');
  const menu = page.getByRole('menu', { name: 'Block actions' });
  const block = (id: string) => host.locator(`[data-block-id="${id}"]`);
  const open = async (id: string) => {
    // The hovered block's own handle: a block the keys selected keeps its handle too.
    await block(id).hover();
    await block(id).getByRole('button', { name: 'Block actions' }).click();
    await expect(menu).toBeVisible();
  };
  const lastProps = () => page.evaluate(() => window.sent.filter((op) => op.op === 'props').at(-1));
  const surfaces = host.locator('.structured-topic-surface:not([hidden])');
  await expect(surfaces).toHaveCount(1);
  // An H3 is never a topic; an H2 offers the mark, and a topic its removal, beside its progress.
  await open('details');
  await expect(menu.getByRole('menuitem', { name: /topic/ })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await open('search');
  await expect(menu.getByRole('menuitem', { name: 'Remove topic' })).toHaveCount(0);
  await menu.getByRole('menuitem', { name: 'Mark as topic' }).click();
  // One op makes it a topic that holds every block up to Billing, and the line says so.
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.getByText('Marked as topic')).toBeVisible();
  await expect
    .poll(() => page.evaluate(() => window.sent.at(-1)))
    .toEqual({ op: 'topic', id: 'search' });
  await expect(host.getByRole('group', { name: /^topic: Search revamp/ })).toHaveCount(1);
  const held = () =>
    block('search').evaluate((node) =>
      [...node.querySelectorAll<HTMLElement>('[data-block-id]')].map((one) => one.dataset.blockId),
    );
  await expect.poll(held).toEqual(['find', 'details', 'notes']);
  // ⌘Z takes it back in one step.
  await expect(block('search')).toBeFocused();
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(held).toEqual([]);
  await expect(block('search').getByRole('heading', { name: 'Search revamp' })).toBeVisible();
  await expect(host.getByRole('group', { name: /^topic: Search revamp/ })).toHaveCount(0);
  await page.keyboard.press('ControlOrMeta+Shift+z');
  await expect.poll(held).toEqual(['find', 'details', 'notes']);
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(held).toEqual([]);
  // Turn into H3 on a topic clears it in the same op, with no dialog.
  await open('billing');
  await menu.getByRole('menuitem', { name: 'Turn into' }).click();
  await menu.getByRole('menuitem', { name: 'Heading 3' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect
    .poll(lastProps)
    .toEqual({ op: 'props', id: 'billing', set: { level: 3 }, unset: ['topic'] });
  await expect(surfaces).toHaveCount(0);
  await page.keyboard.press('ControlOrMeta+z');
  await expect(surfaces).toHaveCount(1);
  // Remove topic asks nothing.
  await open('billing');
  await menu.getByRole('menuitem', { name: 'Remove topic' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect.poll(lastProps).toMatchObject({ id: 'billing', unset: ['topic'] });
  await expect(block('billing').locator('.structured-topic-chip')).toHaveCount(0);
  await expect(surfaces).toHaveCount(0);
});

test('a topic block reads as the article around it, with its details at its title (#9479)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'topic-blocks');
  const at = async (id: string) => (await host.locator(`[data-block-id="${id}"]`).boundingBox())!;
  const topic = host.getByRole('group', { name: 'topic: Billing' });
  const title = topic.getByRole('heading', { name: 'Billing', level: 2 });
  // Its title stands as any H2 does, and its blocks in the same column as those around it.
  const look = (heading: Locator) =>
    heading.evaluate((node) => {
      const { fontSize, fontWeight, color } = getComputedStyle(node);
      return { fontSize, fontWeight, color, x: node.getBoundingClientRect().x };
    });
  const other = host.locator('[data-block-id="other"]');
  expect(await look(title)).toEqual(await look(other.getByRole('heading')));
  const [audit, outside] = await Promise.all([at('audit'), at('outside')]);
  expect([audit.x, audit.width]).toEqual([outside.x, outside.width]);
  const below = async (heading: string, first: string) => {
    const box = (await host.getByRole('heading', { name: heading }).boundingBox())!;
    return Math.round((await at(first)).y - box.y - box.height);
  };
  expect(await below('Billing', 'invoice')).toBe(await below('Search revamp', 'find'));
  // No box and no tint, on it or behind it.
  await expect(host.locator('.structured-topic-surface, .structured-topic-chip')).toHaveCount(0);
  for (const pseudo of [undefined, '::before'])
    expect(
      await topic.locator('.structured-topic').evaluate((node, pseudo) => {
        const { backgroundColor, borderTopWidth } = getComputedStyle(node, pseudo);
        return [backgroundColor, borderTopWidth];
      }, pseudo),
    ).toEqual(['rgba(0, 0, 0, 0)', '0px']);
  for (const id of ['invoice', 'audit', 'box', 'deep'])
    await expect(topic.locator(`[data-block-id="${id}"]`)).toBeVisible();
  await expect(topic.locator('[data-block-id="outside"]')).toHaveCount(0);

  // Code, agent and menu come with the pointer, and nothing moves for them.
  const details = topic.locator('.structured-topic-details');
  const places = () => Promise.all(['billing', 'invoice', 'audit', 'other'].map(at));
  await page.mouse.move(0, 0);
  await expect(details).toHaveCSS('opacity', '0');
  const quiet = [await title.boundingBox(), ...(await places())];
  await title.hover();
  await expect(details).toHaveCSS('opacity', '1');
  await expect(details).toContainText('T-8F4A');
  await expect(details).toContainText('design-agent');
  expect([await title.boundingBox(), ...(await places())]).toEqual(quiet);
  await topic.getByText('Two levels down.').hover();
  await expect(details).toHaveCSS('opacity', '0');

  // Its menu opens under its title, not under its last block, and keeps the details in sight.
  await title.hover();
  await details.getByRole('button', { name: 'Topic actions' }).click();
  const menu = topic.locator('.tmt-block-actions');
  await expect(menu).toBeVisible();
  const row = (await title.boundingBox())!;
  const opened = (await menu.boundingBox())!;
  expect(opened.y - (row.y + row.height)).toBeLessThan(12);
  const head = menu.locator('.structured-topic-menu-head');
  await expect(head).toContainText('T-8F4A');
  await expect(head).toContainText('design-agent');
  await page.mouse.move(0, 0);
  await expect(details).toHaveCSS('opacity', '1');
  await page.keyboard.press('Escape');
  await expect(menu).toHaveCount(0);

  // Typing in its title or in a block two levels down selects nothing.
  const typing = host.locator('[contenteditable="true"]');
  await title.click();
  await expect(typing).toHaveText('Billing');
  await expect(topic).not.toHaveAttribute('data-selected');
  await topic.getByText('Two levels down.').click();
  await expect(typing).toHaveText('Two levels down.');
  await expect(topic).not.toHaveAttribute('data-selected');

  // An archived one is a quiet line that leads to its page.
  const old = host.getByRole('group', { name: 'topic: Earlier plan' });
  await expect(old).toContainText('T-1C2D');
  await expect(old).toContainText('Archived Dec 26');
  await expect(old.getByRole('heading')).toHaveCount(0);
  expect((await old.boundingBox())!.height).toBeLessThan(32);
});

test("a long title keeps its topic's button on its first line, clear of the handle (#9479)", async ({
  page,
}) => {
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    const host = await mountFixture(page, 'topic-blocks');
    const topic = host.locator('[data-block-id="billing"]');
    const title = topic.getByRole('heading', { name: 'Billing' });
    await title.evaluate((node) => {
      const words = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
      words.nextNode();
      words.currentNode.textContent = 'Billing for teams that share an account. '.repeat(4);
    });
    await topic.getByRole('heading').first().hover();
    const button = (await topic.getByRole('button', { name: 'Topic actions' }).boundingBox())!;
    const text = (await topic.getByRole('heading').first().boundingBox())!;
    const line = await topic
      .getByRole('heading')
      .first()
      .evaluate((node) => parseFloat(getComputedStyle(node).lineHeight));
    expect(text.height).toBeGreaterThan(2 * line);
    expect(Math.abs(button.y + button.height / 2 - text.y - line / 2)).toBeLessThan(3);
    expect(button.x).toBeGreaterThanOrEqual(text.x + text.width);
    const handle = (await topic.locator('> [data-slot="block-handle"]').boundingBox())!;
    const apart = handle.x + handle.width <= button.x || handle.y + handle.height <= button.y + 9; // 9: the button's own padding
    expect(apart).toBe(true);
  }
});

test('a topic surface follows a block moved in and out within a frame, under selection and drag (#7243)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'topics');
  // Every write to the surfaces, counted from the start: measuring settles after each change.
  await page.evaluate(() => {
    const counted = window as unknown as { surfaceWrites: number };
    counted.surfaceWrites = 0;
    new MutationObserver((records) => (counted.surfaceWrites += records.length)).observe(
      document.querySelector('.structured-topic-surfaces')!,
      { subtree: true, attributes: true },
    );
  });
  const frames = () =>
    page.evaluate(
      () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
    );
  const writes = () =>
    page.evaluate(() => (window as unknown as { surfaceWrites: number }).surfaceWrites);
  const settles = async () => {
    await frames();
    const now = await writes();
    await frames();
    await frames();
    expect(await writes()).toBe(now);
  };
  const block = (id: string) => host.locator(`[data-block-id="${id}"]`);
  const surface = host.locator('.structured-topic-surface[data-topic="billing"]');
  // It runs from Billing's heading to its last block, 12px past each.
  const edges = async (last: string) => {
    const area = (await surface.boundingBox())!;
    const top = (await block('billing').boundingBox())!;
    const end = (await block(last).boundingBox())!;
    return [top.y - area.y, area.y + area.height - (end.y + end.height)].map(Math.round);
  };
  await expect.poll(() => edges('audit')).toEqual([12, 12]);
  // Moving Outside up into the topic, then back down out of it: the frame after the block lands,
  // the surface already ends 12px under the topic's new last block.
  const follow = (joins: boolean) =>
    page.evaluate((joins) => {
      const body = document.querySelector('.tmt-block-doc-body')!;
      (window as unknown as { follow: Promise<number> }).follow = new Promise((resolve) => {
        const observer = new MutationObserver(() => {
          const outside = document.querySelector<HTMLElement>('[data-block-id="outside"]')!;
          if ((outside.dataset.topic === 'billing') !== joins) return;
          observer.disconnect();
          requestAnimationFrame(() => {
            const last = joins ? outside : document.querySelector('[data-block-id="audit"]')!;
            const area = document
              .querySelector('.structured-topic-surface[data-topic="billing"]')!
              .getBoundingClientRect();
            resolve(Math.round(area.bottom - last.getBoundingClientRect().bottom));
          });
        });
        observer.observe(body, { subtree: true, attributeFilter: ['data-topic'] });
      });
    }, joins);
  const followed = () =>
    page.evaluate(() => (window as unknown as { follow: Promise<number> }).follow);
  await follow(true);
  await block('outside').hover();
  await block('outside').getByRole('button', { name: 'Block actions' }).click();
  await page
    .getByRole('menu', { name: 'Block actions' })
    .getByRole('menuitem', { name: /Move up/ })
    .click();
  expect(await followed()).toBe(12);
  await expect(block('outside')).toHaveAttribute('data-topic', 'billing');
  await follow(false);
  await expect(block('outside')).toBeFocused();
  await page.keyboard.press('Alt+Shift+ArrowDown');
  expect(await followed()).toBe(12);
  await expect(block('outside')).not.toHaveAttribute('data-topic');
  await expect.poll(() => edges('audit')).toEqual([12, 12]);
  await settles();
  expect(await writes()).toBeLessThanOrEqual(8);
  // A selected block inside the topic shows its selection, not the surface under it.
  await block('audit').hover();
  await block('audit').getByRole('button', { name: 'Block actions' }).click();
  await page.keyboard.press('Escape');
  await expect(block('audit')).toHaveAttribute('data-selected', '');
  const audit = (await block('audit').boundingBox())!;
  const selection = channels(
    await block('audit').evaluate((node) => getComputedStyle(node).backgroundColor),
  );
  // Clear of the block's rounded corners and of its text, which ends well short of the column.
  const inside = await paintedAt(page, audit.x + audit.width - 12, audit.y + audit.height / 2);
  expect(inside, `selection ${selection}`).toEqual(selection);
  // Dragging Find within the topic: the drop line paints over the surface.
  await block('find').hover();
  const grip = block('find').locator('[data-grip]');
  const from = (await grip.boundingBox())!;
  await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
  await page.mouse.down();
  await page.mouse.move(from.x + 4, audit.y + audit.height - 2, { steps: 8 });
  const line = host.locator('[data-slot="block-drop"]');
  await expect(line).toHaveCount(1);
  const drop = (await line.boundingBox())!;
  const accent = channels(await line.evaluate((node) => getComputedStyle(node).backgroundColor));
  expect(
    near(await paintedAt(page, drop.x + drop.width / 2, drop.y + drop.height / 2), accent),
  ).toBe(true);
  await page.mouse.up();
  // A surface whose topic has no block left hides once, and its own writes wake nothing.
  await settles();
  const before = await writes();
  await page.evaluate(() => {
    for (const node of document.querySelectorAll('.tmt-block[data-topic="billing"]'))
      node.removeAttribute('data-topic');
  });
  await expect(surface).toBeHidden();
  await settles();
  expect((await writes()) - before).toBeLessThanOrEqual(2);
});

for (const width of [1440, 390, 320])
  test(`the ghost of a dragged block stays whole in the window at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 700 });
    const host = await mountFixture(page);
    const heading = host.locator('[data-block-id="h"]');
    await heading.hover();
    const from = (await heading.locator('[data-grip]').boundingBox())!;
    const x = from.x + from.width / 2;
    const y = from.y + from.height / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    const ghost = host.locator('[data-slot="block-ghost"]');
    for (const [px, py] of [
      [x, y + 40],
      [width / 2, y + 40],
      [width - 1, y + 40],
      [width - 1, 699],
      [1, 699],
      [1, y + 40],
      [width - 1, 1],
    ] as const) {
      await page.mouse.move(px, py, { steps: 4 });
      await expect(ghost).toBeVisible();
      await expect
        .poll(async () => {
          const at = (await ghost.boundingBox())!;
          const inside =
            at.x >= 0 && at.y >= 0 && at.x + at.width <= width && at.y + at.height <= 700;
          // It is just under the pointer, or just over it where the window ends.
          const beside = Math.min(Math.abs(at.y - py), Math.abs(at.y + at.height - py)) <= 16;
          return { inside, beside };
        }, `pointer at ${px}, ${py}`)
        .toEqual({ inside: true, beside: true });
    }
    // Nothing of the page lies over it, whatever its layer: here a box over the whole window.
    const covered = await ghost.evaluate((node: HTMLElement) => {
      const cover = document.createElement('div');
      cover.style.cssText = 'position:fixed;inset:0;z-index:2147483647';
      document.body.append(cover);
      node.style.pointerEvents = 'auto';
      const box = node.getBoundingClientRect();
      const top = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
      node.style.pointerEvents = '';
      cover.remove();
      const root = node.getRootNode() as Document | ShadowRoot;
      return !(node.contains(top) || top === (root as ShadowRoot).host);
    });
    expect(covered).toBe(false);
    // It is as wide as its words, and long words are cut.
    const room = () =>
      ghost.evaluate((node: HTMLElement) => {
        const line = node.querySelector<HTMLElement>('.tmt-block-ghost-line')!;
        return {
          width: node.offsetWidth,
          cut: line.scrollWidth > line.clientWidth,
          empty: node.clientWidth - 24 - line.offsetWidth,
        };
      });
    const short = await room();
    expect(short).toMatchObject({ cut: false, empty: 0 });
    expect(short.width).toBeLessThan(200);
    await ghost.locator('.tmt-block-ghost-line').evaluate((node) => {
      node.textContent = 'A heading with more words than a label has room for '.repeat(3);
    });
    const long = await room();
    expect(long.cut).toBe(true);
    expect(long.width).toBeLessThanOrEqual(260);
    await page.keyboard.press('Escape');
    await page.mouse.up();
    await expect(ghost).toHaveCount(0);
  });

test('the handle opens the block menu, moves and duplicates, and its grip drags a block', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const ids = () =>
    host
      .locator('[data-block-id]')
      .evaluateAll((nodes) => nodes.map((node) => node.dataset.blockId));
  await expect.poll(ids).toEqual(['h', 'p', 'e', 't']);
  // Hovering a block shows the one handle beside it.
  await host.locator('[data-block-id="t"]').hover();
  await expect(host.locator('[data-slot="block-handle"]')).toHaveCount(1);
  await expect(host.locator('[data-block-id="t"] [data-slot="block-handle"]')).toBeVisible();
  // ⋯ opens the block menu; Move up moves the to-do above the empty paragraph.
  await host.getByRole('button', { name: 'Block actions' }).click();
  const menu = page.getByRole('menu', { name: 'Block actions' });
  await expect(menu.getByRole('menuitem')).toHaveText([
    /Move up/,
    /Move down/,
    /Duplicate/,
    'Turn into',
    /Delete/,
  ]);
  await menu.getByRole('menuitem', { name: /Move up/ }).click();
  await expect(menu).toHaveCount(0);
  await expect.poll(ids).toEqual(['h', 'p', 't', 'e']);
  // The keys: ⌥⇧↓ moves the selected block back, ⌘D duplicates it.
  await expect(host.locator('[data-block-id="t"]')).toBeFocused();
  await page.keyboard.press('Alt+Shift+ArrowDown');
  await expect.poll(ids).toEqual(['h', 'p', 'e', 't']);
  await page.keyboard.press('ControlOrMeta+d');
  await expect.poll(async () => (await ids()).length).toBe(5);
  await expect(host.locator('[data-block-id]').nth(4)).toHaveText('Review');
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(ids).toEqual(['h', 'p', 'e', 't']);
  // Dragging the grip: the source dims, the accent line shows where it lands, release drops it.
  const heading = host.locator('[data-block-id="h"]');
  await heading.hover();
  const grip = host.locator('[data-block-id="h"] [data-grip]');
  const from = (await grip.boundingBox())!;
  const below = (await host.locator('[data-block-id="e"]').boundingBox())!;
  await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
  await page.mouse.down();
  await page.mouse.move(from.x + 4, below.y + below.height - 2, { steps: 8 });
  await expect(heading).toHaveAttribute('data-state', 'dragging');
  await expect(host.locator('[data-slot="block-drop"]')).toHaveCount(1);
  // A ghost of the block follows the pointer.
  const ghost = host.locator('[data-slot="block-ghost"]');
  await expect(ghost).toHaveText('Plan');
  const at = (await ghost.boundingBox())!;
  expect(Math.abs(at.x - (from.x + 4 + 12))).toBeLessThan(2);
  await page.mouse.up();
  await expect.poll(ids).toEqual(['p', 'e', 'h', 't']);
  await expect(host.locator('[data-slot="block-drop"]')).toHaveCount(0);
  await expect(ghost).toHaveCount(0);
  // A heading's menu also sets its section (#6619): out of progress, then back to automatic. A
  // section is counted from its to-dos, so nothing marks it done (#6997). An H2 can also become a
  // topic (#7243).
  await heading.hover();
  await host.getByRole('button', { name: 'Block actions' }).click();
  await expect(menu.getByRole('menuitem')).toHaveText([
    /Move up/,
    /Move down/,
    /Duplicate/,
    'Turn into',
    /Delete/,
    'Mark as topic',
    'Not progress',
  ]);
  await menu.getByRole('menuitem', { name: 'Not progress' }).click();
  await expect
    .poll(() => page.evaluate(() => window.sent.filter((op) => op.op === 'props').at(-1)))
    .toMatchObject({ id: 'h', set: { progress: 'off' } });
  await heading.hover();
  await host.getByRole('button', { name: 'Block actions' }).click();
  await expect(menu.getByRole('menuitem').filter({ hasText: /Not progress/ })).toHaveCount(0);
  await menu.getByRole('menuitem', { name: 'Count automatically' }).click();
  await expect
    .poll(() => page.evaluate(() => window.sent.filter((op) => op.op === 'props').at(-1)))
    .toMatchObject({ id: 'h', unset: ['progress'] });
  // The drop was one move op, and the grip's click after a drag opened no menu.
  await expect(menu).toHaveCount(0);
  // This tab's batches go in order, each once the one before it settles.
  await expect
    .poll(async () =>
      (await page.evaluate(() => window.sent.map((op) => op.op))).filter((op) => op === 'move'),
    )
    .toHaveLength(3);
});

test('Turn into Question… asks for the rest in the block, writes once on Done, and one ⌘Z turns it back (#7452)', async ({
  page,
}) => {
  // A page with a creator, as every page that asks has: the answers will go to it.
  const host = await mountFixture(page, 'spec');
  const block = host.locator('[data-block-id="first"]');
  const title = '第一批 13 種區塊。Colab 頁面本身就是 ticket，見 spec 頁。';
  const sent = () => page.evaluate(() => window.sent.length);
  await page.evaluate(() =>
    window.agentBatch([
      { op: 'text', id: 'first', format: { from: 0, to: 3, mark: 'bold', value: true } },
    ]),
  );
  await expect(block.locator('strong')).toHaveText('第一批');
  // Every mark it has comes back with it.
  const marks = await page.evaluate(() => window.serveMarks('first'));
  expect(marks).toContainEqual({ from: 0, to: 3, mark: 'bold' });
  const menu = page.getByRole('menu', { name: 'Block actions' });
  const turn = async () => {
    await block.hover();
    await host.getByRole('button', { name: 'Block actions' }).click();
    await menu.getByRole('menuitem', { name: 'Turn into' }).click();
    await menu.getByRole('menuitem', { name: 'Question…' }).click();
  };
  // The editor opens in the block's place with its text as the title; Esc leaves it as it was.
  const before = await sent();
  await turn();
  const edit = host.getByRole('group', { name: 'Edit question' });
  await expect(edit.getByLabel('Question')).toHaveValue(title);
  await page.keyboard.press('Escape');
  await expect(edit).toHaveCount(0);
  await expect(block.locator('strong')).toHaveText('第一批');
  expect(await sent()).toBe(before);
  // Done without a description keeps it open and writes nothing; with one, one retype.
  await turn();
  await edit.getByRole('button', { name: 'Done' }).click();
  await expect(edit.getByRole('alert')).toHaveText(
    'Add a description: the background for this decision.',
  );
  expect(await sent()).toBe(before);
  await edit
    .getByLabel('Description')
    .fill('Both **pass** review.\n- List ships now\n- Grid waits');
  await edit.getByRole('button', { name: 'Add a choice' }).click();
  await edit.getByLabel('Choice 1', { exact: true }).fill('List');
  await edit.getByLabel('Choice 1', { exact: true }).press('Enter');
  await edit.getByLabel('Choice 2', { exact: true }).fill('Grid');
  await edit.getByRole('button', { name: 'Done' }).click();
  await expect(edit).toHaveCount(0);
  await expect
    .poll(() => page.evaluate(() => window.sent.slice(-1)))
    .toEqual([
      {
        op: 'retype',
        id: 'first',
        type: 'question',
        props: {
          kind: 'single',
          choices: ['List', 'Grid'],
          other: true,
          description: 'Both **pass** review.\n- List ships now\n- Grid waits',
        },
      },
    ]);
  expect(await sent()).toBe(before + 1);
  // The same block is the question now: its title, and its description in the Markdown subset.
  await expect(block.getByRole('heading', { name: title })).toBeVisible();
  const description = block.locator('.tmt-block-question-description');
  await expect(description.locator('strong')).toHaveText('pass');
  await expect(description.getByRole('listitem')).toHaveText(['List ships now', 'Grid waits']);
  await expect(block.getByRole('radio')).toHaveCount(3);
  // One ⌘Z: the paragraph again, with its text and its bold.
  await page.keyboard.press('ControlOrMeta+z');
  await expect(block.locator('.tmt-block-question')).toHaveCount(0);
  await expect(block).toHaveText(title);
  await expect(block.locator('strong')).toHaveText('第一批');
  // Undo sends the retype before the operations that restore the marks.
  await expect
    .poll(() => page.evaluate(() => [window.serveType('first'), window.serveMarks('first')]))
    .toEqual(['paragraph', marks]);
});

for (const scheme of ['light', 'dark'] as const)
  test(`Turn into keeps every active row visible at 390 by 420 in ${scheme} (#8480)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 420 });
    await page.emulateMedia({ colorScheme: scheme });
    const host = await mountFixture(page);
    const block = host.locator('[data-block-id="p"]');
    await block.hover();
    await host.getByRole('button', { name: 'Block actions' }).click();
    const menu = page.getByRole('menu', { name: 'Block actions' });
    await menu.getByRole('menuitem', { name: 'Turn into' }).click();
    await expect(menu.getByRole('menuitem')).toHaveCount(9);
    const seen = new Set<string>();
    for (let i = 0; i < 9; i++) {
      if (i) await page.keyboard.press('ArrowDown');
      const id = await menu.getAttribute('aria-activedescendant');
      expect(id).toBeTruthy();
      seen.add(id!);
      await expect
        .poll(() =>
          menu.evaluate((list) => {
            const row = document.getElementById(list.getAttribute('aria-activedescendant')!)!;
            const rect = row.getBoundingClientRect();
            const box = list.getBoundingClientRect();
            return (
              rect.top >= box.top &&
              rect.bottom <= box.bottom &&
              row.contains(
                document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2),
              )
            );
          }),
        )
        .toBe(true);
    }
    expect(seen.size).toBe(9);
    await page.keyboard.press('Escape');
    await expect(menu).toBeHidden();
    await expect(block).toHaveText('Ship the stack.');
  });

test('Turn into changes a block in place, keeping its ID and text, and one ⌘Z turns it back', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="p"]');
  const last = () => page.evaluate(() => window.sent.at(-1));
  await block.hover();
  await host.getByRole('button', { name: 'Block actions' }).click();
  const menu = page.getByRole('menu', { name: 'Block actions' });
  await menu.getByRole('menuitem', { name: 'Turn into' }).click();
  // Its list opens in the same menu: the way back, then every type but the one the block is.
  await expect(menu.getByRole('menuitem')).toHaveText([
    'Turn into',
    'Heading 2',
    'Heading 3',
    'List',
    'To-do',
    'Quote',
    'Callout',
    'Code',
    'Question…',
  ]);
  await menu.getByRole('menuitem', { name: 'To-do' }).click();
  await expect(menu).toHaveCount(0);
  await expect(block.locator('[data-slot="todo"]')).toHaveCount(1);
  await expect(block).toHaveText('Ship the stack.');
  await expect.poll(last).toEqual({ op: 'retype', id: 'p', type: 'todo' });
  // The keys: the selected block's menu, ↓ to Turn into, Enter opens its list, ↓ and Enter pick.
  // The pointer still rests where To-do was, over the row Delete opens at: it must not take the row.
  await expect(block).toBeFocused();
  await page.keyboard.press('ControlOrMeta+/');
  await expect(menu).toBeVisible();
  for (let i = 0; i < 3; i++) await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(menu.getByRole('menuitem', { name: 'Paragraph' })).toBeVisible();
  // Paragraph is active first; Heading 3 is two rows down.
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(block.getByRole('heading', { level: 3, name: 'Ship the stack.' })).toBeVisible();
  await expect.poll(last).toEqual({ op: 'retype', id: 'p', type: 'heading', level: 3 });
  // One ⌘Z each: back to the to-do, then to the paragraph it was.
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(last).toEqual({ op: 'retype', id: 'p', type: 'todo', props: {} });
  await expect(block.locator('[data-slot="todo"]')).toHaveCount(1);
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(last).toEqual({ op: 'retype', id: 'p', type: 'paragraph', props: {} });
  await expect(block.locator('[data-slot="todo"]')).toHaveCount(0);
  await expect(block).toHaveText('Ship the stack.');
  // Into code the marks and props go; one ⌘Z brings back the paragraph, its tone and its bold.
  // The agent writes once the undo has landed, so the undo's props do not replace its tone.
  await expect.poll(() => page.evaluate(() => window.serveType('p'))).toBe('paragraph');
  await page.evaluate(() =>
    window.agentBatch([
      { op: 'props', id: 'p', set: { tone: 'muted' }, unset: [] },
      { op: 'text', id: 'p', format: { from: 0, to: 4, mark: 'bold', value: true } },
    ]),
  );
  await expect(block.locator('strong')).toHaveText('Ship');
  await block.hover();
  await host.getByRole('button', { name: 'Block actions' }).click();
  await menu.getByRole('menuitem', { name: 'Turn into' }).click();
  await menu.getByRole('menuitem', { name: 'Code' }).click();
  await expect.poll(last).toEqual({ op: 'retype', id: 'p', type: 'code' });
  await expect(block.locator('strong')).toHaveCount(0);
  await page.keyboard.press('ControlOrMeta+z');
  await expect(block.locator('strong')).toHaveText('Ship');
  await expect.poll(() => page.evaluate(() => window.serveProps('p'))).toEqual({ tone: 'muted' });
  // Undo sends the retype, with its props, before the operations that restore the marks.
  await expect
    .poll(() => page.evaluate(() => window.serveMarks('p')))
    .toEqual([{ from: 0, to: 4, mark: 'bold' }]);
  // A table turns into nothing: its menu has no Turn into.
  const spec = await mountFixture(page, 'spec');
  const table = spec
    .locator('[data-block-id]')
    .filter({ has: page.getByRole('table') })
    .first();
  await table.hover();
  await spec.getByRole('button', { name: 'Block actions' }).click();
  await expect(menu.getByRole('menuitem', { name: 'Turn into' })).toHaveCount(0);
  await page.keyboard.press('Escape');
  // A callout waiting turns into a paragraph without its tone, which a paragraph cannot hold;
  // ⌘Z brings the callout back with its tone and heading.
  const callout = spec.locator('[data-block-id="agent"]');
  await callout.hover();
  await callout.getByRole('button', { name: 'Block actions' }).click();
  await menu.getByRole('menuitem', { name: 'Turn into' }).click();
  await menu.getByRole('menuitem', { name: 'Paragraph' }).click();
  await expect.poll(() => page.evaluate(() => window.serveType('agent'))).toBe('paragraph');
  expect(await page.evaluate(() => window.serveProps('agent'))).toEqual({});
  await expect(callout).toHaveText('tmt page block insert PAGE --type table --after b-12 --json');
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(() => page.evaluate(() => window.serveType('agent'))).toBe('callout');
  expect(await page.evaluate(() => window.serveProps('agent'))).toEqual({
    tone: 'waiting',
    label: '等你',
    heading: 'agent 怎麼改',
  });
});

/** The hover a browser sends when a menu appears under a pointer that has not moved: over, enter
 * and move events with no movement. */
const restingHover = (row: import('@playwright/test').Locator) =>
  row.evaluate((node) => {
    for (const type of ['mouseover', 'mouseenter', 'mousemove'])
      node.dispatchEvent(
        new MouseEvent(type, { bubbles: type !== 'mouseenter', movementX: 0, movementY: 0 }),
      );
  });

test('the block menu, opened by keys, keeps its row under a resting pointer', async ({ page }) => {
  const host = await mountFixture(page);
  const last = () => page.evaluate(() => window.sent.at(-1));
  await host.locator('[data-block-id="t"]').click();
  await host.locator('[data-block-id="t"] [contenteditable="true"]').press('Escape');
  await page.keyboard.press('ControlOrMeta+/');
  const actions = page.getByRole('menu', { name: 'Block actions' });
  // A hover without movement on Delete does not take the row: Enter runs the first, Move up.
  await restingHover(actions.getByRole('menuitem', { name: /Delete/ }));
  await page.keyboard.press('Enter');
  await expect.poll(last).toMatchObject({ op: 'move', id: 't' });
  await expect(host.locator('[data-block-id="t"]')).toHaveCount(1);
});

test('the insert menu keeps the keys’ row under a resting pointer and takes a real move', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="e"]').click();
  const editor = host.locator('[data-block-id="e"] [contenteditable="true"]');
  await editor.press('/');
  const insert = page.getByRole('listbox', { name: 'Insert a block' });
  await restingHover(insert.getByRole('option', { name: /Table/ }));
  await expect(insert.getByRole('option', { selected: true })).toHaveText('TextPlain text/text');
  await insert.getByRole('option', { name: /Table/ }).hover();
  await expect(insert.getByRole('option', { selected: true })).toHaveText(/Table/);
});

test('at the window’s bottom edge the insert and @ menus open above their block, in view', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const empty = host.locator('[data-block-id="e"]');
  const box = (await empty.boundingBox())!;
  // The empty paragraph sits on the window's bottom edge.
  await page.setViewportSize({ width: 1440, height: Math.ceil(box.y + box.height + 8) });
  await empty.click();
  await host.locator('[data-block-id="e"] [contenteditable="true"]').press('/');
  const insert = page.getByRole('listbox', { name: 'Insert a block' });
  await expect(insert).toHaveAttribute('data-placement', 'above');
  await expect(insert).toBeInViewport({ ratio: 1 });
  expect(
    (await insert.boundingBox())!.y + (await insert.boundingBox())!.height,
  ).toBeLessThanOrEqual((await empty.boundingBox())!.y);
  // The @ menu at the end of a block on the bottom edge.
  await page.setViewportSize({ width: 1280, height: 720 });
  const spec = await mountFixture(page, 'spec');
  // A click can center an offscreen row. Place it near the bottom before
  // typing so the menu has to choose the side with room.
  await spec.locator('[data-block-id="l2"]').evaluate(async (node) => {
    await document.fonts.ready;
    window.scrollBy({
      top: node.getBoundingClientRect().bottom - (innerHeight - 40),
      behavior: 'instant',
    });
  });
  const { item, menu } = await atMenu(page, spec);
  const at = (await item.boundingBox())!;
  // The block sits low enough that the menu has no room under it.
  expect(at.y + at.height).toBeGreaterThan(720 - 300);
  await expect(menu).toHaveAttribute('data-placement', 'above');
  await expect(menu.getByRole('option').first()).toBeInViewport();
});

test('the @ menu keeps the keys’ row under a resting pointer and takes a real move', async ({
  page,
}) => {
  const spec = await mountFixture(page, 'spec');
  const { menu } = await atMenu(page, spec);
  const rows = menu.getByRole('option');
  const first = (await rows.first().textContent())!;
  await restingHover(rows.nth(1));
  await expect(menu.getByRole('option', { selected: true })).toHaveText(first);
  await rows.nth(1).hover();
  await expect(menu.getByRole('option', { selected: true })).not.toHaveText(first);
});

/** The point just inside the left edge of character `index` of `text`, as `scope` draws it: a click
 * there puts the caret right before that character. */
async function charPoint(scope: import('@playwright/test').Locator, text: string, index: number) {
  return scope.evaluate(
    (node, { text, index }) => {
      // A soft break draws as one line break element.
      const drawnText = (at: Node): string =>
        at.nodeType === Node.TEXT_NODE
          ? (at as Text).data
          : at.nodeName === 'BR'
            ? '\n'
            : [...at.childNodes].map(drawnText).join('');
      const drawn = [node, ...node.querySelectorAll('*')].filter((el) => drawnText(el) === text);
      const walker = document.createTreeWalker(
        drawn.at(-1)!,
        NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT,
      );
      let left = index;
      for (let at = walker.nextNode(); at; at = walker.nextNode()) {
        if (at.nodeName === 'BR') {
          if (left === 0) throw new Error(`Character ${index} is the line break`);
          left--;
          continue;
        }
        if (at.nodeType !== Node.TEXT_NODE) continue;
        const scalars = [...(at as Text).data];
        if (left < scalars.length) {
          const start = scalars.slice(0, left).join('').length;
          const range = document.createRange();
          range.setStart(at, start);
          range.setEnd(at, start + scalars[left]!.length);
          const box = range.getBoundingClientRect();
          return { x: box.left + 1, y: box.top + box.height / 2, top: box.top };
        }
        left -= scalars.length;
      }
      throw new Error(`No character ${index} in ${text}`);
    },
    { text, index },
  );
}

test('a click starts editing with the caret where it landed, and a double click selects a word', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const typeAt = async (id: string, text: string, index: number) => {
    const at = await charPoint(host.locator(`[data-block-id="${id}"]`), text, index);
    await page.mouse.click(at.x, at.y);
    await page.keyboard.type('X');
  };
  const editor = (id: string) => host.locator(`[data-block-id="${id}"] [contenteditable="true"]`);
  // Mid-word in a paragraph, and in a heading.
  await typeAt('p', 'Ship the stack.', 11);
  await expect(editor('p')).toHaveText('Ship the stXack.');
  await typeAt('h', 'Plan', 2);
  await expect(editor('h')).toHaveText('PlXan');
  // On the second line of a paragraph that wraps.
  const long = Array.from({ length: 12 }, (_, n) => `word${n} alpha beta gamma`).join(' ');
  await page.evaluate(
    (text) =>
      window.agentBatch([
        { op: 'insert', id: 'long', type: 'paragraph', parent: 'root', after: 'p', text },
      ]),
    long,
  );
  const wrapped = host.locator('[data-block-id="long"]');
  await expect(wrapped).toHaveText(long);
  const firstTop = (await charPoint(wrapped, long, 0)).top;
  let second = 0;
  while ((await charPoint(wrapped, long, second)).top <= firstTop) second++;
  await typeAt('long', long, second + 2);
  const scalars = [...long];
  await expect(editor('long')).toHaveText(
    [...scalars.slice(0, second + 2), 'X', ...scalars.slice(second + 2)].join(''),
  );
  // After a soft break: the break draws as one line break and counts as one position.
  const broken = 'First line\nsecond line here';
  await page.evaluate(
    (text) =>
      window.agentBatch([
        { op: 'insert', id: 'brk', type: 'paragraph', parent: 'root', after: 'long', text },
      ]),
    broken,
  );
  const brk = host.locator('[data-block-id="brk"]');
  await expect(brk.locator('br')).toHaveCount(1);
  expect((await charPoint(brk, broken, 11)).top).toBeGreaterThan(
    (await charPoint(brk, broken, 0)).top,
  );
  await typeAt('brk', broken, 14);
  await expect
    .poll(() => page.evaluate(() => window.serveText('brk')))
    .toBe('First line\nsecXond line here');
  // A double click selects the word, which typing then replaces.
  const fresh = await mountFixture(page);
  const word = await charPoint(fresh.locator('[data-block-id="p"]'), 'Ship the stack.', 11);
  await page.mouse.dblclick(word.x, word.y);
  await page.keyboard.type('Y');
  await expect(fresh.locator('[data-block-id="p"] [contenteditable="true"]')).toHaveText(
    'Ship the Y.',
  );
  // In a list item.
  const spec = await mountFixture(page, 'spec');
  const item = spec.locator('[data-block-id="l2"]');
  await item.scrollIntoViewIfNeeded();
  const at = await charPoint(item, '滑過或選取是淡色底。', 3);
  await page.mouse.click(at.x, at.y);
  await page.keyboard.type('X');
  await expect(item.locator('[contenteditable="true"]')).toHaveText('滑過或X選取是淡色底。');
});

test('End and Home in a block do what they do in a plain contenteditable at the same place', async ({
  page,
}) => {
  // The platform owns these keys (on macOS they scroll the document, and Cmd+arrows move the
  // caret): a block matches plain editable text there and never takes them over (#6742).
  const text = '滑過或選取是淡色底。';
  const settle = async () => {
    let last = -1;
    for (let tries = 0; tries < 40; tries++) {
      const now = await page.evaluate(() => Math.round(scrollY));
      if (now === last) return now;
      last = now;
      await page.waitForTimeout(100);
    }
    return last;
  };
  const run = async (plain: boolean) => {
    const spec = await mountFixture(page, 'spec');
    const item = spec.locator('[data-block-id="l2"]');
    await item.scrollIntoViewIfNeeded();
    if (plain)
      await item.evaluate((block, text) => {
        const box = block.getBoundingClientRect();
        const field = document.createElement('div');
        field.id = 'plain-field';
        field.contentEditable = 'true';
        field.textContent = text;
        field.style.cssText = `position:absolute;left:${box.left + scrollX}px;top:${box.top + scrollY}px;width:${box.width}px;z-index:99;background:Canvas;font:15px/1.6 sans-serif`;
        document.body.append(field);
      }, text);
    const target = plain ? page.locator('#plain-field') : item;
    const at = await charPoint(target, text, 1);
    await page.mouse.click(at.x, at.y);
    const start = await settle();
    await page.keyboard.press('End');
    const end = await settle();
    await page.keyboard.type('X');
    await page.keyboard.press('Home');
    const home = await settle();
    await page.keyboard.type('Y');
    const typed = plain
      ? await target.textContent()
      : await item.locator('[contenteditable="true"]').textContent();
    return {
      endScrolls: Math.abs(end - start) > 200,
      homeScrolls: Math.abs(home - end) > 200,
      typed,
    };
  };
  const plain = await run(true);
  expect(await run(false)).toEqual(plain);
});

for (const [width, height] of [
  [390, 420],
  [390, 844],
  [1440, 900],
] as const)
  test(`slash selection stays visible at ${width} by ${height} (#8480)`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    const host = await mountFixture(page);
    const block = host.locator('[data-block-id="e"]');
    await block.evaluate((el) =>
      window.scrollBy(0, el.getBoundingClientRect().top - innerHeight + 62),
    );
    await block.click();
    const editor = block.locator('[contenteditable="true"]');
    await editor.press('/');
    const menu = page.getByRole('listbox', { name: 'Insert a block' });
    await expect(menu).toBeVisible();
    const active = menu.getByRole('option', { selected: true });
    const count = await menu.getByRole('option').count();
    const seen = new Set<string>();
    for (let i = 0; i <= count; i++) {
      if (i) await page.keyboard.press('ArrowDown');
      await expect(editor).toBeFocused();
      await expect
        .poll(() =>
          active.evaluate((row) => {
            const rect = row.getBoundingClientRect();
            return row.contains(
              document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2),
            );
          }),
        )
        .toBe(true);
      seen.add(await active.evaluate((row) => row.id));
    }
    expect(count).toBeGreaterThan(1);
    expect(seen.size).toBe(count);
    await page.keyboard.press('ArrowUp');
    await expect(active).toBeInViewport();
  });

for (const width of [1440, 390])
  test(`/To-do and Enter turn the slash paragraph into a to-do at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    const host = await mountFixture(page);
    await host.locator('[data-block-id="e"]').click();
    const editor = host.locator('[data-block-id="e"] [contenteditable="true"]');
    await editor.pressSequentially('/To-do', { delay: 20 });
    const menu = page.getByRole('listbox', { name: 'Insert a block' });
    await expect(menu.getByRole('option', { selected: true })).toHaveText(/To-do/);
    await editor.press('Enter');
    await expect(menu).toHaveCount(0);
    await expect(host.locator('[data-block-id="e"]')).toHaveAttribute('data-kind', 'todo');
    // The plan's own to-do and the new one.
    await expect(host.locator('[data-slot="todo"]')).toHaveCount(2);
  });

test('the reload draft follows undo, redo, paste and a slash pick, and clears once each lands', async ({
  page,
}) => {
  // A reload restores a block's draft (#6769). Whatever sends a block's text keeps it as the draft
  // until it lands: after ⌘Z the undone text, never the text before; a paste as typing; a split
  // or a picked slash entry leaves no stale draft behind.
  const host = await mountFixture(page);
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  const served = () => page.evaluate(() => window.serveText('p'));
  const drafts = () => page.evaluate(() => window.blockDrafts());
  const lastSaved = () => page.evaluate(() => window.draftSaves.at(-1));
  await host.locator('[data-block-id="p"]').click();
  await editor.press(textEnd);
  await editor.pressSequentially(' now', { delay: 20 });
  await expect.poll(served).toBe('Ship the stack. now');
  await expect.poll(drafts).toEqual([]);
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(served).toBe('Ship the stack.');
  expect(await lastSaved()).toBe('Ship the stack.');
  await expect.poll(drafts).toEqual([]);
  await page.keyboard.press('ControlOrMeta+Shift+z');
  await expect.poll(served).toBe('Ship the stack. now');
  expect(await lastSaved()).toBe('Ship the stack. now');
  await expect.poll(drafts).toEqual([]);

  const paste = (data: Record<string, string>) =>
    editor.evaluate((node, data) => {
      const transfer = new DataTransfer();
      for (const [type, value] of Object.entries(data)) transfer.setData(type, value);
      node.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: transfer, bubbles: true, cancelable: true }),
      );
    }, data);
  // A paste inside the block: its text is the draft until it lands.
  await editor.press(textEnd);
  await paste({ 'text/html': '<b>!</b>', 'text/plain': '!' });
  await expect.poll(served).toBe('Ship the stack. now!');
  expect(await lastSaved()).toBe('Ship the stack. now!');
  await expect.poll(drafts).toEqual([]);
  // Typing, then a paste that splits the block: the typing's draft goes once the split lands.
  await editor.pressSequentially(' more', { delay: 20 });
  await paste({ 'text/plain': 'One\n\nTwo' });
  await expect.poll(served).toBe('Ship the stack. now! moreOne');
  await expect.poll(drafts).toEqual([]);
  // The first part of the paste alone was never one: a reload would offer it without the rest.
  expect(await page.evaluate(() => window.draftSaves)).not.toContain(
    'Ship the stack. now! moreOne',
  );
  // A slash entry picked clears the typed '/To-do' with the block's change; no draft of it stays.
  await host.locator('[data-block-id="e"]').click();
  const empty = host.locator('[data-block-id="e"] [contenteditable="true"]');
  await empty.pressSequentially('/To-do', { delay: 20 });
  await empty.press('Enter');
  // The paragraph turns into a to-do in place.
  await expect(host.locator('[data-block-id="e"]')).toHaveAttribute('data-kind', 'todo');
  await expect(host.locator('[data-slot="todo"]')).toHaveCount(2);
  await expect.poll(drafts).toEqual([]);
});

test('while the page reconnects, typing is kept on this device and sent once, and a split is refused with a notice (#6795)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  const served = () => page.evaluate(() => window.serveText('p'));
  const drafts = () => page.evaluate(() => window.blockDrafts());
  const sent = () =>
    page.evaluate(() =>
      window.sent.flatMap((op) =>
        op.op === 'text' && 'set' in op && op.id === 'p' ? [op.set] : [],
      ),
    );
  await page.evaluate(() => window.reconnect(true));
  // A new edit opens as it does when the page is live.
  await host.locator('[data-block-id="p"]').click();
  await editor.press(textEnd);
  await editor.pressSequentially(' later', { delay: 20 });
  // Kept on this device before anything is sent: a reload now would offer it.
  await expect.poll(drafts).toEqual([{ id: 'p', value: 'Ship the stack. later' }]);
  expect(await served()).toBe('Ship the stack.');
  // A split cannot wait for the page: it is refused with a notice, and the typing stays.
  await editor.press('Enter');
  const notice = host.locator('[data-slot="block-toast"]');
  await expect(notice).toContainText('The page is reconnecting, so that change was not made.');
  await expect(host.locator('[data-block-id]')).toHaveCount(4);
  await expect(host.locator('[data-block-id="p"]')).toContainText('Ship the stack. later');
  // Back: the typed text goes out once, and its draft clears when it lands.
  await page.evaluate(() => window.reconnect(false));
  await expect.poll(served).toBe('Ship the stack. later');
  await expect.poll(drafts).toEqual([]);
  expect(await sent()).toEqual(['Ship the stack. later']);
});

test('a paste of paragraphs or of a web page makes blocks, and one ⌘Z takes the paste back', async ({
  page,
}) => {
  const requests: string[] = [];
  page.on('request', (request) => requests.push(request.url()));
  const host = await mountFixture(page);
  const ids = () =>
    host
      .locator('[data-block-id]')
      .evaluateAll((nodes) => nodes.map((node) => node.dataset.blockId));
  const paste = (into: string, data: Record<string, string>) =>
    host.locator(`[data-block-id="${into}"] [contenteditable="true"]`).evaluate((node, data) => {
      const transfer = new DataTransfer();
      for (const [type, value] of Object.entries(data)) transfer.setData(type, value);
      node.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: transfer, bubbles: true, cancelable: true }),
      );
    }, data);
  // Plain text: a paragraph per blank-line break, the first one in the empty paragraph.
  await host.locator('[data-block-id="e"]').click();
  await paste('e', { 'text/plain': 'One\n\nTwo\nstill two\n\nThree' });
  await expect.poll(async () => (await ids()).length).toBe(6);
  await expect(host.locator('[data-block-id]').nth(2)).toHaveText('One');
  expect((await ids())[2]).toBe('e');
  // The single line feed stays in its block and draws as a line break.
  await expect(host.locator('[data-block-id]').nth(3)).toHaveText('Two\nstill two', {
    useInnerText: true,
  });
  await expect(host.locator('[data-block-id]').nth(4)).toHaveText('Three');
  // The caret is at the end of the last pasted block; one ⌘Z there takes the whole paste back.
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(ids).toEqual(['h', 'p', 'e', 't']);
  await expect.poll(() => page.evaluate(() => window.serveText('e'))).toBe('');

  // One heading alone also turns the empty paragraph in place, its caret after the text.
  const single = await mountFixture(page);
  await single.locator('[data-block-id="e"]').click();
  await paste('e', { 'text/html': '<h2>Solo</h2>', 'text/plain': 'Solo' });
  const solo = single.locator('[data-block-id="e"]');
  await expect(solo).toHaveAttribute('data-kind', 'heading');
  await solo.locator('[contenteditable="true"]').pressSequentially('!', { delay: 20 });
  await expect.poll(() => page.evaluate(() => window.serveText('e'))).toBe('Solo!');

  // A web page: headings, list items, marks and links; its image and script never load or run.
  const web = await mountFixture(page);
  await web.locator('[data-block-id="e"]').click();
  await paste('e', {
    'text/html':
      '<h1>Plan B</h1><ul><li><b>Ship</b> it</li><li>Test</li></ul>' +
      '<p>See <a href="https://example.com/x">docs</a></p>' +
      '<img src="https://img.example/x.png"><script>window.ran = 1</script>',
    'text/plain': 'Plan B\nShip it\nTest\nSee docs',
  });
  await expect(web.getByRole('heading', { name: 'Plan B' })).toBeVisible();
  await expect(web.locator('strong', { hasText: 'Ship' })).toBeVisible();
  // The caret is in the last block, which draws its link as styled text while typing; at rest it
  // is a link.
  await page.keyboard.press('Escape');
  await expect(web.getByRole('link', { name: 'docs' })).toHaveAttribute(
    'href',
    'https://example.com/x',
  );
  const inserted = await page.evaluate(() =>
    window.sent.flatMap((op) => (op.op === 'insert' ? [op.type] : [])),
  );
  expect(inserted).toEqual(['list', 'list', 'paragraph']);
  await expect(web.locator('[data-block-id="e"]')).toHaveAttribute('data-kind', 'heading');
  expect(await page.evaluate(() => window.sent.some((op) => op.op === 'delete'))).toBe(false);
  expect(await page.evaluate(() => (window as { ran?: number }).ran)).toBeUndefined();
  expect(requests.filter((url) => url.includes('img.example'))).toEqual([]);

  // A pasted table: a paragraph per row, its cells apart so it stays readable.
  const rows = await mountFixture(page);
  await rows.locator('[data-block-id="e"]').click();
  await paste('e', {
    'text/html':
      '<table><tr><th>Block</th><th>Use</th></tr><tr><td>Heading</td><td>## and ###</td></tr></table>',
    'text/plain': 'Block\tUse\nHeading\t## and ###',
  });
  await expect
    .poll(() =>
      page.evaluate(() => window.sent.flatMap((op) => (op.op === 'insert' ? [op.text] : []))),
    )
    .toEqual(['Heading | ## and ###']);
  await expect.poll(() => page.evaluate(() => window.serveText('e'))).toBe('Block | Use');

  // More blocks than the page has room for: nothing is pasted, and the page says the numbers (#9122).
  const large = await mountFixture(page);
  await large.locator('[data-block-id="e"]').click();
  const lines = (length: number) => ({
    'text/plain': Array.from({ length }, (_, index) => `Line ${index}`).join('\n\n'),
  });
  await paste('e', lines(2100));
  await expect(
    page.getByRole('status').filter({ hasText: 'Nothing was pasted. It makes 2,100 blocks' }),
  ).toBeVisible();
  await expect(large.locator('[data-block-id="e"] [contenteditable="true"]')).toHaveText('');
  expect(await page.evaluate(() => window.sent.some((op) => op.op === 'insert'))).toBe(false);
  // What fits is one block for each paragraph.
  await paste('e', lines(201));
  await expect
    .poll(() => page.evaluate(() => window.sent.filter((op) => op.op === 'insert').length))
    .toBe(200);

  // One paragraph past a block's text limit goes on in the next one, as text and as HTML (#9122).
  // Code stays whole: nothing is pasted, and the page says why, instead of a batch the serve
  // refuses.
  const sentence = 'One more sentence. ';
  const words = sentence.repeat(4000).trim();
  const pastes: Record<string, string>[] = [
    { 'text/plain': words },
    { 'text/html': `<p>${words}</p>` },
  ];
  for (const data of pastes) {
    const long = await mountFixture(page);
    await long.locator('[data-block-id="e"]').click();
    await paste('e', data);
    await expect
      .poll(() =>
        page.evaluate(() =>
          window.sent.flatMap((op) =>
            op.op === 'text' && 'set' in op ? [op.set] : op.op === 'insert' ? [op.text] : [],
          ),
        ),
      )
      .toEqual([sentence.repeat(3449), words.slice(sentence.length * 3449)]);
  }
  const long = await mountFixture(page);
  await long.locator('[data-block-id="e"]').click();
  await paste('e', { 'text/html': `<pre>${'x'.repeat(70 * 1024)}</pre>` });
  await expect(
    page.getByRole('status').filter({ hasText: blockWords.blockEdit.pasteTooLong(64) }),
  ).toBeVisible();
  await expect(long.locator('[data-block-id="e"] [contenteditable="true"]')).toHaveText('');
  expect(await page.evaluate(() => window.sent.some((op) => op.op === 'text'))).toBe(false);
});

test('⌘Z takes typing back a run at a time, across blocks in time order, and ⌘⇧Z makes it again', async ({
  page,
}) => {
  // The page's clock: a pause between runs without waiting for one.
  await page.clock.install();
  const host = await mountFixture(page);
  const p = host.locator('[data-block-id="p"]');
  await p.click();
  const editor = p.locator('[contenteditable="true"]');
  await editor.press(lineEnd);
  await editor.pressSequentially(' One', { delay: 20 });
  await page.clock.fastForward(1500);
  await editor.pressSequentially(' Two', { delay: 20 });
  await editor.press('ControlOrMeta+z');
  await expect(editor).toHaveText('Ship the stack. One');
  await editor.press('ControlOrMeta+z');
  await expect(editor).toHaveText('Ship the stack.');
  await editor.press('ControlOrMeta+Shift+z');
  await expect(editor).toHaveText('Ship the stack. One');
  await editor.press('ControlOrMeta+Shift+z');
  await expect(editor).toHaveText('Ship the stack. One Two');
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the stack. One Two');

  // Two blocks: the later typing comes back first, wherever the caret is.
  const t = host.locator('[data-block-id="t"]');
  await t.getByText('Review').click();
  const todo = t.locator('[contenteditable="true"]');
  await todo.press(lineEnd);
  await todo.pressSequentially(' soon', { delay: 20 });
  await todo.press('ControlOrMeta+z');
  await expect(todo).toHaveText('Review');
  await todo.press('ControlOrMeta+z');
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship the stack. One');
  await expect(todo).toBeFocused();

  // An agent's change to the same block stays: ⌘Z takes back only this tab's typing.
  await p.click();
  await editor.press(lineEnd);
  await editor.pressSequentially(' Three', { delay: 20 });
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the stack. One Three');
  await page.evaluate(() => window.agentReplace('p', 'Ship', 'Merge'));
  await expect(editor).toHaveText('Merge the stack. One Three');
  await editor.press('ControlOrMeta+z');
  await expect(editor).toHaveText('Merge the stack. One');
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Merge the stack. One');
});

test.describe('on a phone', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 } });
  test('a tap opens the block menu, and its Move up and Move down move the block', async ({
    page,
  }) => {
    const host = await mountFixture(page);
    const ids = () =>
      host
        .locator('[data-block-id]')
        .evaluateAll((nodes) => nodes.map((node) => node.dataset.blockId));
    await host.locator('[data-block-id="t"]').getByText('Review').tap();
    const handle = host.locator('[data-block-id="t"] [data-slot="block-handle"]');
    const block = host.locator('[data-block-id="t"]');
    const box = block.getByRole('checkbox');
    const before = [
      (await handle.boundingBox())!,
      (await block.boundingBox())!,
      (await box.boundingBox())!,
    ];
    await host.locator('[data-block-id="t"]').getByRole('button', { name: 'Block actions' }).tap();
    const menu = page.getByRole('menu', { name: 'Block actions' });
    await expect(menu).toBeVisible();
    // The block does not move when its menu opens: the handle and the text stay where they were.
    expect([
      (await handle.boundingBox())!,
      (await block.boundingBox())!,
      (await box.boundingBox())!,
    ]).toEqual(before);
    // A phone has no keyboard: the sheet shows no key hints.
    await expect(menu.locator('kbd')).toHaveCount(0);
    await menu.getByRole('menuitem', { name: /Move up/ }).tap();
    await expect.poll(ids).toEqual(['h', 'p', 't', 'e']);
    await host.locator('[data-block-id="t"]').getByText('Review').tap();
    await host.locator('[data-block-id="t"]').getByRole('button', { name: 'Block actions' }).tap();
    await menu.getByRole('menuitem', { name: /Move down/ }).tap();
    await expect.poll(ids).toEqual(['h', 'p', 'e', 't']);
  });

  test('a block low on the page never covers a row of its menu sheet (#6795)', async ({ page }) => {
    // The block whose menu is open shows over the scrim. A code box, a callout, a table or an
    // image under the sheet once drew over its rows and took the press meant for Delete.
    const host = await mountFixture(page, 'spec');
    await page.evaluate(() => {
      window.agentBatch([
        {
          op: 'insert',
          id: 'code',
          type: 'code',
          parent: 'root',
          after: 'kinds',
          text: 'tmt page ls --json\ntmt page show PAGE --json\ntmt page block ls PAGE',
        },
      ]);
      // Room to bring any block to the bottom of the window.
      document.getElementById('structured-page-fixture')!.style.marginBlock = '900px';
    });
    await expect(host.locator('[data-block-id="code"]')).toBeVisible();
    const menu = page.getByRole('menu', { name: 'Block actions' });
    for (const id of ['code', 'order', 'table', 'pics']) {
      const block = host.locator(`[data-block-id="${id}"]`);
      await block.evaluate((node) =>
        window.scrollBy(0, node.getBoundingClientRect().top - (innerHeight - 140)),
      );
      await block.hover();
      await block.getByRole('button', { name: 'Block actions' }).first().click();
      await expect(menu).toBeVisible();
      const rows = menu.getByRole('menuitem');
      // The block sits under the sheet, so the case is the one that failed.
      const [sheet, under] = [(await menu.boundingBox())!, (await block.boundingBox())!];
      expect(under.y + under.height, id).toBeGreaterThan(sheet.y);
      expect(await rows.count(), id).toBeGreaterThan(2);
      for (const row of await rows.all()) {
        const box = (await row.boundingBox())!;
        for (const x of [box.x + 4, box.x + box.width / 2, box.x + box.width - 4]) {
          const hit = await page.evaluate(
            ([x, y]) =>
              document.elementFromPoint(x!, y!)?.closest('[role="menuitem"]')?.textContent,
            [x, box.y + box.height / 2],
          );
          expect(hit, `${id}: ${await row.textContent()} at ${Math.round(x)}`).toBe(
            await row.textContent(),
          );
        }
      }
      await page.keyboard.press('Escape');
      await expect(menu).toBeHidden();
    }
    // The slash sheet the lift was made for (#6186): its rows win over the block typed in, low on
    // the page, and the typed filter shows over the scrim when the block sits above the sheet.
    await page.evaluate(() =>
      window.agentBatch([
        { op: 'insert', id: 'slash', type: 'paragraph', parent: 'root', after: 'kinds', text: '' },
      ]),
    );
    const slash = host.locator('[data-block-id="slash"]');
    const editor = slash.locator('[contenteditable="true"]');
    const served = () => page.evaluate(() => window.serveText('slash'));
    const options = page.getByRole('listbox', { name: 'Insert a block' });
    for (const low of [true, false]) {
      await slash.evaluate(
        (node, low) =>
          window.scrollBy(0, node.getBoundingClientRect().top - (low ? innerHeight - 60 : 120)),
        low,
      );
      await slash.click();
      await expect(editor).toBeFocused();
      await expect(editor).toHaveText('');
      await editor.pressSequentially('/t', { delay: 20 });
      await expect(options).toBeVisible();
      const choices = options.getByRole('option');
      await expect(options.getByRole('option', { name: /To-do/ })).toBeVisible();
      await expect(choices.last()).toBeInViewport();
      for (const row of await choices.all()) {
        const box = (await row.boundingBox())!;
        const hit = await page.evaluate(
          ([x, y]) => document.elementFromPoint(x!, y!)?.closest('[role="option"]')?.textContent,
          [box.x + box.width / 2, box.y + box.height / 2],
        );
        expect(hit, `slash ${low ? 'low' : 'high'}: ${await row.textContent()}`).toBe(
          await row.textContent(),
        );
      }
      if (!low) {
        // Over the scrim: nothing but the block itself is drawn above the typed filter.
        const typed = (await editor.boundingBox())!;
        expect(typed.y + typed.height).toBeLessThan((await options.boundingBox())!.y);
        await expect(editor).toHaveText('/t');
      }
      await page.keyboard.press('Escape');
      await expect(options).toBeHidden();
      // Escape keeps the filter. Let its write land before clearing it for the next slash.
      await expect.poll(served).toBe('/t');
      await expect(editor).toBeFocused();
      await page.keyboard.press('ControlOrMeta+a');
      await page.keyboard.press('Backspace');
      await expect(editor).toHaveText('');
      await expect.poll(served).toBe('');
      await page.keyboard.press('Escape');
      await expect(editor).toHaveCount(0);
    }
  });
});

test('＋ on the handle chooses a type before inserting a block after it', async ({ page }) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="h"]').hover();
  await host.getByRole('button', { name: 'Insert block' }).click();
  const menu = page.getByRole('listbox', { name: 'Insert a block' });
  await expect(menu).toBeVisible();
  expect(await page.evaluate(() => window.sent)).toHaveLength(0);
  await menu.getByRole('option', { name: /To-do/ }).click();
  await expect(host.locator('[data-block-id]').nth(1).locator('[data-slot="todo"]')).toHaveCount(1);
});

test('keys typed right after Enter, while the text before is in flight, stay in order', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  // The typing goes out and is held at the serve, so Enter waits for it; the next keys arrive
  // meanwhile, at the split.
  await page.evaluate(() => window.holdServe(true));
  await editor.pressSequentially(' Now', { delay: 20 });
  await expect
    .poll(() => page.evaluate(() => window.sent.some((op) => op.op === 'text')))
    .toBe(true);
  await page.keyboard.press('Enter');
  await page.keyboard.type('Th');
  await page.evaluate(() => window.holdServe(false));
  // Once the page has the new block (and shows its text again), typing goes on after "Th".
  const blocks = host.locator('[data-block-id]');
  await expect(blocks).toHaveCount(5);
  const third = await blocks.nth(2).getAttribute('data-block-id');
  await expect.poll(() => page.evaluate((id) => window.serveText(id!), third)).toBe('Th');
  await page.keyboard.type('ird.');
  await expect(blocks.nth(1)).toHaveText('Ship the stack. Now');
  await expect(blocks.nth(2)).toHaveText('Third.');
  await expect.poll(() => page.evaluate((id) => window.serveText(id!), third)).toBe('Third.');
  // The keys typed while Enter waited were the first block's draft for a moment; the split moved
  // them, so a reload offers nothing back once it all landed (#6795).
  await page.keyboard.press('Escape');
  await expect.poll(() => page.evaluate(() => window.blockDrafts())).toEqual([]);
});

test('Enters pressed while a save is on its way split where they were pressed (#9280)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const blocks = host.locator('[data-block-id]');
  await host.locator('[data-block-id="p"]').click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type(' Now');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.keyboard.press('Enter');
  await page.keyboard.type('wall');
  await page.keyboard.press('Enter');
  await page.keyboard.type('last');
  // Backspace right behind an Enter takes that Enter back.
  await page.keyboard.press('Enter');
  await page.keyboard.press('Backspace');
  // Longer than typing rests: nothing overtakes the save before it.
  await page.waitForTimeout(500);
  expect(await page.evaluate(() => window.heldCommits())).toBe(1);
  await page.evaluate(() => window.holdServe(false));
  await expect(blocks).toHaveCount(6);
  await page.keyboard.type(' line');
  for (const [at, text] of ['Ship the stack. Now', 'wall', 'last line'].entries()) {
    const id = await blocks.nth(at + 1).getAttribute('data-block-id');
    await expect(blocks.nth(at + 1)).toHaveText(text);
    await expect.poll(() => page.evaluate((id) => window.serveText(id!), id)).toBe(text);
  }
});

test('Markdown and a URL before Enters that wait keep their marks and their lines (#9280)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const blocks = host.locator('[data-block-id]');
  await host.locator('[data-block-id="p"]').click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type(' One');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.keyboard.type(' **two**');
  await page.keyboard.press('Enter');
  await page.keyboard.type('https://example.com');
  await page.keyboard.press('Enter');
  await page.keyboard.type('four');
  await page.evaluate(() => window.holdServe(false));
  await expect(blocks).toHaveCount(6);
  for (const [at, text] of ['Ship the stack. One two', 'https://example.com', 'four'].entries()) {
    const id = await blocks.nth(at + 1).getAttribute('data-block-id');
    await expect(blocks.nth(at + 1)).toHaveText(text);
    await expect.poll(() => page.evaluate((id) => window.serveText(id!), id)).toBe(text);
  }
  await expect(blocks.nth(1).locator('strong')).toHaveText('two');
  await expect(blocks.nth(2).getByRole('link')).toHaveAttribute('href', 'https://example.com');
});

test('Zhuyin composed while an Enter waits lands once, in the new line (#9280)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const blocks = host.locator('[data-block-id]');
  await host.locator('[data-block-id="p"]').click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type(' Now');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.keyboard.press('Enter');
  const ime = await page.context().newCDPSession(page);
  const compose = (text: string) =>
    ime.send('Input.imeSetComposition', {
      text,
      selectionStart: text.length,
      selectionEnd: text.length,
    });
  await compose('ㄓㄨ');
  // The answer comes while the syllable is still open.
  await page.evaluate(() => window.holdServe(false));
  await page.waitForTimeout(300);
  await compose('ㄓㄨˋ');
  await ime.send('Input.insertText', { text: '注' });
  await expect(blocks).toHaveCount(5);
  await page.keyboard.type('音');
  for (const [at, text] of ['Ship the stack. Now', '注音'].entries()) {
    const id = await blocks.nth(at + 1).getAttribute('data-block-id');
    await expect(blocks.nth(at + 1)).toHaveText(text);
    await expect.poll(() => page.evaluate((id) => window.serveText(id!), id)).toBe(text);
  }
});

test('an editor that goes away with an open syllable holds no change up (#9280)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => {
    window.holdServe(true);
    window.addEventListener('compositionend', (event) => event.stopImmediatePropagation(), true);
  });
  await page.keyboard.type(' Now');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.keyboard.press('Enter');
  const ime = await page.context().newCDPSession(page);
  await ime.send('Input.imeSetComposition', { text: 'ㄓㄨ', selectionStart: 2, selectionEnd: 2 });
  await page.evaluate(() => window.holdServe(false));
  await page.waitForTimeout(300);
  await host.locator('[data-block-id="h"]').click();
  await expect(host.locator('[data-block-id]')).toHaveCount(5);
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship the stack. Now');
});

test('Enters behind a save stay when the person goes to another block (#9280)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const blocks = host.locator('[data-block-id]');
  await host.locator('[data-block-id="p"]').click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type(' Now');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.keyboard.press('Enter');
  await page.keyboard.type('then');
  await page.keyboard.press('Enter');
  await page.keyboard.type('there');
  await host.locator('[data-block-id="h"]').click();
  // Each line is there at once, and stays when the save before it is answered.
  await expect(blocks).toHaveCount(6);
  await expect(host.locator('[data-block-id="p"]')).toHaveText('Ship the stack. Now');
  await page.evaluate(() => window.holdServe(false));
  await expect(blocks).toHaveCount(6);
  await expect(blocks.nth(1)).toHaveText('Ship the stack. Now');
  await expect(blocks.nth(2)).toHaveText('then');
  await expect(blocks.nth(3)).toHaveText('there');
  await expect(host.locator('[data-block-id="h"] [contenteditable="true"]')).toBeFocused();
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship the stack. Now');
});

for (const [how, leave] of [
  ['clicking another block', (page: Page) => page.locator('[data-block-id="h"]').click()],
  ['Escape', (page: Page) => page.keyboard.press('Escape')],
] as const)
  test(`what is typed while a save is on its way goes out after ${how} (#8368)`, async ({
    page,
  }) => {
    const host = await mountFixture(page);
    const block = host.locator('[data-block-id="p"]');
    await block.click();
    await page.keyboard.press(textEnd);
    await page.evaluate(() => window.holdServe(true));
    await page.keyboard.type(' Now');
    await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
    await page.keyboard.type(' and then');
    await leave(page);
    // It is still drawn, and the editor is gone.
    await expect(block.locator('[contenteditable="true"]')).toHaveCount(0);
    await expect(block).toHaveText('Ship the stack. Now and then');
    await page.evaluate(() => window.holdServe(false));
    await expect
      .poll(() => page.evaluate(() => window.serveText('p')))
      .toBe('Ship the stack. Now and then');
    await expect(block).toHaveText('Ship the stack. Now and then');
    await expect.poll(() => page.evaluate(() => window.blockDrafts())).toEqual([]);
  });

test('the editor comes back to a text that is not all sent, and types on (#8368)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="p"]');
  await block.click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type(' Now');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.keyboard.type(' and then');
  await host.locator('[data-block-id="h"]').click();
  await block.click();
  await page.keyboard.press(textEnd);
  await page.keyboard.type(' again');
  await page.evaluate(() => window.holdServe(false));
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the stack. Now and then again');
  await expect(block).toHaveText('Ship the stack. Now and then again');
});

test('Enter while the page reconnects is refused at once, and one before that keeps its line (#8368)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="p"]');
  await block.click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type(' Now');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  // This Enter has made its line when the connection drops.
  await page.keyboard.press('Home');
  await page.keyboard.press('Enter');
  const blocks = host.locator('[data-block-id]');
  await expect(blocks).toHaveCount(5);
  await page.evaluate(() => window.reconnect(true));
  // The page draws that it reconnects.
  await page.evaluate(() => new Promise((drawn) => requestAnimationFrame(() => setTimeout(drawn))));
  await page.keyboard.press('Enter');
  await expect(host.locator('[data-slot="block-toast"]')).toContainText('The page is reconnecting');
  await page.keyboard.press(textEnd);
  await page.keyboard.type(' then');
  // The save lands and the page is back: the first line follows, and nothing of the second.
  await page.evaluate(() => {
    window.holdServe(false);
    window.reconnect(false);
  });
  await page.keyboard.type(' on');
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('');
  await expect(blocks).toHaveCount(5);
  await expect(blocks.nth(1)).toHaveText('');
  await expect(blocks.nth(2)).toHaveText('Ship the stack. Now then on');
  const line = await blocks.nth(2).getAttribute('data-block-id');
  await expect
    .poll(() => page.evaluate((id) => window.serveText(id!), line))
    .toBe('Ship the stack. Now then on');
});

test('Enter as the page comes back waits for the save on its way, and splits after it (#8594)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="p"]');
  await block.click();
  await page.keyboard.press('Home');
  for (let n = 0; n < 4; n++) await page.keyboard.press('ArrowRight');
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type('X');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.evaluate(() => window.reconnect(true));
  // Enter comes in the frame that draws the page back, before that render's effects ran.
  await page.evaluate(() => window.reconnectWithKey('Enter'));
  await page.evaluate(() => window.holdServe(false));
  const blocks = host.locator('[data-block-id]');
  await expect(blocks).toHaveCount(5);
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('ShipX');
  await expect(blocks.nth(1)).toHaveText('ShipX');
  await expect(blocks.nth(2)).toHaveText(' the stack.');
});

test('Enter while the page waits for every save goes on before the next save (#8592)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="p"]').click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type(' Now');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  // The page waits here too, and sends what is typed meanwhile as soon as a save ends.
  await page.evaluate(() => void window.settleEdits());
  await page.keyboard.press('Enter');
  await page.keyboard.type('T');
  await page.evaluate(() => window.holdServe(false));
  const blocks = host.locator('[data-block-id]');
  await expect(blocks).toHaveCount(5);
  const next = await blocks.nth(2).getAttribute('data-block-id');
  await expect.poll(() => page.evaluate((id) => window.serveText(id!), next)).toBe('T');
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship the stack. Now');
});

test('bold while the page waits for every save is kept (#8592)', async ({ page }) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="p"]');
  await block.click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.holdServe(true));
  await page.keyboard.type(' Now');
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await page.evaluate(() => void window.settleEdits());
  await page.keyboard.type('T');
  for (let n = 0; n < 4; n++) await page.keyboard.press('Shift+ArrowLeft');
  await page.keyboard.press('ControlOrMeta+b');
  await page.evaluate(() => window.holdServe(false));
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship the stack. NowT');
  await expect(block.locator('strong, b, [style*="bold"], [class*="bold"]')).toHaveText('NowT');
});

test('after Enter the next block has the focus before another key can come (#8368)', async ({
  page,
}) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="p"]');
  await block.click();
  await page.keyboard.press(textEnd);
  // Wait for the listener to be installed before Enter. The first message after focusout
  // samples focus when another key could arrive, even if the test reads the result later.
  const probe = await page.evaluateHandle(() => ({
    next: new Promise<string | undefined>((resolve) => {
      const { port1, port2 } = new MessageChannel();
      port1.onmessage = () => {
        const active = document.activeElement;
        resolve(
          active?.matches('[contenteditable="true"]')
            ? active.closest<HTMLElement>('[data-block-id]')!.dataset.blockId
            : active?.tagName,
        );
        port1.close();
        port2.close();
      };
      document.addEventListener('focusout', () => port2.postMessage(undefined), { once: true });
    }),
  }));
  await page.keyboard.press('Enter');
  const id = await probe.evaluate(({ next }) => next);
  await probe.dispose();
  await expect(host.locator('[data-block-id]').nth(2)).toHaveAttribute('data-block-id', id!);
});

test('a refused Enter gives the text back with the keys typed since (#8368)', async ({ page }) => {
  const host = await mountFixture(page);
  const block = host.locator('[data-block-id="p"]');
  await block.click();
  await page.keyboard.press(textEnd);
  await page.evaluate(() => window.refuseBatch('missing'));
  await page.keyboard.press('Enter');
  await page.keyboard.type('More');
  await expect(host.locator('[data-slot="block-toast"]')).toBeVisible();
  await expect(block.locator('[contenteditable="true"]')).toBeFocused();
  await page.keyboard.type(' text');
  await expect(block).toHaveText('Ship the stack.More text');
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the stack.More text');
});

test('a gesture shows at once, before the serve commits it', async ({ page }) => {
  const host = await mountFixture(page);
  await page.evaluate(() => window.holdServe(true));
  // Typing, then Esc: the text stays while its op waits.
  await host.locator('[data-block-id="p"]').click();
  const editor = host.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('End');
  await editor.pressSequentially(' Now', { delay: 20 });
  await editor.press('Escape');
  await expect(host.locator('[data-block-id="p"]')).toHaveText('Ship the stack. Now');
  // Delete: the block goes at once.
  await page.keyboard.press('Delete');
  await expect(host.locator('[data-block-id="p"]')).toHaveCount(0);
  expect(await page.evaluate(() => window.serveText('p'))).toBe('Ship the stack.');
  await page.evaluate(() => window.holdServe(false));
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship the stack. Now');
  await expect(host.locator('[data-block-id="p"]')).toHaveCount(0);
});

test('marks draw at rest, toggle with the format keys and link a pasted URL', async ({ page }) => {
  const host = await mountFixture(page, 'spec');
  const first = host.locator('[data-block-id="first"]');
  await expect(first.locator('strong')).toHaveText('第一批');
  await expect(first.locator('code')).toHaveText('13');
  await expect(first.locator('em')).toHaveText('ticket');
  await expect(first.getByRole('link')).toHaveAttribute('href', 'https://example.com/spec');
  // A script URL is never a link.
  await expect(host.locator('[data-block-id="unsafe"] a')).toHaveCount(0);
  // Marked text draws the same while typing as at rest.
  await page.addStyleTag({
    content: '.tmt-block{background:none!important}[contenteditable]{caret-color:transparent}',
  });
  const atRest = await first.screenshot({ path: capturePath('structured-marks-rest.png') });
  await first.getByText('種區塊', { exact: false }).click({ position: { x: 4, y: 4 } });
  await expect(first.locator('[contenteditable="true"]')).toHaveCount(1);
  await page.mouse.move(0, 0);
  const typing = await first.screenshot({ path: capturePath('structured-marks-typing.png') });
  expect(typing.equals(atRest), 'marked text shifts while typing').toBe(true);
  await first.locator('[contenteditable="true"]').press('Escape');
  await page.keyboard.press('Escape');
  // A link opens through the page's path, and the block does not start editing.
  await first.getByRole('link').click();
  expect(await page.evaluate(() => window.opened)).toEqual([
    { href: 'https://example.com/spec', newTab: false },
  ]);
  await expect(host.locator('[contenteditable="true"]')).toHaveCount(0);

  // ⌘B on "Plan"'s neighbour: select the first four characters of "Ship the stack." and bold them.
  const plan = await mountFixture(page);
  await plan.locator('[data-block-id="p"]').click();
  const editor = plan.locator('[data-block-id="p"] [contenteditable="true"]');
  await editor.press('Home');
  for (let i = 0; i < 4; i++) await editor.press('Shift+ArrowRight');
  await editor.press('ControlOrMeta+b');
  await expect(editor.locator('strong')).toHaveText('Ship');
  await expect
    .poll(() => page.evaluate(() => window.sent.filter((op) => 'format' in op)))
    .toEqual([{ op: 'text', id: 'p', format: { from: 0, to: 4, mark: 'bold', value: true } }]);
  // Typing inside the bold run stays bold, as the editor draws it.
  await editor.press('ArrowLeft');
  await editor.press('ArrowRight');
  await editor.press('ArrowRight');
  await editor.pressSequentially('X', { delay: 20 });
  // The typing goes with the mark it was typed into, and the page draws it bold once it holds it.
  await expect
    .poll(() => page.evaluate(() => window.sent.filter((op) => 'format' in op).at(-1)))
    .toEqual({ op: 'text', id: 'p', format: { from: 2, to: 3, mark: 'bold', value: true } });
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('ShXip the stack.');
  await expect(editor.locator('strong')).toHaveText('ShXip');
  // A URL pasted over "stack" links it; a script URL is pasted as text.
  await editor.press('End');
  await editor.press('ArrowLeft');
  for (let i = 0; i < 5; i++) await editor.press('Shift+ArrowLeft');
  const paste = (text: string) =>
    editor.evaluate((node, value) => {
      const data = new DataTransfer();
      data.setData('text/plain', value);
      node.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
      );
    }, text);
  await paste('https://example.com/stack');
  await expect
    .poll(() =>
      page.evaluate(() => window.sent.filter((op) => 'format' in op && op.format.mark === 'link')),
    )
    .toEqual([
      {
        op: 'text',
        id: 'p',
        format: { from: 10, to: 15, mark: 'link', value: 'https://example.com/stack' },
      },
    ]);
  await editor.press('Escape');
  await page.keyboard.press('Escape');
  const rest = plan.locator('[data-block-id="p"]');
  await expect(rest.locator('strong')).toHaveText('ShXip');
  await expect(rest.getByRole('link')).toHaveText('stack');
  // Undo takes the link back.
  await rest.click();
  await page.keyboard.press('Escape');
  await page.keyboard.press('ControlOrMeta+z');
  await expect(rest.getByRole('link')).toHaveCount(0);
});

test('a bare URL links on a space, on Enter and on paste, and undo takes the link back first (#7202)', async ({
  page,
}) => {
  const plan = await mountFixture(page);
  const first = plan.locator('[data-block-id="p"]');
  await first.click();
  const editor = first.locator('[contenteditable="true"]');
  await editor.press('End');
  const links = () =>
    page.evaluate(() => window.sent.filter((op) => 'format' in op && op.format.mark === 'link'));
  const link = (id: string, from: number, to: number, value: string | null) => ({
    op: 'text',
    id,
    format: { from, to, mark: 'link', value },
  });
  // The space after the URL links it, without the sentence's full stop.
  await editor.pressSequentially(' See https://example.com/a.', { delay: 20 });
  await editor.press('Space');
  await expect.poll(links).toEqual([link('p', 20, 41, 'https://example.com/a')]);
  await expect(editor.getByText('https://example.com/a', { exact: true })).toHaveCSS(
    'text-decoration-line',
    'underline',
  );
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the stack. See https://example.com/a. ');
  // ⌘Z takes the link back and keeps the text.
  await editor.press('ControlOrMeta+z');
  await expect
    .poll(links)
    .toEqual([link('p', 20, 41, 'https://example.com/a'), link('p', 20, 41, null)]);
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the stack. See https://example.com/a. ');
  // Enter after a URL links it in the block it stays in; the URL taken back stays plain.
  const blocks = plan.locator('[data-block-id]');
  const count = await blocks.count();
  await editor.press('End');
  await editor.pressSequentially('and http://b.example', { delay: 20 });
  await editor.press('Enter');
  await expect
    .poll(links)
    .toEqual([
      link('p', 20, 41, 'https://example.com/a'),
      link('p', 20, 41, null),
      link('p', 47, 63, 'http://b.example'),
    ]);
  await expect(blocks).toHaveCount(count + 1);
  const next = blocks.nth(2);
  const id = (await next.getAttribute('data-block-id'))!;
  await expect(next.locator('[contenteditable="true"]')).toBeFocused();
  // A URL pasted at the caret is linked too.
  await next.locator('[contenteditable="true"]').evaluate((node) => {
    const data = new DataTransfer();
    data.setData('text/plain', 'docs: https://c.example/x');
    node.dispatchEvent(
      new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
    );
  });
  await expect
    .poll(() => page.evaluate((one) => window.serveText(one), id))
    .toBe('docs: https://c.example/x');
  await expect
    .poll(async () => (await links()).at(-1))
    .toEqual(link(id, 6, 25, 'https://c.example/x'));
  await page.keyboard.press('Escape');
  await page.keyboard.press('Escape');
  await expect(first.getByRole('link')).toHaveText(['http://b.example']);
  await expect(next.getByRole('link')).toHaveText(['https://c.example/x']);
});

test('a narrow table never breaks a column heading inside a word (#7235)', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const host = await mountFixture(page);
  await page.evaluate(() =>
    window.agentBatch([
      {
        op: 'insert',
        id: 'options',
        type: 'table',
        parent: 'root',
        after: null,
        props: {
          columns: [
            { id: 'option', name: 'Option' },
            { id: 'phone', name: 'Phone' },
            { id: 'cost', name: 'Cost' },
          ],
        },
      },
      ...[
        ['List', 'Reads well', 'Small'],
        ['Grid', 'Two columns, cramped', 'Medium'],
        ['List and grid toggle', 'Reads well', 'Large'],
      ].map(([option, phone, cost], index) => ({
        op: 'table' as const,
        id: 'options',
        action: 'add-row' as const,
        row: `option-${index}`,
        cells: { option: option!, phone: phone!, cost: cost! },
      })),
    ]),
  );
  const headings = host.locator('[data-block-id="options"] thead th:not([data-row-actions])');
  // Each column name lies on one line box: the column is never narrower than its word.
  const lines = () =>
    headings.evaluateAll((cells) =>
      cells.map((cell) => {
        const name = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT).nextNode()!;
        const range = document.createRange();
        range.selectNodeContents(name);
        return {
          text: name.textContent,
          lines: new Set([...range.getClientRects()].map((rect) => Math.round(rect.top))).size,
        };
      }),
    );
  const named = (...names: string[]) => names.map((text) => ({ text, lines: 1 }));
  await expect.poll(lines).toEqual(named('Option', 'Phone', 'Cost'));
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    expect(await lines()).toEqual(named('Option', 'Phone', 'Cost'));
    // A cell still wraps between its words.
    await expect(
      host.locator(
        '[data-block-id="options"] [data-cell-row="option-2"][data-cell-column="option"]',
      ),
    ).toHaveText('List and grid toggle');
    if (process.env.COLAB_CAPTURE_DIR)
      await host
        .locator('[data-block-id="options"]')
        .screenshot({ path: capturePath(`table-heading-390-${colorScheme}.png`) });
  }
  // A heading word wider than the table scrolls the table sideways inside its own frame.
  await page.evaluate(() =>
    window.agentBatch([
      {
        op: 'props',
        id: 'options',
        set: {
          columns: [
            { id: 'option', name: 'Option' },
            { id: 'phone', name: 'Internationalisation_configuration_identifier' },
            { id: 'cost', name: 'Cost' },
          ],
        },
        unset: [],
      },
    ]),
  );
  await expect
    .poll(lines)
    .toEqual(named('Option', 'Internationalisation_configuration_identifier', 'Cost'));
  const frame = host.locator('[data-block-id="options"] .tmt-block-table');
  const fits = await frame.evaluate((element) => ({
    scrolls: element.scrollWidth > element.clientWidth,
    inside: element.getBoundingClientRect().right <= document.documentElement.clientWidth,
    page: document.documentElement.scrollWidth <= document.documentElement.clientWidth,
  }));
  expect(fits).toEqual({ scrolls: true, inside: true, page: true });
});

test('a table cell draws its marks, and a URL typed into it links once the cell is saved (#7202)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const table = host.locator('[data-block-id="table"]');
  const cell = (row: string) => table.locator(`[data-cell-row="${row}"][data-cell-column="use"]`);
  await expect(cell('r3').locator('strong')).toHaveText('唯一');
  await expect(cell('r3').locator('em')).toHaveText('其他');
  await expect(cell('r3').locator('code')).toHaveText('區塊');
  await expect(cell('r3')).toHaveText('唯一能放其他區塊的區塊');
  await table.getByText('一般文字').click();
  const editor = table.locator('[contenteditable="true"]');
  await editor.press('End');
  await editor.pressSequentially(' https://example.com/cell.', { delay: 20 });
  await editor.press('Escape');
  await expect
    .poll(() => page.evaluate(() => window.sent.at(-1)))
    .toEqual({
      op: 'table',
      id: 'table',
      action: 'set-cell',
      row: 'r2',
      column: 'use',
      text: '一般文字 https://example.com/cell.',
      base: '一般文字',
      overlap: 'both',
      autolink: true,
      markdown: true,
    });
  await expect(editor).toHaveCount(0);
  const link = cell('r2').getByRole('link');
  await expect(link).toHaveText('https://example.com/cell');
  await expect(link).toHaveAttribute('href', 'https://example.com/cell');
  await expect(cell('r2')).toHaveText('一般文字 https://example.com/cell.');
});

test('typed Markdown converts on its closing delimiter, ⌘⇧S strikes, and undo gives the literal back (#7218)', async ({
  page,
}) => {
  const plan = await mountFixture(page);
  const block = plan.locator('[data-block-id="p"]');
  await block.click();
  const editor = block.locator('[contenteditable="true"]');
  const formats = () => page.evaluate(() => window.sent.filter((op) => 'format' in op));
  const serve = () => page.evaluate(() => window.serveText('p'));
  // The second `*` of the closer converts: the delimiters go and the word is bold, as one step
  // after the typing.
  await editor.press('End');
  await editor.pressSequentially(' **go*', { delay: 20 });
  await expect.poll(formats).toEqual([]);
  await editor.pressSequentially('*', { delay: 20 });
  await expect.poll(serve).toBe('Ship the stack. go');
  await expect
    .poll(formats)
    .toEqual([{ op: 'text', id: 'p', format: { from: 16, to: 18, mark: 'bold', value: true } }]);
  await expect(editor.locator('strong')).toHaveText('go');
  // Typing on after it is plain text again.
  await editor.pressSequentially(' and ~~old~~', { delay: 20 });
  await expect.poll(serve).toBe('Ship the stack. go and old');
  await expect
    .poll(async () => (await formats()).at(-1))
    .toEqual({ op: 'text', id: 'p', format: { from: 23, to: 26, mark: 'strike', value: true } });
  await expect(editor.getByText('old', { exact: true })).toHaveCSS(
    'text-decoration-line',
    'line-through',
  );
  // ⌘Z gives the literal characters back, then takes the typing.
  await editor.press('ControlOrMeta+z');
  await expect.poll(serve).toBe('Ship the stack. go and ~~old~~');
  await expect(editor).toHaveText('Ship the stack. go and ~~old~~');
  await expect(editor.locator('strong')).toHaveText('go');
  // A snake_case word and a lone asterisk stay as typed.
  await editor.press('End');
  await editor.pressSequentially(' snake_case_name 2 * 3', { delay: 20 });
  await expect.poll(serve).toBe('Ship the stack. go and ~~old~~ snake_case_name 2 * 3');
  // ⌘⇧S strikes the selection; again takes it off.
  await editor.press('Home');
  for (let i = 0; i < 4; i++) await editor.press('Shift+ArrowRight');
  await editor.press('ControlOrMeta+Shift+s');
  await expect
    .poll(async () => (await formats()).at(-1))
    .toEqual({ op: 'text', id: 'p', format: { from: 0, to: 4, mark: 'strike', value: true } });
  await expect(editor.getByText('Ship', { exact: true })).toHaveCSS(
    'text-decoration-line',
    'line-through',
  );
  await editor.press('ControlOrMeta+Shift+s');
  await expect
    .poll(async () => (await formats()).at(-1))
    .toEqual({ op: 'text', id: 'p', format: { from: 0, to: 4, mark: 'strike', value: false } });
  // At rest the bold word draws as it did in the editor.
  await editor.press('Escape');
  await page.keyboard.press('Escape');
  await expect(block.locator('strong')).toHaveText('go');
  await expect(block.locator('s')).toHaveCount(0);
});

test('typed Markdown keeps up with keys typed while a save is on its way (#7218)', async ({
  page,
}) => {
  const plan = await mountFixture(page);
  const block = plan.locator('[data-block-id="p"]');
  await block.click();
  const editor = block.locator('[contenteditable="true"]');
  await editor.press('End');
  // The serve holds every commit: both closers and the keys after them wait behind one save.
  await page.evaluate(() => window.holdServe(true));
  await editor.pressSequentially(' `a` `b` x', { delay: 20 });
  await page.evaluate(() => window.holdServe(false));
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship the stack. a b x');
  await expect
    .poll(() =>
      page.evaluate(() =>
        window.sent.flatMap((op) =>
          'format' in op && op.format.mark === 'code' ? [op.format] : [],
        ),
      ),
    )
    .toEqual([
      { from: 16, to: 17, mark: 'code', value: true },
      { from: 18, to: 19, mark: 'code', value: true },
    ]);
  // The caret stayed where the person was typing.
  await editor.pressSequentially('Y', { delay: 20 });
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the stack. a b xY');
  await expect(editor.locator('code')).toHaveText(['a', 'b']);
});

test('what is typed, composed or pasted at the end of a link is plain, inside it is the link (#9262)', async ({
  page,
}) => {
  const plan = await mountFixture(page);
  const block = plan.locator('[data-block-id="p"]');
  await block.click();
  const editor = block.locator('[contenteditable="true"]');
  const paste = (text: string) =>
    editor.evaluate((node, value) => {
      const data = new DataTransfer();
      data.setData('text/plain', value);
      node.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
      );
    }, text);
  /** The text the editor draws as a link, in the moment it is asked. */
  const drawn = () =>
    editor.evaluate((root) => {
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
      const parts: string[] = [];
      for (let node = walker.nextNode(); node; node = walker.nextNode())
        if (node.parentElement!.closest('[style*="underline"]')) parts.push(node.textContent!);
      return parts.join('|');
    });
  const text = () => page.evaluate(() => window.serveText('p'));
  const stored = () =>
    page.evaluate(() =>
      (window.serveMarks('p') ?? [])
        .filter((mark) => mark.mark === 'link')
        .map((mark) => [...window.serveText('p')!].slice(mark.from, mark.to).join('')),
    );
  /** Once `links` are what is stored: leaves the paragraph, and comes back with a click behind
   * its last letter. */
  const rest = async (links: string[]) => {
    await expect.poll(stored).toEqual(links);
    await editor.press('Escape');
    await page.keyboard.press('Escape');
    await expect(block.getByRole('link')).toHaveText(links);
    const { width, height } = (await block.boundingBox())!;
    await block.click({ position: { x: width - 8, y: height / 2 } });
    await expect(editor).toBeFocused();
  };
  // The paragraph ends with a link.
  await editor.press('End');
  for (let i = 0; i < 6; i++) await editor.press('Shift+ArrowLeft');
  await paste('https://example.com/stack');
  await expect.poll(drawn).toBe('stack.');
  // After leaving the paragraph and coming back to its end: the first letter is plain at once.
  await rest(['stack.']);
  await page.keyboard.press('x');
  await expect(editor).toHaveText('Ship the stack.x');
  expect(await drawn()).toBe('stack.');
  await editor.pressSequentially(' now', { delay: 20 });
  await expect.poll(text).toBe('Ship the stack.x now');
  expect(await drawn()).toBe('stack.');
  await rest(['stack.']);
  for (let i = 0; i < 5; i++) await editor.press('Backspace');
  await expect.poll(text).toBe('Ship the stack.');
  // The same with an input method, whose letters stand long enough to be saved while composed.
  const ime = await page.context().newCDPSession(page);
  for (const letters of ['ㄓ', 'ㄓㄨ', 'ㄓㄨㄥ']) {
    await ime.send('Input.imeSetComposition', {
      text: letters,
      selectionStart: letters.length,
      selectionEnd: letters.length,
    });
    await expect(editor).toContainText(letters);
    expect(await drawn()).toBe('stack.');
  }
  await ime.send('Input.insertText', { text: '中' });
  await editor.pressSequentially('文', { delay: 20 });
  await expect.poll(text).toBe('Ship the stack.中文');
  expect(await drawn()).toBe('stack.');
  await rest(['stack.']);
  // A pasted address is one link of its own, and what follows it is plain.
  await editor.press('Space');
  await paste('https://b.example/x');
  await expect.poll(drawn).toBe('stack.|https://b.example/x');
  await editor.pressSequentially('y z', { delay: 20 });
  await expect.poll(text).toBe('Ship the stack.中文 https://b.example/xy z');
  expect(await drawn()).toBe('stack.|https://b.example/x');
  await rest(['stack.', 'https://b.example/x']);
  // Inside a link, typed and composed letters belong to it.
  const inside = await editor.getByText('stack.', { exact: true }).evaluate((node) => {
    const range = document.createRange();
    range.setStart(node.firstChild ?? node, 2);
    const { x, y, height } = range.getBoundingClientRect();
    return { x, y: y + height / 2 };
  });
  await page.mouse.click(inside.x, inside.y);
  await editor.pressSequentially('i', { delay: 20 });
  await ime.send('Input.imeSetComposition', { text: 'ㄓ', selectionStart: 1, selectionEnd: 1 });
  await ime.send('Input.insertText', { text: '中' });
  await expect.poll(text).toBe('Ship the sti中ack.中文 https://b.example/xy z');
  expect(await drawn()).toBe('sti中ack.|https://b.example/x');
  await rest(['sti中ack.', 'https://b.example/x']);
  // Nothing an input method needs for itself reaches the page.
  expect(await page.evaluate(() => JSON.stringify(window.sent))).not.toMatch(/[\u200b\u00a0]/);
});

test('bold and links stay in sight while letters are typed ahead of their save (#9291)', async ({
  page,
}) => {
  const plan = await mountFixture(page);
  const block = plan.locator('[data-block-id="p"]');
  await block.click();
  const editor = block.locator('[contenteditable="true"]');
  await editor.press('Home');
  for (let i = 0; i < 4; i++) await editor.press('Shift+ArrowRight');
  // Every state the paragraph is drawn in, from the format key on.
  await page.evaluate(() => {
    const root = document.querySelector('[data-block-id="p"]')!;
    const states: string[] = ((window as unknown as { states: string[] }).states = []);
    new MutationObserver(() => {
      const bold = root.querySelector('strong')?.textContent ?? 'none';
      const state = `${root.textContent}: ${bold}`;
      if (states.at(-1) !== state) states.push(state);
    }).observe(root, { subtree: true, childList: true, characterData: true, attributes: true });
  });
  await page.evaluate(() => window.holdServe(true));
  await editor.press('ControlOrMeta+b');
  await expect(editor.locator('strong')).toHaveText('Ship');
  // Typed while the bold is on its way; its answer comes before the letters go out.
  await editor.press('End');
  await editor.pressSequentially('xy', { delay: 20 });
  await expect(editor).toHaveText('Ship the stack.xy');
  await page.evaluate(() => window.holdServe(false));
  await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe('Ship the stack.xy');
  const states = await page.evaluate(() => (window as unknown as { states: string[] }).states);
  const from = states.findIndex((state) => state.endsWith(': Ship'));
  expect(from).toBeGreaterThanOrEqual(0);
  expect(states.slice(from).filter((state) => !state.endsWith(': Ship'))).toEqual([]);
});

for (const [keys, left] of [
  [['End', 'Backspace', 'Backspace'], 'Ship the stac'],
  [['End', 'ArrowLeft', 'Backspace'], 'Ship the stac.'],
  [['End', 'ArrowLeft', 'Delete'], 'Ship the stack'],
] as const)
  test(`${keys.join(', ')} that waited in line act where the caret is (#9293)`, async ({
    page,
  }) => {
    const plan = await mountFixture(page);
    const block = plan.locator('[data-block-id="p"]');
    await block.click();
    const editor = block.locator('[contenteditable="true"]');
    await editor.press('Home');
    const browser = await page.context().newCDPSession(page);
    // The page is busy, so all the keys are there before the first of them is handled.
    await page.evaluate(() => {
      setTimeout(() => {
        const start = performance.now();
        while (performance.now() - start < 300);
      });
    });
    const codes = { End: 35, ArrowLeft: 37, Backspace: 8, Delete: 46 };
    await Promise.all(
      keys.flatMap((key) =>
        (['rawKeyDown', 'keyUp'] as const).map((type) =>
          browser.send('Input.dispatchKeyEvent', {
            type,
            key,
            code: key,
            windowsVirtualKeyCode: codes[key],
          }),
        ),
      ),
    );
    await expect.poll(() => page.evaluate(() => window.serveText('p'))).toBe(left);
    await expect(plan.locator('[data-block-id="h"]')).toHaveText('Plan');
  });

test('⌘K adds, edits, removes and opens a link, refuses a script URL, and Escape returns to the text (#7218)', async ({
  page,
}) => {
  const plan = await mountFixture(page);
  const block = plan.locator('[data-block-id="p"]');
  await block.click();
  const editor = block.locator('[contenteditable="true"]');
  const dialog = plan.getByRole('dialog', { name: 'Link' });
  const field = dialog.getByRole('textbox', { name: 'Link' });
  const links = () =>
    page.evaluate(() => window.sent.filter((op) => 'format' in op && op.format.mark === 'link'));
  const link = (value: string | null) => ({
    op: 'text',
    id: 'p',
    format: { from: 9, to: 14, mark: 'link', value },
  });
  // The popover's states for the visual review, at both widths in both themes.
  const shoot = async (state: string) => {
    if (!process.env.COLAB_CAPTURE_DIR) return;
    const size = page.viewportSize()!;
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark']) {
        await page.setViewportSize({ width, height: 700 });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        await page.screenshot({ path: capturePath(`link-popover-${state}-${width}-${theme}.png`) });
      }
    await page.setViewportSize(size);
    await page.evaluate(() => delete document.documentElement.dataset.theme);
  };
  // The caret outside any link: ⌘K does nothing.
  await editor.press('Home');
  await editor.press('ControlOrMeta+k');
  await expect(dialog).toHaveCount(0);
  await expect(editor).toBeFocused();
  // On "stack": the field takes the focus; a script URL is refused and writes nothing.
  await editor.press('End');
  await editor.press('ArrowLeft');
  for (let i = 0; i < 5; i++) await editor.press('Shift+ArrowLeft');
  await editor.press('ControlOrMeta+k');
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('');
  // The text it is for stays marked while the field has the focus.
  const target = () =>
    page.evaluate(() =>
      [...(CSS.highlights.get('tmt-block-link-target') ?? [])].map((range) => range.toString()),
    );
  await expect.poll(target).toEqual(['stack']);
  await expect(dialog.getByRole('button', { name: 'Remove link' })).toHaveCount(0);
  await field.fill('javascript:alert(1)');
  await field.press('Enter');
  await expect(dialog.getByText('A link starts with https://, http:// or mailto:')).toBeVisible();
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  await expect(dialog.getByRole('button', { name: 'Apply' })).toBeDisabled();
  expect(await links()).toEqual([]);
  await shoot('refused');
  // Escape closes it and gives the text its focus and selection back.
  await field.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect.poll(target).toEqual([]);
  await expect(editor).toBeFocused();
  expect(await page.evaluate(() => window.getSelection()?.toString())).toBe('stack');
  // Apply links the selection.
  await editor.press('ControlOrMeta+k');
  await field.fill('https://example.com/stack');
  await shoot('add');
  await field.press('Enter');
  await expect(dialog).toHaveCount(0);
  await expect.poll(links).toEqual([link('https://example.com/stack')]);
  await expect(editor).toBeFocused();
  await expect(editor.getByText('stack', { exact: true })).toHaveCSS(
    'text-decoration-line',
    'underline',
  );
  // The caret in the link: ⌘K selects it and edits it in place.
  await editor.press('ArrowLeft');
  await editor.press('ArrowRight');
  await editor.press('ControlOrMeta+k');
  await expect(field).toHaveValue('https://example.com/stack');
  await shoot('edit');
  await field.fill('https://example.com/v2');
  await dialog.getByRole('button', { name: 'Apply' }).click();
  await expect
    .poll(links)
    .toEqual([link('https://example.com/stack'), link('https://example.com/v2')]);
  // Open goes through the page's trusted path.
  await editor.press('ArrowLeft');
  await editor.press('ArrowRight');
  await editor.press('ControlOrMeta+k');
  await dialog.getByRole('button', { name: 'Open' }).click();
  await expect(dialog).toHaveCount(0);
  await expect
    .poll(() => page.evaluate(() => window.opened))
    .toEqual([{ href: 'https://example.com/v2', newTab: true }]);
  // Remove link takes it off.
  await editor.click();
  await editor.press('End');
  await editor.press('ArrowLeft');
  await editor.press('ArrowLeft');
  await editor.press('ControlOrMeta+k');
  await dialog.getByRole('button', { name: 'Remove link' }).click();
  await expect
    .poll(links)
    .toEqual([link('https://example.com/stack'), link('https://example.com/v2'), link(null)]);
  await editor.press('Escape');
  await page.keyboard.press('Escape');
  await expect(block.getByRole('link')).toHaveCount(0);
  await expect(block).toHaveText('Ship the stack.');
});

test('pasted Markdown and spans draw every new mark from its token in light and dark (#7218)', async ({
  page,
}) => {
  const plan = await mountFixture(page);
  const block = plan.locator('[data-block-id="p"]');
  await block.click();
  const editor = block.locator('[contenteditable="true"]');
  await editor.press('End');
  await editor.evaluate((node) => {
    const data = new DataTransfer();
    data.setData(
      'text/plain',
      ' [red]{.color-red} [lit]{.highlight-yellow} [under]{.underline} ~~gone~~ `**kept**`',
    );
    node.dispatchEvent(
      new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
    );
  });
  await expect
    .poll(() => page.evaluate(() => window.serveText('p')))
    .toBe('Ship the stack. red lit under gone **kept**');
  await expect
    .poll(() =>
      page.evaluate(() => window.sent.flatMap((op) => ('format' in op ? [op.format] : []))),
    )
    .toEqual([
      { from: 16, to: 19, mark: 'color', value: 'red' },
      { from: 20, to: 23, mark: 'highlight', value: 'yellow' },
      { from: 24, to: 29, mark: 'underline', value: true },
      { from: 30, to: 34, mark: 'strike', value: true },
      { from: 35, to: 43, mark: 'code', value: true },
    ]);
  await editor.press('Escape');
  await page.keyboard.press('Escape');
  const red = block.locator('[data-color="red"]');
  const lit = block.locator('mark[data-highlight="yellow"]');
  await expect(red).toHaveText('red');
  await expect(lit).toHaveText('lit');
  await expect(block.locator('u')).toHaveText('under');
  await expect(block.locator('s')).toHaveText('gone');
  await expect(block.locator('code')).toHaveText('**kept**');
  for (const [theme, color, surface] of [
    ['light', 'rgb(179, 58, 42)', 'rgb(248, 237, 201)'],
    ['dark', 'rgb(236, 138, 122)', 'rgb(68, 56, 24)'],
  ] as const) {
    await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
    await expect(red).toHaveCSS('color', color);
    await expect(lit).toHaveCSS('background-color', surface);
  }
});

test('numbered lists count their runs, Tab indents, and a to-do ticks', async ({ page }) => {
  const host = await mountFixture(page, 'spec');
  const marker = (id: string) =>
    host.locator(`[data-block-id="${id}"] .tmt-block-list-marker`).textContent();
  expect(await Promise.all(['n1', 'n2', 'n3', 'n4'].map(marker))).toEqual(['1.', 'a.', 'b.', '2.']);
  // Shift+Tab takes n3 out to the top level: it becomes 2 and n4 becomes 3.
  await host.locator('[data-block-id="n3"]').click();
  await host.locator('[data-block-id="n3"] [contenteditable="true"]').press('Shift+Tab');
  await expect
    .poll(() => Promise.all(['n1', 'n2', 'n3', 'n4'].map(marker)))
    .toEqual(['1.', 'a.', '2.', '3.']);
  await expect
    .poll(() => page.evaluate(() => window.sent.filter((op) => op.op === 'props')))
    .toEqual([{ op: 'props', id: 'n3', set: {}, unset: ['indent'] }]);
  // Tab puts it back; the focus stays in the block.
  await host.locator('[data-block-id="n3"] [contenteditable="true"]').press('Tab');
  await expect.poll(() => marker('n4')).toBe('2.');
  await expect(host.locator('[data-block-id="n3"] [contenteditable="true"]')).toBeFocused();

  const plan = await mountFixture(page);
  const todo = plan.locator('[data-block-id="t"]');
  await todo.getByRole('checkbox').click();
  await expect(todo.getByRole('checkbox')).toBeChecked();
  await expect(plan.locator('[contenteditable="true"]')).toHaveCount(0);
  await expect
    .poll(() => page.evaluate(() => window.sent))
    .toEqual([{ op: 'props', id: 't', set: { checked: true }, unset: [] }]);
});

for (const width of [1440, 390]) {
  test(`nested list levels and shared indent at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    const host = await mountFixture(page, 'spec');
    const rows = ['n1', 'n2', 'n3', 'n4'].map((id) => host.locator(`[data-block-id="${id}"]`));
    const [parent, child, next, sibling] = rows;
    await child!.click();
    await page.keyboard.press('Escape');
    await page.keyboard.press('Shift+ArrowDown');
    await expect(child!).toHaveAttribute('data-selected', '');
    await expect(next!).toHaveAttribute('data-selected', '');
    await page.keyboard.press('Tab');
    await expect(child!).toHaveAttribute('aria-level', '3');
    await expect(next!).toHaveAttribute('aria-level', '3');
    await expect(child!.locator('.tmt-block-list-marker')).toHaveText('i.');
    await expect(next!.locator('.tmt-block-list-marker')).toHaveText('ii.');
    await expect(sibling!.locator('.tmt-block-list-marker')).toHaveText('2.');
    await expect(child!).toHaveAttribute('role', 'listitem');
    const owners = await host
      .locator('[data-list-owner]')
      .evaluateAll((lists) =>
        lists.map((node) => node.getAttribute('aria-owns')?.split(' ') ?? []),
      );
    const itemIds = await Promise.all(rows.map((row) => row.getAttribute('id')));
    expect(owners).toContainEqual(itemIds);
    expect(await host.ariaSnapshot()).toMatch(/listitem[^\n]*level=3/);
    const insets = await Promise.all(
      [parent!, child!].map((row) =>
        row
          .locator('.tmt-block-list')
          .evaluate((node) => getComputedStyle(node).paddingInlineStart),
      ),
    );
    expect(insets).toEqual(['0px', width === 390 ? '32px' : '48px']);
    await page.keyboard.press('Shift+Tab');
    await expect(child!).toHaveAttribute('aria-level', '2');
    await expect(next!).toHaveAttribute('aria-level', '2');
    await next!.click();
    const editor = next!.locator('[contenteditable="true"]');
    await editor.press('ControlOrMeta+a');
    await editor.press('Backspace');
    await expect(editor).toHaveText('');
    await expect.poll(() => page.evaluate(() => window.serveText('n3'))).toBe('');
    await editor.press('Tab');
    await expect(next!).toHaveAttribute('aria-level', '3');
    await editor.press('Enter');
    await expect(next!).toHaveAttribute('aria-level', '2');
    await editor.press('Backspace');
    await expect(next!).toHaveAttribute('aria-level', '1');
    await expect(editor).toBeFocused();
    await expect(editor).toHaveText('');

    const captures = process.env.COLAB_LIST_CAPTURE_DIR;
    if (captures) {
      await mountFixture(page, 'spec');
      await next!.click();
      await editor.press('Tab');
      await expect(next!.locator('.tmt-block-list-marker')).toHaveText('i.');
      await editor.press('Escape');
      await page.keyboard.press('Escape');
      await expect(host.locator('[data-selected]')).toHaveCount(0);
      await parent!.evaluate((node) => node.scrollIntoView({ block: 'center' }));
      await page.mouse.move(0, 0);
      await page.screenshot({
        path: `${captures}/list-levels-${width}.png`,
        animations: 'disabled',
      });
    }
  });
}

for (const width of [1440, 390]) {
  test(`three bullet levels, aligned to-dos and numbering restart at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    const host = await mountFixture(page, 'lists');
    const numbers = host.locator('[data-marker="number"] .tmt-block-list-marker');
    await expect(numbers).toHaveText(['1.', 'a.', 'i.', 'b.', '2.', 'a.']);
    const color = await numbers.first().evaluate((marker) => getComputedStyle(marker).color);
    const bullets = await host
      .locator('[data-marker="bullet"] .tmt-block-list-marker')
      .evaluateAll((markers) =>
        markers.map((marker) => {
          const shape = getComputedStyle(marker, '::before');
          return {
            color: shape.color,
            width: shape.width,
            height: shape.height,
            radius: shape.borderTopLeftRadius,
            fill: shape.backgroundColor,
            borderColor: shape.borderTopColor,
            stroke: parseFloat(shape.borderTopWidth),
          };
        }),
      );
    const [solid, hollow, square] = bullets;
    expect(bullets).toHaveLength(3);
    expect(solid).toMatchObject({
      color,
      width: '6px',
      height: '6px',
      radius: '50%',
      fill: color,
      stroke: 0,
    });
    expect(hollow).toMatchObject({
      color,
      width: '7px',
      height: '7px',
      radius: '50%',
      fill: 'rgba(0, 0, 0, 0)',
      borderColor: color,
    });
    expect(hollow!.stroke).toBeGreaterThanOrEqual(1);
    expect(square).toMatchObject({
      color,
      width: '5px',
      height: '5px',
      radius: '0px',
      fill: color,
      stroke: 0,
    });

    const checkboxStart = async (name: string) =>
      (await host.getByRole('checkbox', { name, exact: true }).boundingBox())!.x;
    const root = await checkboxStart('Prepare the release');
    const one = await checkboxStart('Verify the example');
    const two = await checkboxStart('Check the phone layout');
    const step = width === 390 ? 16 : 24;
    expect(one - root).toBeCloseTo(step);
    expect(two - one).toBeCloseTo(step);
    const captures = process.env.COLAB_LIST_CAPTURE_DIR;
    if (captures) await page.screenshot({ path: `${captures}/lists-and-todos-${width}.png` });

    const row = host.locator('[data-block-id="compare"]');
    const column = host.locator('.tmt-block-doc-body');
    await row.click();
    await page.keyboard.press('Escape');
    await expect(row).toBeFocused();
    const ring = await row.evaluate((block) => {
      const rect = block.getBoundingClientRect();
      const parent = block.closest('.tmt-block-doc-body')!;
      const measure = parent.getBoundingClientRect();
      const style = getComputedStyle(block);
      const parentStyle = getComputedStyle(parent);
      const offset = parseFloat(style.outlineOffset);
      const stroke = parseFloat(style.outlineWidth);
      const columnLeft = measure.left + parseFloat(parentStyle.paddingLeft);
      const columnRight = measure.right - parseFloat(parentStyle.paddingRight);
      return {
        style: style.outlineStyle,
        offset,
        stroke,
        columnLeft,
        columnRight,
        ringLeft: rect.left - offset - stroke,
        ringRight: rect.right + offset + stroke,
      };
    });
    await expect(column).toBeVisible();
    expect(ring.style).toBe('solid');
    expect(ring.stroke).toBeGreaterThan(0);
    console.log(`list focus ring ${width}px ${JSON.stringify(ring)}`);
    if (captures) await page.screenshot({ path: `${captures}/list-focus-${width}.png` });
  });
}

for (const [marker, style] of [
  ['-', 'bullet'],
  ['*', 'bullet'],
  ['1.', 'number'],
] as const) {
  test(`typed ${marker} creates a ${style} list and Undo restores it as text`, async ({ page }) => {
    const host = await mountFixture(page);
    const row = host.locator('[data-block-id="p"]');
    await row.click();
    const editor = row.locator('[contenteditable="true"]');
    await editor.press(process.platform === 'darwin' ? 'Meta+ArrowLeft' : 'Home');
    await editor.pressSequentially(marker + ' ');
    await expect(row).toHaveAttribute('data-kind', 'list-item');
    await expect(row.locator('.tmt-block-list')).toHaveAttribute('data-marker', style);
    await expect(editor).toHaveText('Ship the stack.');
    await page.keyboard.press('ControlOrMeta+z');
    await expect(row).toHaveAttribute('data-kind', 'text');
    await expect
      .poll(() => page.evaluate(() => window.serveText('p')))
      .toBe(marker + ' Ship the stack.');
  });
}

for (const [label, shortcut, style] of [
  ['Bulleted list', '-', 'bullet'],
  ['Numbered list', '1.', 'number'],
] as const) {
  test(`the insert menu creates a ${label.toLowerCase()}`, async ({ page }) => {
    const host = await mountFixture(page);
    await host.locator('[data-block-id="e"]').click();
    const editor = host.locator('[data-block-id="e"] [contenteditable="true"]');
    await editor.pressSequentially('/' + shortcut);
    const menu = host.getByRole('listbox', { name: 'Insert a block' });
    await expect(menu.getByRole('option', { selected: true })).toHaveText(new RegExp(label));
    await editor.press('Enter');
    await expect(menu).toHaveCount(0);
    await expect(host.locator(`.tmt-block-list[data-marker="${style}"]`)).toHaveCount(1);
    await expect
      .poll(() => page.evaluate(() => window.sent.filter((op) => op.op !== 'text')))
      .toMatchObject([{ op: 'retype', id: 'e', type: 'list', props: { style } }]);
  });
}

test('nested HTML paste assigns a checkbox only to its own item', async ({ page }) => {
  const host = await mountFixture(page);
  const row = host.locator('[data-block-id="e"]');
  await row.click();
  const editor = row.locator('[contenteditable="true"]');
  await editor.evaluate((element) => {
    const data = new DataTransfer();
    data.setData(
      'text/html',
      '<ul><li>Plan<ol><li>Links<ul><li><input type="checkbox" checked>Verify</li></ul></li></ol></li></ul>',
    );
    element.dispatchEvent(
      new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
    );
  });
  await expect(host.getByRole('listitem', { name: 'list: Plan' })).toHaveAttribute(
    'aria-level',
    '1',
  );
  await expect(host.getByRole('listitem', { name: 'list: Links' })).toHaveAttribute(
    'aria-level',
    '2',
  );
  const todo = host.getByRole('listitem', { name: 'todo: Verify' });
  await expect(todo).toHaveAttribute('aria-level', '3');
  await expect(todo.getByRole('checkbox', { name: 'Verify' })).toBeChecked();
  // The empty paragraph turns into the first item in place; the rest are new.
  await expect
    .poll(() =>
      page.evaluate(() =>
        window.sent
          .filter((op) => op.op !== 'text')
          .map((op) =>
            op.op === 'retype' || op.op === 'insert' ? [op.op, op.type, op.props] : [op.op],
          ),
      ),
    )
    .toEqual([
      ['retype', 'list', { style: 'bullet' }],
      ['insert', 'list', { style: 'number', indent: 1 }],
      ['insert', 'todo', { checked: true, indent: 2 }],
    ]);
});

test('a work bundle and page views draw owner data only while the page is owner-only', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const bundle = host.locator('[data-block-id="bundle"]');
  await expect(bundle).toContainText('瀏覽器區塊編輯器');
  await expect(bundle).toContainText('瀏覽器編輯器：一個人寫、agent 同時改');
  const pages = host.locator('[data-block-id="pages"]');
  await expect(pages).toContainText('區塊資料模型');
  // An authored row's name is text, never markup.
  await expect(pages).toContainText('<img src=x onerror=alert(1)>');
  await expect(pages.locator('img')).toHaveCount(0);
  const live = host.locator('[data-block-id="live"]');
  await expect(live).toContainText('Colab 區塊');
  // A ticket opens through the page's link path.
  await bundle.getByRole('button', { name: '#6005' }).click();
  expect(await page.evaluate(() => window.opened)).toEqual([
    { href: 'https://github.com/tmt-ninja/tmt/issues/6005', newTab: true },
  ]);
  await expect(host.locator('[contenteditable="true"]')).toHaveCount(0);
  // The gate closes: owner data goes, authored rows stay.
  await page.evaluate(() => window.revokeOwner());
  await expect(bundle).not.toContainText('瀏覽器區塊編輯器');
  await expect(live).not.toContainText('Colab 區塊');
  await expect(pages).toContainText('區塊資料模型');
});

for (const theme of ['light', 'dark'] as const)
  test(`a page that stops taking edits draws what it holds and says where this tab's typing is, in view far down at 390 ${theme} (#6820)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 700 });
    await page.emulateMedia({ colorScheme: theme });
    await servePageRuntime(page);
    const host = await mountFixture(page, 'spec');
    const kept = page.getByText(blockWords.blockEdit.kept);
    // Nothing of this tab on its way: the page says nothing.
    await page.evaluate(() => window.stopEdits(true));
    await expect(host.locator('[data-block-id="order"]')).toBeVisible();
    await expect(kept).toHaveCount(0);
    await page.evaluate(() => window.stopEdits(false));
    // A block far down the page, typed in while the serve holds the commit.
    const block = host.locator('[data-block-id="order"]');
    await block.scrollIntoViewIfNeeded();
    await page.evaluate(() => window.holdServe(true));
    await block.getByText('#5980').click();
    await block.locator('[contenteditable="true"]').press(textEnd);
    await page.keyboard.type(' 保留');
    await expect.poll(() => page.evaluate(() => window.heldCommits())).toBeGreaterThan(0);
    // The page stops taking edits: the text on its way leaves the drawn page, and the line says
    // where it is, in view wherever the person has scrolled.
    await page.evaluate(() => window.stopEdits(true));
    await expect(block).not.toContainText('保留');
    await expect(kept).toBeInViewport();
    if (theme === 'dark')
      expect(await page.evaluate(() => getComputedStyle(document.body).backgroundColor)).not.toBe(
        'rgb(255, 255, 255)',
      );
    if (captureForReview)
      await page.screenshot({ path: capturePath(`structured-kept-toast-390-${theme}.png`) });
    // It takes edits again: the text lands and the line goes.
    await page.evaluate(() => {
      window.stopEdits(false);
      window.holdServe(false);
    });
    await expect(block).toContainText('保留');
    await expect(kept).toHaveCount(0);
  });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a chart block draws its data with written values at ${width} ${theme} (#6746)`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const host = await mountFixture(page, 'charts');
      const block = (id: string) => host.locator(`[data-block-id="${id}"]`);
      // Stacked bars: three series in each of seven columns, each named in the legend.
      const stacked = block('stacked').getByRole('group', { name: '每週 token 用量' });
      await expect(stacked.locator('rect.tmt-ui-chart-bar')).toHaveCount(21);
      await expect(stacked.locator('.tmt-ui-chart-legend-label')).toHaveText([
        'Codex',
        'Claude',
        'Agy',
      ]);
      // Every category is named under its column, at 390 too (seven short names fit).
      await expect(
        stacked.locator('text.tmt-ui-chart-tick').filter({ hasText: /^週/ }),
      ).toHaveCount(7);
      // Bars write their values where the column holds them.
      if (width === 1440)
        await expect(block('bar').locator('text.tmt-ui-chart-value')).toHaveText([
          '24',
          '31',
          '18',
          '36',
          '28',
        ]);
      // A meter always writes its percent, after the series' name.
      const meters = block('meter').getByRole('meter');
      await expect(meters).toHaveCount(3);
      await expect(meters.first()).toHaveAttribute('aria-valuetext', '55%');
      await expect(block('meter')).toContainText('剩 55%');
      // No chart block carries markup of its own: nothing in the page runs.
      expect(
        await page.evaluate(
          () => document.querySelectorAll('#structured-page-fixture script').length,
        ),
      ).toBe(0);
      if (theme === 'dark')
        expect(await page.evaluate(() => getComputedStyle(document.body).backgroundColor)).not.toBe(
          'rgb(255, 255, 255)',
        );
      await page.mouse.move(0, 0);
      await host.screenshot({
        path: capturePath(`structured-charts-${width}-${theme}.png`),
        animations: 'disabled',
      });
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a diagram block draws its flowchart in the page's theme, the source a disclosure away, at ${width} ${theme} (#6746)`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const host = await mountFixture(page, 'diagrams');
      const flow = host.locator('[data-block-id="flow"] .structured-diagram');
      // Shrunk to its column while its text stays at least 11px (Mermaid draws 16px); narrower than
      // that it keeps its size and scrolls sideways, a tab stop that says so. A phone always scrolls.
      await expect(flow.locator('.structured-diagram-drawing svg')).toBeVisible({
        timeout: 30_000,
      });
      const sizes = await flow.locator('.structured-diagram-drawing').evaluate((node) => ({
        column: node.clientWidth,
        natural: node.querySelector('svg')!.viewBox.baseVal.width,
      }));
      const scrolls = sizes.natural * (11 / 16) > sizes.column;
      if (width === 390) expect(scrolls, JSON.stringify(sizes)).toBe(true);
      const drawing = flow.getByRole('img', {
        name: scrolls ? '刪除頁面時發生什麼, scrolls sideways' : '刪除頁面時發生什麼',
        exact: true,
      });
      await expect(drawing.locator('svg')).toBeVisible({ timeout: 30_000 });
      if (!scrolls)
        expect(await drawing.evaluate((node) => node.querySelector('svg')!.clientWidth)).toBe(
          sizes.column,
        );
      if (scrolls) {
        await expect(drawing).toHaveAttribute('tabindex', '0');
        await drawing.focus();
        await page.keyboard.press('ArrowRight');
        await expect.poll(() => drawing.evaluate((node) => node.scrollLeft)).toBeGreaterThan(0);
        await drawing.evaluate((node) => (node.scrollLeft = 0));
      } else await expect(drawing).not.toHaveAttribute('tabindex');
      // Six nodes, one of them the decision, drawn as a diamond: its shape says so, not its colour.
      await expect(drawing.locator('g.node')).toHaveCount(6);
      await expect(drawing.locator('g.node polygon')).toHaveCount(1);
      await expect(drawing).toContainText('資料庫版本對嗎？');
      await expect(drawing).toContainText('是');
      // SVG text, never foreign HTML.
      await expect(drawing.locator('foreignObject')).toHaveCount(0);
      // The node's text reads against its fill in this theme.
      const colours = await drawing
        .locator('g.node')
        .first()
        .evaluate((node) => ({
          fill: getComputedStyle(node.querySelector('rect, polygon, path')!).fill,
          text: getComputedStyle(node.querySelector('text, tspan')!).fill,
        }));
      expect(colours.fill).not.toBe(colours.text);
      const source = flow.locator('details');
      await expect(source).not.toHaveAttribute('open', '');
      await source.locator('summary').click();
      await expect(source.locator('.structured-diagram-line')).toHaveCount(6);
      await expect(source.locator('.structured-diagram-line').nth(1)).toHaveText(
        '2  A[按下刪除] --> B{資料庫版本對嗎？}',
      );
      await source.locator('summary').click();
      // A source Mermaid cannot read says which line, and shows the source as it is.
      const broken = host.locator('[data-block-id="broken"]');
      await expect(broken.getByRole('alert')).toContainText('Line 3 cannot be read.', {
        timeout: 30_000,
      });
      // The caret under the line leads; Mermaid's list of expected tokens waits behind Details.
      await expect(broken.locator('.structured-diagram-message').first()).toHaveText(/\^$/);
      const details = broken.getByRole('alert').locator('details');
      await expect(details).not.toHaveAttribute('open', '');
      await expect(details.locator('summary')).toHaveText('Details');
      await expect(details).toContainText('Expecting');
      await expect(broken.locator('.structured-diagram-line')).toHaveCount(6);
      await expect(broken.locator('svg')).toHaveCount(0);
      // A kind the page does not draw, or a directive, is never drawn and says why.
      await expect(host.locator('[data-block-id="other"]').getByRole('status')).toHaveText(
        text.diagram.kind,
      );
      await expect(host.locator('[data-block-id="directive"]').getByRole('status')).toContainText(
        'remove the %%{…}%% directive',
      );
      await expect(host.locator('[data-block-id="directive"] svg')).toHaveCount(0);
      if (theme === 'dark')
        expect(await page.evaluate(() => getComputedStyle(document.body).backgroundColor)).not.toBe(
          'rgb(255, 255, 255)',
        );
      await host.locator('[data-block-id="flow"]').screenshot({
        path: capturePath(`structured-diagram-${width}-${theme}.png`),
        animations: 'disabled',
      });
      await host.locator('[data-block-id="broken"]').screenshot({
        path: capturePath(`structured-diagram-broken-${width}-${theme}.png`),
        animations: 'disabled',
      });
    });

/** What each kind past the flowchart draws from the fixture (DIAGRAM_KINDS in
 * structured-page-browser.tsx): its words, and the marks that are its own. */
const KIND_DRAWINGS = {
  sequence: {
    words: ['使用者', 'Colab', '按下刪除', '要求確認', '確認', '寫進 owner log'],
    marks: 'text.actor',
  },
  state: { words: ['草稿', '審查中', '已發布', '送出', '退回', '通過'], marks: 'g.node' },
  gantt: { words: ['發布計畫', '設計', '實作', '審查', '開發', '驗收'], marks: 'rect.task' },
  class: {
    words: ['Block', 'Chart', 'Diagram', '+id string', '+kind string', '延伸'],
    marks: 'g.node',
  },
} as const;

for (const [kind, drawn] of Object.entries(KIND_DRAWINGS))
  test(`a ${kind} diagram draws as SVG text in the page's theme, at 1440 and 390, light and dark (#6746)`, async ({
    page,
  }) => {
    const host = await mountFixture(page, 'diagrams');
    const block = host.locator(`[data-block-id="${kind}"]`);
    const figure = block.locator('.structured-diagram');
    await expect(figure).toHaveAttribute('data-kind', kind);
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        const svg = block.locator('.structured-diagram-drawing svg');
        await expect(figure).toHaveAttribute('data-state', 'drawn', { timeout: 30_000 });
        await expect(svg).toBeVisible();
        // Every word is drawn as SVG text, never foreign HTML, so the cleaner keeps it all.
        await expect(svg.locator('foreignObject')).toHaveCount(0);
        const words = await svg.evaluate((node) =>
          [...node.querySelectorAll('text')].map((text) => text.textContent ?? '').join('\n'),
        );
        for (const word of drawn.words) expect(words, word).toContain(word);
        expect(await svg.locator(drawn.marks).count()).toBeGreaterThan(0);
        // The text reads against the page in this theme.
        const colours = await svg.evaluate((node) => ({
          text: getComputedStyle(node.querySelector('text')!).fill,
          page: getComputedStyle(document.body).backgroundColor,
        }));
        expect(colours.text).not.toBe(colours.page);
        if (kind === 'state' || kind === 'class') {
          // Each transition or relation label sits on an opaque backing in the page's colour, as
          // large as its words, so no line runs through them.
          const labels = await svg.locator('g.edgeLabel').evaluateAll((groups) => {
            const probe = document.createElement('span');
            probe.style.color = 'var(--tmt-ui-surface-paper)';
            groups[0]!.closest('.structured-diagram')!.append(probe);
            const paper = getComputedStyle(probe).color;
            probe.remove();
            return groups
              .filter((group) => (group.textContent ?? '').trim() !== '')
              .map((group) => {
                const text = group.querySelector('text')!.getBoundingClientRect();
                const rect = group.querySelector('rect');
                const box = rect?.getBoundingClientRect();
                return {
                  words: group.textContent!.trim(),
                  opacity: rect ? getComputedStyle(rect).opacity : 'none',
                  paper: rect ? getComputedStyle(rect).fill === paper : false,
                  covers:
                    !!box &&
                    box.left <= text.left + 0.5 &&
                    box.right >= text.right - 0.5 &&
                    box.top <= text.top + 0.5 &&
                    box.bottom >= text.bottom - 0.5,
                };
              });
          });
          expect(labels.length, kind).toBeGreaterThan(0);
          for (const label of labels)
            expect(label, label.words).toMatchObject({ opacity: '1', paper: true, covers: true });
        }
        if (kind === 'sequence') {
          // The source's red grouping draws in the design system's sheet, not in red.
          const fill = await svg
            .locator('rect.rect')
            .first()
            .evaluate((node) => getComputedStyle(node).fill);
          expect(fill).not.toBe('rgb(255, 0, 0)');
        }
        if (kind === 'gantt') {
          // The page turns today's marker off, so a Gantt chart never changes with the date.
          await expect(svg.locator('.today')).toHaveCount(0);
          // Each date on the axis clears the next.
          const ticks = await svg.locator('g.tick text').evaluateAll((texts) =>
            texts
              .map((text) => text.getBoundingClientRect())
              .sort((a, b) => a.left - b.left)
              .map(({ left, right }) => [left, right]),
          );
          expect(ticks.length).toBeGreaterThan(5);
          for (let at = 1; at < ticks.length; at++)
            expect(ticks[at]![0]!, JSON.stringify(ticks)).toBeGreaterThan(ticks[at - 1]![1]!);
        }
        if (theme === 'dark')
          expect(
            await page.evaluate(() => getComputedStyle(document.body).backgroundColor),
          ).not.toBe('rgb(255, 255, 255)');
        await page.mouse.move(0, 0);
        await block.screenshot({
          path: capturePath(`structured-diagram-${kind}-${width}-${theme}.png`),
          animations: 'disabled',
        });
      }
  });

test('each kind at its bound draws, and the time it takes is logged (#6746)', async ({ page }) => {
  await mountFixture(page, 'diagrams');
  await expect(page.locator('[data-block-id="flow"] svg')).toBeVisible({ timeout: 30_000 });
  const timings = await page.evaluate(async () => {
    const draw = '/src/diagram-draw.ts';
    const admit = '/src/diagram-source.ts';
    const { drawDiagram } = (await import(draw)) as typeof import('../src/diagram-draw.js');
    const { admitDiagram, DIAGRAM_EDGES, DIAGRAM_LINES } = (await import(
      admit
    )) as typeof import('../src/diagram-source.js');
    // A fixed tangle of 100 names, so every kind lays out the same many crossings.
    let seed = 6746;
    const pick = () => (seed = (seed * 1103515245 + 12345) % 2 ** 31) % 100;
    const lines = (count: number, line: (at: number) => string) =>
      Array.from({ length: count }, (_, at) => line(at));
    const sources = {
      flowchart: ['flowchart TD', ...lines(DIAGRAM_EDGES, () => `  N${pick()} --> N${pick()}`)],
      sequence: [
        'sequenceDiagram',
        ...lines(DIAGRAM_LINES.sequence - 1, (at) => `  P${pick() % 8}->>P${pick() % 8}: m${at}`),
      ],
      state: [
        'stateDiagram-v2',
        ...lines(DIAGRAM_LINES.state - 1, () => `  S${pick()} --> S${pick()}`),
      ],
      gantt: [
        'gantt',
        '  dateFormat YYYY-MM-DD',
        '  section S',
        '  t0 :a0, 2026-01-01, 1d',
        ...lines(
          DIAGRAM_LINES.gantt - 4,
          (at) => `  t${at + 1} :a${at + 1}, after a${at}, ${1 + (pick() % 5)}d`,
        ),
      ],
      class: [
        'classDiagram',
        ...lines(DIAGRAM_LINES.class - 1, () => `  C${pick()} <|-- C${pick()}`),
      ],
    };
    const theme = { dark: false, variables: {}, fontFamily: 'sans-serif', font: '16px sans-serif' };
    const out: Record<string, { admitted: boolean; drawn: boolean; ms: number }> = {};
    for (const [kind, source] of Object.entries(sources)) {
      const admitted = admitDiagram(source.join('\n'));
      if (!admitted.ok) {
        out[kind] = { admitted: false, drawn: false, ms: 0 };
        continue;
      }
      const start = performance.now();
      const drawn = await drawDiagram(`cap-${kind}`, admitted.source, theme);
      out[kind] = {
        admitted: true,
        drawn: 'svg' in drawn,
        ms: Math.round(performance.now() - start),
      };
    }
    return out;
  });
  console.log(`diagram-cap-timing ${JSON.stringify(timings)}`);
  for (const [kind, timing] of Object.entries(timings))
    expect(timing, kind).toMatchObject({ admitted: true, drawn: true });
});

test('a hostile source of each kind draws as text: no link, menu or handler survives (#6746)', async ({
  page,
}) => {
  const requested: string[] = [];
  page.on('request', (request) => requested.push(request.url()));
  const dialogs: string[] = [];
  page.on('dialog', (dialog) => {
    dialogs.push(dialog.message());
    void dialog.dismiss();
  });
  await mountFixture(page, 'diagrams');
  await expect(page.locator('[data-block-id="flow"] svg')).toBeVisible({ timeout: 30_000 });
  const found = await page.evaluate(async () => {
    const draw = '/src/diagram-draw.ts';
    const admit = '/src/diagram-source.ts';
    const { drawDiagram } = (await import(draw)) as typeof import('../src/diagram-draw.js');
    const { admitDiagram } = (await import(admit)) as typeof import('../src/diagram-source.js');
    const sources = {
      sequence: [
        'sequenceDiagram',
        '  participant A as <img src=x onerror=alert(1)>',
        '  link A: Docs @ javascript:alert(2)',
        '  links A: {"Out": "https://example.com/l"}',
        '  rect rgb(255, 0, 0)',
        '    A->>A: <script>alert(3)</script>',
        '  end',
      ],
      state: [
        'stateDiagram-v2',
        '  [*] --> A',
        '  click A "https://example.com/c"',
        '  style A fill:url(https://example.com/s.png)',
      ],
      gantt: [
        'gantt',
        '  dateFormat YYYY-MM-DD',
        '  t :a1, 2026-01-01, 3d',
        '  click a1 href "javascript:alert(4)"',
        '  click a1 call alert(5)',
      ],
      class: [
        'classDiagram',
        '  class A',
        '  click A href "javascript:alert(6)"',
        '  link A "https://example.com/k"',
        '  callback A "alert"',
        '  style A fill:url(https://example.com/s.png)',
      ],
    };
    const theme = { dark: false, variables: {}, fontFamily: 'sans-serif', font: '16px sans-serif' };
    const host = document.createElement('div');
    document.body.append(host);
    const out: Record<string, unknown> = {};
    for (const [kind, source] of Object.entries(sources)) {
      const admitted = admitDiagram(source.join('\n'));
      if (!admitted.ok) {
        out[kind] = admitted.reason;
        continue;
      }
      const drawn = await drawDiagram(`hostile-${kind}`, admitted.source, theme);
      if (!('svg' in drawn)) {
        out[kind] = drawn.error.excerpt;
        continue;
      }
      host.innerHTML = drawn.svg;
      const all = [...host.querySelectorAll('*')];
      out[kind] = {
        links: host.querySelectorAll('a').length,
        hrefs: all.filter((el) => el.hasAttribute('href') || el.hasAttribute('xlink:href')).length,
        foreign: host.querySelectorAll('foreignObject, image, use, script, iframe, img').length,
        handlers: all.filter((el) => [...el.attributes].some((attr) => attr.name.startsWith('on')))
          .length,
        outsideUrls: all.filter((el) =>
          [...el.attributes].some((attr) => /url\(\s*['"]?(?!#)/i.test(attr.value)),
        ).length,
        example: host.innerHTML.includes('example.com'),
      };
      for (const node of host.querySelectorAll('g, text, rect'))
        (node as SVGElement).dispatchEvent(new MouseEvent('click', { bubbles: true }));
    }
    host.remove();
    return out;
  });
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => setTimeout(done, 300))),
  );
  const clean = { links: 0, hrefs: 0, foreign: 0, handlers: 0, outsideUrls: 0, example: false };
  expect(found).toEqual({ sequence: clean, state: clean, gantt: clean, class: clean });
  expect(dialogs).toEqual([]);
  expect(requested.filter((url) => url.includes('example.com'))).toEqual([]);
});

test('a hostile diagram source draws as text: nothing in it runs, links or loads (#6746)', async ({
  page,
}) => {
  const requested: string[] = [];
  page.on('request', (request) => requested.push(request.url()));
  const dialogs: string[] = [];
  page.on('dialog', (dialog) => {
    dialogs.push(dialog.message());
    void dialog.dismiss();
  });
  const host = await mountFixture(page, 'diagrams');
  const drawing = host.locator('[data-block-id="hostile"] .structured-diagram-drawing');
  await expect(drawing.locator('svg')).toBeVisible({ timeout: 30_000 });
  await expect(drawing.locator('g.node')).toHaveCount(3);
  const found = await drawing.evaluate((node) => ({
    links: node.querySelectorAll('a').length,
    hrefs: [...node.querySelectorAll('*')].filter(
      (el) => el.hasAttribute('href') || el.hasAttribute('xlink:href'),
    ).length,
    foreign: node.querySelectorAll('foreignObject, image, use, script, iframe, img').length,
    handlers: [...node.querySelectorAll('*')].filter((el) =>
      [...el.attributes].some((attr) => attr.name.startsWith('on')),
    ).length,
    outsideUrls: [...node.querySelectorAll('*')].filter((el) =>
      [...el.attributes].some((attr) => /url\(\s*['"]?(?!#)/i.test(attr.value)),
    ).length,
    styleText: [...node.querySelectorAll('style')].map((style) => style.textContent ?? '').join(''),
  }));
  expect(found).toMatchObject({ links: 0, hrefs: 0, foreign: 0, handlers: 0, outsideUrls: 0 });
  expect(found.styleText).not.toMatch(/example\.com|@import/);
  await drawing.locator('g.node').first().click();
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => setTimeout(done, 300))),
  );
  expect(dialogs).toEqual([]);
  expect(requested.filter((url) => url.includes('example.com'))).toEqual([]);
});

/** The fixture's flowchart (DELETE_FLOW in structured-page-browser.tsx), a line each. */
const DELETE_FLOW_LINES = [
  'flowchart LR',
  '  A[按下刪除] --> B{資料庫版本對嗎？}',
  '  B -->|是| C[寫進 owner log]',
  '  B -->|否| D[提示重新啟動 Colab]',
  '  C --> E[記下時間與誰]',
  '  E --> F[從列表移除]',
];

test("a diagram's source is edited in place: Enter is a line feed, and a fixed source draws (#6746)", async ({
  page,
}) => {
  const host = await mountFixture(page, 'diagrams');
  const blocks = host.locator('[data-block-id]');
  const count = await blocks.count();
  // The broken source: a click on its problem opens the source in the editor, the drawing's place
  // under it still saying what is wrong.
  const broken = host.locator('[data-block-id="broken"]');
  await expect(broken.getByRole('alert')).toBeVisible({ timeout: 30_000 });
  await broken.getByRole('alert').click();
  const editor = broken.locator('[contenteditable="true"]');
  await expect(editor).toBeFocused();
  await expect(editor).toHaveText(/B -->>\|是\|/);
  // The source typed again with line 3's arrow fixed and a new last edge: Enter adds a line, never
  // a block.
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('Backspace');
  await expect(editor).toHaveText('');
  const fixed = [...DELETE_FLOW_LINES, '  F --> G[完成]'];
  // Typed as a person types: an insert in the same frame as the clear is lost in any text block
  // (filed separately), never a keystroke.
  for (const [at, line] of fixed.entries()) {
    if (at) await page.keyboard.press('Enter');
    await page.keyboard.type(line);
  }
  await page.keyboard.press('Escape');
  await expect(blocks).toHaveCount(count);
  // The page holds the typed source, a line each.
  await expect(broken.locator('.structured-diagram-line')).toHaveText(
    fixed.map((line, at) => `${at + 1}${line}`),
  );
  const drawing = broken.locator('.structured-diagram-drawing svg');
  await expect(drawing).toBeVisible({ timeout: 30_000 });
  await expect(drawing.locator('g.node')).toHaveCount(7);
  await expect(broken.getByRole('alert')).toHaveCount(0);
  // Opening the source reads it, rather than editing it.
  await broken.locator('summary').click();
  await expect(broken.locator('[contenteditable="true"]')).toHaveCount(0);
  await expect(broken.locator('.structured-diagram-line')).toHaveCount(7);
  // Edited again on a wide screen, a drawing that still scrolls says how it would fit; read, or on
  // a phone, where every flowchart scrolls, it says nothing.
  const hint = broken.getByText(text.diagram.wide);
  await expect(hint).toHaveCount(0);
  await page.setViewportSize({ width: 1440, height: 900 });
  await broken.locator('.structured-diagram-drawing').click();
  await expect(broken.locator('[contenteditable="true"]')).toBeFocused();
  await expect(hint).toBeVisible();
  await broken.screenshot({ path: capturePath('structured-diagram-hint-1440.png') });
  await page.keyboard.press('Escape');
  await expect(hint).toHaveCount(0);
  await page.setViewportSize({ width: 390, height: 844 });
  await broken.locator('.structured-diagram-drawing').click();
  await expect(broken.locator('[contenteditable="true"]')).toBeFocused();
  await expect(broken.locator('.structured-diagram-drawing')).toHaveAttribute('tabindex', '0');
  await expect(hint).toHaveCount(0);
});

for (const { name, content, id } of [
  { name: 'code', content: 'keys', id: 'code' },
  { name: "a diagram's source", content: 'diagrams', id: 'broken' },
])
  test(`letters stay where they are typed in ${name} of several lines (#9284)`, async ({
    page,
  }) => {
    const host = await mountFixture(page, content);
    const block = host.locator(`[data-block-id="${id}"]`);
    if (id === 'broken') {
      await expect(block.getByRole('alert')).toBeVisible({ timeout: 30_000 });
      await block.getByRole('alert').click();
    } else await block.getByText('first line').click();
    const editor = block.locator('[contenteditable="true"]');
    await expect(editor).toBeFocused();
    const stored = () => page.evaluate((id) => window.serveText(id), id);
    await page.keyboard.press('ControlOrMeta+a');
    await page.keyboard.press('Backspace');
    await expect(editor).toHaveText('');
    // A rest in the middle of a line: what was typed is stored and the editor hears of it.
    for (const [at, line] of ['one', '', 'three', 'four'].entries()) {
      if (at) await page.keyboard.press('Enter');
      await page.keyboard.type(line);
    }
    await expect.poll(stored).toBe('one\n\nthree\nfour');
    await page.evaluate(() => window.settleEdits());
    await page.keyboard.type('+five');
    await expect.poll(stored).toBe('one\n\nthree\nfour+five');
    // Another person's letters above the line being typed take the caret along.
    await page.keyboard.press('ArrowUp');
    await page.keyboard.press('ArrowUp');
    await page.keyboard.type('tw');
    await expect.poll(stored).toBe('one\ntw\nthree\nfour+five');
    await page.evaluate(() => window.settleEdits());
    await page.evaluate((id) => window.agentReplace(id, 'one', 'zero one'), id);
    await expect(editor).toHaveText(/zero one/);
    await page.keyboard.type('o');
    await expect.poll(stored).toBe('zero one\ntwo\nthree\nfour+five');
  });

test('a paragraph with a line of its own splits and joins where the caret is (#9284)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'keys');
  const end = host.locator('[data-block-id="end"]');
  await end.getByText('The last words').click();
  await expect(end.locator('[contenteditable="true"]')).toBeFocused();
  const stored = (id: string) => page.evaluate((id) => window.serveText(id), id);
  const order = await page.evaluate(() => window.serveOrder());
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.type('one');
  await page.keyboard.press('Shift+Enter');
  await page.keyboard.type('two');
  await page.keyboard.press('Enter');
  await page.keyboard.type('three');
  await expect.poll(() => stored('end')).toBe('one\ntwo');
  await expect.poll(() => page.evaluate(() => window.serveOrder().length)).toBe(order.length + 1);
  const next = await page.evaluate(
    () => window.serveOrder()[window.serveOrder().indexOf('end') + 1]!,
  );
  await expect.poll(() => stored(next)).toBe('three');
  // Backspace at the start of the second line takes the line feed, not the block above.
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('Backspace');
  await page.keyboard.press('Shift+Enter');
  await page.keyboard.type('four');
  for (let at = 0; at < 4; at++) await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('Backspace');
  await expect.poll(() => stored(next)).toBe('four');
  expect(await stored('end')).toBe('one\ntwo');
  expect(await page.evaluate(() => window.serveOrder().length)).toBe(order.length + 1);
});

test('the caret stays where it was moved to while another person writes there (#9285)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'keys');
  const end = host.locator('[data-block-id="end"]');
  await end.getByText('The last words').click();
  const editor = end.locator('[contenteditable="true"]');
  const stored = () => page.evaluate(() => window.serveText('end'));
  const others = async (find: string, replacement: string) => {
    await page.evaluate(
      ([find, by]) => window.agentReplace('end', find!, by!),
      [find, replacement],
    );
    await expect(editor).toHaveText(new RegExp(replacement));
  };
  await page.keyboard.press(textEnd);
  await page.keyboard.type('123');
  await expect.poll(stored).toBe('The last words123');
  await page.evaluate(() => window.settleEdits());
  // By the arrows.
  for (let at = 0; at < 6; at++) await page.keyboard.press('ArrowLeft');
  await others('The', 'These');
  await page.keyboard.type('X');
  await expect.poll(stored).toBe('These last woXrds123');
  await page.evaluate(() => window.settleEdits());
  // By a click.
  await editor.click({ position: { x: 1, y: 8 } });
  await others('123', '45');
  await page.keyboard.type('Y');
  await expect.poll(stored).toBe('YThese last woXrds45');
  await page.evaluate(() => window.settleEdits());
  // By the keys for the text's end and start.
  await page.keyboard.press(textEnd);
  await others('last', 'final');
  await page.keyboard.type('Z');
  await expect.poll(stored).toBe('YThese final woXrds45Z');
  await page.evaluate(() => window.settleEdits());
  await page.keyboard.press(textStart);
  await others('45', '6');
  // And a syllable composed there.
  const ime = await page.context().newCDPSession(page);
  await ime.send('Input.imeSetComposition', { text: 'ㄓㄨ', selectionStart: 2, selectionEnd: 2 });
  await ime.send('Input.insertText', { text: '注' });
  await expect.poll(stored).toBe('注YThese final woXrds6Z');
});

test('the caret in a table cell stays where it was moved to while others write there (#9285)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'keys');
  const cell = host.locator('[data-cell-row="row2"][data-cell-column="a"]');
  await cell.click();
  const editor = host.locator('[data-block-id="table"] [contenteditable="true"]');
  await expect(editor).toHaveText('three');
  const stored = () => page.evaluate(() => window.serveRows('table')[1]!.cells!.a);
  await page.keyboard.press(textEnd);
  await page.keyboard.type('1');
  await expect.poll(stored).toBe('three1');
  await page.evaluate(() => window.settleEdits());
  for (let at = 0; at < 4; at++) await page.keyboard.press('ArrowLeft');
  await page.evaluate(() =>
    window.agentBatch([
      {
        op: 'table',
        id: 'table',
        action: 'set-cell',
        row: 'row2',
        column: 'a',
        text: 'So three1',
        base: 'three1',
        overlap: 'both',
      },
    ]),
  );
  await expect(editor).toHaveText('So three1');
  await page.keyboard.type('X');
  await expect.poll(stored).toBe('So thXree1');
});

/** Paragraphs after the page's last block, so it is as long as a long page is. */
const addParagraphs = (page: Page, prefix: string, count: number, after = 'class') =>
  page.evaluate(
    ({ prefix, count, after }) =>
      window.agentBatch(
        Array.from({ length: count }, (_, at) => ({
          op: 'insert' as const,
          id: `${prefix}${at}`,
          type: 'paragraph' as const,
          parent: 'root',
          after: at ? `${prefix}${at - 1}` : after,
          text: `Paragraph ${at}`,
        })),
      ),
    { prefix, count, after },
  );
const setDiagram = (page: Page, id: string, source: string) =>
  page.evaluate(
    ({ id, source }) =>
      window.agentBatch([
        { op: 'text', id, set: source, base: window.serveText(id) ?? '', overlap: 'both' },
      ]),
    { id, source },
  );
const chain = (length: number) =>
  ['flowchart TD', ...Array.from({ length }, (_, at) => `  N${at} --> N${at + 1}`)].join('\n');
const allDrawn = (page: Page) =>
  expect(
    page.locator('.structured-diagram[data-state="drawing"], .structured-diagram[aria-busy]'),
  ).toHaveCount(0, { timeout: 30_000 });

test('a diagram is drawn outside the page, which computes no more style when it is long (#9083)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'diagrams');
  await allDrawn(page);
  const cdp = await page.context().newCDPSession(page);
  /** The elements whose style the browser computed while the flowchart was drawn again. */
  const computed = async (length: number) => {
    const ended = new Promise<{ stream?: string }>((resolve) =>
      cdp.once('Tracing.tracingComplete', resolve),
    );
    await cdp.send('Tracing.start', {
      transferMode: 'ReturnAsStream',
      traceConfig: { includedCategories: ['devtools.timeline'] },
    });
    await setDiagram(page, 'flow', chain(length));
    await expect(host.locator('[data-block-id="flow"] svg g.node')).toHaveCount(length + 1, {
      timeout: 30_000,
    });
    await allDrawn(page);
    await cdp.send('Tracing.end');
    const handle = (await ended).stream!;
    let trace = '';
    for (;;) {
      const part = await cdp.send('IO.read', { handle, size: 1 << 20 });
      trace += part.base64Encoded ? Buffer.from(part.data, 'base64').toString() : part.data;
      if (part.eof) break;
    }
    await cdp.send('IO.close', { handle });
    const updates = (
      JSON.parse(trace) as { traceEvents: { name: string; args: { elementCount?: number } }[] }
    ).traceEvents.filter((event) => event.name === 'UpdateLayoutTree');
    expect(updates.length).toBeGreaterThan(0);
    return updates.reduce((sum, event) => sum + (event.args.elementCount ?? 0), 0);
  };
  await computed(11);
  // What a drawing puts beside the page: the frame of its own document, and nothing it measures.
  await page.evaluate(() => {
    const beside: string[] = [];
    Object.assign(globalThis, { besidePage: beside });
    new MutationObserver((records) => {
      for (const { addedNodes } of records)
        for (const node of addedNodes) beside.push(node.nodeName);
    }).observe(document.body, { childList: true });
  });
  const short = await computed(12);
  expect(await page.evaluate(() => (globalThis as { besidePage?: string[] }).besidePage)).toEqual([
    'IFRAME',
  ]);
  const elements = () => page.evaluate(() => document.querySelectorAll('*').length);
  const before = await elements();
  await addParagraphs(page, 'more', 400);
  await expect(host.locator('[data-block-id="more399"]')).toBeAttached();
  const added = (await elements()) - before;
  await computed(11);
  const long = await computed(12);
  console.log(`diagram-style-count ${JSON.stringify({ short, long, added })}`);
  // One computing of the whole page is already more than this.
  expect(long - short).toBeLessThan(added / 2);
});

test('what waits to be drawn is drawn nearest to the screen first (#9083)', async ({ page }) => {
  await mountFixture(page, 'diagrams');
  await allDrawn(page);
  const order = await page.evaluate(async () => {
    const draw = '/src/diagram-draw.ts';
    const { drawDiagram } = (await import(draw)) as typeof import('../src/diagram-draw.js');
    const theme = { dark: false, variables: {}, fontFamily: 'sans-serif', font: '16px sans-serif' };
    const order: string[] = [];
    await Promise.all(
      Object.entries({ gone: Infinity, far: 5000, seen: 0, near: 200 }).map(([name, away]) =>
        drawDiagram(`order-${name}`, 'flowchart TD\n  A --> B', theme, () => away).then(() =>
          order.push(name),
        ),
      ),
    );
    return order;
  });
  expect(order).toEqual(['seen', 'near', 'far', 'gone']);
});

// Chromium can hold a scroll place by itself and other browsers cannot, so both are tried.
for (const anchoring of ['auto', 'none'])
  test(`a diagram that grows above the reading place moves nothing there, overflow-anchor ${anchoring} (#9083)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    const host = await mountFixture(page, 'diagrams');
    await allDrawn(page);
    await addParagraphs(page, 'more', 80);
    await page.addStyleTag({ content: `* { overflow-anchor: ${anchoring} !important; }` });
    const flow = host.locator('[data-block-id="flow"] .structured-diagram');
    const height = () => flow.evaluate((node) => node.getBoundingClientRect().height);
    const topOf = (id: string) =>
      host.locator(`[data-block-id="${id}"]`).evaluate((node) => node.getBoundingClientRect().top);
    const redraw = async (length: number) => {
      const was = await height();
      await setDiagram(page, 'flow', chain(length));
      await expect(flow.locator('svg g.node')).toHaveCount(length + 1, { timeout: 30_000 });
      await allDrawn(page);
      expect(Math.abs((await height()) - was)).toBeGreaterThan(200);
    };
    // Somebody reads far below it.
    await host.locator('[data-block-id="more30"]').evaluate((node) => node.scrollIntoView());
    const read = await topOf('more30');
    await redraw(14);
    expect(Math.abs((await topOf('more30')) - read)).toBeLessThan(1);
    await redraw(4);
    expect(Math.abs((await topOf('more30')) - read)).toBeLessThan(1);
    // Somebody came by a link to a block right under it, which the short page could not bring up to
    // its line; the diagram is on the screen.
    await page.evaluate(() => window.scrollTo(0, 60));
    await page.evaluate(async () => {
      const path = '/src/reading-place.ts';
      const { landOn } = (await import(path)) as typeof import('../src/reading-place.js');
      landOn(document.querySelector<HTMLElement>('[data-block-id="broken"]')!);
    });
    const landed = await topOf('broken');
    await redraw(14);
    expect(Math.abs((await topOf('broken')) - landed)).toBeLessThan(1);
    // Once they move on, a diagram they look at grows downward.
    await page.keyboard.press('Shift');
    await page.evaluate(() => window.scrollTo(0, 0));
    const top = await topOf('flow');
    await redraw(4);
    expect(Math.abs((await topOf('flow')) - top)).toBeLessThan(1);
  });

test('a page shown again keeps the room of the diagrams this session has drawn (#9083)', async ({
  page,
}) => {
  const host = await mountFixture(page, 'diagrams');
  await allDrawn(page);
  const heights = () =>
    host
      .locator('.structured-diagram')
      .evaluateAll((nodes) => nodes.map((node) => Math.round(node.getBoundingClientRect().height)));
  const drawn = await heights();
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    document.getElementById('structured-page-fixture')?.remove();
    // The first look at the new page's blocks, before any is drawn.
    const seen = new Promise<unknown>((resolve) => {
      new MutationObserver((_, observer) => {
        const nodes = [...document.querySelectorAll('.structured-diagram')];
        if (!nodes.length) return;
        observer.disconnect();
        resolve({
          busy: nodes.filter((node) => node.getAttribute('data-state') === 'drawing').length,
          heights: nodes.map((node) => Math.round(node.getBoundingClientRect().height)),
        });
      }).observe(document.body, { childList: true, subtree: true });
    });
    Object.assign(globalThis, { diagramRoom: seen });
    (await import(path)).mount('diagrams');
  });
  const room = await page.evaluate(
    () =>
      (globalThis as { diagramRoom?: Promise<{ busy: number; heights: number[] }> }).diagramRoom!,
  );
  expect(room.busy).toBeGreaterThan(4);
  // `broken` never drew: it says why once Mermaid has read it.
  const known = (list: number[]) => list.filter((_, at) => at !== 1);
  expect(known(room.heights)).toEqual(known(drawn));
  await allDrawn(page);
  expect(await heights()).toEqual(drawn);
});

test('a refused diagram shows its reason without loading Mermaid (#7025)', async ({ page }) => {
  const drawer = /diagram-draw|mermaid|dompurify/;
  const loaded: string[] = [];
  page.on('request', (request) => {
    if (drawer.test(request.url())) loaded.push(request.url());
  });
  const host = await mountFixture(page, 'unsupported-diagram');
  const diagram = host.locator('[data-block-id="other"]');
  await expect(diagram.getByRole('status')).toHaveText(text.diagram.kind);
  await expect(diagram.locator('.structured-diagram')).toHaveAttribute('data-state', 'refused');
  await expect(diagram.locator('svg')).toHaveCount(0);
  expect(loaded).toEqual([]);
});

test('a page without a diagram never loads the diagram drawer (#6746)', async ({ page }) => {
  const loaded: string[] = [];
  page.on('request', (request) => {
    if (/diagram-draw|mermaid|dompurify/.test(request.url())) loaded.push(request.url());
  });
  const host = await mountFixture(page, 'charts');
  await expect(host.locator('[data-block-id="meter"]')).toContainText('剩 55%');
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => setTimeout(done, 500))),
  );
  expect(loaded).toEqual([]);
  // A page with one loads it.
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    document.getElementById('structured-page-fixture')?.remove();
    (await import(path)).mount('diagrams');
  });
  await expect(page.locator('[data-block-id="flow"] svg')).toBeVisible({ timeout: 30_000 });
  expect(loaded.some((url) => url.includes('diagram-draw'))).toBe(true);
});

test('a plain mockup opens in the slim shell and still forwards its links and anchors (#8064)', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.goto(fixturePage);
  // What the frame sends the page: the parent's link bar and scroll take it from here.
  await page.evaluate(() => {
    (window as unknown as { frameSent: unknown[] }).frameSent = [];
    addEventListener('message', (event) => {
      const type = (event.data as { type?: string } | null)?.type;
      if (type === 'colab.render.link' || type === 'colab.render.anchor')
        (window as unknown as { frameSent: unknown[] }).frameSent.push(event.data);
    });
  });
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', {
      mockup: {
        preset: '390',
        markup:
          '<main><a href="https://outside.example/a">Outside</a><div style="height:900px"></div><h2 id="end">End</h2><a href="#end">To the end</a></main>',
      },
    });
  });
  const mock = page.locator('#structured-page-fixture [data-block-id="mock"]');
  await mock.first().scrollIntoViewIfNeeded();
  const frame = mock.locator('iframe');
  await expect(frame).toHaveAttribute('src', /\/mockup-renderer\.html$/);
  const inner = mock.frameLocator('iframe');
  const sent = () =>
    page.evaluate(() => (window as unknown as { frameSent: { type: string }[] }).frameSent);
  await inner.getByRole('link', { name: 'Outside', exact: true }).click();
  await expect.poll(sent).toContainEqual(
    expect.objectContaining({
      type: 'colab.render.link',
      href: 'https://outside.example/a',
      newTab: false,
    }),
  );
  await inner.getByRole('link', { name: 'To the end', exact: true }).click();
  await expect
    .poll(async () => (await sent()).find((m) => m.type === 'colab.render.anchor'))
    .toEqual(expect.objectContaining({ top: expect.any(Number) }));
  const top = (await sent()).find((m) => m.type === 'colab.render.anchor') as unknown as {
    top: number;
  };
  expect(top.top).toBeGreaterThan(800);
  // The frame stayed on its own document: no link navigated it.
  await expect(inner.getByRole('heading', { name: 'End', exact: true })).toBeAttached();
});

test('a mockup renders only in an opaque sandboxed frame, never in the page', async ({ page }) => {
  await servePageRuntime(page);
  const host = await mountFixture(page, 'spec');
  const mock = host.locator('[data-block-id="mock"]');
  // A mockup starts once it is near the view (the start queue, gui-smooth).
  await mock.first().scrollIntoViewIfNeeded();
  const frame = mock.locator('iframe');
  await expect(frame).toHaveCount(1);
  // The frame is the renderer's: sandboxed without same-origin, so the markup has no parent access.
  const sandbox = await frame.getAttribute('sandbox');
  expect(sandbox).toContain('allow-scripts');
  expect(sandbox).not.toContain('allow-same-origin');
  await expect(
    mock.frameLocator('iframe').getByRole('heading', { name: '手機上的區塊選單' }),
  ).toBeVisible();
  await expect(mock.getByRole('status')).toHaveCount(0);
  // The markup never reaches the parent's DOM.
  await expect(host.getByRole('heading', { name: '手機上的區塊選單' })).toHaveCount(0);
  expect(
    await page.evaluate(() => document.querySelectorAll('#structured-page-fixture script').length),
  ).toBe(0);
  // The frame takes its page's height, not the viewport's.
  await expect.poll(async () => (await frame.boundingBox())!.height).toBeGreaterThan(40);
  expect((await frame.boundingBox())!.height).toBeLessThan(400);
  await expect(host.locator('[contenteditable="true"]')).toHaveCount(0);
  // The stage's theme control paints the frame: Light and Dark are the stage's; the pressed one
  // pressed again follows the app (#7244).
  const html = mock.frameLocator('iframe').locator('html');
  await expect(html).toHaveAttribute('data-theme', 'light');
  const themes = mock.getByRole('group', { name: 'Theme' });
  // The same frame takes the new theme: it is not drawn again.
  await frame.evaluate((node) => (node.dataset.probe = 'first'));
  await themes.getByRole('button', { name: 'Dark' }).click();
  await expect(html).toHaveAttribute('data-theme', 'dark');
  await expect(html).toHaveAttribute('data-colab-scheme', 'dark');
  await expect(mock.locator('iframe[data-probe="first"]')).toHaveCount(1);
  await themes.getByRole('button', { name: 'Light' }).click();
  await expect(html).toHaveAttribute('data-theme', 'light');
  await page.emulateMedia({ colorScheme: 'dark' });
  await expect(html).toHaveAttribute('data-theme', 'light');
  await themes.getByRole('button', { name: 'Light' }).click();
  await expect(themes.getByRole('button', { name: 'Light' })).toHaveAttribute(
    'aria-pressed',
    'false',
  );
  await expect(html).toHaveAttribute('data-theme', 'dark');
  // The frame fills its stage: the page inside draws to the stage's edges.
  const sheet = await mock.locator('.tmt-block-mockup-stage').boundingBox();
  const inner = await frame.boundingBox();
  expect(inner!.x).toBeCloseTo(sheet!.x, 0);
  expect(inner!.width).toBeCloseTo(sheet!.width, 0);
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a mockup is a card in line with the text, its toolbar always showing, and opens full screen at ${width} ${theme} (#7244)`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await servePageRuntime(page);
      const host = await mountFixture(page, 'spec');
      const mock = host.locator('[data-block-id="mock"]');
      // A mockup starts once it is near the view (the start queue, gui-smooth).
      await mock.first().scrollIntoViewIfNeeded();
      const heading = (frame: import('@playwright/test').Locator) =>
        frame.frameLocator('iframe').getByRole('heading', { name: '手機上的區塊選單' });
      await expect(heading(mock)).toBeVisible();
      // The card's edges are the text column's, at any stage width.
      const edges = async (locator: import('@playwright/test').Locator) => {
        const box = (await locator.boundingBox())!;
        return [Math.round(box.x), Math.round(box.x + box.width)];
      };
      const paragraph = host.locator('.tmt-block-doc-body > .tmt-block[data-kind="text"]').first();
      const column = await edges(paragraph);
      // The card fills the block's content box, as the text does its own (8px block padding).
      const card = mock.locator('.tmt-block-mockup');
      const inset = (box: number[]) => [box[0]! + 8, box[1]! - 8];
      expect(await edges(mock)).toEqual(column);
      expect(await edges(card)).toEqual(inset(column));
      // The toolbar shows without asking; the keyboard reaches it before the stage's frame, with
      // the design system's focus ring.
      const toolbar = mock.getByRole('toolbar', { name: 'Mockup settings' });
      await expect(toolbar).toBeVisible();
      const open = toolbar.getByRole('button', { name: 'Full screen' });
      await expect(open).toBeVisible();
      await mock.locator('.tmt-block-mockup-well').evaluate((node) => {
        const stop = document.createElement('button');
        stop.dataset.probe = '';
        node.closest('[data-block-id]')!.before(stop);
        stop.focus();
      });
      await page.keyboard.press('Tab');
      const auto = toolbar.getByRole('button', { name: 'Auto' });
      await expect(auto).toBeFocused();
      expect(
        await auto.evaluate((node) => {
          const style = getComputedStyle(node);
          const ring = getComputedStyle(document.documentElement).getPropertyValue(
            '--tmt-ui-focus-width',
          );
          return [style.outlineStyle, style.outlineWidth === ring.trim()];
        }),
      ).toEqual(['solid', true]);
      await page.locator('[data-probe]').evaluate((node) => node.remove());
      // A sandboxed frame paints only in an element capture in view, once it has its height.
      const shot = async (name: string, of = mock) => {
        await expect
          .poll(() =>
            of
              .locator('iframe')
              .last()
              .evaluate((node) => (node as HTMLElement).offsetHeight),
          )
          .toBeGreaterThan(40);
        await of.scrollIntoViewIfNeeded();
        await page.mouse.move(0, 0);
        await of.screenshot({
          path: capturePath(`structured-mockup-${name}-${width}-${theme}.png`),
        });
      };
      await shot('read');
      // 1440 scales to the column and keeps to it; its viewport is the scaled stage exactly.
      await toolbar.getByRole('button', { name: '1440' }).click();
      expect(await edges(card)).toEqual(inset(column));
      await expect
        .poll(() =>
          mock.locator('.tmt-block-mockup-viewport').evaluate((viewport) => {
            const frame = viewport.querySelector('iframe')!;
            const scale = viewport.getBoundingClientRect().width / 1440;
            return Math.abs(viewport.getBoundingClientRect().height - frame.offsetHeight * scale);
          }),
        )
        .toBeLessThan(1);
      if (width === 1440) {
        // On a stage wider than the prose measure (the layout fixture's 1100px), the text keeps
        // its measure and the card keeps to it.
        await host.evaluate((node) => (node.style.maxWidth = '1100px'));
        await expect.poll(() => paragraph.evaluate((node) => node.clientWidth)).toBe(720);
        expect(await edges(card)).toEqual(inset(await edges(paragraph)));
        await host.evaluate((node) => (node.style.maxWidth = '720px'));
      }
      await shot('1440');
      await open.click();
      const view = page.getByRole('dialog', { name: 'tmt-gui mockup at full size' });
      await expect(heading(view)).toBeVisible();
      // Measured once the dialog has finished opening (it scales in).
      await expect
        .poll(async () =>
          Math.round((await view.locator('.tmt-block-mockup-stage').boundingBox())!.width),
        )
        .toBe(1440);
      // The stage is as tall as the frame it draws (a size container clips the rest away).
      await expect
        .poll(() =>
          view.locator('.tmt-block-mockup-stage').evaluate((node) => {
            const frame = node.querySelector('iframe')!;
            return frame.offsetHeight > 40 && node.clientHeight === frame.offsetHeight;
          }),
        )
        .toBe(true);
      // Its frame is sandboxed as the block's is: scripts, never the parent's origin.
      const sandbox = await view.locator('iframe').getAttribute('sandbox');
      expect(sandbox).toBe(
        await mock.locator('.tmt-block-mockup-viewport iframe').getAttribute('sandbox'),
      );
      expect(sandbox).not.toContain('allow-same-origin');
      await expect(view.getByRole('button', { name: 'Close full screen' })).toBeFocused();
      await shot('full', view);
      await page.keyboard.press('Escape');
      await expect(view).toHaveCount(0);
      await expect(open).toBeFocused();
      // Closing removes the full-screen frame: the block's is the page's only one.
      await expect(page.locator('iframe')).toHaveCount(1);
      await expect(mock.locator('iframe')).toHaveCount(1);
      await expect(heading(mock)).toBeVisible();
    });

/** The height inside a mockup's frame and of the stage that holds it. */
async function mockupHeights(mock: import('@playwright/test').Locator) {
  return mock.locator('.tmt-block-mockup-viewport').evaluate((viewport) => ({
    viewport: Math.round(viewport.getBoundingClientRect().height),
    frame: viewport.querySelector('iframe')!.offsetHeight,
  }));
}

test('a stored mockup with no preset draws Auto: its markup at its natural size, centred, and no taller than it is (#7244)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await servePageRuntime(page);
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', {
      // A legacy height the page no longer reads; a card, a full-width root and a flex row whose
      // children have no width of their own.
      mockup: {
        height: 900,
        markup:
          '<style>body{margin:0}</style><div id="card" style="width:240px;height:60px">Card</div><div id="full" style="width:100%;height:20px">Full</div><div id="row" style="display:flex;gap:8px"><div style="flex:1;height:20px;background:#888"></div><div style="flex:1;height:20px;background:#888"></div></div>',
      },
    });
  });
  const mock = page.locator('[data-block-id="mock"]');
  // A mockup starts once it is near the view (the start queue, gui-smooth).
  await mock.first().scrollIntoViewIfNeeded();
  const frame = mock.frameLocator('iframe');
  await expect(frame.locator('#card')).toBeVisible();
  await expect(mock.getByRole('button', { name: 'Auto' })).toHaveAttribute('aria-pressed', 'true');
  await expect(frame.locator('html')).toHaveAttribute('data-colab-mockup-fit', '');
  // The frame marks the flex row, whose children have no width of their own, to take the whole
  // width; the card keeps its own.
  await expect(frame.locator('#row')).toHaveAttribute('data-colab-fill', '');
  await expect(frame.locator('#card')).not.toHaveAttribute('data-colab-fill');
  const laid = await frame.locator('body').evaluate((body) => {
    const width = body.getBoundingClientRect().width;
    const rect = (id: string) => body.querySelector(`#${id}`)!.getBoundingClientRect();
    return {
      card: [Math.round(rect('card').left), Math.round(width - rect('card').right)],
      full: Math.round(rect('full').width) === Math.round(width),
      row: Math.round(rect('row').width) === Math.round(width),
    };
  });
  expect(Math.abs(laid.card[0]! - laid.card[1]!)).toBeLessThanOrEqual(1);
  expect(laid.full).toBe(true);
  expect(laid.row).toBe(true);
  // As tall as the markup (60 + 20 + 20), not the stored 900.
  await expect.poll(() => mockupHeights(mock)).toEqual({ viewport: 100, frame: 100 });
});

for (const [name, markup, widths] of [
  [
    'a root',
    '<div id="wide" style="width:700px;height:80px;background:#888">Wide</div>',
    { wide: 700 },
  ],
  // A size container hides its content's width from a min-content measure (board 50164c36).
  [
    'a design-system stage',
    '<div id="wide" data-tmt-ds-scope style="height:80px;display:flex;gap:28px">' +
      '<div id="side" style="width:240px;background:#888">Side</div>' +
      '<div id="main" style="width:432px;background:#888">Main</div></div>',
    { wide: 700, side: 240, main: 432 },
  ],
] as const)
  test(`Auto scales ${name} wider than the column down to fit, whole, at 390 (#7244)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await servePageRuntime(page);
    await page.goto(fixturePage);
    await page.evaluate(async (markup) => {
      const path = '/test/structured-page-browser.tsx';
      (await import(path)).mount('spec', {
        mockup: { markup: `<style>body{margin:0}</style>${markup}` },
      });
    }, markup);
    const mock = page.locator('[data-block-id="mock"]');
    // A mockup starts once it is near the view (the start queue, gui-smooth).
    await mock.first().scrollIntoViewIfNeeded();
    const frame = mock.frameLocator('iframe');
    await expect(frame.locator('#wide')).toBeVisible();
    // The stage lays the page out at its 700px and scales it to the well, aspect kept.
    await expect(mock.getByLabel(/^Scaled \d+%$/)).toBeVisible();
    const fit = await mock.locator('.tmt-block-mockup-well').evaluate((well) => {
      const inner = well.getBoundingClientRect().width - 32;
      const drawn = well.querySelector('iframe')!.getBoundingClientRect();
      return { inner, width: drawn.width, height: drawn.height };
    });
    expect(fit.width).toBeCloseTo(fit.inner, 0);
    expect(fit.height).toBeCloseTo((80 * fit.inner) / 700, 0);
    // Inside the frame every part keeps its own width, and the whole root lies within the page:
    // nothing is squeezed or clipped.
    for (const [id, width] of Object.entries(widths))
      expect(
        await frame.locator(`#${id}`).evaluate((node) => (node as HTMLElement).offsetWidth),
      ).toBe(width);
    expect(
      await frame.locator('#wide').evaluate((node) => {
        const rect = node.getBoundingClientRect();
        return rect.left >= 0 && rect.right <= document.documentElement.clientWidth;
      }),
    ).toBe(true);
  });

test('markup that paints its own colours draws once, with the themes off (#7244)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await servePageRuntime(page);
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', {
      mockup: {
        theme: 'both',
        markup: '<main style="background:#fff;color:#222;padding:16px"><h2>Own colours</h2></main>',
        // The page's own words, the toolbar's name and the reason included.
        toolbarLabels: 'Fit,Day,Night,Pair,Expand,Collapse,Preview settings,Colours are fixed here',
      },
    });
  });
  const mock = page.locator('[data-block-id="mock"]');
  // A mockup starts once it is near the view (the start queue, gui-smooth).
  await mock.first().scrollIntoViewIfNeeded();
  await expect(
    mock.frameLocator('iframe').getByRole('heading', { name: 'Own colours' }),
  ).toBeVisible();
  // A stored Both would only draw the same light page twice under a Dark caption.
  await expect(mock.locator('iframe')).toHaveCount(1);
  await expect(mock.locator('figcaption')).toHaveCount(0);
  await expect(mock.getByRole('toolbar', { name: 'Preview settings' })).toBeVisible();
  const themes = mock.getByRole('group', { name: 'Theme' });
  await expect(themes).toHaveAttribute('title', 'Colours are fixed here');
  // Off, yet reachable: the keyboard lands on each, and its description gives the reason.
  for (const name of ['Day', 'Night', 'Pair']) {
    const button = themes.getByRole('button', { name });
    await expect(button).toBeDisabled();
    await expect(button).toHaveAccessibleDescription('Colours are fixed here');
    await button.focus();
    await expect(button).toBeFocused();
  }
  // A pointer click on a disabled control: Playwright would wait for it to enable.
  await themes.getByRole('button', { name: 'Night' }).dispatchEvent('click');
  await expect(mock.locator('iframe')).toHaveCount(1);
  await expect(themes.getByRole('button', { name: 'Night' })).toHaveAttribute(
    'aria-pressed',
    'false',
  );
});

test('an open fixed dialog draws whole, at its own height (#7244)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await servePageRuntime(page);
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    const lines = Array.from({ length: 10 }, (_, index) => `<p>Dialog line ${index + 1}</p>`);
    (await import(path)).mount('spec', {
      mockup: {
        preset: '390',
        markup: `<p>Behind the dialog.</p><dialog class="tmt-ui-dialog" open><div style="padding:16px">${lines.join('')}</div></dialog>`,
      },
    });
  });
  const mock = page.locator('[data-block-id="mock"]');
  // A mockup starts once it is near the view (the start queue, gui-smooth).
  await mock.first().scrollIntoViewIfNeeded();
  const frame = mock.frameLocator('iframe');
  await expect(frame.getByText('Dialog line 1', { exact: true })).toBeVisible();
  expect(
    await frame.locator('dialog').evaluate((dialog) => getComputedStyle(dialog).position),
  ).toBe('fixed');
  // The page behind is one line, yet the frame grows to the dialog: every line shows, inside the
  // dialog and inside the frame, and the dialog scrolls nothing away.
  await expect
    .poll(() =>
      frame.locator('dialog').evaluate((dialog) => {
        const rect = dialog.getBoundingClientRect();
        const last = dialog.querySelector('p:last-child')!.getBoundingClientRect();
        return (
          rect.top >= 0 &&
          rect.bottom <= innerHeight + 0.5 &&
          last.bottom <= rect.bottom + 0.5 &&
          dialog.scrollHeight <= dialog.clientHeight + 1 &&
          innerHeight >= 300
        );
      }),
    )
    .toBe(true);
});

test('Auto keeps a page sized by the viewport at scale 1 (#7244)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await servePageRuntime(page);
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', {
      mockup: {
        // Body margins on top of a viewport-wide header: adding them to the fit width would widen
        // the stage by them on every report.
        markup:
          '<style>body{margin:8px 12px}</style><header id="bar" style="width:100vw;height:40px;background:#888">Header</header>',
      },
    });
  });
  const mock = page.locator('[data-block-id="mock"]');
  // A mockup starts once it is near the view (the start queue, gui-smooth).
  await mock.first().scrollIntoViewIfNeeded();
  await expect(mock.frameLocator('iframe').locator('#bar')).toBeVisible();
  // The first report carries the fit width with the height: once the frame is the header's height
  // (plus the body's margins), its width has been applied too.
  await expect
    .poll(() => mock.locator('iframe').evaluate((frame) => frame.getBoundingClientRect().height))
    .toBeGreaterThanOrEqual(40);
  await expect(mock.getByLabel(/^Scaled \d+%$/)).toHaveCount(0);
  // The stage is the column's width, unscaled: no width was added on top of the viewport's.
  const fit = await mock.locator('.tmt-block-mockup-well').evaluate((well) => ({
    inner: well.getBoundingClientRect().width - 32,
    frame: well.querySelector('iframe')!.offsetWidth,
  }));
  expect(fit.frame).toBeCloseTo(fit.inner, 0);
});

test('a design-system stage with no height draws its content, and the frame names it (#7244)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await servePageRuntime(page);
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', {
      mockup: {
        preset: '390',
        markup:
          '<div id="stage" data-tmt-ds-scope style="width:320px"><p id="inside">Inside the stage</p><tmt-ui-button>Save</tmt-ui-button></div>',
      },
    });
  });
  const mock = page.locator('[data-block-id="mock"]');
  // A mockup starts once it is near the view (the start queue, gui-smooth).
  await mock.first().scrollIntoViewIfNeeded();
  const frame = mock.frameLocator('iframe');
  await expect(frame.getByRole('button', { name: 'Save' })).toBeVisible();
  await expect(frame.locator('#stage')).toHaveAttribute('data-colab-scope-fallback', '');
  const stage = await frame.locator('#stage').evaluate((node) => ({
    height: Math.round(node.getBoundingClientRect().height),
    content: Math.round(node.scrollHeight),
  }));
  expect(stage.height).toBeGreaterThan(40);
  expect(stage.height).toBe(stage.content);
  await expect(frame.getByRole('status', { name: 'Design system check' })).toContainText(
    '<div>: A data-tmt-ds-scope stage has no height of its own, so it draws nothing.',
  );
});

test('an outline badge reads in a light stage and in a dark one (#7244)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await servePageRuntime(page);
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    const stage = (theme: string) =>
      `<div class="stage" data-tmt-ds-scope data-theme="${theme}" style="height:80px;padding:16px;background:var(--tmt-ui-surface-paper);color:var(--tmt-ui-color-text)"><tmt-ui-badge variant="outline">Draft</tmt-ui-badge></div>`;
    (await import(path)).mount('spec', {
      mockup: { preset: '390', markup: stage('light') + stage('dark') },
    });
  });
  // A mockup starts once it is near the view (the start queue, gui-smooth).
  await page.locator('[data-block-id="mock"]').first().scrollIntoViewIfNeeded();
  const frame = page.locator('[data-block-id="mock"]').frameLocator('iframe');
  await expect(frame.locator('[data-slot="badge"]')).toHaveCount(2);
  const contrast = await frame.locator('.stage').evaluateAll((stages) => {
    const rgb = (color: string) =>
      color
        .match(/[\d.]+/g)!
        .slice(0, 3)
        .map(Number);
    const luminance = (color: string) => {
      const [r, g, b] = rgb(color).map((value) => {
        const c = value / 255;
        return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
    };
    return stages.map((stage) => {
      const badge = stage.querySelector('[data-slot="badge"]')!;
      const [a, b] = [
        luminance(getComputedStyle(badge).color),
        luminance(getComputedStyle(stage).backgroundColor),
      ].sort((x, y) => y - x);
      return Math.round(((a! + 0.05) / (b! + 0.05)) * 10) / 10;
    });
  });
  expect(contrast[0]).toBeGreaterThanOrEqual(4.5);
  expect(contrast[1]).toBeGreaterThanOrEqual(4.5);
});

test('a mockup shows loading until its design system draws', async ({ page }) => {
  if (loadingCaptures) test.slow(); // Four full turns in this test, one per width and theme.
  await servePageRuntime(page);
  for (const width of [1440, 390]) {
    for (const theme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto(fixturePage);
      await page.evaluate(async () => {
        const path = '/test/structured-page-browser.tsx';
        (await import(path)).mount('spec', { slowMockup: true });
      });
      const mock = page.locator('[data-block-id="mock"]');
      // A mockup starts once it is near the view (the start queue, gui-smooth).
      await mock.first().scrollIntoViewIfNeeded();
      await expect(mock.getByRole('status')).toHaveText('Loading…');
      await expect(mock.locator('.tmt-block-mockup-frame')).toHaveAttribute('aria-busy', 'true');
      const dir = process.env.COLAB_MOCKUP_CAPTURE_DIR ?? loadingCaptures;
      if (dir) await mock.screenshot({ path: `${dir}/loading-${width}-${theme}.png` });
      await captureTurn(
        mock.locator('.tmt-block-mockup-loading .tmt-ui-busy-steps'),
        `block-${width}-${theme}`,
      );
      await page.evaluate(() => window.releaseMockup());
      await expect(
        mock.frameLocator('iframe').getByRole('heading', { name: '手機上的區塊選單' }),
      ).toBeVisible();
      await expect(mock.getByRole('status')).toHaveCount(0);
      await expect(mock.locator('.tmt-block-mockup-frame')).not.toHaveAttribute('aria-busy');
      if (dir) {
        await mock.screenshot({ path: `${dir}/rendered-${width}-${theme}.png` });
        await mock
          .frameLocator('iframe')
          .locator('body')
          .screenshot({
            path: `${dir}/frame-${width}-${theme}.png`,
          });
      }
    }
  }
});

test('a stored height reserves exactly that height before the first draw, and a matching one moves nothing', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const markup = '<main style="height:480px"><h1>Reserved</h1></main>';
  const mount = (mockup: Record<string, unknown>) =>
    page.evaluate(async (mockup) => {
      const path = '/test/structured-page-browser.tsx';
      (await import(path)).mount('spec', { slowMockup: true, mockup });
    }, mockup);
  const mock = page.locator('[data-block-id="mock"]').first();
  const frame = mock.locator('.tmt-block-mockup-frame');
  const viewport = mock.locator('.tmt-block-mockup-viewport');
  const height = () => viewport.evaluate((node) => node.getBoundingClientRect().height);
  // The block after the mockup: where the page's text resumes.
  const below = () =>
    mock.evaluate((node) => {
      const bottom = node.getBoundingClientRect().bottom;
      const next = [...document.querySelectorAll('[data-block-id]')].find(
        (other) =>
          !node.contains(other) &&
          !other.contains(node) &&
          other.getBoundingClientRect().top >= bottom - 1,
      )!;
      return next.getBoundingClientRect().top;
    });
  // The height this stage draws at, on a first page. The mockup starts once it is near the view.
  await page.goto(fixturePage);
  await mount({ preset: '390', theme: 'light', markup });
  await mock.scrollIntoViewIfNeeded();
  await page.evaluate(() => window.releaseMockup());
  await expect(frame).not.toHaveAttribute('aria-busy');
  // Read once the stage stands at its frame's height: before that it holds its first guess (#7449).
  await expect.poll(settledOn(viewport)).toBe(true);
  const drawn = await height();
  // A fresh page in a browser that remembers nothing (#7449), with that height stored: reserved
  // before the draw, and the draw moves nothing below it, at any point while it draws.
  await page.goto(fixturePage);
  await page.evaluate(() => localStorage.clear());
  await mount({ preset: '390', theme: 'light', markup, height: drawn });
  await mock.scrollIntoViewIfNeeded();
  await expect(frame).toHaveAttribute('aria-busy', 'true');
  expect(await height()).toBe(drawn);
  const before = await below();
  await viewport.evaluate((node) => {
    const seen = new Set<number>();
    new ResizeObserver(() => seen.add(node.getBoundingClientRect().height)).observe(node);
    (window as unknown as { reservedSeen: Set<number> }).reservedSeen = seen;
  });
  await page.evaluate(() => window.releaseMockup());
  await expect(frame).not.toHaveAttribute('aria-busy');
  await expect(
    mock.frameLocator('iframe').getByRole('heading', { name: 'Reserved' }),
  ).toBeVisible();
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
  );
  expect(
    await page.evaluate(() => [
      ...(window as unknown as { reservedSeen: Set<number> }).reservedSeen,
    ]),
  ).toEqual([drawn]);
  expect(await below()).toBe(before);
});

test('mockups start near the view a few at a time, and a far one only once it is scrolled to', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    // Each stage is 700px tall, drawn or waiting (its stored height), so the page does not move.
    const markup = (n: number) =>
      `<main style="min-height:700px"><h1>Mockup ${n}</h1><tmt-ui-button>Act</tmt-ui-button></main>`;
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', {
      mockupsFirst: true,
      mockup: { preset: '390', theme: 'light', height: 700, markup: markup(1) },
      mockups: Array.from({ length: 19 }, (_, index) => ({
        id: `mock-${index + 2}`,
        props: { preset: '390', theme: 'light', height: 700, markup: markup(index + 2) },
      })),
    });
  });
  const stage = (id: string) => page.locator(`[data-block-id="${id}"]`).first();
  const far = stage('mock-20');
  // The two stages in the first view start and draw.
  for (const id of ['mock', 'mock-2'])
    await expect(stage(id).locator('.tmt-block-mockup-frame')).not.toHaveAttribute('aria-busy');
  // Two frames: a start the last draw freed a place for has committed by then.
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
  );
  // The third is past the 600px margin, so it waits though a place is free. A root that only
  // scrolled sideways once held every stage near, and the third started as the first drew.
  expect(
    await stage('mock-3').evaluate((node) => node.getBoundingClientRect().top - innerHeight),
  ).toBeGreaterThan(600);
  await expect(stage('mock-3').locator('iframe')).toHaveCount(0);
  await expect(far.locator('iframe')).toHaveCount(0);
  await far.scrollIntoViewIfNeeded();
  await expect(
    far.frameLocator('iframe').getByRole('heading', { name: 'Mockup 20' }),
  ).toBeVisible();
});

// The mount and the design system both read the markup; a page of mockups paid for each reading.
test('a mockup frame parses its markup once in the app (#9038)', async ({ page }) => {
  await servePageRuntime(page);
  await page.addInitScript(() => {
    if (window !== top) return;
    const parsed = { count: 0 };
    Object.assign(window, { parsed });
    const parse = DOMParser.prototype.parseFromString;
    DOMParser.prototype.parseFromString = function (source, type) {
      if (String(source).includes('Parsed once')) parsed.count++;
      return parse.call(this, source, type);
    };
  });
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', {
      mockup: {
        preset: '390',
        theme: 'light',
        markup: '<main><h1>Parsed once</h1><tmt-ui-button>Act</tmt-ui-button></main>',
      },
    });
  });
  const mock = page.locator('[data-block-id="mock"]').first();
  await mock.scrollIntoViewIfNeeded();
  await expect(mock.frameLocator('iframe').getByRole('button', { name: 'Act' })).toBeVisible();
  await expect(mock.locator('.tmt-block-mockup-frame')).not.toHaveAttribute('aria-busy');
  expect(
    await page.evaluate(() => (window as unknown as { parsed: { count: number } }).parsed.count),
  ).toBe(1);
});

test('a mockup keeps one frame through size changes, and drawn again reserves its height', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec');
  });
  const mock = page.locator('[data-block-id="mock"]').first();
  // A mockup starts once it is near the view (the start queue, gui-smooth).
  await mock.scrollIntoViewIfNeeded();
  const heading = (name: string) => mock.frameLocator('iframe').getByRole('heading', { name });
  await expect(heading('手機上的區塊選單')).toBeVisible();
  await expect(mock.locator('.tmt-block-mockup-frame')).not.toHaveAttribute('aria-busy');
  // One frame: a size goes into it, never a fresh sandbox.
  await mock.locator('iframe').evaluate((frame) => (frame.dataset.kept = 'yes'));
  for (const size of ['Auto', '1440', '390'])
    await mock.getByRole('group', { name: 'Size' }).getByRole('button', { name: size }).click();
  await expect(mock.locator('iframe')).toHaveCount(1);
  await expect(mock.locator('iframe')).toHaveAttribute('data-kept', 'yes');
  // New markup draws in a fresh frame: a pinned design-system page's frame follows its source
  // (renderer.ts `update`), since its runtime owns the frame's document.
  await page.evaluate(() =>
    window.agentBatch([
      {
        op: 'props',
        id: 'mock',
        set: { markup: '<main><h1>同一個框</h1><tmt-ui-button>新增區塊</tmt-ui-button></main>' },
        unset: [],
      },
    ]),
  );
  await expect(heading('同一個框')).toBeVisible();
  await expect(mock.locator('iframe')).toHaveCount(1);
  const viewport = mock.locator('.tmt-block-mockup-viewport');
  // The frame and stage can agree on the heading alone before the button's height report
  // reaches the parent (#8258). Wait for the complete content to size the frame first.
  const button = mock.frameLocator('iframe').getByRole('button');
  await expect(button).toBeVisible();
  await expect
    .poll(() =>
      button.evaluate(
        () => Math.ceil(document.body.getBoundingClientRect().bottom + scrollY) === innerHeight,
      ),
    )
    .toBe(true);
  await expect.poll(settledOn(viewport)).toBe(true);
  const drawn = await viewport.evaluate((node) => node.getBoundingClientRect().height);
  expect(drawn).toBeGreaterThan(40);
  // The same block drawn again in this session, its design system still loading: the stage
  // already stands at the height it drew, so nothing below it moves when it draws.
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', { slowMockup: true });
  });
  const again = page.locator('[data-block-id="mock"]').nth(1);
  await expect(again.locator('.tmt-block-mockup-frame')).toHaveAttribute('aria-busy', 'true');
  expect(
    await again
      .locator('.tmt-block-mockup-viewport')
      .evaluate((node) => node.getBoundingClientRect().height),
  ).toBe(drawn);
});

/** Whether a stage stands at its frame's height (a phone stage, unscaled): what it drew. */
function settledOn(viewport: import('@playwright/test').Locator) {
  return () =>
    viewport.evaluate((node) => {
      const frame = node.querySelector('iframe');
      return (
        frame !== null &&
        frame.offsetHeight > 40 &&
        Math.abs(node.getBoundingClientRect().height - frame.offsetHeight) < 1
      );
    });
}

/** Mount the spec page with a mockup of these props, its design system held until released. */
async function mountMockup(page: import('@playwright/test').Page, mockup: Record<string, unknown>) {
  await page.evaluate(async (mockup) => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', { slowMockup: true, mockup });
  }, mockup);
}

/** Where the page's text resumes below a block: the top of the next block after it. */
function belowOf(block: import('@playwright/test').Locator) {
  return () =>
    block.evaluate((node) => {
      const bottom = node.getBoundingClientRect().bottom;
      const next = [...document.querySelectorAll('[data-block-id]')].find(
        (other) =>
          !node.contains(other) &&
          !other.contains(node) &&
          other.getBoundingClientRect().top >= bottom - 1,
      )!;
      return next.getBoundingClientRect().top;
    });
}

/** Every height `node` takes from now on, read back with `seen`. */
async function watchHeights(viewport: import('@playwright/test').Locator) {
  await viewport.evaluate((node) => {
    const seen = new Set<number>();
    new ResizeObserver(() => seen.add(node.getBoundingClientRect().height)).observe(node);
    (window as unknown as { heightsSeen: Set<number> }).heightsSeen = seen;
  });
  return () =>
    viewport
      .page()
      .evaluate(() => [...(window as unknown as { heightsSeen: Set<number> }).heightsSeen]);
}

test('full screen, a size and a theme go into the one open frame, and Escape in it leaves full screen (#7449)', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  // Every renderer document a frame loads: a new frame, or one moved or reloaded, loads it again.
  let loads = 0;
  page.on('framenavigated', (frame) => {
    if (frame !== page.mainFrame() && frame.url().includes('renderer.html')) loads += 1;
  });
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec');
  });
  const mock = page.locator('[data-block-id="mock"]').first();
  await mock.scrollIntoViewIfNeeded();
  const heading = (of: import('@playwright/test').Locator) =>
    of.frameLocator('iframe').getByRole('heading', { name: '手機上的區塊選單' });
  await expect(heading(mock)).toBeVisible();
  await expect(mock.locator('.tmt-block-mockup-frame')).not.toHaveAttribute('aria-busy');
  await mock.locator('iframe').evaluate((frame) => (frame.dataset.kept = 'yes'));
  const bound = loads;
  expect(bound).toBeGreaterThan(0);
  // Closed, the block is a region of the page: no dialog, nothing held inert.
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(mock.getByRole('region', { name: 'tmt-gui mockup', exact: true })).toBeVisible();
  const inert = () => page.locator('[inert]').count();
  const inertAtRest = await inert();
  for (const theme of ['Dark', 'Light'])
    await mock.getByRole('group', { name: 'Theme' }).getByRole('button', { name: theme }).click();
  for (const size of ['390', '1440', 'Auto'])
    await mock.getByRole('group', { name: 'Size' }).getByRole('button', { name: size }).click();
  const open = mock.getByRole('button', { name: 'Full screen', exact: true });
  await open.click();
  const view = page.getByRole('dialog', { name: 'tmt-gui mockup at full size' });
  await expect(view).toBeVisible();
  // The same frame, larger: no second sandbox and no new load.
  await expect(page.locator('iframe')).toHaveCount(1);
  await expect(view.locator('iframe')).toHaveAttribute('data-kept', 'yes');
  await expect(heading(view)).toBeVisible();
  // The rest of the page takes no input, and Tab stays in the view.
  expect(await inert()).toBeGreaterThan(inertAtRest);
  await expect(view.getByRole('button', { name: 'Close full screen' })).toBeFocused();
  for (let press = 0; press < 12; press += 1) {
    await page.keyboard.press('Tab');
    expect(await view.evaluate((node) => node.contains(document.activeElement))).toBe(true);
  }
  // Escape pressed in the frame leaves full screen, as it does in the toolbar.
  await heading(view).click();
  await page.keyboard.press('Escape');
  await expect(view).toHaveCount(0);
  await expect(open).toBeFocused();
  expect(await inert()).toBe(inertAtRest);
  await expect(mock.locator('iframe')).toHaveAttribute('data-kept', 'yes');
  expect(loads).toBe(bound);
});

test('a mockup drawn before in this browser reserves that height after a reload, and nothing below moves (#7449)', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const markup = '<main style="height:480px"><h1>Remembered</h1></main>';
  const mock = page.locator('[data-block-id="mock"]').first();
  const frame = mock.locator('.tmt-block-mockup-frame');
  const viewport = mock.locator('.tmt-block-mockup-viewport');
  const height = () => viewport.evaluate((node) => node.getBoundingClientRect().height);
  await page.goto(fixturePage);
  await mountMockup(page, { preset: '390', theme: 'light', markup });
  await mock.scrollIntoViewIfNeeded();
  await page.evaluate(() => window.releaseMockup());
  await expect(frame).not.toHaveAttribute('aria-busy');
  // Read once the stage stands at its frame's height: before that it holds its first guess.
  await expect.poll(settledOn(viewport)).toBe(true);
  const drawn = await height();
  // What the browser keeps: numbers under a one-way name, never the block's ID.
  await expect
    .poll(() => page.evaluate(() => localStorage.getItem('tmt-ui-mockup-heights')))
    .toContain(`,${drawn}]`);
  const kept = (await page.evaluate(() => localStorage.getItem('tmt-ui-mockup-heights')))!;
  expect(kept).not.toContain('mock');
  // Opened again: the box stands at that height while the frame loads, with the busy mark in it,
  // and the draw moves nothing below.
  await page.goto(fixturePage);
  await mountMockup(page, { preset: '390', theme: 'light', markup });
  await mock.scrollIntoViewIfNeeded();
  await expect(frame).toHaveAttribute('aria-busy', 'true');
  await expect(mock.getByRole('status')).toHaveText('Loading…');
  expect(await height()).toBe(drawn);
  const below = belowOf(mock);
  const before = await below();
  const seen = await watchHeights(viewport);
  await page.evaluate(() => window.releaseMockup());
  await expect(
    mock.frameLocator('iframe').getByRole('heading', { name: 'Remembered' }),
  ).toBeVisible();
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
  );
  expect(await seen()).toEqual([drawn]);
  expect(await below()).toBe(before);
  // A kept value outside sane bounds is not used: the stage holds its first guess.
  await page.evaluate(() => {
    const kept = JSON.parse(localStorage.getItem('tmt-ui-mockup-heights')!) as [string, number][];
    localStorage.setItem(
      'tmt-ui-mockup-heights',
      JSON.stringify(kept.map(([name]) => [name, 99_999])),
    );
  });
  await page.goto(fixturePage);
  await mountMockup(page, { preset: '390', theme: 'light', markup });
  await mock.scrollIntoViewIfNeeded();
  await expect(frame).toHaveAttribute('aria-busy', 'true');
  expect(await height()).toBe(240);
});

test('a stage height the markup declares is reserved on a first view, and the draw moves nothing below (#7449)', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  const mock = page.locator('[data-block-id="mock"]').first();
  const viewport = mock.locator('.tmt-block-mockup-viewport');
  await page.goto(fixturePage);
  await mountMockup(page, {
    preset: '390',
    theme: 'light',
    markup:
      '<div data-tmt-ds-scope style="width:390px;height:600px"><h1>Declared</h1><tmt-ui-button>Go</tmt-ui-button></div>',
  });
  await mock.scrollIntoViewIfNeeded();
  await expect(mock.locator('.tmt-block-mockup-frame')).toHaveAttribute('aria-busy', 'true');
  expect(await viewport.evaluate((node) => node.getBoundingClientRect().height)).toBe(600);
  const below = belowOf(mock);
  const before = await below();
  const seen = await watchHeights(viewport);
  await page.evaluate(() => window.releaseMockup());
  await expect(
    mock.frameLocator('iframe').getByRole('heading', { name: 'Declared' }),
  ).toBeVisible();
  await page.evaluate(
    () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
  );
  expect(await seen()).toEqual([600]);
  expect(await below()).toBe(before);
});

const SCREENS = [
  { markup: '<main><h1>Desktop</h1></main>', label: 'Desktop', preset: '1440' },
  {
    markup: '<main style="color:var(--tmt-ui-color-text)"><h1>Dark desktop</h1></main>',
    label: 'Dark',
    preset: '1440',
    theme: 'dark',
  },
  { markup: '<main><h1>Phone</h1></main>', label: 'Phone', preset: '390' },
];

test("each mockup screen shows the page's attached images, read through the page's own list (#8036)", async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  // A short reference and a full ID, one per screen: both name descriptors this page holds.
  await mountMockup(page, {
    layout: 'grid',
    screens: [
      { markup: '<img src="colab-attachment:a1b2c3d4" alt="Step 1">', label: 'Step 1' },
      {
        markup: '<img src="colab-attachment:b2c3d4e5-0000-4000-8000-000000000002" alt="Step 2">',
        label: 'Step 2',
      },
    ],
  });
  await page.evaluate(() => window.releaseMockup());
  const mock = page.locator('[data-block-id="mock"]').first();
  await mock.scrollIntoViewIfNeeded();
  const shown = (index: number, name: string) =>
    mock.locator(`[data-screen="${index}"]`).frameLocator('iframe').getByRole('img', { name });
  for (const [index, name] of [
    [0, 'Step 1'],
    [1, 'Step 2'],
  ] as const) {
    await expect(shown(index, name)).toBeVisible();
    await expect
      .poll(() => shown(index, name).evaluate((node) => (node as HTMLImageElement).naturalWidth))
      .toBe(320);
  }
});
// Tailwind in mockups (#7828): the default palette, shadows and the dark variant compile in every
// mockup combination, beside the tmt paint roles, and each paints its real light and dark colour.
const PALETTE =
  '<div id="tw" class="bg-blue-500 dark:bg-blue-900 shadow-lg p-4"><span id="role" class="bg-accent text-on-accent">Role</span></div>';
for (const [combination, markup] of [
  ['without React', PALETTE],
  ['with React', `<meta name="tmt-colab-runtime" content="react">${PALETTE}`],
  ['with design-system components', `<tmt-ui-button>Go</tmt-ui-button>${PALETTE}`],
] as const)
  for (const theme of ['light', 'dark'] as const)
    test(`a mockup ${combination} paints Tailwind's default palette and the paint roles in ${theme} (#7828)`, async ({
      page,
    }) => {
      await servePageRuntime(page);
      await page.goto(fixturePage);
      await mountMockup(page, { preset: '390', theme, markup });
      await page.evaluate(() => window.releaseMockup());
      const mock = page.locator('[data-block-id="mock"]').first();
      await mock.scrollIntoViewIfNeeded();
      const frame = mock.frameLocator('iframe');
      await expect(frame.locator('#tw')).toBeVisible();
      // What each class must paint, as the frame's own browser writes the literal colour.
      const accent = { light: '#1f1d1a', dark: '#ece9e3' }[theme];
      const blue = { light: 'oklch(62.3% 0.214 259.815)', dark: 'oklch(37.9% 0.146 265.522)' }[
        theme
      ];
      await expect
        .poll(() =>
          frame.locator('#tw').evaluate(
            (node, { blue, accent }) => {
              const probe = (value: string) => {
                const span = node.ownerDocument.createElement('span');
                span.style.backgroundColor = value;
                node.ownerDocument.body.append(span);
                const painted = getComputedStyle(span).backgroundColor;
                span.remove();
                return painted;
              };
              const role = node.querySelector('#role')!;
              const root = node.ownerDocument.documentElement;
              return {
                theme: root.dataset.theme,
                palette: getComputedStyle(node).backgroundColor === probe(blue),
                shadow: getComputedStyle(node).boxShadow !== 'none',
                role: getComputedStyle(role).backgroundColor === probe(accent),
              };
            },
            { blue, accent },
          ),
        )
        .toEqual({ theme, palette: true, shadow: true, role: true });
    });

test('paged mockups fill the well and retain each visited frame through full screen (#7449)', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await mountMockup(page, { screens: SCREENS });
  await page.evaluate(() => window.releaseMockup());
  const mock = page.locator('[data-block-id="mock"]').first();
  await mock.scrollIntoViewIfNeeded();
  const screen = (index: number) => mock.locator(`[data-screen="${index}"]`);
  const heading = (index: number, name: string) =>
    screen(index).frameLocator('iframe').getByRole('heading', { name });
  await expect(heading(0, 'Desktop')).toBeVisible();
  // A pending neighbour never peeks out, and its frame has not started.
  await expect(mock.locator('iframe')).toHaveCount(1);
  await expect(screen(1)).toBeHidden();
  await expect(screen(2)).toBeHidden();
  await expect(mock.getByRole('button', { name: 'Previous screen' })).toBeDisabled();
  // The well is as tall as the screen it shows: the phone screen's taller box leaves no empty
  // band under the desktop one.
  const strip = mock.locator('.tmt-block-mockup-well');
  await expect(strip).toHaveAttribute('data-layout', 'single');
  expect(
    await strip.evaluate((well) => {
      const css = getComputedStyle(well);
      return Math.abs(
        well.clientWidth -
          parseFloat(css.paddingLeft) -
          parseFloat(css.paddingRight) -
          well.querySelector<HTMLElement>('[data-screen="0"]')!.offsetWidth,
      );
    }),
  ).toBeLessThanOrEqual(1);
  const bottoms = async () => {
    const [shown, well] = [(await screen(0).boundingBox())!, (await strip.boundingBox())!];
    return [Math.round(shown.y + shown.height + 16), Math.round(well.y + well.height)];
  };
  await expect.poll(async () => new Set(await bottoms()).size).toBe(1);
  const size = mock.getByRole('group', { name: 'Size' });
  await expect(size.getByRole('button', { name: '1440' })).toHaveAttribute('aria-pressed', 'true');
  await expect(mock.getByText('1 / 3', { exact: true })).toBeVisible();
  await mock.getByRole('button', { name: 'Next screen' }).click();
  await expect(mock.getByText('2 / 3', { exact: true })).toBeVisible();
  await expect(heading(1, 'Dark desktop')).toBeVisible();
  await expect(screen(0)).toBeHidden();
  await expect(screen(2)).toBeHidden();
  await expect(mock.locator('iframe')).toHaveCount(2);
  await mock
    .locator('iframe')
    .evaluateAll((frames) =>
      frames.forEach((frame) => ((frame as HTMLElement).dataset.kept = 'yes')),
    );
  // Full screen shows the screen in view, alone; the arrows move between screens.
  await mock.getByRole('button', { name: 'Full screen', exact: true }).click();
  const view = page.getByRole('dialog', { name: 'tmt-gui mockup at full size' });
  await expect(view).toBeVisible();
  await expect(view.locator('[data-screen="1"]')).toBeVisible();
  await expect(view.locator('[data-screen="0"]')).toBeHidden();
  await page.keyboard.press('ArrowRight');
  await expect(view.getByText('3 / 3', { exact: true })).toBeVisible();
  await expect(
    view
      .locator('[data-screen="2"]')
      .frameLocator('iframe')
      .getByRole('heading', { name: 'Phone' }),
  ).toBeVisible();
  await expect(
    view.getByRole('group', { name: 'Size' }).getByRole('button', { name: '390' }),
  ).toHaveAttribute('aria-pressed', 'true');
  await page.keyboard.press('ArrowLeft');
  await expect(view.getByText('2 / 3', { exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(view).toHaveCount(0);
  // Every frame drawn so far stays, the same ones.
  await expect(mock.locator('iframe')).toHaveCount(3);
  await expect(mock.locator('iframe[data-kept="yes"]')).toHaveCount(2);
});

for (const width of [1440, 390])
  test(`a mockup screen keeps its size however one comes back to it at ${width} (#9336)`, async ({
    page,
  }) => {
    await servePageRuntime(page);
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await mountMockup(page, {
      screens: ['One', 'Two', 'Three'].map((label) => ({
        markup: `<main><h1>${label}</h1><button>Go on</button></main>`,
        label,
      })),
    });
    await page.evaluate(() => window.releaseMockup());
    const mock = page.locator('[data-block-id="mock"]').first();
    await mock.scrollIntoViewIfNeeded();
    const main = (index: number) =>
      page.locator(`[data-screen="${index}"]`).frameLocator('iframe').locator('main');
    const wide = async (index: number) => {
      await expect(main(index)).toBeVisible();
      return Math.round((await main(index).boundingBox())!.width);
    };
    const go = (name: string) => page.getByRole('button', { name, exact: true }).click();
    const first = await wide(0);
    // Its natural width, not the column's.
    expect(first).toBeLessThan(200);
    const back = async () => {
      await expect(main(0)).toBeVisible();
      // The frame measures again when it shows.
      await page.waitForTimeout(300);
      expect(await wide(0)).toBe(first);
    };
    await go('Next screen');
    const second = await wide(1);
    await go('Previous screen');
    await back();
    // Full screen on another screen, while the first is hidden.
    await go('Next screen');
    await go('Full screen');
    expect(await wide(1)).toBe(second);
    await go('Close full screen');
    await go('Next screen');
    await wide(2);
    await go('Previous screen');
    expect(await wide(1)).toBe(second);
    await go('Previous screen');
    await back();
    // And paged inside the full screen.
    await go('Full screen');
    await go('Next screen');
    await go('Previous screen');
    await go('Close full screen');
    await back();
  });

test('legacy mockup pages keep long and absent labels usable without a strip', async ({ page }) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 390, height: 820 });
  await page.goto(fixturePage);
  const label = 'One long screen title that has to wrap in a narrow column';
  await mountMockup(page, {
    layout: 'carousel',
    screens: [{ ...SCREENS[0], label }, { markup: '<main><h1>Unnamed</h1></main>' }],
  });
  const mock = page.locator('[data-block-id="mock"]').first();
  await mock.scrollIntoViewIfNeeded();
  const well = mock.locator('.tmt-block-mockup-well');
  const name = mock.locator('button.tmt-block-mockup-name');
  await expect(name).toHaveAttribute('title', label);
  await name.click();
  await expect(name).toHaveAttribute('aria-expanded', 'true');
  await expect(mock.locator('.tmt-block-mockup-loading .tmt-ui-busy-steps')).toBeVisible();
  await page.evaluate(() => window.releaseMockup());
  await well.press('ArrowRight');
  await expect(mock.getByText('2 / 2', { exact: true })).toBeVisible();
  await expect(mock.locator('.tmt-block-mockup-name')).toHaveCount(0);
  await expect(mock.getByRole('button', { name: 'Next screen' })).toBeDisabled();
  await well.press('ArrowRight');
  await expect(mock.locator('[data-screen="1"]')).toBeVisible();
  expect(await well.evaluate((node) => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(1);
  await well.press('ArrowLeft');
  await expect(name).toHaveAttribute('aria-expanded', 'false');
});

test('grid tiles screens two to a row and each opens full screen on itself; single shows one at a time (#7449)', async ({
  page,
}) => {
  await servePageRuntime(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await mountMockup(page, { screens: SCREENS, layout: 'grid' });
  await page.evaluate(() => window.releaseMockup());
  const mock = page.locator('[data-block-id="mock"]').first();
  await mock.scrollIntoViewIfNeeded();
  const tile = (index: number) => mock.locator(`[data-screen="${index}"]`);
  await expect(
    tile(2).frameLocator('iframe').getByRole('heading', { name: 'Phone' }),
  ).toBeVisible();
  const [first, second, third] = await Promise.all(
    [0, 1, 2].map(async (index) => (await tile(index).boundingBox())!),
  );
  expect(Math.round(first!.y)).toBe(Math.round(second!.y));
  expect(third!.y).toBeGreaterThan(first!.y + first!.height - 1);
  // Tiles keep their own settings: no size or theme in the toolbar.
  await expect(mock.getByRole('group', { name: 'Size' })).toHaveCount(0);
  await mock.getByRole('button', { name: 'Full screen: Phone' }).click();
  const view = page.getByRole('dialog', { name: 'tmt-gui mockup at full size' });
  await expect(view.getByText('3 / 3', { exact: true })).toBeVisible();
  await expect(view.locator('[data-screen="0"]')).toBeHidden();
  await page.keyboard.press('Escape');
  await expect(view).toHaveCount(0);

  await page.goto(fixturePage);
  await mountMockup(page, { screens: SCREENS, layout: 'single' });
  await page.evaluate(() => window.releaseMockup());
  await mock.scrollIntoViewIfNeeded();
  await expect(
    tile(0).frameLocator('iframe').getByRole('heading', { name: 'Desktop' }),
  ).toBeVisible();
  await expect(tile(1)).toBeHidden();
  await mock.getByRole('button', { name: 'Next screen' }).click();
  await expect(tile(0)).toBeHidden();
  await expect(
    tile(1).frameLocator('iframe').getByRole('heading', { name: 'Dark desktop' }),
  ).toBeVisible();
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a mockup's screens with legacy paging, tiles and explicit paging, and in full screen, at ${width} ${theme} (#7449)`, async ({
      page,
    }) => {
      await servePageRuntime(page);
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      // Every frame drawn, and each shown stage at its frame's height (drawn and reported), so
      // nothing changes size while it is measured or captured.
      const settled = async (of: import('@playwright/test').Locator) => {
        await expect(of.locator('.tmt-block-mockup-frame[aria-busy="true"]')).toHaveCount(0);
        await expect
          .poll(() =>
            of.locator('.tmt-block-mockup-stage').evaluateAll((stages) =>
              stages.every((stage) => {
                const frame = stage.querySelector('iframe');
                if (!frame || stage.getClientRects().length === 0) return true;
                return frame.offsetHeight > 1 && stage.clientHeight === frame.offsetHeight;
              }),
            ),
          )
          .toBe(true);
      };
      // In view: a sandboxed frame paints in an element capture only then.
      const shot = async (name: string, of: import('@playwright/test').Locator) => {
        if (!process.env.COLAB_CAPTURE_DIR && !loadingCaptures) return;
        await settled(of);
        await of.scrollIntoViewIfNeeded();
        await page.mouse.move(0, 0);
        await of.screenshot({
          path: loadingCaptures
            ? `${loadingCaptures}/mockup-screens-${name}-${width}-${theme}.png`
            : capturePath(`mockup-screens-${name}-${width}-${theme}.png`),
          animations: 'disabled',
        });
      };
      const mock = page.locator('[data-block-id="mock"]').first();
      const screen = (index: number) => mock.locator(`[data-screen="${index}"]`);
      for (const layout of ['carousel', 'grid', 'single'] as const) {
        await page.goto(fixturePage);
        await mountMockup(page, { screens: SCREENS, layout });
        await page.evaluate(() => window.releaseMockup());
        await mock.scrollIntoViewIfNeeded();
        if (layout !== 'grid') {
          await expect(mock.locator('.tmt-block-mockup-well')).toHaveAttribute(
            'data-layout',
            'single',
          );
          await expect(screen(1)).toBeHidden();
          await expect(mock.locator('iframe')).toHaveCount(1);
          // The themes are off for these screens, and the group still has both rounded ends.
          const corners = await mock
            .getByRole('group', { name: 'Theme' })
            .getByRole('button')
            .evaluateAll((buttons) =>
              buttons.map((button) => [
                getComputedStyle(button).borderStartStartRadius,
                getComputedStyle(button).borderEndEndRadius,
              ]),
            );
          expect(corners.map(([start, end]) => [start !== '0px', end !== '0px'])).toEqual([
            [true, false],
            [false, false],
            [false, true],
          ]);
        }
        await expect(
          screen(0).frameLocator('iframe').getByRole('heading', { name: 'Desktop' }),
        ).toBeVisible();
        if (layout === 'grid') {
          // Two tiles to a row where each keeps 320px; at a phone's width, one.
          await expect(
            screen(1).frameLocator('iframe').getByRole('heading', { name: 'Dark desktop' }),
          ).toBeVisible();
          await settled(mock);
          const [first, second] = [
            (await screen(0).boundingBox())!,
            (await screen(1).boundingBox())!,
          ];
          if (width === 1440) expect(Math.round(second.y)).toBe(Math.round(first.y));
          else expect(second.y).toBeGreaterThanOrEqual(first.y + first.height);
        }
        await shot(layout, mock);
      }
      // The last layout's next screen, in full screen with its controls.
      await mock.getByRole('button', { name: 'Next screen' }).click();
      await mock.getByRole('button', { name: 'Full screen', exact: true }).click();
      const view = page.getByRole('dialog', { name: 'tmt-gui mockup at full size' });
      await expect(
        view
          .locator('[data-screen="1"]')
          .frameLocator('iframe')
          .getByRole('heading', { name: 'Dark desktop' }),
      ).toBeVisible();
      await expect(view.getByText('2 / 3', { exact: true })).toBeVisible();
      await shot('full', view);
      if (width === 390) {
        const well = view.locator('.tmt-block-mockup-well');
        const stages = view.locator('[data-screen="1"] .tmt-block-mockup-stage');
        // A centered oversized stage can start outside the scrollable area. Check both
        // ends against the actual scrollport, including both rows in the stacked view.
        const checkEdges = async (count: number, fixed: boolean) => {
          await expect(stages).toHaveCount(count);
          await settled(view);
          const edges = await well.evaluate((node) => {
            const left = node.getBoundingClientRect().left + node.clientLeft;
            const right = left + node.clientWidth;
            const visible = [...node.querySelectorAll('[data-screen="1"] .tmt-block-mockup-stage')];
            const start = visible.map((stage) => stage.getBoundingClientRect());
            node.scrollLeft = node.scrollWidth;
            const end = visible.map((stage) => stage.getBoundingClientRect().right - right);
            node.scrollLeft = 0;
            return start.map((box, i) => ({
              left: box.left - left,
              right: end[i]!,
              width: box.width,
              available: node.clientWidth,
            }));
          });
          expect(edges).toHaveLength(count);
          for (const edge of edges) {
            if (fixed) expect(edge.width).toBe(1440);
            else expect(edge.width).toBeLessThanOrEqual(edge.available);
            expect(edge.left).toBeGreaterThanOrEqual(0);
            expect(edge.right).toBeLessThanOrEqual(1);
          }
        };
        await checkEdges(1, true);
        await view.getByRole('button', { name: 'Both', exact: true }).click();
        await checkEdges(2, true);
        await shot('full-both', view);
        await view.getByRole('button', { name: 'Auto', exact: true }).click();
        await checkEdges(2, false);
        await shot('full-auto-both', view);
      }
      await page.keyboard.press('Escape');
      await expect(view).toHaveCount(0);
    });

test('a diagram redrawn for new source keeps its last drawing and height until the new one draws', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const host = await mountFixture(page, 'diagrams');
  const flow = host.locator('[data-block-id="flow"] .structured-diagram');
  await expect(flow).toHaveAttribute('data-state', 'drawn', { timeout: 30_000 });
  const before = await flow.evaluate((node) => node.getBoundingClientRect().height);
  // Record every height the figure takes and whether "Drawing…" ever replaces the drawing.
  await flow.evaluate((node) => {
    const seen = { pending: false, heights: [] as number[] };
    Object.assign(globalThis, { diagramSeen: seen });
    new MutationObserver(() => {
      seen.pending ||= node.querySelector('[data-pending]') !== null;
      seen.heights.push(node.getBoundingClientRect().height);
    }).observe(node, { childList: true, subtree: true, attributes: true });
  });
  await page.evaluate(() =>
    window.agentBatch([
      {
        op: 'text',
        id: 'flow',
        set: 'flowchart TD\n  A[開始] --> B[完成]',
        base: window.serveText('flow') ?? '',
        overlap: 'both',
      },
    ]),
  );
  await expect(flow.locator('svg text', { hasText: '完成' }).first()).toBeAttached({
    timeout: 30_000,
  });
  await expect(flow).toHaveAttribute('data-state', 'drawn');
  const seen = await page.evaluate(
    () => (globalThis as { diagramSeen?: { pending: boolean; heights: number[] } }).diagramSeen!,
  );
  expect(seen.pending).toBe(false);
  // Until the new drawing lands the figure never drops below the old one's height.
  const landed = await flow.evaluate((node) => node.getBoundingClientRect().height);
  for (const height of seen.heights)
    expect(height).toBeGreaterThanOrEqual(Math.min(before, landed) - 1);
});

test('a table cell edits in place, Tab walks the cells and adds a row, and the table duplicates', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const table = host.locator('[data-block-id="table"]');
  const editor = table.locator('[contenteditable="true"]');
  const rows = () => page.evaluate(() => window.serveRows('table'));
  // A line feed an agent writes into a cell draws as a line break.
  await page.evaluate(() =>
    window.agentBatch([
      {
        op: 'table',
        id: 'table',
        action: 'set-cell',
        row: 'r1',
        column: 'use',
        text: '一行\n兩行',
      },
    ]),
  );
  const broken = table.locator('[data-cell-row="r1"][data-cell-column="use"]');
  await expect(broken.locator('br')).toHaveCount(1);
  await expect(broken).toHaveText('一行\n兩行', { useInnerText: true });
  const height = (await table.boundingBox())!.height;
  await table.getByText('一般文字').click();
  await expect(editor).toHaveCount(1);
  await expect(editor).toHaveText('一般文字');
  // The cell's editor draws in place: the table keeps its height.
  expect((await table.boundingBox())!.height).toBe(height);
  await editor.press('End');
  await editor.pressSequentially('和清單', { delay: 20 });
  await expect.poll(async () => (await rows())[1]!.cells!.use).toBe('一般文字和清單');
  expect(await page.evaluate(() => window.sent.at(-1))).toEqual({
    op: 'table',
    id: 'table',
    action: 'set-cell',
    row: 'r2',
    column: 'use',
    text: '一般文字和清單',
    base: '一般文字',
    overlap: 'both',
    autolink: true,
    markdown: true,
  });
  // An agent edits the same cell while the person types: both edits are kept.
  await editor.pressSequentially('！', { delay: 20 });
  await page.evaluate(() =>
    window.agentBatch([
      {
        op: 'table',
        id: 'table',
        action: 'set-cell',
        row: 'r2',
        column: 'use',
        text: '常用：一般文字和清單',
      },
    ]),
  );
  await expect.poll(async () => (await rows())[1]!.cells!.use).toBe('常用：一般文字和清單！');
  await expect(editor).toHaveText('常用：一般文字和清單！');
  // Tab and Shift+Tab walk the cells in reading order.
  await editor.press('Tab');
  await expect(editor).toHaveText('卡片／區段');
  await editor.press('Shift+Tab');
  await expect(editor).toHaveText('常用：一般文字和清單！');
  await editor.press('Tab');
  await editor.press('Tab');
  await expect(editor).toHaveText('唯一能放其他區塊的區塊');
  // Tab in the last cell adds a row, its first cell focused at once.
  await editor.press('Tab');
  await expect(table.locator('tbody tr')).toHaveCount(4);
  await expect(editor).toHaveText('');
  await editor.pressSequentially('圖片', { delay: 20 });
  await expect
    .poll(async () => (await rows()).map((row) => row.cells?.name))
    .toEqual(['小標題', '段落', '卡片／區段', '圖片']);
  // Esc selects the table; ⌘Z takes back the typing in the new row, as a step of its own (#6742),
  // then the added row.
  await editor.press('Escape');
  await expect(editor).toHaveCount(0);
  await expect(table).toHaveAttribute('data-selected', '');
  await page.keyboard.press('ControlOrMeta+z');
  await expect
    .poll(async () => (await rows()).map((row) => row.cells?.name ?? ''))
    .toEqual(['小標題', '段落', '卡片／區段', '']);
  await page.keyboard.press('ControlOrMeta+z');
  await expect(table.locator('tbody tr')).toHaveCount(3);
  await expect.poll(async () => (await rows()).length).toBe(3);
  // ⌘D: a copy right after it, with copies of its rows (new IDs, the same cells).
  await table.focus();
  await page.keyboard.press('ControlOrMeta+d');
  const tables = host.locator('[data-block-id]').filter({ has: page.getByRole('table') });
  await expect(tables).toHaveCount(2);
  const copy = tables.nth(1);
  await expect(copy.locator('tbody tr')).toHaveCount(3);
  await expect(copy.locator('tbody')).toHaveText((await table.locator('tbody').textContent())!);
  const copyId = (await copy.getAttribute('data-block-id'))!;
  const copied = () => page.evaluate((id) => window.serveRows(id), copyId);
  const cells = (await rows()).map((row) => row.cells);
  await expect.poll(async () => (await copied()).map((row) => row.cells)).toEqual(cells);
  expect((await copied()).map((row) => row.id)).not.toContain('r1');
  // The copy is selected; Enter on a selected table goes to its first cell.
  await expect(copy).toHaveAttribute('data-selected', '');
  await expect(table).not.toHaveAttribute('data-selected', '');
  await page.keyboard.press('Enter');
  await expect(copy.locator('[contenteditable="true"]')).toHaveText('小標題');
});

test('the row and column menus add and remove rows, and add, rename, move and remove columns', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const table = host.locator('[data-block-id="table"]');
  const ids = async () => (await page.evaluate(() => window.serveRows('table'))).map((r) => r.id);
  const names = async () =>
    (await page.evaluate(() => window.serveColumns('table'))).map((c) => c.name);
  const item = (name: string) => page.getByRole('menuitem', { name, exact: true });
  const headings = table.locator('thead .tmt-block-table-heading > span:first-child');
  // A row's ⋯ is quiet until the row is hovered.
  const rowMenu = table.getByRole('button', { name: 'Row 2 actions' });
  await expect(
    rowMenu.locator('xpath=ancestor::span[contains(@class, "tmt-block-table-action")]'),
  ).toHaveCSS('opacity', '0');
  await table.locator('tbody tr').nth(1).hover();
  await expect(
    rowMenu.locator('xpath=ancestor::span[contains(@class, "tmt-block-table-action")]'),
  ).toHaveCSS('opacity', '1');
  // Insert a row above row 2: its first cell opens at once.
  await rowMenu.click();
  await item('Insert a row above').click();
  await expect(table.locator('tbody tr')).toHaveCount(4);
  const editor = table.locator('[contenteditable="true"]');
  await expect(editor).toBeFocused();
  await editor.pressSequentially('清單', { delay: 20 });
  await expect.poll(ids).toHaveLength(4);
  const added = (await ids())[1]!;
  expect((await ids()).filter((id) => id !== added)).toEqual(['r1', 'r2', 'r3']);
  await expect
    .poll(async () => (await page.evaluate(() => window.serveRows('table')))[1]!.cells)
    .toEqual({ name: '清單' });
  // Remove it from its own menu; the open cell closes with it.
  await table.locator('tbody tr').nth(1).hover();
  await table.getByRole('button', { name: 'Row 2 actions' }).click();
  await item('Remove the row').click();
  await expect(table.locator('tbody tr')).toHaveCount(3);
  await expect(editor).toHaveCount(0);
  await expect.poll(ids).toEqual(['r1', 'r2', 'r3']);
  // Insert below the last row.
  await table.locator('tbody tr').nth(2).hover();
  await table.getByRole('button', { name: 'Row 3 actions' }).click();
  await item('Insert a row below').click();
  await expect.poll(async () => (await ids()).length).toBe(4);
  expect((await ids()).slice(0, 3)).toEqual(['r1', 'r2', 'r3']);
  await editor.press('Escape');

  // Columns: the first cannot move left; a table keeps one column.
  const columnMenu = (name: string) =>
    table.getByRole('button', { name: `Column actions: ${name}` });
  await columnMenu('區塊').click();
  await expect(item('Move left')).toBeDisabled();
  await expect(item('Move right')).toBeEnabled();
  await page.keyboard.press('Escape');
  // Add a column after 用途: its name field opens with the new name selected.
  await columnMenu('用途').click();
  await item('Add a column after').click();
  const field = table.getByRole('textbox', { name: 'Column name' });
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Column 3');
  await field.fill('備註');
  await field.press('Enter');
  await expect(field).toHaveCount(0);
  await expect.poll(names).toEqual(['區塊', '用途', '備註']);
  await expect(headings).toHaveText(['區塊', '用途', '備註']);
  // Move it left, then rename it; Esc in the name field keeps the old name.
  await columnMenu('備註').click();
  await item('Move left').click();
  await expect.poll(names).toEqual(['區塊', '備註', '用途']);
  await columnMenu('備註').click();
  await item('Rename').click();
  await field.fill('不要');
  await field.press('Escape');
  await expect(field).toHaveCount(0);
  await columnMenu('備註').click();
  await item('Rename').click();
  await field.fill('說明');
  await field.press('Enter');
  await expect.poll(names).toEqual(['區塊', '說明', '用途']);
  // A cell under the new column edits like any other; a click anywhere in the empty cell opens it.
  await table.locator('tbody tr').first().locator('td').first().click();
  await editor.pressSequentially('常用', { delay: 20 });
  const column = (await page.evaluate(() => window.serveColumns('table')))[1]!.id;
  await expect
    .poll(async () => (await page.evaluate(() => window.serveRows('table')))[0]!.cells?.[column])
    .toBe('常用');
  await editor.press('Escape');
  // Remove it; ⌘Z brings it back between the same columns, with its cells.
  await columnMenu('說明').click();
  await item('Remove the column').click();
  await expect.poll(names).toEqual(['區塊', '用途']);
  await expect(headings).toHaveText(['區塊', '用途']);
  await table.focus();
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(names).toEqual(['區塊', '說明', '用途']);
  await expect(table.locator('tbody tr').first()).toContainText('常用');
});

test('⌘Z in a table cell takes back the cell’s typing, never an earlier step elsewhere', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const rows = () => page.evaluate(() => window.serveRows('table'));
  const moves = () => page.evaluate(() => window.sent.filter((op) => op.op === 'move').length);
  // An earlier step elsewhere on the page: a block moved down from its menu.
  const first = host.locator('[data-block-id="first"]');
  await first.hover();
  await first.getByRole('button', { name: 'Block actions' }).click();
  await page
    .getByRole('menu', { name: 'Block actions' })
    .getByRole('menuitem', { name: /Move down/ })
    .click();
  await expect.poll(moves).toBe(1);
  const table = host.locator('[data-block-id="table"]');
  await table.getByText('一般文字').click();
  const editor = table.locator('[contenteditable="true"]');
  await editor.press(textEnd);
  await editor.pressSequentially('和清單', { delay: 20 });
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(async () => (await rows())[1]!.cells!.use).toBe('一般文字');
  await expect(editor).toHaveText('一般文字');
  // The move stays: ⌘Z took back the cell's typing only.
  expect(await moves()).toBe(1);
  await page.keyboard.press('ControlOrMeta+Shift+z');
  await expect.poll(async () => (await rows())[1]!.cells!.use).toBe('一般文字和清單');
  expect(await moves()).toBe(1);
});

test('an empty table offers Add a row, which adds one and focuses its first cell', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  await page.evaluate(() =>
    window.agentBatch([
      {
        op: 'insert',
        id: 'empty',
        type: 'table',
        parent: 'root',
        after: 'table',
        props: { label: '空表格', columns: [{ id: 'x', name: '項目' }] },
      },
    ]),
  );
  const empty = host.locator('[data-block-id="empty"]');
  const add = empty.getByRole('button', { name: 'Add a row' });
  await expect(add).toBeVisible();
  await add.click();
  const editor = empty.locator('[contenteditable="true"]');
  await expect(editor).toBeFocused();
  await editor.pressSequentially('第一列', { delay: 20 });
  await expect
    .poll(() => page.evaluate(() => window.serveRows('empty').map((row) => row.cells)))
    .toEqual([{ x: '第一列' }]);
  await expect(add).toHaveCount(0);
});

async function selectQuestionInFixture(page: import('@playwright/test').Page) {
  const host = await mountFixture(page, 'spec');
  const beforeQuestion = host.locator('[data-block-id="n4"]');
  await beforeQuestion.click();
  await expect(beforeQuestion.locator('[contenteditable="true"]')).toBeFocused();
  await page.keyboard.press('Escape');
  // Walk from the last numbered item past the work bundle and two page views.
  for (let step = 0; step < 4; step++) await page.keyboard.press('ArrowDown');
  const question = host.locator('[data-block-id="7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b"]');
  await expect(question).toHaveAttribute('data-selected', '');
  return { host, question };
}

test('Backspace keeps focus in the selected question’s Other answer (#6966)', async ({ page }) => {
  const { host, question } = await selectQuestionInFixture(page);
  const blockIds = () =>
    host
      .locator('[data-block-id]')
      .evaluateAll((blocks) => blocks.map((block) => block.getAttribute('data-block-id')));
  const before = await blockIds();
  const other = question.getByLabel('Other…', { exact: true });
  await other.check();
  const input = question.getByRole('textbox', { name: 'Other: your answer' });
  await expect(input).toBeFocused();

  await page.keyboard.press('Backspace');
  await expect(input).toBeFocused();
  await page.keyboard.type('ab');
  await page.keyboard.press('Backspace');
  await expect(input).toHaveValue('a');
  await page.keyboard.press('Backspace');
  await expect(input).toBeFocused({ timeout: 2000 });
  await expect(input).toHaveValue('');
  await page.keyboard.press('Backspace');
  await expect(input).toBeFocused();
  await expect(other).toBeChecked();
  await expect(input).toHaveAccessibleDescription('Enter a response for Other.');
  await expect(input).not.toHaveAttribute('aria-invalid');
  await page.keyboard.press('Enter');
  await expect(input).toHaveAttribute('aria-invalid', 'true');
  await expect(input).toBeFocused();
  await expect(question.getByRole('button', { name: 'Send' })).toBeDisabled();
  await page.keyboard.type('a');
  await expect(input).not.toHaveAttribute('aria-invalid');
  await page.keyboard.press('Backspace');
  await expect(input).not.toHaveAttribute('aria-invalid');
  await expect(input).toBeFocused();
  await expect(question).toHaveAttribute('data-selected', '');
  expect(await blockIds()).toEqual(before);
  expect(await page.evaluate(() => window.sent)).toEqual([]);
  expect(await page.evaluate(() => window.answers())).toEqual([]);
});

test('Backspace stays in an empty table column name field (#6966)', async ({ page }) => {
  const host = await mountFixture(page, 'spec');
  const table = host.locator('[data-block-id="table"]');
  await table.locator('tbody td').first().click();
  await expect(table.locator('[contenteditable="true"]')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(table).toHaveAttribute('data-selected', '');
  await table.getByRole('button', { name: 'Column actions: 區塊' }).click();
  await page.getByRole('menuitem', { name: 'Rename' }).click();
  const name = table.getByRole('textbox', { name: 'Column name' });
  await expect(name).toBeFocused();
  const before = await page.evaluate(() => window.sent);
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.type('a');
  await page.keyboard.press('Backspace');
  await expect(name).toHaveValue('');
  await page.keyboard.press('Backspace');
  await expect(name).toBeFocused();
  await expect(name).toHaveValue('');
  await expect(table).toHaveAttribute('data-selected', '');
  expect(await page.evaluate(() => window.sent)).toEqual(before);
});

for (const [width, theme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const)
  test(`a question block answers through the page discussion, bound to its question ${width} ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    const host = await mountFixture(page, 'spec');
    const question = host.locator('[data-block-id="7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b"]');
    await expect(question.getByRole('group', { name: '先做哪個區塊？' })).toBeVisible();
    // The built-in choice appears even on a question authored without Other.
    await expect(question.getByLabel('Other…')).toHaveCount(1);
    await question.getByLabel('圖片', { exact: true }).check();
    await question.scrollIntoViewIfNeeded();
    await page.mouse.move(0, 0);
    await question.screenshot({
      path: capturePath(`structured-question-${width}-${theme}-waiting.png`),
    });
    await question.getByRole('button', { name: /Send/ }).click();
    await expect
      .poll(() => page.evaluate(() => window.answers()))
      .toEqual([
        {
          body: 'Answer to “先做哪個區塊？”: 圖片\nPage: 區塊編輯器',
          questionId: '7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b',
        },
      ]);
    // The recorded answer stays in place at the card's height with Change answer, never folding
    // or shifting blocks below (#8043).
    await expect(question.getByRole('button', { name: 'Change answer' })).toBeVisible();
    await expect(question.getByLabel('圖片', { exact: true })).toBeChecked();
    await expect(question.getByLabel('圖片', { exact: true })).toBeDisabled();
    await page.mouse.move(0, 0);
    await question.screenshot({
      path: capturePath(`structured-question-${width}-${theme}-answered.png`),
    });
    // Answering never starts editing the block, and sends no block op.
    await expect(host.locator('[contenteditable="true"]')).toHaveCount(0);
    expect(await page.evaluate(() => window.sent)).toEqual([]);
  });

for (const [width, theme] of [
  [1440, 'light'],
  [390, 'dark'],
] as const)
  test(`an answer that did not reach its agent says so, and Ask again sends that answer once (#8111) ${width} ${theme}`, async ({
    page,
  }, info) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.goto(fixturePage);
    await page.evaluate(async () => {
      const path = '/test/structured-page-browser.tsx';
      (await import(path)).mount('spec', { failAsks: 2 });
    });
    const question = page.locator(
      '#structured-page-fixture [data-block-id="7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b"]',
    );
    const failure = question.getByTestId('recipient-failure');
    // With a recipient, the recorded answer names it.
    const answer = (choice: string) =>
      `Answer to “先做哪個區塊？”: ${choice}\nPage: 區塊編輯器\n@tmt-gui-lead`;
    const recorded = () =>
      page.evaluate(() => window.answers()).then((all) => all.map(({ body }) => body));
    const send = async (choice: string) => {
      await question.getByLabel(choice, { exact: true }).check();
      await question.getByRole('button', { name: 'Send', exact: true }).click();
      await expect(question.getByRole('button', { name: 'Change answer' })).toBeVisible();
    };

    await send('圖片');
    await expect(failure).toContainText('tmt-gui-lead · Not delivered');
    expect(await page.evaluate(() => window.asked)).toEqual([]);
    await question.scrollIntoViewIfNeeded();
    await page.mouse.move(0, 0);
    await question.screenshot({
      path: info.outputPath(`structured-question-${width}-${theme}-not-delivered.png`),
    });

    // A changed answer fails as well: one notice, for the answer on show.
    await question.getByRole('button', { name: 'Change answer' }).click();
    await send('問題');
    await expect.poll(recorded).toEqual([answer('圖片'), answer('問題')]);
    await expect(failure).toHaveCount(1);
    await failure.getByRole('button', { name: 'Ask again', exact: true }).click();
    await expect(failure).toHaveCount(0);
    expect(await page.evaluate(() => window.asked)).toEqual([
      { agent: 'tmt-gui-lead', comment: answer('問題') },
    ]);
    expect(await recorded()).toEqual([answer('圖片'), answer('問題')]);
  });

const answeredQuestion = '7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b';
for (const [width, theme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const)
  test(`a stored answer that its agent was never told of says so, and is sent once on request (#9353) ${width} ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.goto(fixturePage);
    // Another tab of this browser still sends the answer.
    await page.evaluate((id) => {
      const held = new Promise<void>((resolve) => Object.assign(window, { otherTabEnds: resolve }));
      void navigator.locks.request(
        `colab-answer-send:device-1:${id}`,
        { mode: 'shared' },
        () => held,
      );
    }, answeredQuestion);
    // What the page that closed noted on this device before its Send, unsealed as alpha.790 did.
    await page.evaluate(
      async ([id, body, machine]) => {
        const path = '/src/storage.ts';
        await (
          await import(path)
        ).record(`answer-ask:device-1:${'1'.repeat(32)}:${id}`, {
          body,
          agents: [
            {
              machine,
              agent: '50000000-0000-4000-8000-000000000003',
              agentName: 'tmt-gui-lead',
            },
          ],
        });
      },
      [
        answeredQuestion,
        'Answer to “先做哪個區塊？”: 圖片\nPage: 區塊編輯器\n@tmt-gui-lead',
        destination().machine,
      ],
    );
    await page.clock.install();
    await page.evaluate(async () => {
      const path = '/test/structured-page-browser.tsx';
      (await import(path)).mount('spec', {
        failAsks: 0,
        questionAnswered: '圖片',
        answeredTo: 'tmt-gui-lead',
      });
    });
    const question = page.locator(`#structured-page-fixture [data-block-id="${answeredQuestion}"]`);
    const failure = question.getByTestId('recipient-failure');
    await expect(question.locator('.tmt-block-question-answered')).toContainText('Not sent yet');
    await page.clock.runFor(10_000);
    await expect(failure).toHaveCount(0);
    await page.evaluate(() => (window as unknown as { otherTabEnds(): void }).otherTabEnds());
    await expect
      .poll(async () => {
        await page.clock.runFor(500);
        return failure.count();
      })
      .toBe(1);
    await expect(failure).toContainText('tmt-gui-lead · Not delivered');
    const line = question.locator('.tmt-block-question-answered');
    await expect(line).toContainText('Not delivered: 圖片');
    await expect(line).not.toContainText('✓');
    // Nothing goes by itself.
    expect(await page.evaluate(() => window.asked)).toEqual([]);
    await question.scrollIntoViewIfNeeded();
    await page.mouse.move(0, 0);
    await question.screenshot({
      path: capturePath(`9353-block-not-delivered-${width}-${theme}.png`),
    });
    const noted = () =>
      page.evaluate(async (id) => {
        const path = '/src/storage.ts';
        const storage = await import(path);
        return JSON.stringify(
          (await storage.record(`answer-ask:device-1:${'1'.repeat(32)}:${id}`)) ?? null,
        );
      }, answeredQuestion);
    expect(await noted()).toMatch(/^\{"nonce":/u);
    await failure.getByRole('button', { name: 'Ask again', exact: true }).click();
    await expect(failure).toHaveCount(0);
    await expect.poll(noted).toBe('null');
    await expect(line).toContainText('✓');
    expect(await page.evaluate(() => window.asked)).toEqual([
      {
        agent: 'tmt-gui-lead',
        comment: 'Answer to “先做哪個區塊？”: 圖片\nPage: 區塊編輯器\n@tmt-gui-lead',
      },
    ]);
    expect(await page.evaluate(() => window.answers())).toHaveLength(1);
  });

for (const [width, theme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const)
  test(`an answer whose delivery nobody could confirm asks again as the same Ask (#9404) ${width} ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.goto(fixturePage);
    const body = 'Answer to “先做哪個區塊？”: 圖片\nPage: 區塊編輯器\n@tmt-gui-lead';
    await page.evaluate(
      async ([id, body, machine]) => {
        const path = '/src/storage.ts';
        await (
          await import(path)
        ).record(`answer-ask:device-1:${'1'.repeat(32)}:${id}`, {
          body,
          agents: [
            { machine, agent: '50000000-0000-4000-8000-000000000003', agentName: 'tmt-gui-lead' },
          ],
        });
        const fixture = '/test/structured-page-browser.tsx';
        (await import(fixture)).mount('spec', {
          failAsks: 0,
          questionAnswered: '圖片',
          answeredTo: 'tmt-gui-lead',
          askUnconfirmed: true,
        });
      },
      [answeredQuestion, body, destination().machine],
    );
    const question = page.locator(`#structured-page-fixture [data-block-id="${answeredQuestion}"]`);
    const failure = question.getByTestId('recipient-failure');
    await expect(failure).toContainText('tmt-gui-lead · Delivery unconfirmed', { timeout: 15_000 });
    await expect(question.locator('.tmt-block-question-answered')).toContainText(
      'Delivery unconfirmed: 圖片',
    );
    expect(await page.evaluate(() => window.asked)).toEqual([]);
    await question.scrollIntoViewIfNeeded();
    await page.mouse.move(0, 0);
    await question.screenshot({ path: capturePath(`9404-block-${width}-${theme}.png`) });
    const again = failure.getByRole('button', { name: 'Ask again', exact: true });
    const beside = async () => {
      const [words, action, card] = await Promise.all(
        [failure.locator('.notice-line'), again, question].map(
          async (part) => (await part.boundingBox())!,
        ),
      );
      expect(Math.abs(words!.y + words!.height / 2 - action!.y - action!.height / 2)).toBeLessThan(
        1.5,
      );
      expect(words!.x + words!.width).toBeLessThanOrEqual(action!.x);
      expect(action!.x + action!.width).toBeLessThanOrEqual(card!.x + card!.width);
    };
    await beside();
    // A long agent name gives way; the state and the action stay.
    const name = failure.locator('.agent-chip-name');
    await name.evaluate((node) => (node.textContent = 'a-very-long-agent-name-'.repeat(8)));
    await beside();
    const chip = failure.locator('.agent-chip');
    await expect(chip).toHaveCSS('text-overflow', 'ellipsis');
    expect(await chip.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
    await question.screenshot({ path: capturePath(`9404-block-long-${width}-${theme}.png`) });
    // A short one has room, whatever font the system has.
    await name.evaluate((node) => (node.textContent = 'Atlas'));
    expect(await chip.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    await name.evaluate((node) => (node.textContent = 'tmt-gui-lead'));
    await failure.getByRole('button', { name: 'Ask again', exact: true }).click();
    await expect(failure).toHaveCount(0);
    await expect(question.locator('.tmt-block-question-answered')).toContainText('✓');
    expect(await page.evaluate(() => window.asked)).toEqual([
      { agent: 'tmt-gui-lead', comment: 'unconfirmed-ask-1' },
    ]);
  });

test('an answer from before stays answered, though no record of its Ask is there (#9353)', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await page.clock.install();
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', {
      failAsks: 0,
      questionAnswered: '圖片',
      answeredTo: 'tmt-gui-lead',
    });
  });
  const question = page.locator(`#structured-page-fixture [data-block-id="${answeredQuestion}"]`);
  const line = question.locator('.tmt-block-question-answered');
  await expect(line).toContainText('✓');
  for (let step = 0; step < 20; step++) {
    await page.clock.runFor(500);
    await expect(line).toHaveText(/^✓[^:]*圖片$/);
  }
  await expect(question.getByTestId('recipient-failure')).toHaveCount(0);
});

// QA-412: what is pressed is the control, and the block around it stays as it was.
test('a press on a control of a question never selects the block (#9465)', async ({ page }) => {
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', { failAsks: 0 });
  });
  const question = page.locator(`#structured-page-fixture [data-block-id="${answeredQuestion}"]`);
  const chosen = page.locator('#structured-page-fixture [data-chosen]');
  const controls = question.locator('.tmt-block-question-content').locator('label, button:enabled');
  await question.getByLabel('圖片', { exact: true }).check();
  // The last one is Send, which ends the question.
  const count = await controls.count();
  expect(count).toBeGreaterThan(4);
  for (let n = 0; n < count; n++) {
    const control = controls.nth(n);
    if (!(await control.isVisible())) continue;
    const name = (await control.innerText()) || (await control.getAttribute('aria-label')) || '';
    if (/^Send$/.test(name)) continue;
    await test.step(name, async () => {
      // The words, not the mark before them.
      const box = (await control.boundingBox())!;
      await control.click({ position: { x: box.width / 2, y: box.height / 2 } });
      await expect(chosen, name).toHaveCount(0);
      if (/fold|collapse/i.test((await control.getAttribute('class')) ?? '')) await control.click();
      await page.keyboard.press('Escape');
    });
  }
  await question.getByText('圖片', { exact: true }).click();
  await question.getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => page.evaluate(() => window.answers().length)).toBe(1);
  await expect(chosen).toHaveCount(0);
  // The block itself is still selected where it has no control.
  await question.locator('.tmt-block-question-mark').click();
  await expect(chosen).toHaveCount(1);
});

// No list of names: whatever a block draws that takes the focus, also one that comes later.
for (const content of ['spec', 'layout', 'charts', 'diagrams'])
  test(`a press on any control of the ${content} page never selects its block (#9465)`, async ({
    page,
  }) => {
    const host = await mountFixture(page, content);
    await expect(host.locator('[data-block-id]').first()).toBeVisible();
    // A diagram has its controls only once it is drawn or refused.
    if (content === 'diagrams') await allDrawn(page);
    const selecting = await host.evaluate(async (root) => {
      const frame = () => new Promise((done) => requestAnimationFrame(() => setTimeout(done)));
      const controls = [
        ...root.querySelectorAll<HTMLElement>(
          '[data-block-id] :is(label, button, input, select, textarea, summary, a[href], [contenteditable="true"], [role="button"], [role="tab"], [role="row"][tabindex])',
        ),
      ];
      const faults: string[] = [];
      let pressed = 0;
      for (const control of controls) {
        if (!control.isConnected || control.matches(':disabled')) continue;
        pressed++;
        // Its own work is not wanted here, only what the block makes of the press.
        const stay = (event: Event) => event.preventDefault();
        addEventListener('click', stay, { capture: true, once: true });
        control.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
        await frame();
        if (root.querySelector('[data-chosen]')) {
          faults.push(control.outerHTML.slice(0, 120));
          document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
          break;
        }
      }
      return { faults, pressed };
    });
    expect(selecting.faults).toEqual([]);
    if (content !== 'charts') expect(selecting.pressed).toBeGreaterThan(2);
  });

// QA-412: a field in a block has the caret for as long as the person types in it.
for (const field of ['Message', 'Other…'] as const)
  test(`${field} in a question takes every key, also in a selected block (#9465)`, async ({
    page,
  }) => {
    const host = await mountFixture(page, 'spec');
    const question = host.locator(`[data-block-id="${QUESTION}"]`);
    if (field === 'Message') await question.getByRole('button', { name: 'Discuss Mockup' }).click();
    else await question.getByText('Other…', { exact: true }).click();
    const input =
      field === 'Message'
        ? question.locator('.question-discuss-panel').getByRole('combobox', { name: 'Message' })
        : question.locator('textarea');
    const client = await page.context().newCDPSession(page);
    const letters = 'the quick brown fox jumps over it '.repeat(3);
    const type = async () => {
      await page.keyboard.type(letters);
      for (const text of ['ㄋ', 'ㄋㄧ', 'ㄋㄧˇ'])
        await client.send('Input.imeSetComposition', {
          text,
          selectionStart: text.length,
          selectionEnd: text.length,
        });
      await client.send('Input.insertText', { text: '你' });
      await expect(input).toBeFocused();
    };
    const words = () =>
      input.evaluate((node) =>
        node instanceof HTMLTextAreaElement ? node.value : (node.textContent ?? ''),
      );
    await input.click();
    await type();
    await expect(host.locator('[data-chosen]')).toHaveCount(0);
    expect(await words()).toContain(`${letters}你`);
    // Selected on purpose first, then a press into the field.
    await question.locator('.tmt-block-question-mark').click();
    await expect(question).toHaveAttribute('data-chosen');
    await input.click();
    await page.keyboard.press(textEnd);
    await type();
    expect((await words()).split(`${letters}你`)).toHaveLength(3);
  });

test('the message box keeps the caret while the answer above it is on its way (#9465)', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', { failAsks: 0, holdAnswers: true, holdAsks: true });
  });
  const question = page.locator(`#structured-page-fixture [data-block-id="${answeredQuestion}"]`);
  await question.getByRole('button', { name: 'Discuss', exact: true }).click();
  const input = question.getByRole('combobox', { name: 'Message' });
  await input.click();
  const box = await input.elementHandle();
  await question.getByText('圖片', { exact: true }).click();
  await question
    .locator('.tmt-block-question-actions')
    .getByRole('button', { name: 'Send' })
    .click();
  const typed = async (words: string) => {
    await page.keyboard.type(words, { delay: 10 });
    await expect(input).toContainText(words);
    await expect(input).toBeFocused();
    expect(await input.evaluate((node, first) => node === first, box)).toBe(true);
  };
  // Not stored yet, then stored and its agent not asked yet, then told.
  await input.click();
  await typed('first words ');
  const send = question.locator('.question-discuss-panel').getByRole('button', { name: 'Send' });
  await expect(send).toBeDisabled();
  await page.evaluate(() => window.releaseAnswers());
  await expect.poll(() => page.evaluate(() => window.answers().length)).toBe(1);
  await typed('and then more ');
  await page.evaluate(() => window.releaseAsks());
  await expect(send).toBeEnabled();
  await typed('and the end');
  await expect(input).toContainText('first words and then more and the end');
});

test('an answer is not called answered, and leaving asks first, until its agent was asked (#9353)', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', { failAsks: 0, holdAsks: true });
  });
  const leaveWarns = () =>
    page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })));
  const question = page.locator(`#structured-page-fixture [data-block-id="${answeredQuestion}"]`);
  const status = question.locator('.tmt-block-question-eyebrow');
  await question.getByLabel('圖片', { exact: true }).check();
  expect(await leaveWarns()).toBe(false);
  await question.getByRole('button', { name: 'Send', exact: true }).click();
  await expect.poll(() => page.evaluate(() => window.answers().length)).toBe(1);
  await expect(status).toContainText('Not sent yet');
  expect(await leaveWarns()).toBe(true);
  await page.evaluate(() => window.releaseAsks());
  await expect(status).toContainText('✓ Answered');
  expect(await leaveWarns()).toBe(false);
  expect(await page.evaluate(() => window.asked)).toHaveLength(1);
  await expect(question.getByTestId('recipient-failure')).toHaveCount(0);
});

for (const [width, theme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const)
  test(`a question asked again names its round and folds the earlier one with its answer (#7452) ${width} ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    const host = await mountFixture(page, 'spec');
    const id = '7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b';
    const question = host.locator(`[data-block-id="${id}"]`);
    await question.getByLabel('圖片', { exact: true }).check();
    await question.getByRole('button', { name: /Send/ }).click();
    const first = 'Answer to “先做哪個區塊？”: 圖片\nPage: 區塊編輯器';
    await expect
      .poll(() => page.evaluate(() => window.answers()))
      .toEqual([{ body: first, questionId: id }]);
    // The agent asks the next round in the same block, with the same title (as `question reask`).
    await page.evaluate(
      (id) =>
        window.agentBatch([
          {
            op: 'props',
            id,
            set: {
              round: 2,
              rounds: [
                {
                  round: 1,
                  title: '先做哪個區塊？',
                  kind: 'single',
                  choices: ['問題', '圖片', 'Mockup'],
                  description: '三個區塊都有規格。\n問題先做可以最早拿到回饋。',
                },
              ],
              choices: ['先做上傳', '先做檢視器'],
              description: '你選了**圖片**。哪一半先做？',
            },
            unset: [],
          },
        ]),
      id,
    );
    const card = question.getByRole('group', { name: '先做哪個區塊？' });
    // Round 2 waits for its own answer: round 1's answer is not this round's.
    await expect(card).toContainText('◆ Waiting for your answer · Round 2');
    // A new round, not an edit of the one answered: nothing asks to review a change.
    await expect(card.getByRole('alert')).toHaveCount(0);
    await expect(card.getByLabel('先做上傳', { exact: true })).toBeVisible();
    const fold = card.locator('.tmt-block-question-rounds details');
    await expect(fold.locator('summary')).toHaveText('Earlier rounds (1)');
    await expect(fold).not.toHaveAttribute('open');
    await fold.locator('summary').click();
    await expect(fold.getByRole('listitem')).toHaveText(['Round 1先做哪個區塊？圖片']);
    await card.getByLabel('先做上傳', { exact: true }).check();
    await question.scrollIntoViewIfNeeded();
    await page.mouse.move(0, 0);
    await question.screenshot({
      path: capturePath(`structured-question-${width}-${theme}-round-2.png`),
    });
    await card.getByRole('button', { name: /Send/ }).click();
    // The answer names its round; the first round's reads as it always did.
    await expect
      .poll(() => page.evaluate(() => window.answers()))
      .toEqual([
        { body: first, questionId: id },
        {
          body: 'Answer to “先做哪個區塊？” (round 2): 先做上傳\nPage: 區塊編輯器',
          questionId: id,
        },
      ]);
    await expect(card).toContainText('✓ Answered · Round 2');
    await expect(card.getByRole('button', { name: 'Change answer' })).toBeVisible();
    expect(await page.evaluate(() => window.sent)).toEqual([]);
  });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a filled table and its row and column menus at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const host = await mountFixture(page, 'spec');
      const table = host.locator('[data-block-id="table"]');
      // Filled: a third column the phone folds away, and long cells that wrap.
      await page.evaluate(() =>
        window.agentBatch([
          {
            op: 'table',
            id: 'table',
            action: 'add-column',
            column: { id: 'note', name: '備註', hideNarrow: true },
          },
          ...(
            [
              ['r1', '只有兩層'],
              ['r2', '行內只有粗體、斜體、行內程式碼、連結、@agent 和 @區塊'],
              ['r3', '只有一層，卡片裡不能再放卡片'],
            ] as const
          ).map(([row, text]) => ({
            op: 'table' as const,
            id: 'table',
            action: 'set-cell' as const,
            row,
            column: 'note',
            text,
          })),
        ]),
      );
      await expect(table.locator('thead th')).toHaveCount(4);
      await table.scrollIntoViewIfNeeded();
      const shot = async (name: string, below = 0) => {
        if (!captureForReview) return;
        const box = (await table.boundingBox())!;
        await page.screenshot({
          path: capturePath(`structured-table-${width}-${theme}-${name}.png`),
          clip: {
            x: 0,
            y: Math.max(0, box.y - 16),
            width,
            height: box.height + 32 + below,
          },
        });
      };
      await page.mouse.move(0, 0);
      await shot('filled');
      // Short labels never break while there is room: each row of the label columns is one line.
      const labels = table.locator('tbody th');
      const heights = await labels.evaluateAll((cells) =>
        cells.map((cell) => Math.round(cell.getBoundingClientRect().height)),
      );
      const line = await table
        .locator('tbody tr')
        .first()
        .evaluate((row) => Math.round(row.getBoundingClientRect().height));
      if (width === 1440) expect(heights).toEqual([line, heights[1], line]);
      // The label columns hug their content; the long 備註 column wraps in what is left.
      expect(
        await table
          .locator('thead th')
          .evaluateAll((cells) =>
            cells.slice(0, 3).map((cell) => getComputedStyle(cell).whiteSpace),
          ),
      ).toEqual(['nowrap', 'nowrap', 'normal']);
      // The phone folds the 備註 column; its cells stay in the DOM.
      const note = table.locator('thead th').nth(2);
      if (width === 390) await expect(note).toBeHidden();
      else await expect(note).toBeVisible();
      const weight = (name: string) =>
        page.getByRole('menuitem', { name }).evaluate((node) => getComputedStyle(node).fontWeight);
      await table.locator('tbody tr').nth(1).hover();
      await table.getByRole('button', { name: 'Row 2 actions' }).click();
      await expect(page.getByRole('menuitem', { name: 'Insert a row above' })).toBeVisible();
      await shot('row-menu', 200);
      const bodyWeight = await weight('Insert a row above');
      await page.keyboard.press('Escape');
      await table.getByRole('button', { name: 'Column actions: 用途' }).click();
      await expect(page.getByRole('menuitem', { name: 'Rename' })).toBeVisible();
      await shot('column-menu', 260);
      // The menu in a heading cell draws at the same weight as the one in a body cell.
      expect(await weight('Rename')).toBe(bodyWeight);
      await page.keyboard.press('Escape');
      const boxes = () =>
        table.locator('thead th').evaluateAll((cells) =>
          cells.map((cell) => {
            const box = cell.getBoundingClientRect();
            return [box.x, box.width, box.height].map(Math.round);
          }),
        );
      const resting = await boxes();
      await table.getByRole('button', { name: 'Column actions: 用途' }).click();
      await page.getByRole('menuitem', { name: 'Rename' }).click();
      const field = table.getByRole('textbox', { name: 'Column name' });
      await expect(field).toBeFocused();
      // The field takes the heading's own box: no column moves or grows.
      expect(await boxes()).toEqual(resting);
      await shot('rename');
      await page.keyboard.press('Escape');
      // Density (#6196): roomy is the default and today's look; compact is the token step down.
      const cell = () =>
        table
          .locator('tbody td')
          .first()
          .evaluate((node) => {
            const style = getComputedStyle(node);
            return {
              padding: style.padding,
              size: style.fontSize,
              line: style.lineHeight,
              row: Math.round(node.closest('tr')!.getBoundingClientRect().height),
            };
          });
      const slot = table.locator('[data-slot="table-block"]');
      await expect(slot).toHaveAttribute('data-density', 'roomy');
      const roomy = await cell();
      expect(roomy).toMatchObject({ padding: '8px 12px 8px 0px', size: '15px', line: '24px' });
      // Row heights are whole-pixel rounding of the computed box above (Linux CI draws 42px where
      // macOS draws 41px), so they hold within a pixel; the computed values are exact.
      if (width === 1440) expect(Math.abs(roomy.row - 41)).toBeLessThanOrEqual(1);
      await page.evaluate(() =>
        window.agentBatch([{ op: 'props', id: 'table', set: { density: 'compact' }, unset: [] }]),
      );
      await expect(slot).toHaveAttribute('data-density', 'compact');
      const compact = await cell();
      expect(compact).toMatchObject({ padding: '4px 12px 4px 0px', size: '14px', line: '19.6px' });
      // 19.6px text plus 8px padding is 29px; a writer's row menu button (24px, in its padded cell)
      // holds the row at 32px.
      if (width === 1440) {
        expect(Math.abs(compact.row - 32)).toBeLessThanOrEqual(1);
        expect(compact.row).toBeLessThan(roomy.row);
      }
      await page.mouse.move(0, 0);
      await shot('compact');
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`the spec page draws read-only and mid-typing at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await servePageRuntime(page);
      const host = await mountFixture(page, 'spec');
      await expect(host.locator('[data-block-id]')).toHaveCount(24);
      await expect(host.getByRole('table')).toContainText('唯一能放其他區塊的區塊');
      // A mockup starts once it is near the view (the start queue, gui-smooth).
      await host.locator('[data-block-id="mock"]').scrollIntoViewIfNeeded();
      // The mockup's frame has drawn its page.
      await expect(
        host
          .locator('[data-block-id="mock"]')
          .frameLocator('iframe')
          .getByRole('heading', { name: '手機上的區塊選單' }),
      ).toBeVisible();
      // ...and taken its page's height.
      await expect
        .poll(
          async () => (await host.locator('[data-block-id="mock"] iframe').boundingBox())!.height,
        )
        .toBeGreaterThan(40);
      // A full-page capture does not paint a sandboxed (cross-origin) frame: the mockup is captured
      // on its own, in view.
      await host.locator('[data-block-id="mock"]').scrollIntoViewIfNeeded();
      await page.mouse.move(0, 0);
      // Each stage theme: the viewer's (the app's), then the stage's own Light and Dark.
      const mock = host.locator('[data-block-id="mock"]');
      const toolbar = await mock.locator('.tmt-block-mockup-toolbar').boundingBox();
      const stage = await mock.locator('.tmt-block-mockup-viewport').boundingBox();
      // The well's 16px inset under the toolbar's rule (#7244).
      expect(Math.round(stage!.y - (toolbar!.y + toolbar!.height))).toBe(16);
      const html = mock.frameLocator('iframe').locator('html');
      for (const stage of ['Viewer', 'Light', 'Dark'] as const) {
        if (stage !== 'Viewer')
          await mock
            .getByRole('group', { name: 'Theme' })
            .getByRole('button', { name: stage })
            .click();
        // The frame paints the theme once its page's scheme follows it.
        const painted = stage === 'Viewer' ? theme : stage.toLowerCase();
        await expect(html).toHaveAttribute('data-theme', painted);
        await expect(html).toHaveAttribute('data-colab-scheme', painted);
        await expect
          .poll(() => mock.locator('iframe').evaluate((node) => (node as HTMLElement).offsetHeight))
          .toBeGreaterThan(40);
        await page.mouse.move(0, 0);
        await mock.screenshot({
          path: capturePath(`structured-${width}-${theme}-mockup-${stage.toLowerCase()}.png`),
        });
      }
      // Dark pressed again follows the viewer once more.
      await mock
        .getByRole('group', { name: 'Theme' })
        .getByRole('button', { name: 'Dark' })
        .click();
      await expect(html).toHaveAttribute('data-theme', theme);
      await page.evaluate(() => scrollTo(0, 0));
      await expect(host.locator('[contenteditable="true"]')).toHaveCount(0);
      if (captureForReview)
        await page.screenshot({
          path: capturePath(`structured-${width}-${theme}-read.png`),
          fullPage: true,
        });
      await host.locator('[data-block-id="long"]').click();
      const editor = host.locator('[data-block-id="long"] [contenteditable="true"]');
      await editor.press(textEnd);
      await editor.pressSequentially('我正在打', { delay: 20 });
      // The pointer leaves, so only the typed-in block shows a tint.
      await page.mouse.move(0, 0);
      await expect(editor).toContainText('頁面的字排在前面。我正在打');
      if (captureForReview)
        await page.screenshot({
          path: capturePath(`structured-${width}-${theme}-typing.png`),
          fullPage: true,
        });
      // Enter at the end makes an empty paragraph; / there opens the insert menu.
      await editor.press('End');
      await editor.press('Enter');
      const empty = host.locator('[contenteditable="true"]');
      await expect(empty).toHaveText('');
      await empty.press('/');
      await empty.pressSequentially('t', { delay: 20 });
      await expect(page.getByRole('listbox', { name: 'Insert a block' })).toBeVisible();
      await page.mouse.move(0, 0);
      // The window as the person sees it: a phone sheet is fixed to the viewport, not the page.
      if (captureForReview)
        await page.screenshot({ path: capturePath(`structured-${width}-${theme}-insert.png`) });
      // Esc closes the menu, Esc again selects the block; the table is selected and deleted.
      await empty.press('Escape');
      await empty.press('Escape');
      await page.keyboard.press('ArrowDown');
      await expect(host.locator('[data-block-id="table"]')).toHaveAttribute('data-selected', '');
      if (captureForReview)
        await page.screenshot({ path: capturePath(`structured-${width}-${theme}-selected.png`) });
      await page.keyboard.press('Delete');
      await expect(page.getByRole('status').filter({ hasText: 'Deleted 1 block' })).toBeVisible();
      if (captureForReview)
        await page.screenshot({ path: capturePath(`structured-${width}-${theme}-deleted.png`) });
      // The block menu on the selected block from the menu key (the phone shows the sheet).
      await page.keyboard.press('Shift+F10');
      await expect(page.getByRole('menu', { name: 'Block actions' })).toBeVisible();
      if (captureForReview)
        await page.screenshot({ path: capturePath(`structured-${width}-${theme}-blockmenu.png`) });
      await page.keyboard.press('Escape');
      if (width === 1440) {
        // Dragging the long paragraph by its grip, held over the list.
        const long = host.locator('[data-block-id="long"]');
        await long.hover();
        const grip = (await long.locator('[data-grip]').boundingBox())!;
        const over = (await host.locator('[data-block-id="l2"]').boundingBox())!;
        await page.mouse.move(grip.x + grip.width / 2, grip.y + grip.height / 2);
        await page.mouse.down();
        await page.mouse.move(grip.x + 4, over.y + over.height - 2, { steps: 8 });
        await expect(host.locator('[data-slot="block-drop"]')).toHaveCount(1);
        await expect(host.locator('[data-slot="block-ghost"]')).toBeVisible();
        if (captureForReview)
          await page.screenshot({ path: capturePath(`structured-${width}-${theme}-drag.png`) });
        // Over the card's middle the block would go into it: the card takes the selection tint.
        const card = (await host.locator('[data-block-id="card"]').boundingBox())!;
        await page.mouse.move(grip.x + 4, card.y + card.height / 2, { steps: 8 });
        await expect(host.locator('[data-block-id="card"]')).toHaveAttribute('data-selected', '');
        if (captureForReview)
          await page.screenshot({
            path: capturePath(`structured-${width}-${theme}-drag-card.png`),
          });
        await page.keyboard.press('Escape');
        await page.mouse.up();
        await expect(host.locator('[data-slot="block-drop"]')).toHaveCount(0);
      }
    });

/** A new question block from the insert menu after the spec page's first paragraph, its editor
 * open. */
async function insertQuestion(page: import('@playwright/test').Page) {
  const host = await mountFixture(page, 'spec');
  // Enter at the end of a paragraph, then / in the new empty one.
  await host.locator('[data-block-id="first"]').click();
  const editor = host.locator('[contenteditable="true"]');
  await editor.press(textEnd);
  await editor.press('Enter');
  await expect(editor).toHaveText('');
  await editor.press('/');
  await editor.pressSequentially('q', { delay: 20 });
  const menu = page.getByRole('listbox', { name: 'Insert a block' });
  await expect(menu.getByRole('option')).toHaveText([
    'QuestionChoices or a short answer/q',
    'QuoteQuoted passage>',
  ]);
  await expect(menu.getByRole('option', { selected: true })).toHaveText(
    'QuestionChoices or a short answer/q',
  );
  await editor.press('Enter');
  const edit = host.getByRole('group', { name: 'Edit question' });
  await expect(edit.getByLabel('Question')).toBeFocused();
  const id = await edit.evaluate((node) =>
    node.closest('[data-block-id]')!.getAttribute('data-block-id')!,
  );
  return { host, edit, id, block: host.locator(`[data-block-id="${id}"]`) };
}

test('a person inserts, edits, answers and deletes a question block (#6194)', async ({ page }) => {
  const { host, edit, id, block } = await insertQuestion(page);
  const sent = () => page.evaluate(() => window.sent);
  await expect.poll(sent).toContainEqual(
    expect.objectContaining({
      op: 'insert',
      id,
      type: 'question',
      props: { kind: 'single', choices: [], other: true },
    }),
  );
  // The recipient is named, read-only: the page's creator.
  await expect(edit).toContainText('Answers go to gui-2');
  // Enter on the title goes to the description. Done does not close a question without one; Esc
  // does, and the card then tells a writer (never a reader) what is missing (#7436).
  await edit.getByLabel('Question').fill('先做哪一種？');
  await edit.getByLabel('Question').press('Enter');
  await expect(edit.getByLabel('Description')).toBeFocused();
  await edit.getByRole('button', { name: 'Done' }).click();
  await expect(edit.getByRole('alert')).toHaveText(
    'Add a description: the background for this decision.',
  );
  await expect(edit.getByLabel('Description')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(edit).toHaveCount(0);
  const missing = block.locator('.tmt-block-question-description[data-missing]');
  await expect(missing).toContainText('No description yet.');
  await page.evaluate(() => window.stopEdits(true));
  await expect(missing).toHaveCount(0);
  await page.evaluate(() => window.stopEdits(false));
  // A copy keeps the title, and undo takes it away again (#8835).
  const notice = host.locator('[data-slot="block-toast"]');
  const questions = await host.locator('.tmt-block-question').count();
  await block.hover();
  await block.getByRole('button', { name: 'Block actions' }).click();
  await page.getByRole('menuitem', { name: /Duplicate/ }).click();
  await expect(host.locator('.tmt-block-question')).toHaveCount(questions + 1);
  await expect(host.locator('.tmt-block-question').filter({ hasText: '先做哪一種？' })).toHaveCount(
    2,
  );
  // The copy goes out after the change before it, and only once.
  const inserts = async () =>
    (await sent()).filter((op) => op.op === 'insert' && op.type === 'question');
  await expect.poll(async () => (await inserts()).length).toBeGreaterThan(1);
  await page.evaluate(() => window.settleEdits());
  expect(await inserts()).toHaveLength(2);
  expect((await inserts())[1]).not.toHaveProperty('text');
  await page.keyboard.press('ControlOrMeta+z');
  await expect(host.locator('.tmt-block-question')).toHaveCount(questions);
  await missing.getByRole('button', { name: 'Add a description' }).click();
  await expect(edit.getByLabel('Description')).toBeFocused();
  await page.keyboard.type('兩種都有規格。');
  await page.keyboard.press('Enter');
  await page.keyboard.type('表格先做可以解鎖匯入。');
  await edit.getByRole('button', { name: 'Done' }).click();
  await expect(edit).toHaveCount(0);
  const described = block.locator('.tmt-block-question-description');
  await expect(described).toHaveText('兩種都有規格。\n表格先做可以解鎖匯入。', {
    useInnerText: true,
  });
  // Everything since is saved too, and no second copy came late.
  await page.evaluate(() => window.settleEdits());
  expect(await inserts()).toHaveLength(2);
  // ⌘Z cannot take a first description back, since a question keeps it: the page says so and
  // sends nothing, so the card never shows "No description yet". The next ⌘Z goes on to the step
  // before it, the title, and ⌘⇧Z makes that again.
  await host.evaluate((root, id) => {
    new MutationObserver(() => {
      if (root.hasAttribute('data-saw-missing')) return;
      if (root.querySelector(`[data-block-id="${id}"] [data-missing]`))
        root.setAttribute('data-saw-missing', '');
    }).observe(root, { childList: true, subtree: true, attributes: true });
  }, id);
  await block.focus();
  await page.keyboard.press('ControlOrMeta+z');
  await expect(notice).toHaveText('A question keeps its description. Edit it to change it.');
  await expect(described).toHaveText('兩種都有規格。\n表格先做可以解鎖匯入。', {
    useInnerText: true,
  });
  await page.keyboard.press('ControlOrMeta+z');
  await expect.poll(() => page.evaluate((id) => window.serveText(id), id)).toBe('');
  await page.keyboard.press('ControlOrMeta+Shift+z');
  await expect.poll(() => page.evaluate((id) => window.serveText(id), id)).toBe('先做哪一種？');
  await expect(host).not.toHaveAttribute('data-saw-missing');
  expect(await page.evaluate((id) => window.serveProps(id)?.description, id)).toBe(
    '兩種都有規格。\n表格先做可以解鎖匯入。',
  );
  // Block actions reopen the editor; Esc closes it.
  const reopen = async () => {
    await block.hover();
    await block.getByRole('button', { name: 'Block actions' }).click();
    await page.getByRole('menuitem', { name: 'Edit question', exact: true }).click();
    await expect(edit.getByLabel('Question')).toBeFocused();
  };
  await reopen();
  // Add a choice makes the first; Enter on a choice adds the next.
  await edit.getByRole('button', { name: 'Add a choice' }).click();
  await expect(edit.getByLabel('Choice 1', { exact: true })).toBeFocused();
  await page.keyboard.type('表格');
  await page.keyboard.press('Enter');
  await expect(edit.getByLabel('Choice 2', { exact: true })).toBeFocused();
  await page.keyboard.type('圖片');
  await page.keyboard.press('Enter');
  // Backspace in the new empty choice removes it and returns to the one before.
  await page.keyboard.press('Backspace');
  await expect(edit.getByLabel('Choice 3', { exact: true })).toHaveCount(0);
  await expect(edit.getByLabel('Choice 2', { exact: true })).toBeFocused();
  await expect(edit.getByText('Other…')).toBeVisible();
  await edit.getByRole('button', { name: 'Several' }).click();
  await expect(edit.getByRole('button', { name: 'Several' })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  await edit.getByRole('button', { name: 'Done' }).click();
  await expect(edit).toHaveCount(0);
  await expect
    .poll(() => page.evaluate((id) => window.serveProps(id), id))
    .toEqual({
      kind: 'multiple',
      choices: ['表格', '圖片'],
      other: true,
      description: '兩種都有規格。\n表格先做可以解鎖匯入。',
    });
  expect(await page.evaluate((id) => window.serveText(id), id)).toBe('先做哪一種？');
  // The card draws the description under the title, with its lines.
  await expect(described).toHaveText('兩種都有規格。\n表格先做可以解鎖匯入。', {
    useInnerText: true,
  });
  await expect(block.getByRole('button', { name: 'Edit question' })).toHaveCount(0);
  await reopen();
  await page.keyboard.press('Escape');
  await expect(edit).toHaveCount(0);
  // A title past its limit says so before any write and is not sent; the text stays in the field.
  await reopen();
  const long = '題'.repeat(201);
  await edit.getByLabel('Question').fill(long);
  await expect(edit.getByRole('alert')).toContainText(
    'Keep the question to 200 characters (now 201).',
  );
  await edit.getByRole('button', { name: 'Done' }).click();
  await expect(edit.getByLabel('Question')).toHaveValue(long);
  expect(await page.evaluate((id) => window.serveText(id), id)).toBe('先做哪一種？');
  await edit.getByLabel('Question').fill('先做哪一種？');
  // A description the serve refuses stays in the editor, which stays open; Done sends it again.
  await page.evaluate(() => window.refuseBatch('unavailable'));
  await edit.getByLabel('Description').fill('改過的說明。');
  await edit.getByRole('button', { name: 'Done' }).click();
  await expect(edit.getByRole('alert')).toContainText('The description was not saved.');
  await expect(edit.getByLabel('Description')).toHaveValue('改過的說明。');
  await edit.getByRole('button', { name: 'Done' }).click();
  await expect(edit).toHaveCount(0);
  await expect
    .poll(() => page.evaluate((id) => window.serveProps(id)?.description, id))
    .toBe('改過的說明。');
  // The answer card sends to the creator through the discussion.
  const card = block.getByRole('group', { name: '先做哪一種？' });
  await card.getByLabel('圖片', { exact: true }).check();
  await card.getByRole('button', { name: /Send/ }).click();
  await expect
    .poll(() => page.evaluate(() => window.answers()))
    .toContainEqual(expect.objectContaining({ questionId: id }));
  // Opened again to change it, the form holds the answer given, so adding a choice keeps the
  // first (#6749).
  const change = block.getByRole('button', { name: 'Change answer' });
  await expect(change).toBeVisible();
  await change.click();
  await expect(card.getByLabel('圖片', { exact: true })).toBeChecked();
  await expect(card.getByLabel('表格', { exact: true })).not.toBeChecked();
  await card.getByLabel('表格', { exact: true }).check();
  await expect(card.getByLabel('圖片', { exact: true })).toBeChecked();
  // The block menu deletes it, with its Undo line.
  await block.hover();
  await host.getByRole('button', { name: 'Block actions' }).click();
  await page
    .getByRole('menu', { name: 'Block actions' })
    .getByRole('menuitem', { name: /Delete/ })
    .click();
  await expect(block).toHaveCount(0);
  await expect.poll(sent).toContainEqual({ op: 'delete', id });
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a question's editor keeps the waiting card's box at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const { edit, id, block } = await insertQuestion(page);
      const shot = async (name: string) => {
        await page.mouse.move(0, 0);
        await block.scrollIntoViewIfNeeded();
        await block.screenshot({
          path: capturePath(`structured-question-${width}-${theme}-${name}.png`),
        });
      };
      await shot('editor-empty');
      await edit.getByLabel('Question').fill('先做哪個區塊？');
      await edit.getByLabel('Question').press('Enter');
      // Without a description: what Done says, then what a writer and a reader see at rest.
      await edit.getByRole('button', { name: 'Done' }).click();
      await expect(edit.getByRole('alert')).toBeVisible();
      await shot('editor-required');
      await page.keyboard.press('Escape');
      await expect(block.getByRole('button', { name: 'Add a description' })).toBeVisible();
      await shot('missing-writer');
      await page.evaluate(() => window.stopEdits(true));
      await expect(block.getByRole('button', { name: 'Add a description' })).toHaveCount(0);
      await shot('missing-reader');
      await page.evaluate(() => window.stopEdits(false));
      await block.getByRole('button', { name: 'Add a description' }).click();
      await page.keyboard.type('三個區塊都有規格。');
      await page.keyboard.press('Enter');
      await page.keyboard.type('表格先做可以解鎖匯入。');
      await edit.getByRole('button', { name: 'Add a choice' }).click();
      for (const choice of ['表格', '圖片', '提示框']) {
        await page.keyboard.type(choice);
        await page.keyboard.press('Enter');
      }
      await page.keyboard.press('Backspace');
      await shot('editing');
      // The same question at rest: the box is as wide, with the same padding and type.
      const box = async (selector: string) =>
        block
          .locator(selector)
          .first()
          .evaluate((node) => {
            const style = getComputedStyle(node);
            const rect = node.getBoundingClientRect();
            return { width: rect.width, padding: style.padding, font: style.font };
          });
      const editing = {
        section: await box('.tmt-block-question'),
        title: await box('h3'),
      };
      // An unfocused choice reads as the card's choice; Done is below the kind, at the left.
      const chip = (selector: string) =>
        block
          .locator(selector)
          .first()
          .evaluate((node) => {
            const style = getComputedStyle(node);
            return { weight: style.fontWeight, size: style.fontSize, color: style.color };
          });
      const editingChip = await chip('.tmt-block-question-choice-edit');
      const kind = (await edit.getByRole('group', { name: 'Answer type' }).boundingBox())!;
      const doneBox = (await edit.getByRole('button', { name: 'Done' }).boundingBox())!;
      expect(doneBox.y).toBeGreaterThanOrEqual(kind.y + kind.height);
      await edit.getByRole('button', { name: 'Done' }).click();
      await expect(block.getByRole('group', { name: '先做哪個區塊？' })).toBeVisible();
      await shot('rest');
      expect({ section: await box('.tmt-block-question'), title: await box('h3') }).toEqual(
        editing,
      );
      expect(await chip('.tmt-block-question-choices label')).toEqual(editingChip);
      // The title is the DS card title, a space-s step under the meta line (#6257).
      const heading = await block.locator('h3').evaluate((node) => {
        const style = getComputedStyle(node);
        const token = (name: string) => {
          const probe = document.createElement('div');
          probe.style.width = `var(${name})`;
          node.append(probe);
          const value = getComputedStyle(probe).width;
          probe.remove();
          return value;
        };
        return {
          size: style.fontSize === token('--tmt-ui-card-title-size'),
          gap: style.marginTop === token('--tmt-ui-space-s'),
          weight: style.fontWeight === style.getPropertyValue('--tmt-ui-card-title-weight').trim(),
        };
      });
      expect(heading).toEqual({ size: true, gap: true, weight: true });
      const sendBox = (await block.getByRole('button', { name: 'Send' }).boundingBox())!;
      expect(sendBox.x).toBe(doneBox.x);
      expect(sendBox.height).toBe(doneBox.height);
      await expect(block.getByRole('button', { name: 'Edit question' })).toHaveCount(0);
      // 20 choices and a long title, from an agent once this tab's edits have committed.
      await expect
        .poll(() => page.evaluate((id) => window.serveProps(id)?.choices, id))
        .toEqual(['表格', '圖片', '提示框']);
      await page.evaluate(
        (id) =>
          window.agentBatch([
            {
              op: 'text',
              id,
              set: '這一題的題目很長：先做哪一個區塊，才能讓 agent 和人在同一頁上一起編輯、拖曳和回答，又不會讓版面跑掉？',
              base: '先做哪個區塊？',
            },
            {
              op: 'props',
              id,
              set: {
                choices: Array.from({ length: 20 }, (_, n) => `選項 ${n + 1}`),
                description:
                  '背景：這一頁同時給 agent 和人編輯，所以區塊的順序會影響每個人第一眼看到的內容。\n表格：可以直接匯入現有的清單，但手機上需要橫向捲動。\n圖片：最容易看懂，但需要先決定上傳大小的上限。\nLong Latin text wraps too: the description keeps its line breaks and never widens the card, whatever the viewport is.',
              },
              unset: [],
            },
          ]),
        id,
      );
      await expect(block.getByLabel('選項 20', { exact: true })).toBeVisible();
      await shot('full-rest');
      await expect(block.getByRole('button', { name: 'Edit question' })).toHaveCount(0);
      await block.hover();
      await block.getByRole('button', { name: 'Block actions' }).click();
      await page.getByRole('menuitem', { name: 'Edit question', exact: true }).click();
      const open = block.getByRole('group', { name: 'Edit question' });
      await expect(open.getByLabel('Choice 20', { exact: true })).toHaveValue('選項 20');
      // At the limit there is no Add a choice.
      await expect(open.getByRole('button', { name: 'Add a choice' })).toHaveCount(0);
      await shot('full-editing');
    });

const IMAGE_C = 'c3d4e5f6-0000-4000-8000-000000000003';
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`an image block draws only the page's attachments, in the spec's states, at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const outside: string[] = [];
      await page.route('https://example.com/**', (route) => {
        outside.push(route.request().url());
        return route.abort();
      });
      // Loading: the reads wait, so each held image is its grey tile.
      await page.goto(fixturePage);
      await page.evaluate(async () => {
        const path = '/test/structured-page-browser.tsx';
        (await import(path)).mount('spec');
        window.holdImages();
      });
      const host = page.locator('#structured-page-fixture');
      const pics = host.locator('[data-block-id="pics"]');
      await pics.scrollIntoViewIfNeeded();
      const shot = async (name: string) => {
        await page.mouse.move(0, 0);
        await pics.screenshot({
          path: capturePath(`structured-image-${width}-${theme}-${name}.png`),
        });
      };
      const tile = (alt: string) => pics.getByRole('group', { name: alt, exact: true });
      const slot = (locator: import('@playwright/test').Locator) =>
        locator.evaluate((node) => Math.round(node.getBoundingClientRect().height));
      await expect(pics.locator('.tmt-block-image-placeholder')).toHaveCount(3);
      await shot('loading');
      await page.evaluate(() => window.releaseImages());
      // Ready: the two attachments draw from the read; the outside URL is a not-found tile.
      const drawn = pics.locator('img');
      await expect(drawn).toHaveCount(2);
      await expect
        .poll(() =>
          drawn.evaluateAll((nodes) => nodes.map((n) => (n as HTMLImageElement).naturalWidth)),
        )
        .toEqual([320, 320]);
      await expect(drawn.first()).toHaveAttribute('alt', '插入選單的草圖');
      // No alt text: the caption stands in.
      await expect(drawn.nth(1)).toHaveAttribute('alt', '手機上的把手');
      await expect(drawn.first()).toHaveAttribute('src', /^blob:/);
      // Any other source: never fetched, an honest not-found tile in the image's slot, no Retry.
      await expect(tile('外部圖片')).toHaveText('Image not shown on this page');
      await expect(tile('外部圖片').getByRole('button')).toHaveCount(0);
      // The failed tile is a frame as tall as an image's frame (#7310).
      expect(await slot(tile('外部圖片'))).toBe(
        await slot(pics.locator('figure > button').first()),
      );
      expect((await page.evaluate(() => window.imageReads)).sort()).toEqual([
        'a1b2c3d4-0000-4000-8000-000000000001',
        'b2c3d4e5-0000-4000-8000-000000000002',
      ]);
      // Captions and a failed tile's copy are the small secondary caption.
      const caption = await pics
        .locator('figcaption')
        .first()
        .evaluate((node) => {
          const style = getComputedStyle(node);
          const probe = document.createElement('span');
          probe.style.color = 'var(--tmt-ui-color-secondary)';
          node.append(probe);
          const secondary = getComputedStyle(probe).color;
          probe.remove();
          return {
            size: style.fontSize,
            weight: style.fontWeight,
            secondary: style.color === secondary,
          };
        });
      expect(caption).toEqual({ size: '12px', weight: '400', secondary: true });
      expect(
        await tile('外部圖片').evaluate((node) => [
          getComputedStyle(node).fontSize,
          getComputedStyle(node).fontWeight,
        ]),
      ).toEqual(['12px', '400']);
      // Every image tile wears the mockup block's frame, its border, radius and edge, and holds its
      // image as the mockup's well holds its stage: the same inset and surface. The caption sits
      // below the frame (#7310).
      const frame = (locator: import('@playwright/test').Locator) =>
        locator.evaluate((node) => {
          const style = getComputedStyle(node);
          return [
            style.borderTopWidth,
            style.borderTopStyle,
            style.borderTopColor,
            style.borderBottomColor,
            style.borderTopLeftRadius,
          ];
        });
      const well = (locator: import('@playwright/test').Locator) =>
        locator.evaluate((node) => {
          const style = getComputedStyle(node);
          return [style.paddingTop, style.paddingLeft, style.backgroundColor];
        });
      const mock = host.locator('[data-block-id="mock"]');
      const mockup = await frame(mock.locator('.tmt-block-mockup'));
      const inset = await well(mock.locator('.tmt-block-mockup-well'));
      expect(mockup[0]).toBe('1px');
      expect(inset[0]).toBe('16px');
      for (const framed of [pics.locator('figure > button').first(), tile('外部圖片')]) {
        expect(await frame(framed)).toEqual(mockup);
        expect(await well(framed)).toEqual(inset);
      }
      const first = pics.locator('figure').first();
      const shown = (await first.locator('> button').boundingBox())!;
      expect((await first.locator('figcaption').boundingBox())!.y).toBeGreaterThanOrEqual(
        shown.y + shown.height,
      );
      await shot('grid');
      // A carousel with a failed read in the middle, and a file the page does not hold.
      await page.evaluate(
        ({ failing }) =>
          window.agentBatch([
            {
              op: 'props',
              id: 'pics',
              set: {
                layout: 'carousel',
                images: [
                  { src: 'colab-attachment:a1b2c3d4', alt: '插入選單的草圖', caption: '插入選單' },
                  { src: `colab-attachment:${failing}`, alt: '讀不到的圖', caption: '讀取失敗' },
                  { src: 'colab-attachment:ffffffff', alt: '不在這頁', caption: '不在這頁的檔案' },
                  {
                    src: 'colab-attachment:b2c3d4e5',
                    alt: '手機上的把手',
                    caption: '手機上的把手',
                  },
                ],
              },
              unset: [],
            },
          ]),
        { failing: IMAGE_C },
      );
      await expect(tile('讀不到的圖')).toContainText('× Failed to load');
      await expect(tile('不在這頁')).toHaveText('File not found');
      await expect(tile('不在這頁').getByRole('button')).toHaveCount(0);
      // Each failed tile keeps the slot of the images beside it: one frame height.
      await expect(pics.locator('img')).toHaveCount(2);
      const height = await slot(pics.locator('figure > button').first());
      expect(await slot(tile('讀不到的圖'))).toBe(height);
      expect(await slot(tile('不在這頁'))).toBe(height);
      // Retry is the DS button at its small size, under the copy.
      const retry = tile('讀不到的圖').getByRole('button', { name: 'Retry' });
      await expect(retry).toHaveAttribute('data-slot', 'button');
      await expect(retry).toHaveAttribute('data-size', 'sm');
      // The image opener's reset never reaches it: it keeps the button's border.
      expect(await retry.evaluate((node) => getComputedStyle(node).borderTopStyle)).toBe('solid');
      expect(
        await retry.evaluate(
          (node) => getComputedStyle(node).borderTopColor !== 'rgba(0, 0, 0, 0)',
        ),
      ).toBe(true);
      await shot('carousel-failed');
      // That Retry reads the failed image again is test/block-images.test.ts's (#6357).
      expect(outside).toEqual([]);
    });

test('deleting an image block and undoing it draws the image again', async ({ page }) => {
  const host = await mountFixture(page, 'spec');
  const pics = host.locator('[data-block-id="pics"]');
  await pics.scrollIntoViewIfNeeded();
  await expect(pics.locator('img')).toHaveCount(2);
  await pics.hover();
  await host.getByRole('button', { name: 'Block actions' }).click();
  await page
    .getByRole('menu', { name: 'Block actions' })
    .getByRole('menuitem', { name: /Delete/ })
    .click();
  await expect(pics).toHaveCount(0);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(pics.locator('img')).toHaveCount(2);
  await expect
    .poll(() =>
      pics
        .locator('img')
        .evaluateAll((nodes) => nodes.map((n) => (n as HTMLImageElement).naturalWidth)),
    )
    .toEqual([320, 320]);
});

/** Drops (or pastes) files on a block: a PNG drawn in the page and plain-text files. */
async function addFiles(
  page: import('@playwright/test').Page,
  target: string,
  files: { name: string; png?: string; text?: string }[],
  how: 'drop' | 'paste' = 'drop',
) {
  await page.evaluate(
    async ({ target, files, how }) => {
      const transfer = new DataTransfer();
      for (const file of files) {
        let blob: Blob;
        if (file.png) {
          const canvas = new OffscreenCanvas(240, 160);
          const context = canvas.getContext('2d')!;
          context.fillStyle = file.png;
          context.fillRect(0, 0, 240, 160);
          blob = await canvas.convertToBlob({ type: 'image/png' });
        } else blob = new Blob([file.text ?? ''], { type: 'text/plain' });
        transfer.items.add(new File([blob], file.name, { type: blob.type }));
      }
      const at = document.querySelector(`[data-block-id="${target}"]`)!;
      const node = how === 'paste' ? (at.querySelector('[contenteditable="true"]') ?? at) : at;
      node.dispatchEvent(
        how === 'paste'
          ? new ClipboardEvent('paste', {
              clipboardData: transfer,
              bubbles: true,
              cancelable: true,
            })
          : new DragEvent('drop', { dataTransfer: transfer, bubbles: true, cancelable: true }),
      );
    },
    { target, files, how },
  );
}

/** The blocks at the top level, in drawing order. */
const topLevel = (host: import('@playwright/test').Locator) =>
  host.evaluate((node) =>
    [...node.querySelectorAll<HTMLElement>('[data-block-id]')]
      .filter((block) => !block.parentElement?.closest('[data-block-id]'))
      .map((block) => block.dataset.blockId),
  );

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`dropped files upload as an image and a file card after the block, at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const host = await mountFixture(page, 'spec');
      const blocks = await topLevel(host);
      const after = blocks[1]!;
      await page.evaluate(() => window.holdUploads());
      await addFiles(page, after, [
        { name: 'board.png', png: '#c8553d' },
        { name: 'notes.txt', text: 'Ship the stack.\n' },
      ]);
      // The file's grey tile shows at once, after the block it was dropped on (the second file
      // waits for the first upload).
      await expect.poll(async () => (await topLevel(host)).length).toBe(blocks.length + 1);
      const now = await topLevel(host);
      expect(now.slice(0, 2)).toEqual(blocks.slice(0, 2));
      const tile = host.locator(`[data-block-id="${now[2]}"]`);
      await expect(tile.locator('.tmt-block-image-placeholder')).toHaveCount(1);
      await expect(tile.locator('.tmt-block-image-failed')).toHaveCount(0);
      await tile.scrollIntoViewIfNeeded();
      await page.mouse.move(0, 0);
      await tile.screenshot({
        path: capturePath(`structured-upload-${width}-${theme}-loading.png`),
      });
      await page.evaluate(() => window.releaseUploads());
      // The image reads back through the page's authorized read; the text file is a card.
      const image = host.locator(`[data-block-id="${now[2]}"] img`);
      await expect(image).toHaveAttribute('alt', 'board.png');
      await expect
        .poll(() => image.evaluate((n) => (n as HTMLImageElement).naturalWidth))
        .toBe(240);
      const card = host.locator('.tmt-block-file');
      await expect(card).toHaveCount(1);
      await expect(card).toContainText('notes.txt');
      // The spec's card: name, its size in the caption style, Download; no media type string.
      await expect(card.locator('.tmt-block-file-size')).toHaveText('16 B');
      await expect(card).not.toContainText('text/plain');
      // The card never carries the raw reference as a link: Download asks the page's confirmed path.
      await expect(card.locator('a')).toHaveCount(0);
      await card.getByRole('button', { name: 'Download notes.txt' }).click();
      expect(await page.evaluate(() => window.downloads)).toEqual([
        await page.evaluate(() => window.listedFiles[1]![0]!),
      ]);
      const final = await topLevel(host);
      expect(final).toHaveLength(blocks.length + 2);
      expect(final.slice(0, 2)).toEqual(blocks.slice(0, 2));
      // Bytes, not names, decided each type; each file was listed in its block's own batch.
      expect(await page.evaluate(() => window.uploaded)).toEqual([
        { filename: 'board.png', mediaType: 'image/png', size: expect.any(Number) },
        { filename: 'notes.txt', mediaType: 'text/plain', size: 16 },
      ]);
      await expect
        .poll(() => page.evaluate(() => window.listedFiles.map((ids) => ids.length)))
        .toEqual([1, 1]);
      await host.locator(`[data-block-id="${final[2]}"]`).scrollIntoViewIfNeeded();
      await page.mouse.move(0, 0);
      await host
        .locator(`[data-block-id="${final[3]}"]`)
        .screenshot({ path: capturePath(`structured-upload-${width}-${theme}-file.png`) });
    });

test('a pasted image goes after the focused block, and delete and Undo bring it back', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const blocks = await topLevel(host);
  const at = blocks.indexOf('l2');
  await host.locator('[data-block-id="l2"]').getByText('滑過或選取是淡色底。').click();
  await expect(host.locator('[data-block-id="l2"] [contenteditable="true"]')).toBeFocused();
  await addFiles(page, 'l2', [{ name: 'shot.png', png: '#2d6a8f' }], 'paste');
  const now = () => topLevel(host);
  await expect.poll(async () => (await now()).length).toBe(blocks.length + 1);
  const added = (await now())[at + 1]!;
  const image = host.locator(`[data-block-id="${added}"] img`);
  await expect.poll(() => image.evaluate((n) => (n as HTMLImageElement).naturalWidth)).toBe(240);
  // The list item keeps its text: the paste took only the file.
  expect(await page.evaluate(() => window.serveText('l2'))).toBe('滑過或選取是淡色底。');
  await page.keyboard.press('Escape');
  const block = host.locator(`[data-block-id="${added}"]`);
  await block.hover();
  await block.getByRole('button', { name: 'Block actions' }).click();
  await page
    .getByRole('menu', { name: 'Block actions' })
    .getByRole('menuitem', { name: /Delete/ })
    .click();
  await expect(block).toHaveCount(0);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect.poll(() => image.evaluate((n) => (n as HTMLImageElement).naturalWidth)).toBe(240);
  expect(await page.evaluate(() => window.uploaded.length)).toBe(1);
});

test('a failed upload, or a refused batch, leaves a failed tile whose Retry finishes it', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const blocks = await topLevel(host);
  // The upload fails: Retry uploads again.
  await page.evaluate(() => (window.failUpload = true));
  await addFiles(page, blocks[0]!, [{ name: 'a.png', png: '#5b8c51' }]);
  let failed = host.getByRole('group', { name: 'a.png', exact: true });
  await expect(failed).toContainText('Failed to load');
  await page.evaluate(() => (window.failUpload = false));
  await failed.getByRole('button', { name: 'Retry' }).click();
  await expect(host.locator('img[alt="a.png"]')).toHaveCount(1);
  expect(await page.evaluate(() => window.uploaded.length)).toBe(2);
  // The upload succeeds but the serve refuses the batch: Retry repeats the batch, not the upload.
  await page.evaluate(() => (window.refuseFiles = true));
  await addFiles(page, blocks[0]!, [{ name: 'b.txt', text: 'b' }]);
  failed = host.getByRole('group', { name: 'b.txt', exact: true });
  await expect(failed).toContainText('Failed to load');
  expect(await page.evaluate(() => window.uploaded.length)).toBe(3);
  await page.evaluate(() => (window.refuseFiles = false));
  await failed.getByRole('button', { name: 'Retry' }).click();
  await expect(host.locator('.tmt-block-file')).toContainText('b.txt');
  await expect(failed).toHaveCount(0);
  expect(await page.evaluate(() => window.uploaded.length)).toBe(3);
  expect(await page.evaluate(() => window.listedFiles.length)).toBe(2);
});

test('files past the page cap are refused before any upload, with what to do', async ({ page }) => {
  const host = await mountFixture(page, 'spec');
  const blocks = await topLevel(host);
  // The page lists 3 images; 124 more files leave room for one.
  await page.evaluate(() => (window.extraFiles = 124));
  await addFiles(page, blocks[0]!, [
    { name: 'one.txt', text: '1' },
    { name: 'two.txt', text: '2' },
  ]);
  await expect(page.getByRole('status')).toContainText(
    'A page holds at most 128 files, and these would pass that, so nothing was added. Delete files the page no longer uses, or ask an agent to run block detach, then add again.',
  );
  expect(await topLevel(host)).toEqual(blocks);
  expect(await page.evaluate(() => window.uploaded.length)).toBe(0);
  await expect(page.getByRole('status').getByRole('button', { name: 'Undo' })).toHaveCount(0);
});

const QUESTION = '7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b';

test('@ in a block offers agents and blocks, by keyboard, and inserts a block mark', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const item = host.locator('[data-block-id="l2"]');
  await item.getByText('滑過或選取是淡色底。').click();
  const editor = item.locator('[contenteditable="true"]');
  await expect(editor).toBeFocused();
  await editor.press('End');
  await editor.pressSequentially(' @', { delay: 20 });
  const menu = page.getByRole('listbox', { name: '@ mention' });
  // Agents first, then the page's blocks a mark can name, in reading order.
  await expect(menu.getByRole('option').first()).toHaveText('@tmt-gui-lead');
  await expect(menu.getByRole('option').nth(1)).toHaveText('@gui-2');
  await expect(menu.getByRole('option', { name: 'Question: 先做哪個區塊？' })).toBeVisible();
  await editor.pressSequentially('先做', { delay: 20 });
  await expect(menu.getByRole('option')).toHaveText(['Question: 先做哪個區塊？']);
  await expect(menu.getByRole('option', { selected: true })).toHaveText('Question: 先做哪個區塊？');
  await editor.press('Enter');
  await expect(menu).toHaveCount(0);
  // The @ and its query became the chip text and a space; the chip text carries the block mark.
  const expected = '滑過或選取是淡色底。 Question: 先做哪個區塊？ ';
  await expect.poll(() => page.evaluate(() => window.serveText('l2'))).toBe(expected);
  await expect
    .poll(() => page.evaluate(() => window.serveMarks('l2')))
    .toEqual([{ from: 11, to: 28, mark: 'block', value: QUESTION }]);
  // Typing goes on after the chip.
  await editor.pressSequentially('next', { delay: 20 });
  await expect.poll(() => page.evaluate(() => window.serveText('l2'))).toBe(`${expected}next`);
  // At rest the mark draws as the DS chip, linking to the block.
  await editor.press('Escape');
  const chip = item.locator('[data-slot="block-mention"]');
  await expect(chip).toHaveText('Question: 先做哪個區塊？');
  await expect(chip).toHaveAttribute('href', `#block-${QUESTION}`);
});

test('@ picks an agent with the mouse, and Esc closes the menu keeping the text', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const item = host.locator('[data-block-id="l1"]');
  await item.getByText('區塊之間沒有框線，只有卡片畫框。').click();
  const editor = item.locator('[contenteditable="true"]');
  await editor.press('End');
  await editor.pressSequentially(' @gui', { delay: 20 });
  const menu = page.getByRole('listbox', { name: '@ mention' });
  await expect(menu.getByRole('option')).toHaveText(['@tmt-gui-lead', '@gui-2']);
  // Esc closes and keeps what was typed; an @ in a word never opens it.
  await editor.press('Escape');
  await expect(menu).toHaveCount(0);
  await expect(editor).toHaveText('區塊之間沒有框線，只有卡片畫框。 @gui');
  await editor.pressSequentially(' a@b', { delay: 20 });
  await expect(menu).toHaveCount(0);
  for (let i = 0; i < 9; i++) await editor.press('Backspace');
  await editor.pressSequentially(' @', { delay: 20 });
  const agent = menu.getByRole('option', { name: '@gui-2' });
  await agent.hover();
  await expect(agent).toHaveAttribute('aria-selected', 'true');
  await agent.click();
  await expect(menu).toHaveCount(0);
  await expect(editor).toBeFocused();
  const expected = '區塊之間沒有框線，只有卡片畫框。 @gui-2 ';
  await expect.poll(() => page.evaluate(() => window.serveText('l1'))).toBe(expected);
  await expect
    .poll(() => page.evaluate(() => window.serveMarks('l1')))
    .toEqual([{ from: 17, to: 23, mark: 'agent', value: 'gui-2' }]);
});

test('the insert menu offers Image or file, which opens the file picker and adds the files', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const blocks = await topLevel(host);
  // An empty paragraph after l2, where the slash opens the insert menu.
  const blank = 'e0000000-0000-4000-8000-000000000001';
  await page.evaluate(
    (id) =>
      window.agentBatch([
        { op: 'insert', id, type: 'paragraph', parent: 'root', after: 'l2', text: '' },
      ]),
    blank,
  );
  await host.locator(`[data-block-id="${blank}"]`).click();
  const empty = host.locator(`[data-block-id="${blank}"] [contenteditable="true"]`);
  await empty.press('/');
  await empty.pressSequentially('fi', { delay: 20 });
  const menu = page.getByRole('listbox', { name: 'Insert a block' });
  await expect(menu.getByRole('option')).toHaveText([/Image or file/]);
  // Chosen by keyboard, it opens the device's file picker.
  const chooser = page.waitForEvent('filechooser');
  await empty.press('Enter');
  const picker = await chooser;
  expect(picker.isMultiple()).toBe(true);
  await picker.setFiles([
    { name: 'plan.txt', mimeType: 'text/plain', buffer: Buffer.from('Plan\n') },
  ]);
  await expect(host.locator('.tmt-block-file')).toContainText('plan.txt');
  // The slash paragraph was cleared, and the file went after it.
  const now = await topLevel(host);
  const at = now.indexOf('l2');
  expect(now).toHaveLength(blocks.length + 2);
  expect(now[at + 1]).toBe(blank);
  expect(await page.evaluate((id) => window.serveText(id), blank)).toBe('');
  await expect(host.locator(`[data-block-id="${now[at + 2]}"] .tmt-block-file`)).toHaveCount(1);
});

test('a page without files offers no Image or file entry', async ({ page }) => {
  const host = await mountFixture(page);
  await host.locator('[data-block-id="e"]').click();
  const editor = host.locator('[data-block-id="e"] [contenteditable="true"]');
  await editor.press('/');
  await editor.pressSequentially('fi', { delay: 20 });
  await expect(page.getByRole('listbox', { name: 'Insert a block' })).toContainText(
    'No matching block',
  );
});

const RELEASE = 'b1000000-0000-4000-8000-000000000001';
const TAG = 'c1000000-0000-4000-8000-000000000002';

/** Opens the @ menu at the end of list item l2 of the spec fixture. */
async function atMenu(
  page: import('@playwright/test').Page,
  host: import('@playwright/test').Locator,
) {
  const item = host.locator('[data-block-id="l2"]');
  await item.getByText('滑過或選取是淡色底。').click();
  const editor = item.locator('[contenteditable="true"]');
  await editor.press(lineEnd);
  await editor.pressSequentially(' @', { delay: 20 });
  return { item, editor, menu: page.getByRole('listbox', { name: '@ mention' }) };
}

async function heldMentionPage(page: Page) {
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec', { holdMentionAgents: true });
  });
  return page.locator('#structured-page-fixture');
}

test('an agent chosen as the typing goes out, before the page draws it, is still mentioned', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount('spec');
  });
  const item = page.locator('#structured-page-fixture [data-block-id="l2"]');
  await item.getByText('滑過或選取是淡色底。').click();
  const editor = item.locator('[contenteditable="true"]');
  await editor.press(lineEnd);
  // Enter comes in the same moment as the save of the typed @ (#9549).
  await page.evaluate(() => {
    const push = window.attempts.push.bind(window.attempts);
    window.attempts.push = (...batches) => {
      window.attempts.push = push;
      const length = push(...batches);
      document.activeElement!.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }),
      );
      return length;
    };
  });
  await editor.pressSequentially(' @');
  await expect
    .poll(() => page.evaluate(() => window.serveMarks('l2')))
    .toEqual([expect.objectContaining({ mark: 'agent', value: 'tmt-gui-lead' })]);
  expect(await page.evaluate(() => window.serveText('l2'))).toContain('@tmt-gui-lead ');
});

test('a late agent list leaves every @ row and the Enter choice in place', async ({ page }) => {
  const host = await heldMentionPage(page);
  const item = host.locator('[data-block-id="l2"]');
  await expect(item).toBeVisible();
  expect(await page.evaluate(() => window.mentionReads)).toBe(0);
  await item.getByText('滑過或選取是淡色底。').click();
  const editor = item.locator('[contenteditable="true"]');
  await expect.poll(() => page.evaluate(() => window.mentionReads)).toBe(1);
  await editor.press(lineEnd);
  await editor.pressSequentially(' @');
  const menu = page.getByRole('listbox', { name: '@ mention' });
  const marked = menu.getByRole('option', { selected: true });
  await expect(marked).toHaveText('@tmt-gui-lead');
  await expect(menu.getByRole('option', { name: 'Release checklist' })).toBeVisible();
  const rows = () =>
    menu
      .getByRole('option')
      .evaluateAll((options) =>
        options.map((row) => [row.textContent, row.getBoundingClientRect().y]),
      );
  const before = await rows();
  await page.evaluate(() => window.releaseMentionAgents());
  await expect(menu.getByRole('option').last()).toHaveText('@new-agent-gui');
  expect((await rows()).slice(0, -1)).toEqual(before);
  await expect(marked).toHaveText('@tmt-gui-lead');
  await editor.press('Enter');
  await expect
    .poll(() => page.evaluate(() => window.serveMarks('l2')))
    .toEqual([expect.objectContaining({ mark: 'agent', value: 'tmt-gui-lead' })]);
  await editor.pressSequentially('@');
  await expect(marked).toHaveText('@new-agent-gui');
  expect(await page.evaluate(() => window.mentionReads)).toBe(1);
});

test('a late matching agent is selectable without retyping the @ query', async ({ page }) => {
  const { editor, menu } = await atMenu(page, await heldMentionPage(page));
  await editor.pressSequentially('new-agent-gui');
  await expect(menu.getByText(blockWords.blockMention.empty)).toBeVisible();
  await page.evaluate(() => window.releaseMentionAgents());
  await expect(menu.getByRole('option', { selected: true })).toHaveText('@new-agent-gui');
  await editor.press('Enter');
  await expect
    .poll(() => page.evaluate(() => window.serveMarks('l2')))
    .toEqual([expect.objectContaining({ mark: 'agent', value: 'new-agent-gui' })]);
});

test('a late agent in an upward @ menu leaves the first row in place and is reachable by End', async ({
  page,
}) => {
  const host = await heldMentionPage(page);
  await host.locator('[data-block-id="l2"]').evaluate(async (node) => {
    await document.fonts.ready;
    window.scrollBy({
      top: node.getBoundingClientRect().bottom - (innerHeight - 40),
      behavior: 'instant',
    });
  });
  const { editor, menu } = await atMenu(page, host);
  await expect(menu).toHaveAttribute('data-placement', 'above');
  await editor.pressSequentially('gui');
  const marked = menu.getByRole('option', { selected: true });
  await expect(marked).toHaveText('@tmt-gui-lead');
  const before = await marked.boundingBox();
  await page.evaluate(() => window.releaseMentionAgents());
  await expect(menu.getByRole('option').last()).toHaveText('@new-agent-gui');
  expect(await marked.boundingBox()).toEqual(before);
  await editor.press('End');
  await expect(marked).toHaveText('@new-agent-gui');
  await expect(marked).toBeInViewport();
});

test('@ opens another page by keyboard and marks its block with the page', async ({ page }) => {
  const host = await mountFixture(page, 'spec');
  const { item, editor, menu } = await atMenu(page, host);
  // The page list is read once for the menu; no page is opened by typing.
  await expect(menu.getByRole('option', { name: 'Release checklist' })).toBeVisible();
  // The other pages are their own group, under a quiet heading; Enter opens the active one.
  const others = menu.getByRole('group', { name: 'Other pages' });
  await expect(others).toContainText('Other pages');
  await editor.pressSequentially('rel', { delay: 20 });
  await expect(menu.getByRole('option')).toHaveText(['Release checklist']);
  await expect(others.getByRole('option', { name: 'Release checklist' })).toBeVisible();
  await expect(menu.locator('[data-slot="block-menu-footer"]')).toContainText('Enter open');
  expect(await page.evaluate(() => [window.pageListReads, window.pageReads.length])).toEqual([
    1, 0,
  ]);
  // → opens the page: its blocks are read once, behind the way back.
  await editor.press('ArrowRight');
  await expect(menu.getByRole('option').first()).toHaveText('Release checklist');
  for (let i = 0; i < 3; i++) await editor.press('Backspace');
  await editor.pressSequentially('tag', { delay: 20 });
  await expect(menu.getByRole('option')).toHaveText([
    'Release checklist',
    'To-do: Tag the release',
  ]);
  await expect(menu.getByRole('option', { selected: true })).toHaveText('To-do: Tag the release');
  expect(await page.evaluate(() => window.pageReads)).toEqual([RELEASE]);
  await editor.press('Enter');
  await expect(menu).toHaveCount(0);
  const expected = '滑過或選取是淡色底。 To-do: Tag the release ';
  await expect.poll(() => page.evaluate(() => window.serveText('l2'))).toBe(expected);
  await expect
    .poll(() => page.evaluate(() => window.serveMarks('l2')))
    .toEqual([{ from: 11, to: 33, mark: 'block', value: `${RELEASE}/${TAG}` }]);
  // At rest the chip shows the stored text, never reads that page, and opens it through the
  // page's trusted link path.
  await editor.press('Escape');
  const chip = item.locator('[data-slot="block-mention"]');
  const href = `https://colab.example/pages/${RELEASE}#block-${TAG}`;
  await expect(chip).toHaveText('To-do: Tag the release');
  await expect(chip).toHaveAttribute('href', href);
  await chip.click();
  expect(await page.evaluate(() => window.opened)).toEqual([{ href, newTab: false }]);
  expect(await page.evaluate(() => window.pageReads)).toEqual([RELEASE]);
});

test('@ opens another page with the mouse, goes back, retries a failed read, and ends reads on close', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const { editor, menu } = await atMenu(page, host);
  await page.evaluate(() => (window.failPageReads = true));
  await menu.getByRole('option', { name: 'Release checklist' }).click();
  const retry = menu.getByRole('option', { name: 'Could not read this page. Retry' });
  await expect(retry).toBeVisible();
  await page.evaluate(() => (window.failPageReads = false));
  await retry.click();
  await expect(menu.getByRole('option', { name: 'To-do: Tag the release' })).toBeVisible();
  // ← and the way-back row both return to the list.
  await editor.press('ArrowLeft');
  await expect(menu.getByRole('option', { name: 'Release checklist' })).toBeVisible();
  await menu.getByRole('option', { name: 'Release checklist' }).click();
  await expect(menu.getByRole('option', { name: 'To-do: Tag the release' })).toBeVisible();
  await menu.getByRole('option', { name: 'Release checklist' }).click();
  await expect(menu.getByRole('option', { name: 'Roadmap' })).toBeVisible();
  // A page that does not answer shows it is being read; closing the menu ends that read.
  await menu.getByRole('option', { name: 'Roadmap' }).click();
  await expect(menu).toContainText('Reading this page…');
  await editor.press('Escape');
  await expect(menu).toHaveCount(0);
  await expect
    .poll(() => page.evaluate(() => window.pageAborts))
    .toEqual(['b2000000-0000-4000-8000-000000000002']);
  // Backspace with nothing after the @ goes back from an opened page instead of deleting the @.
  await editor.pressSequentially(' @', { delay: 20 });
  await menu.getByRole('option', { name: 'Release checklist' }).click();
  await expect(menu.getByRole('option', { name: 'To-do: Tag the release' })).toBeVisible();
  await editor.press('Backspace');
  await expect(menu.getByRole('option', { name: 'Release checklist' })).toBeVisible();
  await expect(editor).toContainText('@');
});

test('@ without the page list authority offers no other page and no hint', async ({ page }) => {
  const host = await mountFixture(page);
  const item = host.locator('[data-block-id="p"]');
  await item.click();
  const editor = item.locator('[contenteditable="true"]');
  await editor.press('End');
  await editor.pressSequentially(' @', { delay: 20 });
  const menu = page.getByRole('listbox', { name: '@ mention' });
  await expect(menu.getByRole('option')).toHaveText(['@tmt-gui-lead', '@gui-2']);
  await expect(menu.getByRole('group', { name: 'Other pages' })).toHaveCount(0);
});

// #6274: a dropped file shows its uploading tile at once, even while an earlier batch of this page
// is still held at the serve; the upload waits for that batch, the tile does not.
test('a dropped file shows its tile while an earlier batch is still in flight', async ({
  page,
}) => {
  const host = await mountFixture(page, 'spec');
  const blocks = await topLevel(host);
  const target = blocks[1]!;
  await host.locator(`[data-block-id="${target}"]`).click();
  const editor = host.locator(`[data-block-id="${target}"] [contenteditable="true"]`);
  await editor.press('End');
  await page.evaluate(() => window.holdServe(true));
  await editor.pressSequentially('X', { delay: 20 });
  await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
  await addFiles(page, target, [{ name: 'board.png', png: '#c8553d' }]);
  // The tile is a new block right after the one the file was dropped on.
  await expect.poll(async () => (await topLevel(host)).length).toBe(blocks.length + 1);
  const tile = (await topLevel(host))[2]!;
  await expect(host.locator(`[data-block-id="${tile}"] .tmt-block-image-placeholder`)).toHaveCount(
    1,
  );
  // Nothing is uploaded before the held batch settles; then the image lands.
  expect(await page.evaluate(() => window.uploaded)).toEqual([]);
  await page.evaluate(() => window.holdServe(false));
  await expect(host.locator(`[data-block-id="${tile}"] img[alt="board.png"]`)).toHaveCount(1);
});

// #6274: files dropped or pasted on a page that cannot take them are not lost silently: the status
// line says nothing was added.
for (const how of ['drop', 'paste'] as const)
  test(`files ${how === 'drop' ? 'dropped' : 'pasted'} on a page without file access say they were not added`, async ({
    page,
  }) => {
    const host = await mountFixture(page, 'plan');
    const blocks = await topLevel(host);
    await addFiles(page, blocks[0]!, [{ name: 'notes.txt', text: 'Ship the stack.\n' }], how);
    await expect(host.getByText(blockWords.blockFiles.unavailable)).toBeVisible();
    expect(await topLevel(host)).toEqual(blocks);
  });

for (const theme of ['light', 'dark'] as const)
  test(`the question answer field uses one soft-to-strong edge in ${theme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
    await page.goto(fixturePage);
    await page.evaluate(async () => {
      const fixture = '/test/structured-page-browser.tsx';
      (await import(fixture)).mount('spec', { questionKind: 'short' });
    });
    const answer = page.locator(`[data-block-id="${QUESTION}"]`).getByRole('textbox', {
      name: 'Your answer',
    });
    await expect(answer).toBeEnabled();
    await answer.scrollIntoViewIfNeeded();
    const colors = await answer.evaluate((node) => {
      const probe = document.createElement('span');
      node.parentElement!.append(probe);
      try {
        return ['surface-rule', 'color-edge', 'color-focus'].map((role) => {
          probe.style.color = `var(--tmt-ui-${role})`;
          return getComputedStyle(probe).color;
        });
      } finally {
        probe.remove();
      }
    });
    const [rule, edge, focus] = colors;
    expect(new Set(colors).size).toBe(3);
    await page.mouse.move(0, 0);
    await expect(answer).toHaveCSS('border-top-color', rule!);
    await answer.hover();
    await expect(answer).toHaveCSS('border-top-color', edge!);
    await answer.focus();
    await answer.press('Tab');
    await page.keyboard.press('Shift+Tab');
    await expect(answer).toBeFocused();
    await expect(answer).toHaveCSS('border-top-color', focus!);
    await expect(answer).toHaveCSS('border-top-width', '1px');
    await expect(answer).toHaveCSS('outline-style', 'none');
  });

for (const kind of ['single', 'multiple', 'short'] as const) {
  test(`a selected ${kind} question takes an answer directly (#6749)`, async ({ page }) => {
    await page.goto(fixturePage);
    await page.evaluate(async (kind) => {
      const fixture = '/test/structured-page-browser.tsx';
      (await import(fixture)).mount('spec', { questionKind: kind });
    }, kind);
    const block = page.locator(`[data-block-id="${QUESTION}"]`);
    const answer =
      kind === 'short'
        ? block.getByRole('textbox', { name: 'Your answer' })
        : block.getByLabel('問題', { exact: true });
    for (const target of [block.getByRole('heading'), block.getByText(/Waiting for your answer/)]) {
      await target.click();
      await expect(answer).toBeFocused();
    }
    await answer.click();
    await expect(answer).toBeFocused();
    await page.keyboard.press('Tab');
    await block.focus();
    await page.keyboard.press('Enter');
    await expect(answer).toBeFocused();
    await expect(block.getByRole('group', { name: 'Edit question' })).toHaveCount(0);
    if (kind === 'short') await answer.fill('Ship Friday');
    else await answer.check();
    await block.getByRole('button', { name: 'Send', exact: true }).click();
    await expect
      .poll(() => page.evaluate(() => window.answers()))
      .toContainEqual(expect.objectContaining({ questionId: QUESTION }));
    await block.getByRole('button', { name: 'Change answer' }).click();
    await expect(answer).toBeFocused();
  });
}

// #9335: on a phone the handle lay over the button that folds a question, so a tap never folded it.
for (const width of [390, 360])
  test(`a tap folds a question, and the block handle lies clear of its button ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    const host = await mountFixture(page, 'spec');
    const card = host.locator('[data-block-id="' + QUESTION + '"]');
    const fold = card.locator('.tmt-block-question-fold');
    const handle = card.locator('.tmt-block-handle');
    await card.scrollIntoViewIfNeeded();
    /** The button's place on its card. */
    const place = () =>
      fold.evaluate((node) => {
        const own = node.getBoundingClientRect();
        const block = node.closest('[data-block-id]')!.getBoundingClientRect();
        return [own.x - block.x, own.y - block.y, own.width, own.height].map(Math.round);
      });
    await page.mouse.move(0, 0);
    await expect(handle).toHaveCount(0);
    const rest = await place();
    const clear = async (what: string) => {
      const [line, over, title] = await Promise.all([
        fold.boundingBox(),
        handle.boundingBox(),
        card.locator('.tmt-block-question-heading').boundingBox(),
      ]);
      expect(over!.y + over!.height, `${what}: the handle ends above it`).toBeLessThanOrEqual(
        line!.y,
      );
      expect(title!.y, `${what}: the title is under the line`).toBeGreaterThanOrEqual(
        line!.y + line!.height,
      );
      expect(await place(), `${what}: the button keeps its place`).toEqual(rest);
    };
    const touch = await page.context().newCDPSession(page);
    await touch.send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 1 });
    const tap = async (at: import('@playwright/test').Locator) => {
      const box = (await at.boundingBox())!;
      const point = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
      await touch.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [point] });
      await touch.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
    };
    for (const open of [false, true, false, true]) {
      await tap(fold);
      await expect(fold).toHaveAttribute('aria-expanded', String(open));
      await expect(handle).toBeVisible();
      await clear(open ? 'open' : 'folded');
    }
    await card.locator('.tmt-block-question-heading').evaluate((node) => {
      node.textContent = 'Which of these blocks should be built first, and why that one? '.repeat(
        3,
      );
    });
    await clear('a long title');
    // A tap on its words brings the handle too, and the button still takes the next one.
    await page.keyboard.press('Escape');
    await tap(card.locator('.tmt-block-question-heading'));
    await expect(handle).toBeVisible();
    await tap(fold);
    await expect(fold).toHaveAttribute('aria-expanded', 'false');
  });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`discuss a choice as a comment, then explicitly adopt it and send the answer ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const host = await mountFixture(page, 'spec');
      const card = host.locator('[data-block-id="' + QUESTION + '"]');
      const image = card.getByRole('radio', { name: '圖片' });
      await image.check();
      if (loadingCaptures) {
        await page.mouse.move(0, 0);
        await card.screenshot({ path: `${loadingCaptures}/question-${width}-${theme}.png` });
      }
      await card.getByRole('button', { name: 'Discuss Mockup' }).click();
      const input = card
        .locator('.question-discuss-panel')
        .getByRole('combobox', { name: 'Message' });
      await input.fill('Will this fit on a phone?');
      await card.getByRole('button', { name: 'Collapse 先做哪個區塊？' }).click();
      await expect(input).toBeHidden();
      const expand = card.getByRole('button', { name: 'Expand 先做哪個區塊？' });
      await expect(expand).toHaveAttribute('aria-expanded', 'false');
      if (loadingCaptures) {
        await page.mouse.move(0, 0);
        await card.screenshot({ path: `${loadingCaptures}/question-folded-${width}-${theme}.png` });
      }
      await card.focus();
      await page.keyboard.press('Enter');
      await expect(expand).toBeFocused();
      await page.keyboard.press('Enter');
      await expect(input).toContainText('Will this fit on a phone?');
      await expect(image).toBeChecked();
      const panel = card.locator('.question-discuss-panel');
      await expect(panel).toBeVisible();
      expect(
        await panel.evaluate((node) => node.scrollWidth - node.clientWidth),
      ).toBeLessThanOrEqual(1);
      if (captureForReview || loadingCaptures) {
        await page.mouse.move(0, 0);
        const file = `structured-question-${width}-${theme}-discussion.png`;
        await card.screenshot({
          path: loadingCaptures ? `${loadingCaptures}/${file}` : capturePath(file),
        });
      }
      await input.press('Enter');
      const note = { body: 'About “Mockup”\nWill this fit on a phone?' };
      await expect.poll(() => page.evaluate(() => window.answers())).toEqual([note]);
      await expect(image).toBeChecked();
      await expect(image).toBeEnabled();
      await card.getByRole('button', { name: 'Use in draft' }).click();
      await expect(card.getByRole('radio', { name: 'Mockup' })).toBeChecked();
      expect(await page.evaluate(() => window.answers())).toEqual([note]);
      await card.getByRole('button', { name: 'Hide discussion' }).click();
      await card.getByRole('button', { name: 'Send', exact: true }).click();
      await expect
        .poll(() => page.evaluate(() => window.answers()))
        .toEqual([
          note,
          { body: 'Answer to “先做哪個區塊？”: Mockup\nPage: 區塊編輯器', questionId: QUESTION },
        ]);
      await expect(card.getByRole('button', { name: 'Change answer' })).toBeVisible();
      expect(await page.evaluate(() => window.sent)).toEqual([]);
    });

test('answering and re-answering a question block causes zero layout shift (#8043)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.addInitScript(() => {
    const scope = globalThis as {
      __cls8043?: number;
      __shifts8043?: number;
      __sources8043?: string[];
    };
    scope.__cls8043 = 0;
    scope.__shifts8043 = 0;
    scope.__sources8043 = [];
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries() as (PerformanceEntry & {
        value: number;
        hadRecentInput: boolean;
        sources?: Array<{
          node?: Element | null;
          previousRect?: DOMRectReadOnly;
          currentRect?: DOMRectReadOnly;
        }>;
      })[]) {
        scope.__shifts8043! += entry.value;
        if (!entry.hadRecentInput) scope.__cls8043! += entry.value;
        for (const source of entry.sources ?? []) {
          const el = source.node;
          const label = el
            ? `${el.tagName.toLowerCase()}${el.className ? `.${String(el.className).trim().replace(/\s+/g, '.')}` : ''}`
            : 'unknown';
          const p = source.previousRect;
          const c = source.currentRect;
          scope.__sources8043!.push(
            `${label} (${p?.x.toFixed(1)},${p?.y.toFixed(1)} ${p?.width.toFixed(1)}x${p?.height.toFixed(1)} -> ${c?.x.toFixed(1)},${c?.y.toFixed(1)} ${c?.width.toFixed(1)}x${c?.height.toFixed(1)})`,
          );
        }
      }
    }).observe({ type: 'layout-shift', buffered: true });
  });
  await servePageRuntime(page);
  const host = await mountFixture(page, 'spec');
  const question = host.locator(`[data-block-id="${QUESTION}"]`);
  await expect(question.getByRole('group', { name: '先做哪個區塊？' })).toBeVisible();
  await question.scrollIntoViewIfNeeded();
  await expect(host.locator('[data-block-id="mock"] .tmt-block-mockup-frame')).not.toHaveAttribute(
    'aria-busy',
    'true',
  );
  await expect(host.locator('[data-block-id="pics"] img').first()).toBeVisible();

  const boxes = () =>
    page.evaluate((qId) => {
      const result: Record<string, { top: number; bottom: number; height: number }> = {};
      for (const id of ['live', qId, 'mock', 'pics', 'order']) {
        const rect = document.querySelector(`[data-block-id="${id}"]`)!.getBoundingClientRect();
        result[id] = {
          top: Math.round(rect.top),
          bottom: Math.round(rect.bottom),
          height: Math.round(rect.height),
        };
      }
      return result;
    }, QUESTION);
  const resetShifts = () =>
    page.evaluate(() => {
      const scope = globalThis as {
        __cls8043?: number;
        __shifts8043?: number;
        __sources8043?: string[];
      };
      scope.__cls8043 = 0;
      scope.__shifts8043 = 0;
      scope.__sources8043 = [];
    });
  const shifts = () =>
    page.evaluate(() => {
      const scope = globalThis as {
        __cls8043?: number;
        __shifts8043?: number;
        __sources8043?: string[];
      };
      return {
        cls: scope.__cls8043 ?? 0,
        total: scope.__shifts8043 ?? 0,
        sources: scope.__sources8043 ?? [],
      };
    });

  await resetShifts();
  const before = await boxes();
  await question.getByLabel('圖片', { exact: true }).check();
  await question.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(question.getByRole('button', { name: 'Change answer' })).toBeVisible();
  const afterEcho = await boxes();
  await expect.poll(() => page.evaluate(() => window.answers().length)).toBe(1);
  await page.evaluate(
    () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))),
  );
  const afterConfirm = await boxes();

  expect(afterEcho).toEqual(before);
  expect(afterConfirm).toEqual(before);
  expect(await shifts()).toEqual({ cls: 0, total: 0, sources: [] });

  // Change answer and re-send: still zero shift across open, Send, and server confirm.
  await question.getByRole('button', { name: 'Change answer' }).click();
  await question.getByLabel('Mockup', { exact: true }).check();
  await question.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(question.getByRole('button', { name: 'Change answer' })).toBeVisible();
  await expect.poll(() => page.evaluate(() => window.answers().length)).toBe(2);
  await page.evaluate(
    () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))),
  );
  const afterReanswer = await boxes();

  expect(afterReanswer).toEqual(before);
  expect(await shifts()).toEqual({ cls: 0, total: 0, sources: [] });
});

for (const [width, theme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const)
  test(`a reloaded answered question renders compact during discussionPending and never shifts on confirm or re-answer (#8043) ${width} ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.addInitScript(() => {
      const scope = globalThis as { __cls8043?: number; __shifts8043?: number };
      scope.__cls8043 = 0;
      scope.__shifts8043 = 0;
      new PerformanceObserver((list) => {
        for (const entry of list.getEntries() as (PerformanceEntry & {
          value: number;
          hadRecentInput: boolean;
        })[]) {
          scope.__shifts8043! += entry.value;
          if (!entry.hadRecentInput) scope.__cls8043! += entry.value;
        }
      }).observe({ type: 'layout-shift', buffered: true });
    });
    await servePageRuntime(page);
    await page.goto(fixturePage);
    await page.evaluate(async () => {
      const fixture = '/test/structured-page-browser.tsx';
      (await import(fixture)).mount('spec', {
        questionAnswered: '圖片',
        discussionPending: true,
      });
    });
    const host = page.locator('#structured-page-fixture');
    const question = host.locator(`[data-block-id="${QUESTION}"]`);
    const strip = question.locator('.tmt-block-question-answered');
    await expect(strip).toBeVisible();
    await expect(strip).toContainText('圖片');
    await question.scrollIntoViewIfNeeded();
    await expect(
      host.locator('[data-block-id="mock"] .tmt-block-mockup-frame'),
    ).not.toHaveAttribute('aria-busy', 'true');
    await page.mouse.move(0, 0);
    await question.screenshot({
      path: capturePath(`structured-question-${width}-${theme}-reloaded-answered.png`),
    });

    const boxes = () =>
      page.evaluate((qId) => {
        const result: Record<string, { top: number; bottom: number; height: number }> = {};
        for (const id of ['live', qId, 'mock', 'pics', 'order']) {
          const rect = document.querySelector(`[data-block-id="${id}"]`)!.getBoundingClientRect();
          result[id] = {
            top: Math.round(rect.top),
            bottom: Math.round(rect.bottom),
            height: Math.round(rect.height),
          };
        }
        return result;
      }, QUESTION);
    const resetShifts = () =>
      page.evaluate(() => {
        const scope = globalThis as { __cls8043?: number; __shifts8043?: number };
        scope.__cls8043 = 0;
        scope.__shifts8043 = 0;
      });
    const shifts = () =>
      page.evaluate(() => {
        const scope = globalThis as { __cls8043?: number; __shifts8043?: number };
        return { cls: scope.__cls8043 ?? 0, total: scope.__shifts8043 ?? 0 };
      });

    await resetShifts();
    const whilePending = await boxes();
    await page.evaluate(() => window.resolveDiscussion());
    await page.evaluate(
      () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))),
    );
    const afterResolved = await boxes();

    expect(afterResolved).toEqual(whilePending);
    expect(await shifts()).toEqual({ cls: 0, total: 0 });

    // Expand the reloaded compact strip, then re-answer: zero shift on Send AND on server confirm.
    await strip.click();
    await expect(question.getByLabel('Mockup', { exact: true })).toBeVisible();
    await resetShifts();
    const beforeResend = await boxes();
    await question.getByLabel('Mockup', { exact: true }).check();
    await question.getByRole('button', { name: 'Send', exact: true }).click();
    await expect.poll(() => page.evaluate(() => window.answers().length)).toBe(2);
    await page.evaluate(
      () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))),
    );
    const afterResendConfirm = await boxes();
    await page.mouse.move(0, 0);
    await question.screenshot({
      path: capturePath(`structured-question-${width}-${theme}-re-answer.png`),
    });

    expect(afterResendConfirm).toEqual(beforeResend);
    expect(await shifts()).toEqual({ cls: 0, total: 0 });
  });
