import { expect, test, type Page } from '@playwright/test';
import { reviewScreenshot } from './captures.js';

const fixture = '/test/send-identity-browser.tsx';
const anonymous = {
  state: 'anonymous',
  reason: 'USER_NAME_UNAVAILABLE',
  message:
    'USER_NAME_UNAVAILABLE: no login name; set one with tmt config set user.name <name> and send again.',
};
const renamed = { state: 'person', name: 'ben-user', renamedFrom: 'ben' };
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
const line = (page: Page) => page.getByTestId('send-identity');

test('a refused name is told once: Dismiss removes the line in Chat', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');
  await run(page, 'mountChat', anonymous);
  await expect(line(page)).toBeVisible();
  await line(page).scrollIntoViewIfNeeded();
  await reviewScreenshot(page, 'send-identity-anonymous-390.png');
  // A later send in the same page session does not bring it back, even after a dismissal.
  await run(page, 'sendAgain', renamed);
  await expect(line(page)).toHaveCount(1);
  await line(page).getByRole('button', { name: 'Dismiss' }).click();
  await expect(line(page)).toHaveCount(0);
  await run(page, 'sendAgain', anonymous);
  await expect(line(page)).toHaveCount(0);
});

test('a name collision is visible in Chat on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');
  // An older Remote can omit identity. Its Chat still opens.
  await run(page, 'mountChat');
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  await run(page, 'mountChat', renamed);
  await expect(line(page)).toBeVisible();
  await line(page).scrollIntoViewIfNeeded();
  await reviewScreenshot(page, 'send-identity-renamed-390.png');
});
