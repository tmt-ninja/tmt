import { readFileSync } from 'node:fs';
import { expect, test, type Page, type Route } from '@playwright/test';
import { servePageRuntime } from './page-runtime.js';

// What a frame draws a design system with is a late chunk (`src/design-frame.ts`, #9095), so first
// paint does not carry it. These tests hold, drop or watch that chunk.
const FILE = /\/assets\/design-frame-[\w-]+\.js$/;
const bundle = JSON.parse(
  readFileSync(
    new URL('../../../../../design/systems/tmt-gui/generated/bundle.json', import.meta.url),
    'utf8',
  ),
) as { hash: string };
const source = `<meta name="tmt-ds" content="tmt-gui@0.1.0#${bundle.hash}"><h1>Pinned page</h1><tmt-ui-button>Save</tmt-ui-button>`;

async function lateFile(page: Page, answer: (route: Route) => Promise<void>) {
  const asked: string[] = [];
  await page.route(FILE, async (route) => {
    asked.push(new URL(route.request().url()).pathname);
    await answer(route);
  });
  return asked;
}

/** Starts a pinned page's frame and does not wait for it; `data-state` follows it. */
async function start(page: Page) {
  await page.evaluate(
    async ({ source, bundle }) => {
      const path = '/src/renderer.ts';
      const { mountRenderer } = await import(path);
      const host = document.createElement('div');
      host.id = 'probe';
      document.body.prepend(host);
      void mountRenderer(host, source, {
        signal: new AbortController().signal,
        onState: (state: string) => {
          host.dataset.state = state;
        },
        designSystem: {
          release: async () => bundle,
          draft: async () => bundle,
          watch: () => () => {},
        },
      });
    },
    { source, bundle },
  );
  return page.frameLocator('#probe iframe');
}

test('an open page has the chunk once it is idle, and a pinned page then asks for no more', async ({
  page,
}) => {
  await servePageRuntime(page);
  const asked = await lateFile(page, (route) => route.continue());
  const loaded = page.waitForResponse(FILE);
  await page.goto('/test/metadata-browser.html');
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Metadata page' }),
  ).toBeVisible();
  await (await loaded).finished();
  expect(asked).toHaveLength(1);
  const frame = await start(page);
  await expect(frame.getByRole('button', { name: 'Save' })).toBeVisible();
  expect(asked).toHaveLength(1);
});

test('a slow chunk holds the whole page back, so no component shows undrawn', async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>((done) => (release = done));
  await servePageRuntime(page);
  const asked = await lateFile(page, async (route) => {
    await held;
    await route.continue();
  });
  await page.goto('/');
  const frame = await start(page);
  await expect.poll(() => asked.length).toBe(1);
  await expect(page.locator('#probe')).not.toHaveAttribute('data-state', 'ready');
  await expect(frame.getByRole('heading', { name: 'Pinned page' })).toHaveCount(0);
  release();
  await expect(page.locator('#probe')).toHaveAttribute('data-state', 'ready');
  await expect(frame.getByRole('button', { name: 'Save' })).toHaveAttribute(
    'data-variant',
    'default',
  );
  await expect(frame.locator('[data-tmt-ds-notice]')).toHaveCount(0);
});

// After an upgrade an open tab asks for a file the server no longer has.
test('a chunk that is gone leaves the text and says to reload', async ({ page }) => {
  await servePageRuntime(page);
  await lateFile(page, (route) => route.fulfill({ status: 404, body: '' }));
  await page.goto('/');
  const frame = await start(page);
  await expect(frame.getByRole('heading', { name: 'Pinned page' })).toBeVisible();
  await expect(frame.getByRole('alert')).toHaveText(
    'This page’s components could not load. Reload Colab to show them.',
  );
});
