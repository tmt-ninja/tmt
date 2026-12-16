import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
import { chooseTheme } from '../test/shell-menu.js';

const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
async function mount(page: Page, question: object) {
  // One load per test: a later mount replaces the fixture's root and Remote double in place, with
  // the storage (web and IndexedDB), selection and hover a new tab would have.
  if (page.url() === 'about:blank') await page.goto('/');
  else {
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
  await run(page, 'mount', {});
  await run(page, 'question', question);
  await expect(page.locator('[data-inline-question]')).not.toHaveAttribute('data-detached');
  const card = page.locator('.question-group-card');
  await card.locator('.question-line').click();
  return card;
}

// One view keeps the shard model's budget: the narrow dark one.
for (const width of [390]) {
  for (const theme of ['dark'] as const) {
    test(`choice rows are the shared row in one wrapped line, picked by a digit that no cap draws ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      const card = await mount(page, {
        kind: 'multiple',
        choices: ['Keep it', 'Change it'],
        other: true,
      });
      if (theme === 'dark') await chooseTheme(page.locator('#ask-page-fixture'), 'Dark');
      const rows = card.locator('.tmt-ui-choice');
      await expect(rows).toHaveCount(3);
      // The kind line and the instruction head the group.
      await expect(card.locator('.question-kind')).toHaveText('Multiple choice · Other available');
      await expect(card.locator('.tmt-ui-choices-legend')).toHaveText(
        'Choose any that apply, or write your own.',
      );
      // No row draws a key cap: the digit that picks a row is announced to assistive technology and
      // as the row control's hint, and the control is named by its label alone.
      await expect(card.locator('kbd')).toHaveCount(0);
      for (const [index, name] of ['Keep it', 'Change it', 'Other'].entries()) {
        const control = rows.nth(index).getByRole('checkbox', { name, exact: true });
        await expect(control).toHaveCount(1);
        await expect(control).toHaveAttribute('aria-keyshortcuts', String(index + 1));
        await expect(control).toHaveAttribute('title', `Press ${index + 1} to pick`);
      }
      // The old private row is gone.
      await expect(card.locator('.question-option, .question-option-key')).toHaveCount(0);
      // The Other field is not drawn until Other is picked; then it sits under the choices.
      const field = card.getByLabel('Your other answer', { exact: true });
      await expect(field).toHaveCount(0);
      await card.getByRole('checkbox', { name: 'Other', exact: true }).check();
      await expect(field).toBeVisible();
      await expect(field).toHaveAttribute('placeholder', 'Tell us what is missing…');
      const [fieldBox, otherBox] = [
        await field.boundingBox(),
        await card.getByRole('checkbox', { name: 'Other', exact: true }).boundingBox(),
      ];
      expect(fieldBox!.y).toBeGreaterThan(otherBox!.y + otherBox!.height);
      await field.fill('Something else');
      await card.getByRole('checkbox', { name: 'Keep it', exact: true }).check();
      await expect(card.getByRole('checkbox', { name: 'Keep it', exact: true })).toBeChecked();
      await expect(card.getByRole('checkbox', { name: 'Other', exact: true })).toBeChecked();
      await page.screenshot({ path: capturePath(`question-rows-${width}-${theme}.png`) });
    });
  }
}

test('a single question picks its row with the digit and the Other row clears the choice', async ({
  page,
}) => {
  const card = await mount(page, {
    kind: 'single',
    choices: ['Keep it', 'Change it'],
    other: true,
  });
  await card.locator('.question-card:visible').first().focus();
  await page.keyboard.press('2');
  await expect(card.getByRole('radio', { name: 'Change it', exact: true })).toBeChecked();
  await page.keyboard.press('3');
  await expect(card.getByRole('radio', { name: 'Other', exact: true })).toBeChecked();
  await expect(card.getByRole('radio', { name: 'Change it', exact: true })).not.toBeChecked();
  await expect(card.getByLabel('Your other answer', { exact: true })).toBeVisible();
  // A digit also works while a choice has focus, and the focus follows the pick; in a text field
  // it is just a character.
  await card.getByRole('radio', { name: 'Change it', exact: true }).focus();
  await page.keyboard.press('1');
  await expect(card.getByRole('radio', { name: 'Keep it', exact: true })).toBeChecked();
  await expect(card.getByRole('radio', { name: 'Keep it', exact: true })).toBeFocused();
  await expect(card.getByLabel('Your other answer', { exact: true })).toHaveCount(0);
  await card.getByRole('radio', { name: 'Other', exact: true }).check();
  await card.getByLabel('Your other answer', { exact: true }).focus();
  await page.keyboard.type('2');
  await expect(card.getByLabel('Your other answer', { exact: true })).toHaveValue('2');
});

for (const width of [1586, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`choice descriptions keep label-only answers and native controls ${width} ${theme}`, async ({
      page,
    }) => {
      // Two former cases, each with the default 30 s budget.
      test.setTimeout(2 * 30_000);
      await page.setViewportSize({ width, height: 900 });
      for (const kind of ['single', 'multiple'] as const)
        await test.step(kind, async () => {
          const description = 'Open the discussion when a user clicks an inline marker.';
          const card = await mount(page, {
            kind,
            choices: [{ label: 'Keep it', description }, { label: 'Change it' }],
            other: true,
          });
          await chooseTheme(page, theme === 'dark' ? 'Dark' : 'Light');
          const role = kind === 'single' ? 'radio' : 'checkbox';
          const first = card.getByRole(role, { name: 'Keep it', exact: true });
          await expect(first).toHaveAccessibleDescription(description);
          await expect(
            card.getByRole(role, { name: 'Change it', exact: true }),
          ).toHaveAccessibleDescription('Press 2 to pick');
          await expect(card.locator('.tmt-ui-choices')).toHaveAttribute('data-layout', 'stack');
          await card.getByText(description, { exact: true }).click();
          await expect(first).toBeChecked();
          await first.focus();
          await page.keyboard.press('2');
          await expect(card.getByRole(role, { name: 'Change it', exact: true })).toBeChecked();
          if (kind === 'single') await expect(first).not.toBeChecked();
          else await expect(first).toBeChecked();
          expect(
            await page.evaluate(() => document.documentElement.scrollWidth),
          ).toBeLessThanOrEqual(width);
          await page.screenshot({
            path: capturePath(`choice-description-${kind}-${width}-${theme}.png`),
          });
          await card.getByRole('button', { name: /^Send answer/ }).click();
          await expect(card.locator('.question-line')).toHaveAttribute('aria-expanded', 'false');
          const threads = await run(page, 'discussionProof');
          expect(threads).toHaveLength(1);
          expect(threads[0].comments[0].body).toBe(
            `Answer to “Which heading should we use?”: ${kind === 'single' ? 'Change it' : 'Keep it; Change it'}\nPage: Live shared page\n@Agent 1`,
          );
          expect(threads[0].comments[0].body).not.toContain(description);
        });
    });

// Choices with descriptions stack as rows, like the block-page question's choices
// (`.tmt-block-question-choices`): the card radius and a small row gap, never full-width pills
// that touch. Short inline choices stay pills (#6316). The rules win in either stylesheet order.
for (const width of [1440, 390])
  test(`stacked described choices are spaced card-radius rows; inline choices stay pills ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    const described = await mount(page, {
      kind: 'multiple',
      choices: [
        { label: 'Keep it', description: 'Open the discussion on a marker.' },
        { label: 'Change it', description: 'Show the thread in the side panel.' },
      ],
      other: true,
    });
    const list = described.locator('.tmt-ui-choices');
    await expect(list).toHaveAttribute('data-layout', 'stack');
    const tokens = await list.evaluate((node) => {
      const style = getComputedStyle(node);
      const probe = (value: string) => {
        const element = document.createElement('div');
        element.style.cssText = `position:absolute;width:${value};border-radius:${value}`;
        node.append(element);
        const width = getComputedStyle(element).width;
        element.remove();
        return width;
      };
      return {
        gap: style.rowGap,
        spaceS: probe('var(--tmt-ui-space-s)'),
        radius: probe('var(--tmt-ui-radius-card)'),
      };
    });
    expect(tokens.gap).toBe(tokens.spaceS);
    const chips = described.locator('.question-choice-chip');
    await expect(chips).toHaveCount(3);
    for (const radius of await chips.evaluateAll((nodes) =>
      nodes.map((node) => getComputedStyle(node).borderTopLeftRadius),
    ))
      expect(radius).toBe(tokens.radius);
    const boxes = await chips.evaluateAll((nodes) =>
      nodes.map((node) => node.getBoundingClientRect().toJSON() as DOMRect),
    );
    for (let index = 1; index < boxes.length; index++)
      expect(Math.round(boxes[index]!.top - boxes[index - 1]!.bottom)).toBe(
        Number.parseFloat(tokens.spaceS),
      );

    const inline = await mount(page, { kind: 'single', choices: ['Keep it', 'Change it'] });
    await expect(inline.locator('.tmt-ui-choices')).toHaveAttribute('data-layout', 'inline');
    const pill = await inline
      .locator('.tmt-ui-choices')
      .evaluate((node) => getComputedStyle(node).getPropertyValue('--tmt-ui-radius-pill').trim());
    for (const radius of await inline
      .locator('.question-choice-chip')
      .evaluateAll((nodes) => nodes.map((node) => getComputedStyle(node).borderTopLeftRadius)))
      expect(radius).toBe(pill);
  });
