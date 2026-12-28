import { expect, type Page } from '@playwright/test';
import { pageAction } from './page-actions.js';
import { text } from '../src/strings.js';
import { annotationInput } from '../acceptance/harness/ask.js';

export const fixture = '/test/ask-page-browser.tsx';
// A 1x1 PNG: a real raster the parent may preview.
export const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  'base64',
);

export async function mount(page: Page) {
  await page.goto('/');
  await page.evaluate(async ({ fixture }) => (await import(fixture)).mount({ attachments: true }), {
    fixture,
  });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
}
export const actions = async (page: Page): Promise<string[]> =>
  page.evaluate(async (path) => (await import(path)).proof().actions, fixture);
export const threads = async (page: Page) =>
  page.evaluate(async (path) => (await import(path)).discussionProof(), fixture);
export async function openChat(page: Page) {
  const host = page.locator('#ask-page-fixture');
  const toggle = await pageAction(host, 'Chat');
  await toggle.click();
  const panel = page.locator(
    '#ask-page-fixture .tmt-side-panel .discussion-region[data-panel="chat"]',
  );
  return { panel, input: await annotationInput(panel, 'Agent 1') };
}
export async function attach(
  page: Page,
  files: { name: string; mimeType: string; buffer: Buffer }[],
) {
  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: text.messageAttach }).click();
  await (await chooser).setFiles(files);
}
/** Holds every read of the picked file with this name until `finishRead`. */
export const holdRead = (page: Page, name: string) =>
  page.evaluate((name) => {
    const read = File.prototype.arrayBuffer;
    File.prototype.arrayBuffer = async function (this: File) {
      if (this.name === name) document.documentElement.dataset.readHeld = name;
      if (this.name === name)
        await new Promise<void>((resolve, reject) =>
          addEventListener(
            'test-read',
            (event) =>
              (event as CustomEvent<boolean>).detail
                ? resolve()
                : reject(new DOMException('gone', 'NotReadableError')),
            { once: true },
          ),
        );
      return read.call(this);
    };
  }, name);
export const finishRead = (page: Page, readable = true) =>
  page.evaluate((detail) => void dispatchEvent(new CustomEvent('test-read', { detail })), readable);
/** Send, or Comment on a new thread's card (m3, #7089). */
export const send = (page: Page) =>
  page
    .getByTestId('annotation-compose')
    .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true });
