import { expect, type Locator } from '@playwright/test';

/** An answered strip exposes its state through its accessible label. */
export async function expectAnswered(line: Locator, answer: string) {
  await expect(line).toHaveAttribute('aria-label', /Answered:/);
  await expect(line.locator('.question-line-answer')).toContainText(answer);
}

/** The answer is stored and on its line, but its agent is not asked yet (#9353). */
export async function expectSending(line: Locator, answer: string) {
  await expect(line).toHaveAttribute('aria-label', /Not sent yet:/);
  await expect(line.locator('.question-line-answer')).toContainText(answer);
}

/** History assertions hand off from the admitted fold, independent of renderer placement. */
export async function openAnsweredQuestion(line: Locator) {
  await expect(line).toBeEnabled();
  await expect(line).toHaveAttribute('aria-expanded', 'false');
  await line.press('Enter');
  await expect(line).toHaveAttribute('aria-expanded', 'true');
}
