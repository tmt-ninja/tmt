import { fixturePage } from './ask-fixture.js';
import { discussionThread } from '../test/comments-region.js';
import { chatAction, pageAction } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { mkdirSync, writeFileSync } from 'node:fs';
import { id } from '../test/ask-fixtures.js';
import { captureForReview, capturePath } from './captures.js';

const fixture = '/test/message-composer-browser.html';
const longCitation =
  'A long cited block title that must truncate before the trailing remove button even in a narrow conversation composer';
const longDraft = Array.from(
  { length: 12 },
  (_, index) => `Draft line ${index + 1}: keep the first and last glyphs visible while scrolling.`,
).join('\n');

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Chat keeps a long citation removable and the scrolling draft square at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.goto(fixturePage);
      await page.evaluate(async (outlineFirstTitle) => {
        const path = '/test/ask-page-browser.tsx';
        await (
          await import(path)
        ).mount({ structuredOutline: true, creator: true, outlineFirstTitle });
      }, longCitation);
      await chatAction(page).click();
      const chat = page.getByTestId('chat-panel');
      const input = chat.getByRole('combobox', { name: 'Message', exact: true });
      await input.focus();
      const paste = (value: string) =>
        input.evaluate((node, text) => {
          const data = new DataTransfer();
          data.setData('text/plain', text);
          node.dispatchEvent(
            new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
          );
        }, value);
      await paste(`colab://block/${id(1)}/${id(101)}`);
      const jumpName = { name: `Jump to ${longCitation}`, exact: true };
      const chip = input
        .locator('.tmt-ui-chip')
        .filter({ has: page.getByRole('button', jumpName) });
      await expect(chip).toHaveCount(1);
      const jump = chip.getByRole('button', jumpName);
      await expect(jump).toBeVisible();
      await paste(`\n${longDraft}`);
      const remove = chip.getByRole('button', {
        name: `Remove block reference: ${longCitation}`,
        exact: true,
      });
      await expect(chip).toHaveCSS('border-top-right-radius', '999px');
      const label = jump.locator('.reply-reference-label');
      await expect(label).toHaveAttribute('title', longCitation);
      await expect(label).toHaveCSS('text-overflow', 'ellipsis');
      expect(await label.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
      await input.evaluate((node) => {
        node.scrollTop = 0;
      });
      const outer = (await chip.boundingBox())!;
      const hit = (await remove.boundingBox())!;
      expect(hit.width).toBeGreaterThanOrEqual(24);
      expect(hit.height).toBeGreaterThanOrEqual(24);
      expect(hit.x).toBeGreaterThan(outer.x);
      expect(hit.y).toBeGreaterThanOrEqual(outer.y);
      expect(hit.y + hit.height).toBeLessThanOrEqual(outer.y + outer.height);
      expect(outer.x + outer.width - hit.x - hit.width).toBe(1);
      if (width === 390) {
        const contentRight = await input.evaluate((node) => {
          const style = getComputedStyle(node);
          return (
            node.getBoundingClientRect().right -
            parseFloat(style.borderRightWidth) -
            parseFloat(style.paddingRight)
          );
        });
        expect(outer.x + outer.width).toBeLessThanOrEqual(contentRight);
        const roundedEnd = await chip.evaluate((node) => {
          const { right, top, bottom, height } = node.getBoundingClientRect();
          const hitsChip = (y: number) => node.contains(document.elementFromPoint(right - 2, y));
          return [hitsChip(top + 2), hitsChip(top + height / 2), hitsChip(bottom - 2)];
        });
        expect(roundedEnd).toEqual([false, true, false]);
      }
      expect(
        await remove.evaluate((node) => {
          const box = node.getBoundingClientRect();
          return node.contains(
            document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2),
          );
        }),
      ).toBe(true);

      for (const corner of ['top-left', 'top-right', 'bottom-left', 'bottom-right'])
        await expect(input).toHaveCSS(`border-${corner}-radius`, '0px');
      await expect(input).toHaveCSS('overflow-y', 'auto');
      await expect(input).toContainText('Draft line 12');
      expect(await input.evaluate((node) => node.scrollHeight > node.clientHeight)).toBe(true);
      if (process.env.COLAB_CAPTURE_DIR) {
        await page.mouse.move(0, 0);
        await page.screenshot({
          path: capturePath(`7413-filled-draft-${width}-${theme}.png`),
          animations: 'disabled',
        });
      }
      await input.hover();
      await page.mouse.wheel(0, 500);
      await expect.poll(() => input.evaluate((node) => node.scrollTop)).toBeGreaterThan(0);
      await input.evaluate((node) => {
        node.scrollTop = 0;
      });
      await remove.click();
      await expect(remove).toHaveCount(0);
      await expect(input).toContainText('Draft line 12');
    });

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`Chat and comment paste each produce one editable block citation at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      const normalMotion = process.env.COLAB_CITATION_NORMAL_MOTION === '1';
      await page.emulateMedia({
        colorScheme: theme,
        reducedMotion: normalMotion ? 'no-preference' : 'reduce',
      });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.goto(fixturePage);
      await page.evaluate(async () => {
        const path = '/test/ask-page-browser.tsx';
        await (await import(path)).mount({ structuredOutline: true, creator: true });
      });
      const target = page.locator(`[data-block-id="${id(101)}"]`);
      await expect(target.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible();
      // This fixture is comment-capable and has no edit menu. The mounted test covers copying.
      const href = await page.evaluate(async (blockId) => {
        const path = '/test/ask-page-browser.tsx';
        return (await import(path)).blockCitationHref(blockId);
      }, id(101));
      expect(href).toMatch(new RegExp(`[?&#]anchor=block-${id(101)}$`));
      await chatAction(page).click();
      const chat = page.getByTestId('chat-panel');
      if (width === 390) {
        const editor = chat.getByRole('combobox', { name: 'Message', exact: true });
        await expect(editor).toBeInViewport({ ratio: 1 });
        const settled = await editor.evaluate(async (field) => {
          const sheet = field.closest('.tmt-side-panel')!;
          const finite = sheet
            .getAnimations({ subtree: true })
            .filter((animation) => animation.effect?.getComputedTiming().iterations !== Infinity);
          await Promise.allSettled(finite.map((animation) => animation.finished));
          const bar = document.querySelector('.tmt-ui-topbar')!;
          const measure = () => {
            const bounds = field.getBoundingClientRect();
            return {
              barTop: bar.getBoundingClientRect().top,
              fieldTop: bounds.top,
              fieldBottom: bounds.bottom,
              viewportHeight: innerHeight,
            };
          };
          const frames = [];
          for (let frame = 0; frame < 6; frame++) {
            frames.push(
              await new Promise<ReturnType<typeof measure>>((resolve) =>
                requestAnimationFrame(() => resolve(measure())),
              ),
            );
          }
          return frames;
        });
        for (const layout of settled) {
          expect(layout.barTop).toBeGreaterThanOrEqual(0);
          expect(layout.barTop).toBeLessThan(24);
          expect(layout.fieldTop).toBeGreaterThan(0);
          expect(layout.fieldBottom).toBeLessThanOrEqual(layout.viewportHeight);
        }
      }
      const paste = async (input: import('@playwright/test').Locator, value: string) => {
        await input.evaluate((node, text) => {
          const data = new DataTransfer();
          data.setData('text/plain', text);
          node.dispatchEvent(
            new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
          );
        }, value);
      };
      const token = `colab://block/${id(1)}/${id(101)}`;
      const deleted = `colab://block/${id(1)}/${id(999)}`;
      const checkDraft = async (panel: import('@playwright/test').Locator) => {
        const input = panel.getByRole('combobox', { name: 'Message', exact: true });
        await input.focus();
        await input.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
        await input.pressSequentially('Before ');
        const recipients = await input.locator('.agent-chip').allTextContents();
        for (const value of [href, token]) {
          await paste(input, value);
          const chip = input.getByRole('button', { name: 'Jump to Overview', exact: true });
          await expect(chip).toHaveCount(1);
          await expect(chip).toHaveText('Overview');
          await expect(chip.locator('svg[aria-hidden="true"]')).toHaveCount(1);
          await expect(chip).toBeInViewport({ ratio: 1 });
          await expect(input).toBeInViewport({ ratio: 1 });
          if (width === 390 && panel === chat) {
            await expect
              .poll(async () => {
                // Full-screen Chat covers the shell. Its own heading and editor stay in view.
                const bar = await page
                  .locator('.tmt-side-panel:not([hidden]) .page-chat-heading')
                  .boundingBox();
                const field = await input.boundingBox();
                return (
                  !!bar &&
                  !!field &&
                  bar.y >= 0 &&
                  bar.y < 24 &&
                  field.y > 0 &&
                  field.y + field.height <= 900
                );
              })
              .toBe(true);
          }
          await expect(input).toContainText('Before');
          expect(await input.locator('.agent-chip').allTextContents()).toEqual(recipients);
          await page.screenshot({
            animations: normalMotion ? 'allow' : 'disabled',
            path: capturePath(
              `block-citation-draft-${width}-${theme}-${value === token ? 'token' : 'url'}-${panel === chat ? 'chat' : 'comment'}.png`,
            ),
          });
          await input
            .getByRole('button', { name: 'Remove block reference: Overview', exact: true })
            .click();
          await expect(input.locator('[data-block-reference]')).toHaveCount(0);
        }
        await paste(input, deleted);
        await expect(
          input.getByRole('button', { name: 'Deleted block', exact: true }),
        ).toBeDisabled();
      };
      await checkDraft(chat);
      await page
        .locator('.tmt-side-panel[aria-label="Page panel"]')
        .getByRole('button', { name: 'Close (Esc)', exact: true })
        .click();
      if (width === 390) {
        const heading = target.getByRole('heading', { name: 'Overview', exact: true });
        await heading.scrollIntoViewIfNeeded();
        const range = await heading.evaluate((node) => {
          const range = document.createRange();
          range.selectNodeContents(node);
          const { left, right, top, height } = range.getBoundingClientRect();
          return { left, right, y: top + height / 2 };
        });
        await page.mouse.move(range.left + 1, range.y);
        await page.mouse.down();
        await page.mouse.move(range.right - 1, range.y, { steps: 12 });
        await page.mouse.up();
        await page.getByRole('button', { name: 'Annotate', exact: true }).click();
      } else {
        await target.hover();
        await target.getByRole('button', { name: 'Comment on block', exact: true }).click();
      }
      const comment = page.getByRole('dialog', { name: 'Annotate selection', exact: true });
      await checkDraft(comment);
      const proof = await page.evaluate(async () => {
        const path = '/test/ask-page-browser.tsx';
        const fixture = await import(path);
        return { sends: fixture.proof().sends, threads: fixture.discussionProof() };
      });
      expect(proof.sends).toEqual([]);
      expect(proof.threads ?? []).toHaveLength(0);
    });
  }
}

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`mention choices use available viewport outside the popover: ${width}px ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto(fixture);
      const input = page.getByRole('combobox', { name: 'Message', exact: true });
      await expect(input).toHaveText('', { useInnerText: true });
      const evidence = [];
      for (const position of ['Top', 'Bottom']) {
        await page.getByRole('button', { name: position, exact: true }).click();
        // Use trusted editing keys: fill('') selects the DOM before Lexical admits that selection.
        await input.press('ControlOrMeta+A');
        await input.press('Backspace');
        await expect(input).toHaveText('', { useInnerText: true });
        await input.pressSequentially('@');
        const list = page.getByRole('listbox');
        await expect(list).toBeVisible();
        await expect(list.getByRole('option')).toHaveCount(3);
        // A visible full list must also follow the current field, not retain an old position.
        await expect
          .poll(() =>
            list.evaluate((node) => {
              const menu = node.getBoundingClientRect();
              const field = document.querySelector('[contenteditable]')!.getBoundingClientRect();
              return Math.min(
                Math.abs(menu.top - field.bottom - 2),
                Math.abs(field.top - menu.bottom - 2),
              );
            }),
          )
          .toBeLessThanOrEqual(4);
        const geometry = await list.evaluate((node) => {
          const rect = (element: Element) => {
            const r = element.getBoundingClientRect();
            return { x: r.x, y: r.y, width: r.width, height: r.height, bottom: r.bottom };
          };
          const element = node as HTMLElement;
          const popover = document.getElementById('annotation-fixture')!;
          return {
            viewport: { width: innerWidth, height: innerHeight },
            list: rect(node),
            input: rect(document.querySelector('[contenteditable]')!),
            popover: rect(popover),
            portalParent: node.parentElement!.tagName,
            scrollHeight: element.scrollHeight,
            clientHeight: element.clientHeight,
            maxHeight: getComputedStyle(element).maxHeight,
            popoverOverflow: getComputedStyle(popover).overflowY,
            hitTargets: [...node.querySelectorAll('[role=option]')].every((option) => {
              const box = option.getBoundingClientRect();
              return option.contains(
                document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2),
              );
            }),
          };
        });
        evidence.push({ position, ...geometry });
        const directory = process.env.COLAB_COMPOSER_CAPTURE_DIR;
        if (directory) {
          mkdirSync(directory, { recursive: true });
          await page.screenshot({ path: `${directory}/${width}-${theme}-${position}.png` });
        }
        await input.press('Escape');
      }
      const directory = process.env.COLAB_COMPOSER_CAPTURE_DIR;
      if (directory)
        writeFileSync(`${directory}/${width}-${theme}-geometry.json`, JSON.stringify(evidence));
      // Three short options fit within the viewport at both positions; the popover is not their clip.
      for (const geometry of evidence) {
        expect(geometry.clientHeight).toBeGreaterThanOrEqual(geometry.scrollHeight);
        expect(geometry.hitTargets).toBe(true);
        expect(geometry.list.y).toBeGreaterThanOrEqual(8);
        expect(geometry.list.bottom).toBeLessThanOrEqual(geometry.viewport.height - 8);
      }
    });
  }
}

test('recipient selection keeps multiline surrounding text and performs no effects', async ({
  page,
}) => {
  await page.goto(fixture);
  const input = page.getByRole('combobox', { name: 'Message', exact: true });
  await expect(input).toHaveText('', { useInnerText: true });
  await input.fill('Before @O\nAfter');
  await input.evaluate((node) => {
    const text = document.createTreeWalker(node, NodeFilter.SHOW_TEXT).nextNode()!;
    document.getSelection()!.setBaseAndExtent(text, 9, text, 9);
  });
  await input.press('ArrowDown');
  await input.press('End');
  await input.press('Enter');
  const proof = await page.evaluate(async () => {
    const modulePath = '/test/annotation-browser.tsx';
    return (await import(modulePath)).proof();
  });
  expect(proof.writes).toBe(0);
  expect(proof.preparations).toBe(0);
  expect(proof.sends).toHaveLength(0);
  await expect(input).toHaveText('Before @Other agent \nAfter', { useInnerText: true });
});

// Chinese and Japanese text has no spaces, and a CJK IME may type the full-width ＠: the
// recipient list must open in both cases, and choosing from it binds a recipient as usual.
for (const [name, type] of [
  [
    'straight after CJK text',
    async (page: Page) => {
      await page.keyboard.insertText('請問');
      await page.keyboard.type('@');
    },
  ],
  [
    'as the full-width ＠',
    async (page: Page) => {
      await page.keyboard.insertText('＠');
    },
  ],
  [
    'after an IME-committed CJK word',
    async (page: Page) => {
      const client = await page.context().newCDPSession(page);
      await client.send('Input.imeSetComposition', {
        text: 'ㄋ',
        selectionStart: 1,
        selectionEnd: 1,
      });
      await client.send('Input.insertText', { text: '你' });
      await client.send('Input.imeSetComposition', {
        text: '@',
        selectionStart: 1,
        selectionEnd: 1,
      });
      await client.send('Input.insertText', { text: '@' });
    },
  ],
] as const)
  test(`the recipient list opens for @ ${name} and picking binds the recipient`, async ({
    page,
  }) => {
    await page.goto(fixture);
    const input = page.getByRole('combobox', { name: 'Message', exact: true });
    await expect(input).toHaveText('', { useInnerText: true });
    await input.focus();
    await type(page);
    const list = page.getByRole('listbox');
    await expect(list).toBeVisible();
    await page.getByRole('option').filter({ hasText: '@Other agent' }).click();
    await expect(list).toBeHidden();
    // The token is the agent's name; the typed trigger and prefix text are not lost.
    await expect(input).toContainText('@Other agent', { useInnerText: true });
  });

test('shared field retains its root, label association and undo history across access changes', async ({
  page,
}) => {
  await page.goto(`${fixture}?field`);
  await page.evaluate(async () => {
    const path = '/test/message-composer-browser.tsx';
    (await import(path)).mountField();
  });
  const input = page.getByRole('combobox', { name: 'Retained message', exact: true });
  await expect(input).toHaveText('', { useInnerText: true });
  await input.pressSequentially('Draft survives');
  await input.evaluate((node) => Object.assign(window, { retainedField: node }));
  const id = await input.getAttribute('id');
  expect(id).toBeTruthy();
  await expect(page.locator(`[id="${id}-label"]`)).toHaveText('Retained message');
  await expect(input).toHaveAttribute('aria-labelledby', `${id}-label`);
  await page.getByRole('button', { name: 'Toggle access' }).click();
  await expect(input).toHaveAttribute('contenteditable', 'false');
  await expect(input).toHaveAttribute('aria-disabled', 'true');
  await expect(input).toHaveText('Draft survives', { useInnerText: true });
  await page.getByRole('button', { name: 'Toggle access' }).click();
  await expect(input).toHaveAttribute('aria-disabled', 'false');
  expect(
    await input.evaluate(
      (node) => (window as unknown as { retainedField: Element }).retainedField === node,
    ),
  ).toBe(true);
  await expect(input).toHaveAttribute('id', id!);
  await input.press('ControlOrMeta+Z');
  await expect(input).toHaveText('', { useInnerText: true });
});

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`interaction presentation evidence: ${width}px ${theme}`, async ({ page }) => {
      const directory =
        process.env.COLAB_INTERACTION_CAPTURE_DIR ??
        (captureForReview || process.env.COLAB_INTERACTION_BASELINE
          ? '/tmp/colab-interaction-captures'
          : undefined);
      if (directory) mkdirSync(directory, { recursive: true });
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto(fixturePage);
      const run = (method: string) =>
        page.evaluate(async (method) => {
          const path = '/test/ask-page-browser.tsx';
          return (await import(path))[method]();
        }, method);
      await run('mount');
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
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
      const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
      const input = dialog.getByRole('combobox', { name: 'Message', exact: true });
      const capture = async (name: string) => {
        const fields = await page
          .locator('.annotation-compose .message-composer-field:visible')
          .evaluateAll((nodes) =>
            nodes.map((control) => {
              const composer = control.closest('.annotation-compose')!;
              // Chat's field and a thread's are the shared chat composer, whose frame holds Send; a
              // new thread's card draws its own box.
              const shared = composer.querySelector('.tmt-chat-composer') !== null;
              const label = composer.querySelector('.tmt-ui-field-label')!;
              const frame = shared ? composer.querySelector('.tmt-chat-composer-field')! : control;
              const send = composer.querySelector(
                shared
                  ? '.tmt-chat-composer-send'
                  : '.message-toolbar-end [data-variant="primary"]',
              )!;
              const style = getComputedStyle(frame);
              const fieldBox = control.getBoundingClientRect(),
                frameBox = frame.getBoundingClientRect(),
                sendBox = send.getBoundingClientRect();
              return {
                labelWidth: label.getBoundingClientRect().width,
                clearance: sendBox.top - fieldBox.bottom,
                inset: frameBox.right - sendBox.right,
                // The card's Comment sits 6px in from its box; the shared composer's Send sits on
                // the frame's padding inside its edge.
                expectedInset: shared
                  ? parseFloat(style.paddingRight) + parseFloat(style.borderRightWidth)
                  : 6,
                // A new thread's card sends with the text action Comment (m3, #7089).
                card: send.textContent?.trim() === 'Comment',
                shared,
              };
            }),
          );
        expect(fields.length).toBeGreaterThan(0);
        for (const field of fields) {
          expect(field.labelWidth).toBe(1);
          // Send sits under the text, at least 4px below it, and in from the box's edge.
          expect(field.clearance).toBeGreaterThanOrEqual(4);
          expect(Math.abs(field.inset - field.expectedInset)).toBeLessThan(1);
          // Every composer is one of the two: the card before its first send, the shared one after.
          expect(field.card).toBe(!field.shared);
        }
        const state = await page.evaluate(() =>
          [...document.querySelectorAll<HTMLButtonElement>('.tmt-ui-action')].map((button) => {
            const style = getComputedStyle(button);
            return {
              label: button.getAttribute('aria-label') ?? button.textContent,
              hovered: button.matches(':hover'),
              focused: button.matches(':focus'),
              focusVisible: button.matches(':focus-visible'),
              disabled: button.disabled,
              variant: button.dataset.variant,
              // A mention chip's remove control is a filled corner badge on a device with a pointer.
              chipRemove: button.closest('.agent-chip[data-variant="chip"]') !== null,
              // A selected tab or an open panel's opener shows that state with its fill.
              marked:
                button.getAttribute('aria-selected') === 'true' ||
                button.getAttribute('aria-expanded') === 'true',
              background: style.backgroundColor,
              color: style.color,
              disabledColor: (() => {
                const probe = document.createElement('span');
                probe.style.color = style.getPropertyValue('--tmt-ui-color-disabled-text');
                return probe.style.color;
              })(),
            };
          }),
        );
        for (const button of state) {
          if (
            button.variant === 'text' &&
            !button.chipRemove &&
            !button.marked &&
            ((!button.hovered && !button.focusVisible) || button.disabled)
          )
            expect(button.background, button.label).toBe('rgba(0, 0, 0, 0)');
          if (button.disabled && button.variant === 'text')
            expect(button.color, `${button.label} reads as disabled`).toBe(button.disabledColor);
        }
        if (!directory) return;
        writeFileSync(
          `${directory}/${width}-${theme}-${name}.json`,
          `${JSON.stringify(state, null, 2)}\n`,
        );
        await page.screenshot({ path: `${directory}/${width}-${theme}-${name}.png` });
      };
      await expect(input).toBeFocused();
      await capture('annotation-empty');
      await input.pressSequentially('A plain comment about the selected text.');
      await capture('annotation-comment');
      await input.press('Enter');
      await expect(dialog).toHaveCount(0);
      const discussion = discussionThread(page);
      await expect(discussion.getByTestId('comment-entry')).toHaveCount(1);
      const replyInput = discussion.getByRole('combobox', { name: 'Message', exact: true });
      await replyInput.pressSequentially('A reply to the original comment.');
      await capture('reply-comment');
      await replyInput.press('End');
      await replyInput.pressSequentially(' @');
      await page.getByRole('option').filter({ hasText: '@Agent 1 ·' }).click();
      await capture('reply-agent');
      await run('pausePrepare');
      await discussion
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      // The pending reply shows as the sent message; the composer is cleared and stays editable.
      await expect(
        discussion.locator('[data-testid="comment-echo"], [data-testid="comment-entry"]').last(),
      ).toContainText('A reply to the original comment.');
      await expect(replyInput).toHaveText('', { useInnerText: true });
      await expect(replyInput).toHaveAttribute('contenteditable', 'true');
      await capture('reply-busy');
      await run('resumePrepare');
      await expect(replyInput).toHaveAttribute('contenteditable', 'true');
      await page.getByRole('button', { name: 'Close (Esc)', exact: true }).click();
      const toggle = await pageAction(page.locator('#ask-page-fixture'), 'Chat');
      await toggle.click();
      const chat = page.getByTestId('chat-panel');
      const chatInput = chat.getByRole('combobox', { name: 'Message', exact: true });
      await chatInput.pressSequentially('@');
      await page.getByRole('option').filter({ hasText: '@Agent 1 ·' }).click();
      await chatInput.pressSequentially('Ask about the complete page.');
      await capture('chat-ready');
      await run('pausePrepare');
      await chat
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      // The pending Chat message shows in place; the composer is cleared and stays editable.
      await expect(
        chat.locator('[data-testid="comment-echo"], [data-testid="comment-entry"]').last(),
      ).toContainText('Ask about the complete page.');
      await expect(chatInput).toHaveText('', { useInnerText: true });
      await expect(chatInput).toHaveAttribute('contenteditable', 'true');
      await capture('chat-busy');
      await run('resumePrepare');
      await expect(chatInput).toHaveAttribute('contenteditable', 'true');
      const close = page
        .locator('.tmt-side-panel[aria-label="Page panel"]')
        .getByRole('button', { name: 'Close (Esc)', exact: true });
      await close.focus();
      await close.press('Shift+Tab');
      await page.keyboard.press('Tab');
      await expect(close).toBeFocused();
      if (!process.env.COLAB_INTERACTION_BASELINE)
        await expect(page.locator('.tmt-ui-icon-action-tooltip:popover-open')).toHaveText(
          'Close (Esc)',
        );
      await capture('drawer-focus');
      if (!process.env.COLAB_INTERACTION_BASELINE) {
        await page.keyboard.press('Escape');
        await expect(page.locator('.tmt-ui-icon-action-tooltip:popover-open')).toHaveCount(0);
        await expect(chat).not.toBeVisible();
        await expect(chatAction(page.locator('#ask-page-fixture'))).toBeFocused();
        await (await pageAction(page.locator('#ask-page-fixture'), 'Chat')).click();
        await expect(chat).toBeVisible();
      }
      await run('block');
      await expect(chatInput).toHaveAttribute('contenteditable', 'false');
      await capture('chat-disabled');
      if (!process.env.COLAB_INTERACTION_BASELINE) {
        await page.keyboard.press('Escape');
        await expect(chat).not.toBeVisible();
      }
    });
  }
}
