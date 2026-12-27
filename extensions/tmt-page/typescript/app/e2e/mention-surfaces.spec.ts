import { dismissOpen, pageAction } from '../test/page-actions.js';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { mkdirSync, writeFileSync } from 'node:fs';
import { captureDirectory } from './captures.js';
import { tokens } from './tokens.js';
import { sheetMarkers } from './sheet-markers.js';
const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
async function open(page: Page, surface: string, checking: boolean) {
  await run(page, 'mount', { creator: true, checking });
  const app = page.locator('#ask-page-fixture');
  await expect(app.locator('.status')).toContainText('Live');
  // The preceding surface may have left Chat covering the selection on a phone (#7572).
  if (surface !== 'chat') await dismissOpen(app);
  if (surface === 'thread') {
    await run(page, 'conversation', { surface: 'thread', state: 'replied' });
    await sheetMarkers(page).click();
  } else if (surface === 'chat') {
    const toggle = await pageAction(app, 'Chat');
    await toggle.click();
  } else {
    await page
      .frameLocator('#ask-page-fixture iframe')
      .locator('#selected')
      .evaluate((node) => {
        const range = node.ownerDocument.createRange();
        range.selectNodeContents(node);
        const selection = node.ownerDocument.getSelection()!;
        selection.removeAllRanges();
        selection.addRange(range);
      });
    await page.getByTestId('selection-ask').click();
  }
  return page.getByTestId(
    surface === 'chat'
      ? 'chat-panel'
      : surface === 'thread'
        ? 'comment-thread'
        : 'annotation-window',
  );
}
async function appearance(composer: Locator) {
  return composer.evaluate((node) => {
    const read = (element: Element) => {
      const style = getComputedStyle(element);
      return Object.fromEntries(
        [
          'border-radius',
          'box-shadow',
          'background-color',
          'color',
          'font-size',
          'padding',
          'border-bottom',
          'line-height',
          'display',
          'gap',
        ].map((key) => [key, style.getPropertyValue(key)]),
      );
    };
    return {
      field: read(node.querySelector('.message-composer-field')!),
      // The field's box: the shared chat composer's frame, or the card's own field surface.
      box: read(node.querySelector('.tmt-chat-composer-field, .rich-input-surface')!),
      status: read(node.querySelector('.annotation-hint[role="status"]')!),
      // Chat's Send is the shared chat composer's (#7026).
      send: read(
        node.querySelector(
          '.message-toolbar-end [data-variant="primary"], .tmt-chat-composer-send',
        )!,
      ),
      structure: [...node.querySelectorAll('*')]
        .map((element) => ({ tag: element.tagName, className: element.className }))
        .filter((element) => element.tag !== 'P'),
    };
  });
}
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`identical composers on all surfaces: ${width} ${theme}`, async ({ page }, testInfo) => {
      // Four former cases, each with the default 30 s budget.
      test.setTimeout(4 * 30_000);
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      const root = process.env.COLAB_MENTION_CAPTURE_DIR ?? captureDirectory();
      // Repeats can share a worker run; each keeps its own copy of the same captures.
      const directory = testInfo.repeatEachIndex
        ? `${root}/repeat-${testInfo.repeatEachIndex}`
        : root;
      mkdirSync(directory, { recursive: true });
      await page.goto('/test/ask-page-browser.html');
      // Each state and surface gets a new React root and Remote double in the loaded fixture.
      for (const state of ['default', 'multi', 'unknown', 'checking'])
        await test.step(state, async () => {
          // A new tab's empty storage, selection and hover: the last state's panel and thread-seen
          // records do not carry over.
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
          const proof: Record<string, unknown> = {};
          let chat: Awaited<ReturnType<typeof appearance>> | undefined;
          for (const surface of ['chat', 'annotate', 'thread']) {
            const window = await open(page, surface, state === 'checking');
            const composer = window.getByTestId('annotation-compose');
            const input = composer.getByRole('combobox', { name: 'Message', exact: true });
            await expect(composer).toBeVisible();
            if (state === 'checking') {
              await input.fill('@Agent 1 Explain.');
              await expect(composer.getByRole('status')).toHaveText(/^.+ · Checking for agents…$/);
              await expect(
                // A new thread's card sends with Comment (m3, #7089).
                composer.getByRole('button', {
                  name: /^(?:Send(?: · to .+)?|Comment)$/,
                  exact: true,
                }),
              ).toBeDisabled();
            } else {
              await expect(input).toHaveText('@Agent 1 ', { useInnerText: true });
              if (state === 'multi') {
                // Append after the prefilled chip even when the launcher focused the header.
                await input.click();
                await expect(input).toBeFocused();
                await page.keyboard.press(
                  process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End',
                );
                await page.keyboard.type('@Agent 2 Explain.');
                await expect(input).toHaveText('@Agent 1 @Agent 2 Explain.', {
                  useInnerText: true,
                });
              }
              if (state === 'unknown') {
                await input.press('ControlOrMeta+A');
                await input.pressSequentially('@missing Explain.');
              }
              const status = composer.getByRole('status', { includeHidden: true });
              await expect(status).toHaveAttribute('role', 'status');
              await expect(status).toHaveText(
                state === 'default'
                  ? 'Send to Agent 1 · Enter to send'
                  : state === 'multi'
                    ? 'Send to Agent 1, Agent 2 · Enter to send'
                    : 'Comment only · No agent named @missing. This posts as a comment.',
              );
              await expect(status).toBeVisible();
            }
            if (surface === 'chat' && state === 'unknown') {
              const send = composer.locator('.tmt-chat-composer-send');
              await expect(send).toBeInViewport({ ratio: 1 });
              const field = (await composer.locator('.tmt-chat-composer-field').boundingBox())!;
              const panel = (await window.boundingBox())!;
              expect(field.x + field.width).toBeLessThanOrEqual(panel.x + panel.width);
            }
            await expect(
              // A new thread's card sends with Comment (m3, #7089).
              composer.getByRole('button', {
                name: /^(?:Send(?: · to .+)?|Comment)$/,
                exact: true,
              }),
            ).toBeInViewport();
            await expect(composer.locator('.tmt-ui-field-label')).toHaveCSS('width', '1px');
            // Three surfaces, two composers (#7415). Chat and a thread have the shared chat composer:
            // its frame is the field's box, so the text has no corners of its own. The new thread's
            // card is a form with its own field, which keeps the field radius.
            const shared = surface !== 'annotate';
            await expect(composer.locator('.tmt-chat-composer')).toHaveCount(shared ? 1 : 0);
            await expect(input).toHaveCSS(
              'border-radius',
              shared ? '0px' : tokens.browser.metric['radius-field'],
            );
            await expect(input).toHaveCSS('box-shadow', 'none');
            // Chat and a thread can open with different focus targets. Compare their frames
            // in the same state, including the focus border.
            await input.focus();
            await expect(input).toBeFocused();
            const current = await appearance(composer);
            if (surface === 'chat') chat = current;
            // A thread's composer is Chat's: the same box, text and status line.
            else if (surface === 'thread') {
              // The frame's own look; its type is the panel's and reaches no text of its own.
              const frame = (box: Record<string, string>) =>
                Object.fromEntries(
                  Object.entries(box).filter(
                    ([key]) => !['color', 'font-size', 'line-height'].includes(key),
                  ),
                );
              expect(frame(current.box)).toEqual(frame(chat!.box));
              expect(current.field).toEqual(chat!.field);
              // A thread's composer follows its turns, so its status line is rounded to a whole pixel
              // (#7325); Chat's is anchored to the panel's end.
              const { 'line-height': line, ...status } = current.status;
              const { 'line-height': chatLine, ...chatStatus } = chat!.status;
              expect(status).toEqual(chatStatus);
              expect(Math.abs(parseFloat(line!) - parseFloat(chatLine!))).toBeLessThanOrEqual(0.5);
            }
            const name = `${surface}-${width}-${theme}-${state}`;
            proof[name] = current;
            await page.screenshot({ path: `${directory}/${name}.png` });
          }
          writeFileSync(
            `${directory}/${width}-${theme}-${state}-parity.json`,
            JSON.stringify(proof, null, 2),
          );
        });
    });
