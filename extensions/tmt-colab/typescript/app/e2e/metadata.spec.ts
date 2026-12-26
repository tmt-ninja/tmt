import { pendingDot } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { pageAction } from '../test/page-actions.js';
const fixture = '/test/metadata-browser.html';
async function command(page: Page, method: string, value?: unknown) {
  return page.evaluate(
    async ({ method, value }) => {
      const path = '/test/metadata-browser.tsx';
      return (await import(path))[method](value);
    },
    { method, value },
  );
}
async function open(page: Page, name: string) {
  await (await pageAction(page, name)).click();
  return page.getByRole('dialog', { name: 'Questions', exact: true });
}
async function ready(page: Page, suffix = '') {
  await page.goto(fixture + suffix);
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Metadata page' }),
  ).toBeVisible();
}
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`conversion keeps legacy HTML hidden and revert confirms the block count ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await ready(page);
      if (process.env.COLAB_CONVERSION_CAPTURE_DIR) {
        mkdirSync(process.env.COLAB_CONVERSION_CAPTURE_DIR, { recursive: true });
        await command(page, 'showArchiveReference');
        await expect(page.getByRole('dialog')).toBeVisible();
        await page.screenshot({
          path: `${process.env.COLAB_CONVERSION_CAPTURE_DIR}/reference-${width}-${theme}.png`,
        });
        await command(page, 'hideArchiveReference');
      }
      await (await pageAction(page, 'Convert to structured page…')).click();
      if (process.env.COLAB_CONVERSION_CAPTURE_DIR) {
        mkdirSync(process.env.COLAB_CONVERSION_CAPTURE_DIR, { recursive: true });
        await page.screenshot({
          path: `${process.env.COLAB_CONVERSION_CAPTURE_DIR}/page-convert-${width}-${theme}.png`,
        });
      }
      await page
        .getByRole('dialog', { name: 'Convert to a structured page?' })
        .getByRole('button', { name: 'Convert page' })
        .click();
      await expect(
        page.frameLocator('iframe').getByRole('heading', { name: 'Metadata page' }),
      ).toHaveCount(0);
      await command(page, 'addExampleBlock');
      await (await pageAction(page, 'Switch back to HTML…')).click();
      const dialog = page.getByRole('dialog', { name: 'Switch back to HTML?' });
      await expect(dialog).toContainText('The page shows its old HTML and layout again.');
      await expect(dialog).toContainText(
        'Switching back removes the 1 block written since conversion.',
      );
      if (process.env.COLAB_CONVERSION_CAPTURE_DIR) {
        await page.screenshot({
          path: `${process.env.COLAB_CONVERSION_CAPTURE_DIR}/page-revert-${width}-${theme}.png`,
        });
      }
      await dialog.getByRole('button', { name: 'Switch back', exact: true }).click();
      await expect(
        page.frameLocator('iframe').getByRole('heading', { name: 'Metadata page' }),
      ).toBeVisible();
    });
test('revert refuses when the block count changed after confirmation opened', async ({ page }) => {
  await ready(page);
  await (await pageAction(page, 'Convert to structured page…')).click();
  await page
    .getByRole('dialog', { name: 'Convert to a structured page?' })
    .getByRole('button', { name: 'Convert page' })
    .click();
  await (await pageAction(page, 'Switch back to HTML…')).click();
  const dialog = page.getByRole('dialog', { name: 'Switch back to HTML?' });
  await expect(dialog).toContainText('removes the 0 blocks');
  await command(page, 'addExampleBlock');
  await dialog.getByRole('button', { name: 'Switch back', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText(
    'The page changed. Open the confirmation again and check the block count.',
  );
  const proof = await command(page, 'proof');
  expect(proof.view.pageType).toBe('blocks');
  expect(Object.keys(proof.view.blocks)).toHaveLength(1);
});
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`metadata menu, registry and About at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await ready(page);
      await expect(await pageAction(page, 'Questions…')).toBeVisible();
      await expect(page.getByRole('menuitem', { name: /creator/i })).toHaveCount(0);
      await page.keyboard.press('Escape');
      const dialog = await open(page, 'Questions…');
      await expect(dialog.locator('.metadata-question-state')).toHaveText([
        'Open',
        'Answered',
        'Handled',
        'Open',
      ]);
      await expect(dialog.getByText('Removed from page source')).toHaveCount(2);
      await expect(
        dialog.getByText('2 open · 1 answered · 1 handled', { exact: true }),
      ).toBeVisible();
      await expect(dialog.getByText('Assigned to First owner', { exact: true })).toHaveCount(4);
      const row = dialog.locator('.metadata-questions > li').first();
      const action = row.getByRole('button', { name: 'Mark handled', exact: true });
      expect((await action.boundingBox())!.width).toBeLessThan(
        (await row.boundingBox())!.width * 0.75,
      );
      const first = dialog
        .locator('li')
        .filter({ has: page.getByText('First question', { exact: true }) });
      await first.getByRole('button', { name: 'Mark handled', exact: true }).click();
      await expect(first.locator('.metadata-question-state')).toHaveText('Handled');
      await first.getByRole('button', { name: 'Reopen', exact: true }).click();
      await expect(first.locator('.metadata-question-state')).toHaveText('Open');
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
        true,
      );
      await dialog.getByRole('button', { name: 'Close', exact: true }).click();
      await expect(
        page.locator('.page-header-actions').getByRole('button', { name: 'More', exact: true }),
      ).toBeFocused();
      await (await pageAction(page, 'About this page')).click();
      const about = page.locator('.tmt-ui-drawer[data-panel=about]');
      await expect(about.locator('.page-attribution dt').first()).toHaveText('Owner');
      await expect(about.locator('.page-attribution dd').first()).toHaveText('First owner');
      await expect(about.getByText('Original author', { exact: true })).toHaveCount(2);
      const proof = await command(page, 'proof');
      expect(proof.commands.map((item: { action: string }) => item.action)).toEqual([
        'question.handle',
        'question.reopen',
      ]);
    });
  }
test('a stale choice stays visible with its reason, and Retry reads the page again', async ({
  page,
}) => {
  await ready(page);
  const dialog = await open(page, 'Questions…');
  const first = dialog
    .locator('li')
    .filter({ has: page.getByText('First question', { exact: true }) });
  await command(page, 'setMode', 'stale');
  await first.getByRole('button', { name: 'Mark handled', exact: true }).click();
  await expect(dialog.getByRole('alert')).toContainText(
    'The page changed first, so nothing was changed.',
  );
  await expect(first.locator('.metadata-question-state')).toHaveText('Open');
  await command(page, 'setMode', 'ready');
  await dialog.getByRole('button', { name: 'Retry', exact: true }).click();
  await first.getByRole('button', { name: 'Mark handled', exact: true }).click();
  await expect(first.locator('.metadata-question-state')).toHaveText('Handled');
});
test('link editor sees states read-only without owner-store CLI guidance', async ({ page }) => {
  await ready(page, '?role=editor');
  const dialog = await open(page, 'Questions…');
  await expect(
    dialog.getByText('Only the page owner can change this here', { exact: true }),
  ).toBeVisible();
  await expect(dialog.getByRole('button', { name: /Mark handled|Reopen/ })).toHaveCount(0);
  await expect(dialog.locator('code')).toHaveCount(0);
  expect((await command(page, 'proof')).commands).toEqual([]);
});
test('unknown discussion is shown as verification, never open questions', async ({ page }) => {
  await ready(page);
  await command(page, 'checking');
  const dialog = await open(page, 'Questions…');
  await expect(dialog.getByText('Verifying question answers…', { exact: true })).toBeVisible();
  await expect(dialog.locator('.metadata-question-state')).toHaveCount(0);
});
test('pending metadata fences reactivation and dismissal, with one overlay', async ({ page }) => {
  await ready(page);
  const dialog = await open(page, 'Questions…');
  await command(page, 'setMode', 'pending');
  const save = dialog.getByRole('button', { name: 'Mark handled', exact: true }).first();
  await save.click();
  await expect(save).toHaveAttribute('aria-busy', 'true');
  await save.press('Enter');
  await page.keyboard.press('Escape');
  await expect(dialog).toBeVisible();
  expect((await command(page, 'proof')).commands).toHaveLength(1);
  await expect(page.locator('dialog[open]')).toHaveCount(1);
  await command(page, 'settle');
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(dialog).not.toBeVisible();
});

test('a removed registered question stays in metadata and out of anchored header navigation', async ({
  page,
}) => {
  await ready(page);
  await expect(pendingDot(page, 1)).toBeVisible();
  await (await pageAction(page, 'Questions…')).click();
  const dialog = page.getByRole('dialog', { name: 'Questions', exact: true });
  const removed = dialog
    .getByRole('listitem')
    .filter({ has: page.getByText('Removed question', { exact: true }) });
  await expect(removed.getByText('Removed from page source', { exact: true })).toBeVisible();
  await removed.getByRole('button', { name: 'Mark handled', exact: true }).click();
  await expect(removed.locator('.metadata-question-state')).toHaveText('Handled');
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(pendingDot(page, 1)).toBeVisible();
});

test('a metadata edit preserves a dirty Source draft and original attribution', async ({
  page,
}) => {
  await ready(page);
  await (await pageAction(page, 'Source')).click();
  const source = page.getByRole('textbox', { name: 'Page source', exact: true });
  const base = await source.inputValue();
  const draft = base + '\n<p>A retained unsaved draft</p>';
  await source.fill(draft);
  await page.getByRole('button', { name: 'Close Source', exact: true }).click();
  const dialog = await open(page, 'Questions…');
  await dialog.getByRole('button', { name: 'Mark handled', exact: true }).first().click();
  await expect(dialog.locator('.metadata-question-state').first()).toHaveText('Handled');
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await (await pageAction(page, 'Source')).click();
  await expect(source).toHaveValue(draft);
  const proof = await command(page, 'proof');
  expect(proof.view.source).toBe(base);
  expect(proof.view.originalAuthor).toBe('Original author');
  expect(proof.commands).toHaveLength(1);
});

test('owner changes seed new question drafts without remounting dirty drafts or rewriting sent recipients', async ({
  page,
}) => {
  const run = (method: string, value?: unknown) =>
    page.evaluate(
      async ({ method, value }) => {
        const path = '/test/ask-page-browser.tsx';
        return (await import(path))[method](value);
      },
      { method, value },
    );
  await page.goto('/');
  await run('mount', { creator: true });
  await run('questionGroup', { split: true, agents: ['', ''] });
  const rows = page.locator('.question-line');
  await rows.first().click();
  await page.getByLabel('Keep it', { exact: true }).check();
  await expect(
    page.getByRole('button', { name: 'Send answer · to @Agent 1', exact: true }),
  ).toBeVisible();
  await run('changePageOwner', 1);
  await expect(page.getByLabel('Keep it', { exact: true })).toBeChecked();
  await expect(
    page.getByRole('button', { name: 'Send answer · to @Agent 1', exact: true }),
  ).toBeVisible();
  await rows.nth(1).click();
  await page.getByLabel('Your answer', { exact: true }).fill('Keep this second draft');
  await expect(
    page.getByRole('button', { name: 'Send answer · to @Agent 2', exact: true }),
  ).toBeVisible();
  await rows.first().click();
  await page.getByRole('button', { name: 'Send answer · to @Agent 1', exact: true }).click();
  await expect(rows.first()).toHaveAttribute('aria-label', /Answered:/);
  await expect.poll(async () => (await run('proof')).sends.length).toBe(1);
  const sent = (await run('proof')).sends;
  expect(sent[0].agentId).toBe('00000000-0000-4000-8000-000000000006');
  await run('changePageOwner', 2);
  await rows.nth(1).click();
  await expect(page.getByLabel('Your answer', { exact: true })).toHaveValue(
    'Keep this second draft',
  );
  await expect(
    page.getByRole('button', { name: 'Send answer · to @Agent 2', exact: true }),
  ).toBeVisible();
  expect((await run('proof')).sends).toEqual(sent);
});

import answerVectors from '../../../contracts/vectors/question-answers-v1.json' with { type: 'json' };
for (const vector of answerVectors.cases)
  test(`native/browser registry parity: ${vector.name}`, async ({ page }) => {
    await ready(page);
    await command(page, 'registryVector', vector);
    const dialog = await open(page, 'Questions…');
    // Wait for the projected rows before checking the real frame. The component test
    // verifies every label against this same native corpus.
    await expect(dialog.locator('.metadata-question-state')).toHaveCount(vector.expected.length);
    await dialog.getByRole('button', { name: 'Close', exact: true }).click();
    // #5814: this corpus has no authored controls; retained state cannot supply an anchor.
    await expect(pendingDot(page)).toHaveCount(0);
  });

test('an ID collision cannot supply a reading or registered question with a false target', async ({
  page,
}) => {
  await ready(page);
  await command(page, 'readingCollision');
  // #5814 retains the source and registry, but the shared control owner refuses the colliding slot.
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Same ID reading' }),
  ).toBeVisible();
  await expect(page.getByLabel('✓ Nothing waits', { exact: true })).toBeVisible();
  await expect(pendingDot(page)).toHaveCount(0);
  const dialog = await open(page, 'Questions…');
  await expect(dialog.locator('.metadata-question-title strong')).toHaveText([
    'First question',
    'Second question',
    'Handled question',
    'Removed question',
  ]);
});

test('short phone viewport keeps long registry content reachable and restores dialog focus', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 568 });
  await ready(page);
  await command(page, 'longLabels');
  const dialog = await open(page, 'Questions…');
  await expect(dialog.locator('.metadata-question-title strong')).toHaveCount(4);
  await expect(
    dialog.getByRole('button', { name: 'Mark handled', exact: true }).last(),
  ).toBeAttached();
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  const more = page
    .locator('.page-header-actions')
    .getByRole('button', { name: 'More', exact: true });
  await expect(more).toBeFocused();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
});

test('navigation disposes a pending editor and its late result cannot reopen an overlay', async ({
  page,
}) => {
  await ready(page);
  const dialog = await open(page, 'Questions…');
  await command(page, 'setMode', 'pending');
  const save = dialog.getByRole('button', { name: 'Mark handled', exact: true }).first();
  await save.click();
  await expect(save).toHaveAttribute('aria-busy', 'true');
  await page.evaluate(() => {
    location.hash = '/';
  });
  await expect(dialog).not.toBeVisible();
  await command(page, 'settle');
  await expect(page.locator('dialog[open]')).toHaveCount(0);
  expect((await command(page, 'proof')).commands).toHaveLength(1);
});

test('an explicit empty registry replaces legacy markup pending targets', async ({ page }) => {
  await ready(page);
  await expect(pendingDot(page, 1)).toBeVisible();
  await command(page, 'emptyRegistry');
  await expect(pendingDot(page)).toHaveCount(0);
});
