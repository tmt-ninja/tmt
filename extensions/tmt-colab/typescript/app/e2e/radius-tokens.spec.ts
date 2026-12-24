import { expect, test, type Locator } from '@playwright/test';
import { mount, openChat, attach, send } from '../test/attachment-page.js';
import { pageAction } from '../test/page-actions.js';
import { sheetMarkers } from './sheet-markers.js';

// Rounded authoring controls distinguish field, card, menu and pill roles.
const radius = (locator: Locator) =>
  locator.evaluate((node) => {
    const style = getComputedStyle(node);
    return [
      style.borderTopLeftRadius,
      style.borderTopRightRadius,
      style.borderBottomRightRadius,
      style.borderBottomLeftRadius,
    ];
  });
const all = (px: string) => [px, px, px, px];

for (const width of [1440, 390])
  test(`attachments, the mention list and the viewer use the radius tokens at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await mount(page);
    const { panel, input } = await openChat(page);
    await input.fill('Image with a message.');
    await attach(page, [
      {
        name: 'image-1.png',
        mimeType: 'image/png',
        buffer: Buffer.from(
          'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
          'base64',
        ),
      },
    ]);
    await send(page).click();
    const thumbnail = panel.locator('.attachment-thumbnail').first();
    await expect(thumbnail).toBeVisible();
    expect(await radius(thumbnail)).toEqual(all('10px'));
    await thumbnail.click();
    // A Chat image opens in the design system's image viewer, a surface-radius layer.
    const viewer = page.locator('.tmt-block-image-viewer');
    await expect(viewer).toBeVisible();
    expect(await radius(viewer)).toEqual(all('18px'));
    await page.keyboard.press('Escape');
    await input.click();
    await input.pressSequentially('@');
    const list = page.locator('.tmt-listbox-input-list:visible').first();
    await expect(list).toBeVisible();
    expect(await radius(list)).toEqual(all('14px'));
    expect(await radius(list.locator('.tmt-listbox-option').first())).toEqual(all('10px'));
  });

test("the Selection callout is rounded like the rail's tooltips", async ({ page }) => {
  await mount(page);
  await page.getByRole('button', { name: 'Selection mode', exact: true }).click();
  // The hint is a callout beside the pressed button (#7026): the field radius tooltips use.
  expect(await radius(page.locator('.tmt-side-rail-callout'))).toEqual(all('10px'));
});

test('the New messages chip is rounded', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  const fixture = '/test/ask-page-browser.tsx';
  const run = (method: string, argument?: unknown) =>
    page.evaluate(
      async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
      {
        fixture,
        method,
        argument,
      },
    );
  await run('mount', { history: 'chat' });
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('.status')).toContainText('Live');
  await (await pageAction(host, 'Chat')).click();
  const window = page.getByTestId('chat-panel');
  const history = window.locator('.conversation-messages');
  await expect
    .poll(() => history.evaluate((node) => node.scrollHeight - node.clientHeight))
    .toBeGreaterThan(200);
  await history.evaluate((node) => {
    node.scrollTop = 100;
  });
  await history.evaluate(
    () => new Promise<void>((resolve) => requestAnimationFrame(() => resolve())),
  );
  await run('scrollArrival');
  await expect(window.getByRole('button', { name: 'New messages', exact: true })).toBeVisible();
  expect(await radius(window.locator('.conversation-arrivals'))).toEqual(all('14px'));
});

test('the group marker is a pill', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  const fixture = '/test/ask-page-browser.tsx';
  await page.evaluate(async (path) => (await import(path)).mount({ creator: true }), fixture);
  await page.evaluate(async (path) => (await import(path)).annotationLook(), fixture);
  const group = sheetMarkers(page, '.annotation-number[data-colab-group]').first();
  // One retried read: the frame redraws its markers on each resolve (#6356).
  await expect(group).toHaveCSS('border-top-left-radius', '999px');
});
