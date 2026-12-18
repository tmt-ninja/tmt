import { expect, type Locator } from '@playwright/test';

/** A new design system's creation, as its dialog reports it (#7240). Creating copies the template's
 * pages and then publishes the first version; the dialog's status line names each step, says "Still
 * creating" after 60 s with no step, and an alert names a refusal. This waits while the steps
 * advance, and fails at once in the dialog's own words on a stall or a refusal, never on a fixed
 * budget shorter than a slow runner's creation. */
export async function awaitCreation(dialog: Locator, limit: number) {
  const started = Date.now();
  let step = '';
  const state = async () => {
    if ((await dialog.count()) === 0) return 'closed';
    const refusal = (await dialog.getByRole('alert').allTextContents()).join(' ');
    if (refusal) return `refused: ${refusal}`;
    step = (await dialog.getByRole('status').allTextContents()).join(' ') || step;
    return step.startsWith('Still creating') ? `stalled: ${step}` : 'creating';
  };
  let last = 'creating';
  await expect
    .poll(async () => (last = await state()), { timeout: limit, intervals: [250] })
    .not.toBe('creating');
  // The CI log keeps how long creation took on that runner and where it ended (#7240).
  console.log(
    `design system creation: ${last} after ${Date.now() - started} ms (last step: ${step || 'none'})`,
  );
  expect(last, 'the New design system dialog').toBe('closed');
}
