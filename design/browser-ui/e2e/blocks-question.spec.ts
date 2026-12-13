import { expect, test } from '@playwright/test';

test('a choice question requires text for Other and sends the selected answer', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountQuestion();
  });
  const question = page.getByRole('group', { name: 'Which screen first?' });
  await question.getByLabel('Other…').check();
  const field = question.getByRole('textbox', { name: 'Other: your answer' });
  await expect(field).toBeFocused();
  await expect(question.getByRole('button', { name: 'Send' })).toBeDisabled();
  await field.fill('Start with the phone');
  // Shift+Enter is a new line; an IME's Enter only ends its composition; Enter sends (#6400).
  await field.press('Shift+Enter');
  await expect(field).toHaveValue('Start with the phone\n');
  await field.press('Backspace');
  for (const composing of [{ isComposing: true }, { keyCode: 229 }])
    await field.evaluate((node, init) => {
      const event = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, ...init });
      if ('keyCode' in init) Object.defineProperty(event, 'keyCode', { value: init.keyCode });
      node.dispatchEvent(event);
    }, composing);
  await expect(page.locator('[data-answer]')).toHaveText('');
  await field.press('Enter');
  await expect(page.locator('[data-answer]')).toHaveText(
    '{"choices":[],"other":"Start with the phone"}',
  );
  await question.getByLabel('Insert menu').check();
  await expect(field).toHaveCount(0);
  await question.getByRole('button', { name: 'Send' }).click();
  await expect(page.locator('[data-answer]')).toHaveText('{"choices":["Insert menu"]}');
});

for (const width of [1440, 390]) {
  test(`Other counts and sends up to 2000 code points at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.evaluate(async () => {
      const fixture = '/blocks-harness.tsx';
      (await import(fixture)).mountQuestion();
    });
    const question = page.getByRole('group', { name: 'Which screen first?' });
    await question.getByLabel('Other…').check();
    const field = question.getByRole('textbox', { name: 'Other: your answer' });
    await field.fill('🟢'.repeat(1599));
    await expect(field).toHaveAccessibleDescription('');
    await field.fill('🟢'.repeat(1600));
    await expect(question.getByText('1600 / 2000', { exact: true })).toBeVisible();

    const answer = '🟢'.repeat(2000);
    await field.fill(answer + 'x');
    await expect(field).toHaveValue(answer);
    await expect(question.getByText('2000 / 2000', { exact: true })).toBeVisible();
    await question.getByRole('button', { name: 'Send' }).click();
    await expect(page.locator('[data-answer]')).toHaveText(
      JSON.stringify({ choices: [], other: answer }),
    );
  });
}

test('multiple choice keeps selections when the Other text is cleared', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountQuestion('multiple');
  });
  const question = page.getByRole('group', { name: 'Which screen first?' });
  await question.getByLabel('Insert menu').check();
  const other = question.getByLabel('Other…');
  await other.check();
  const field = question.getByRole('textbox', { name: 'Other: your answer' });
  await page.keyboard.type('a');
  await page.keyboard.press('Backspace');
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('');
  await expect(other).toBeChecked();
  await expect(question.getByLabel('Insert menu')).toBeChecked();
  const send = question.getByRole('button', { name: 'Send' });
  await expect(send).toBeDisabled();
  await expect(page.locator('[data-answer]')).toHaveText('');

  await other.uncheck();
  await expect(field).toHaveCount(0);
  await expect(question.getByLabel('Insert menu')).toBeChecked();
  await send.click();
  await expect(page.locator('[data-answer]')).toHaveText('{"choices":["Insert menu"]}');
});

test('a short answer is bounded by characters and sends with a keyboard shortcut', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountQuestion('short');
  });
  const question = page.getByRole('group', { name: 'Which screen first?' });
  const field = question.getByRole('textbox', { name: 'Your answer' });
  await field.fill('🟢'.repeat(205));
  await expect(field).toHaveValue('🟢'.repeat(200));
  await field.press('Control+Enter');
  await expect(page.locator('[data-answer]')).toHaveText(
    JSON.stringify({ choices: [], text: '🟢'.repeat(200) }),
  );
});

test('an answered question expands and collapses with the answer retained', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountAnsweredQuestion();
  });
  const strip = page.getByRole('button', { name: /Which screen first.*Insert menu/ });
  await expect(strip).toHaveAttribute('aria-expanded', 'false');
  await strip.click();
  await expect(strip).toHaveAttribute('aria-expanded', 'true');
  // A fresh form to change it starts from the answer given (#6749).
  await expect(page.getByLabel('Insert menu', { exact: true })).toBeChecked();
  await expect(page.getByLabel('Block handle', { exact: true })).not.toBeChecked();
  await expect(page.getByRole('button', { name: 'Follow up' })).toBeVisible();
  await strip.click();
  await expect(strip).toHaveAttribute('aria-expanded', 'false');
});

test('number shortcuts select choices and focus Other', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/blocks-harness.tsx';
    (await import(fixture)).mountQuestion();
  });
  const question = page.getByRole('group', { name: 'Which screen first?' });
  const first = question.getByLabel('Insert menu');
  await first.focus();
  await first.press('2');
  await expect(question.getByLabel('Block handle')).toBeChecked();
  await first.press('3');
  await expect(question.getByRole('textbox', { name: 'Other: your answer' })).toBeFocused();
  await expect(question.getByLabel('Block handle')).not.toBeChecked();
});
