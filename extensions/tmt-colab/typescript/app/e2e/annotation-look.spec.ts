import { mkdirSync } from 'node:fs';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { captureDirectory, capturePath } from './captures.js';
import { readFrameStyle } from './frame-style.js';
import { destination } from '../test/ask-fixtures.js';
import { commentsClose, commentsRegion, discussionThread } from '../test/comments-region.js';
import {
  pageAction,
  showResolvedOn,
  chooseThreadFilter,
  selectDiscussion,
} from '../test/page-actions.js';
import { rgb, tokens } from './tokens.js';

const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
const captures = captureDirectory();
const rule = {
  light: rgb(tokens.browser.surface.rule.light),
  dark: rgb(tokens.browser.surface.rule.dark),
};
/** The side panel's edge (#7026): one rule along its start beside the page, or, as a phone's sheet,
 * a whole border; either way in --tmt-ui-surface-rule. */
async function expectCommentsEdge(panel: Locator, theme: 'light' | 'dark') {
  const side = panel.page().locator('.tmt-side-panel:not([hidden])');
  const edge = await side.evaluate((node) => {
    const before = getComputedStyle(node, '::before');
    const own = getComputedStyle(node);
    return {
      phone: innerWidth <= 760,
      before: { display: before.display, width: before.width, color: before.backgroundColor },
      border: { width: own.borderTopWidth, color: own.borderTopColor },
    };
  });
  if (edge.phone) expect(edge.border).toEqual({ width: '1px', color: rule[theme] });
  else expect(edge.before).toEqual({ display: 'block', width: '1px', color: rule[theme] });
}
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`annotation design matrix ${width} ${theme}`, async ({ page }) => {
      mkdirSync(captures, { recursive: true });
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      // The matrix lists every thread, resolved ones included.
      await showResolvedOn(page);
      await page.goto('/');
      await run(page, 'mount', {
        creator: true,
        agents: [{ ...destination(), agentName: 'Atlas', presence: 'active' }],
      });
      await run(page, 'annotationLook');
      const app = page.locator('#ask-page-fixture');
      const frame = page.frameLocator('#ask-page-fixture iframe');
      // The two notes on one line share the right lane as one `+2` marker (#4489).
      const markers = frame.locator('.annotation-number');
      await expect(markers).toHaveCount(3);
      await expect(markers).toHaveText(['1', '2', '+2']);
      for (const marker of await markers.all()) {
        // A number has no border; the `+2` pill's target is a transparent one.
        const pill = (await marker.getAttribute('data-colab-group')) !== null;
        await expect(marker).toHaveCSS('border-top-width', pill ? '4px' : '0px');
        await expect(marker).toHaveCSS('border-top-color', pill ? 'rgba(0, 0, 0, 0)' : /.*/);
        await expect(marker).toHaveCSS('box-shadow', 'none');
        await expect(marker).toHaveCSS(
          'color',
          rgb(tokens.browser.color['annotation-on-action'][theme]),
        );
      }
      const authored = await frame.locator('body').evaluate((body) => {
        const clone = body.cloneNode(true) as HTMLElement;
        clone.querySelectorAll('[data-colab-highlight]').forEach((node) => node.remove());
        return clone.innerHTML;
      });
      mkdirSync(captures, { recursive: true });
      await page.screenshot({ path: `${captures}/annotation-ranges-${width}-${theme}.png` });
      const range = frame.locator('#selected');
      await range.evaluate((node) => {
        const range = node.ownerDocument.createRange();
        range.selectNodeContents(node);
        const selection = node.ownerDocument.getSelection()!;
        selection.removeAllRanges();
        selection.addRange(range);
      });
      // An icon-only round control: its name is the shared tooltip and the accessible name.
      const annotate = page.getByRole('button', { name: 'Annotate', exact: true });
      await expect(annotate).toHaveText('');
      await expect(annotate).toHaveAttribute('aria-keyshortcuts', 'c Alt+Enter');
      await expect(annotate.locator('svg')).toBeVisible();
      await expect(annotate.locator('kbd')).toHaveCount(0);
      const control = (await annotate.boundingBox())!;
      expect([control.width, control.height]).toEqual([34, 34]);
      await expect(annotate).toHaveCSS('border-radius', '999px');
      if (width > 640) {
        // No connector, and the control hangs from the selection's lower right corner.
        const frameBox = (await page.locator('#ask-page-fixture iframe').boundingBox())!;
        const text = await range.evaluate((node) => {
          const text = node.ownerDocument.createRange();
          text.selectNodeContents(node);
          const { x, y, width, height } = text.getBoundingClientRect();
          return { x, y, width, height };
        });
        const selected = { ...text, x: frameBox.x + text.x, y: frameBox.y + text.y };
        expect(Math.abs(control.y - (selected.y + selected.height))).toBeLessThanOrEqual(8);
        expect(Math.abs(control.x - (selected.x + selected.width - 6))).toBeLessThanOrEqual(2);
      }
      await page.screenshot({ path: `${captures}/annotation-affordance-${width}-${theme}.png` });
      await annotate.click();
      const window = page.getByTestId('annotation-window');
      await expect(window).toBeVisible();
      // The new thread opens at the top of Comments (#7026, m3), inside the panel's own edge.
      await expect(commentsRegion(page).getByTestId('annotation-window')).toBeVisible();
      await expectCommentsEdge(commentsRegion(page), theme);
      const editor = window.getByRole('combobox', { name: 'Message', exact: true });
      await editor.fill('Could @Atlas check this at 390px?');
      // Who is asked is the control in the line under the field, naming the agent (m11, #7089).
      const pill = window
        .locator('.annotation-hint[role="status"]')
        .getByRole('button', { name: /^Who is asked/ });
      await expect(pill).toHaveText('Atlas');
      await expect(window.locator('.message-toolbar .recipient-control')).toHaveCount(0);
      await pill.focus();
      await expect(pill).toHaveCSS('outline-style', 'solid');
      await editor.focus();
      await page.screenshot({ path: `${captures}/annotation-new-${width}-${theme}.png` });
      if (width === 390) {
        // On a phone the annotation sheet leaves the page tools available for switching.
        const sheet = (await page
          .locator('#ask-page-fixture .tmt-side-panel[aria-label="Page panel"]')
          .boundingBox())!;
        const rail = (await page.locator('#ask-page-fixture .tmt-side-rail').boundingBox())!;
        expect(sheet.y + sheet.height).toBe(900 - 72);
        expect(sheet.y + sheet.height).toBeLessThanOrEqual(rail.y);
      }
      // Escape in the field puts the new thread away; the next one closes the panel, whose Comments
      // tab otherwise keeps a thread's passage selected.
      await page.keyboard.press('Escape');
      await expect(window).toBeHidden();
      await page.keyboard.press('Escape');
      await expect(
        page.locator('#ask-page-fixture .tmt-side-panel[aria-label="Page panel"]'),
      ).toBeHidden();
      // Collapse the browser selection too, so its Annotate control does not float over the sheet the
      // marker opens below.
      await range.evaluate((node) => node.ownerDocument.getSelection()!.removeAllRanges());
      // The passage at rest is not selected; the one whose thread window opens takes the selected look
      // (#4490) and returns to rest when the window closes.
      const selectedPassages = () =>
        frame.locator('html').evaluate(() => {
          const selected = CSS.highlights.get('colab-selected');
          return selected ? [...selected].map((range) => range.toString()) : null;
        });
      expect(await selectedPassages()).toBeNull();
      await markers.filter({ hasText: /^1$/ }).click();
      const thread = page.getByTestId('comment-thread');
      await expect(thread).toBeVisible();
      await expect.poll(selectedPassages).toEqual(['Check the mobile layout before release.']);
      // The open thread's marker, and only that one, wears the ring: 2 px in the selected rule colour,
      // drawn inside the 24 px target.
      const ringed = frame.locator('.annotation-number[data-colab-selected]');
      await expect(ringed).toHaveText(['1']);
      await expect(ringed).toHaveCSS('outline-width', '2px');
      await expect(ringed).toHaveCSS('outline-style', 'solid');
      await expect(ringed).toHaveCSS('outline-offset', '-2px');
      await expect(ringed).toHaveCSS(
        'outline-color',
        rgb(tokens.browser.color['annotation-rule-selected'][theme]),
      );
      // A marker opens the thread's Discussion view in the panel, which draws its mode's edge.
      await expectCommentsEdge(commentsRegion(page), theme);
      await expect(thread.locator('.annotation-number')).toHaveText('1');
      const human = thread.locator('.conversation-turn[data-turn-role="user"]');
      const agent = thread.locator('.conversation-turn[data-turn-role="agent"]');
      // The avatar carries the kind: an agent's mark is drawn apart from a person's at a glance.
      const personMark = human.locator('header > .tmt-ui-avatar');
      const agentMark = agent.locator('header > .tmt-ui-avatar');
      await expect(personMark).toBeVisible();
      await expect(agentMark).toBeVisible();
      await expect(personMark).toHaveAttribute('data-kind', 'person');
      await expect(agentMark).toHaveAttribute('data-kind', 'agent');
      const fill = (mark: Locator) =>
        mark.evaluate((node) => getComputedStyle(node).backgroundColor);
      expect(await fill(agentMark)).not.toBe(await fill(personMark));
      await expect(agent.locator('.comment-byline .lucide-bot')).toHaveCount(0);
      await expect(agent.locator('.conversation-agent-label')).toHaveCount(0);
      await expect(agent).toHaveCSS('border-left-width', '0px');
      await expect(human).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
      await expect(human.locator('.conversation-body .agent-chip')).toHaveCount(2);
      await page.screenshot({ path: `${captures}/annotation-thread-${width}-${theme}.png` });
      await commentsClose(page, 'discussion').click();
      await expect.poll(selectedPassages).toBeNull();
      await expect(frame.locator('.annotation-number[data-colab-selected]')).toHaveCount(0);
      const comments = await pageAction(app, 'Comments');
      await comments.click();
      const panel = page.getByTestId('comments-panel');
      await expectCommentsEdge(commentsRegion(page), theme);
      await chooseThreadFilter(page, 'All');
      // Comments opens to its cards (#7089): All lists the five threads.
      await expect(
        commentsRegion(page).getByTestId('comments-list').locator('.tmt-thread-card'),
      ).toHaveCount(5);
      await selectDiscussion(page, 'old decision text');
      const resolved = panel.getByTestId('comment-thread');
      await expect(resolved.locator('.conversation-history')).toBeVisible();
      await expect(resolved.locator('.resolved-summary')).toHaveCount(0);
      await resolved.scrollIntoViewIfNeeded();
      const rejectedDrop = await resolved.evaluate((element) => {
        const dataTransfer = new DataTransfer();
        dataTransfer.items.add(new File(['draft'], 'hidden.txt', { type: 'text/plain' }));
        const event = new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer });
        element.dispatchEvent(event);
        return event.defaultPrevented;
      });
      expect(rejectedDrop).toBe(true);
      await page.screenshot({ path: `${captures}/annotation-resolved-${width}-${theme}.png` });
      await expect(resolved.locator('.conversation-history')).toBeVisible();
      await expect(resolved.locator('.attachment-pending')).toHaveCount(0);
      await resolved.scrollIntoViewIfNeeded();
      await page.screenshot({
        path: `${captures}/annotation-resolved-expanded-${width}-${theme}.png`,
      });
      await run(page, 'annotationLookDelete');
      await expect(commentsRegion(page).locator('.discussion-position')).toContainText('/ 4');
      await expect(markers).toHaveText(['1', '+2']);
      expect(
        await frame.locator('body').evaluate((body) => {
          const clone = body.cloneNode(true) as HTMLElement;
          clone.querySelectorAll('[data-colab-highlight]').forEach((node) => node.remove());
          return clone.innerHTML;
        }),
      ).toBe(authored);
      expect(await run(page, 'proof')).toMatchObject({ sends: [], actions: [] });
    });
  }

async function numberMetrics(number: Locator) {
  let metrics: Record<string, string> | undefined;
  await expect
    .poll(
      async () => {
        metrics = await number.evaluate((node) => {
          const style = getComputedStyle(node);
          const rect = node.getBoundingClientRect();
          const values = Object.fromEntries(
            [
              'width',
              'height',
              'font-family',
              'font-size',
              'font-weight',
              'line-height',
              'align-items',
              'justify-items',
              'padding',
              'border-radius',
              'letter-spacing',
            ].map((key) => [key, style.getPropertyValue(key)]),
          );
          // Capture readiness and metrics together: resolving annotations can replace the node.
          return node.isConnected &&
            rect.width > 0 &&
            rect.height > 0 &&
            (style.display === 'inline-grid' || style.display === 'grid') &&
            Object.values(values).every((value) => value !== '')
            ? values
            : undefined;
        });
        return metrics !== undefined;
      },
      { message: 'Number circle must be connected, styled and laid out' },
    )
    .toBe(true);
  return metrics!;
}
test('number metrics wait for a replacement marker to be styled and laid out', async ({ page }) => {
  await page.setContent('<iframe title="Marker lifecycle"></iframe>');
  const frame = page.frameLocator('iframe');
  await frame.locator('body').evaluate((body) => {
    body.innerHTML =
      '<style>.annotation-number { display: inline-grid; position: absolute; width: 22px; height: 22px; }</style><button class="annotation-number">1</button>';
    const view = body.ownerDocument.defaultView!;
    const computedStyle = view.getComputedStyle.bind(view);
    let replaced = false;
    view.getComputedStyle = (node, pseudo) => {
      if (!replaced && node.matches('.annotation-number')) {
        replaced = true;
        node.replaceWith(node.cloneNode(true));
        body.dataset.replacements = '1';
      }
      return computedStyle(node, pseudo);
    };
  });
  const marker = frame.locator('.annotation-number');
  const metrics = await numberMetrics(marker);
  await expect(marker).toHaveCSS('display', 'grid');
  expect(metrics).toMatchObject({ width: '22px', height: '22px' });
  await expect(frame.locator('body')).toHaveAttribute('data-replacements', '1');
});

/** A thread's replies send with the shared chat composer (#7415): who is asked over one bordered
    field on the sheet surface, the arrow Send inside it under the text. */
async function sharedComposer(
  window: Locator,
  frame: { padding: string; rule: string } = { padding: '12px 16px 16px', rule: '1px' },
) {
  const compose = window.locator('.annotation-compose');
  await expect(compose).toHaveCount(1);
  await expect(compose.locator('.tmt-chat-composer')).toHaveCount(1);
  await expect(compose.locator('.rich-input-field')).toHaveCount(1);
  const send = compose.getByRole('button', { name: 'Send', exact: true });
  await expect(send.locator('.lucide-arrow-up')).toHaveCount(1);
  await expect(send).toHaveText('');
  const geometry = await compose.evaluate((node) => {
    const field = node.querySelector('.tmt-chat-composer-field')!;
    const box = field.getBoundingClientRect(),
      hint = node
        .querySelector('.tmt-chat-composer-hint .annotation-hint')!
        .getBoundingClientRect(),
      text = node.querySelector('.rich-input-field')!.getBoundingClientRect(),
      send = node.querySelector('.tmt-chat-composer-send')!.getBoundingClientRect();
    const tools = node.querySelector('.tmt-chat-composer-tools')!.getBoundingClientRect();
    const style = getComputedStyle(field);
    const composer = getComputedStyle(node.parentElement!);
    const inset = (side: 'Left' | 'Right') =>
      parseFloat(style[`padding${side}`]) + parseFloat(style[`border${side}Width`]);
    return {
      hintOverField: hint.height > 0 && hint.bottom <= box.top + 1,
      sendUnderText: send.top >= text.bottom - 1,
      sendInField: send.right <= box.right && send.bottom <= box.bottom,
      // The tools and Send start on the field's own padding, at either end of one row.
      left: tools.left - box.left - inset('Left'),
      right: box.right - send.right - inset('Right'),
      border: style.borderTopWidth,
      background: style.backgroundColor,
      padding: composer.padding,
      rule: composer.borderTopWidth,
    };
  });
  expect(geometry).toMatchObject({
    hintOverField: true,
    sendUnderText: true,
    sendInField: true,
    border: '1px',
    ...frame,
  });
  expect(Math.abs(geometry.left)).toBeLessThanOrEqual(1);
  expect(Math.abs(geometry.right)).toBeLessThanOrEqual(1);
  expect(geometry.background).not.toBe('rgba(0, 0, 0, 0)');
}
/** A new thread's window is m3's card (#7089): no title row, a rule around the sheet surface, and
    the field's row ends with Cancel, then Comment as the primary action. */
async function cardComposer(window: Locator) {
  await expect(window.locator('.annotation-compose .message-toolbar-end button')).toHaveText([
    'Cancel',
    'Comment',
  ]);
  const look = await window.evaluate((node) => {
    const card = getComputedStyle(node);
    const comment = [...node.querySelectorAll('.message-toolbar-end button')].at(-1)!;
    return {
      border: card.borderTopWidth,
      radius: card.borderTopLeftRadius,
      background: card.backgroundColor,
      comment: getComputedStyle(comment).backgroundColor,
    };
  });
  expect(look.border).toBe('1px');
  expect(look.radius).not.toBe('0px');
  expect(look.background).not.toBe('rgba(0, 0, 0, 0)');
  expect(look.comment).not.toBe('rgba(0, 0, 0, 0)');
}
/**
 * The agent byline is the shared chip's name with no boxed role badge. A turn leads with the shared
 * avatar, in a thread and in Chat alike, so the chip drops its icon.
 */
async function sharedAgentByline(window: Locator) {
  const byline = window.locator('[data-turn-role="agent"] .comment-byline');
  await expect(byline.locator('.conversation-agent-label')).toHaveCount(0);
  const chip = byline.locator('.conversation-author .agent-chip');
  await expect(chip).toHaveCount(1);
  await expect(chip.locator('.lucide-bot')).toHaveCount(0);
  await expect(window.locator('[data-turn-role="agent"] .tmt-ui-avatar')).toHaveCount(1);
  await expect(chip).toHaveCSS('border-top-width', '0px');
  const geometry = await byline.evaluate((node) => {
    const chip = node.querySelector('.conversation-author')!.getBoundingClientRect();
    const time = node.querySelector('time')!.getBoundingClientRect();
    return { chipRight: chip.right, timeLeft: time.left };
  });
  expect(geometry.timeLeft).toBeGreaterThan(geometry.chipRight);
  return chip.locator('.agent-chip-name').evaluate((node) => {
    const style = getComputedStyle(node);
    return { weight: style.fontWeight, size: style.fontSize, letterSpacing: style.letterSpacing };
  });
}
for (const width of [1440, 1024, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`annotation and Discussion share circles composer and agent byline ${width} ${theme}`, async ({
      page,
    }) => {
      mkdirSync(captures, { recursive: true });
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto('/');
      const options = {
        creator: true,
        attachments: true,
        agents: [{ ...destination(), agentName: 'Atlas', presence: 'active' }],
      };
      await run(page, 'mount', options);
      await run(page, 'annotationLook');
      const frame = page.frameLocator('#ask-page-fixture iframe');
      // The annotation window (a new selection) is the composer the other surfaces match.
      await frame.locator('#selected').evaluate((node) => {
        const range = node.ownerDocument.createRange();
        range.selectNodeContents(node);
        const selection = node.ownerDocument.getSelection()!;
        selection.removeAllRanges();
        selection.addRange(range);
      });
      await page.getByTestId('selection-ask').click();
      // The new thread opens at the top of Comments, never over the page (#7026, m3): the
      // selection's quote, then the composer, with focus in its field.
      const comments = commentsRegion(page);
      await expect(comments).toBeVisible();
      const annotationWindow = comments.getByTestId('annotation-window');
      await expect(annotationWindow).toBeVisible();
      // The only window that shows is the one in Comments: nothing is drawn over the page.
      await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(1);
      await expect(comments.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(1);
      // It leads the tab's body, above the saved drafts and the thread list.
      await expect(
        comments.locator(
          '.discussion-region > .discussion-annotation [data-testid="annotation-window"]',
        ),
      ).toBeVisible();
      expect(
        await comments
          .locator('.discussion-region')
          .evaluate(
            (region) =>
              [...region.children].find((child) => child.getClientRects().length > 0)?.className,
          ),
      ).toBe('discussion-annotation');
      await expect(
        annotationWindow.getByRole('combobox', { name: 'Message', exact: true }),
      ).toBeFocused();
      await cardComposer(annotationWindow);
      // Escape puts the window away and the next closes the panel; nothing floats in its place.
      await page.keyboard.press('Escape');
      await expect(page.getByTestId('annotation-window')).toBeHidden();
      await page.keyboard.press('Escape');
      await expect(
        page.locator('#ask-page-fixture .tmt-side-panel[aria-label="Page panel"]'),
      ).toBeHidden();
      await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(0);
      // A marker opens the thread's Discussion view; its number circle and agent byline are shared.
      const marker = frame.locator('[data-colab-thread]').filter({ hasText: /^1$/ });
      await marker.click();
      const thread = page.getByTestId('comment-thread');
      await expect(thread).toBeVisible();
      // In Comments the thread's composer keeps the panel's inset and draws no rule of its own.
      await sharedComposer(thread, { padding: '12px 0px 16px', rule: '0px' });
      const circle = thread.locator('.annotation-number');
      const metrics = await numberMetrics(marker);
      const panelMetrics = await numberMetrics(circle);
      // One number circle in two sizes (#4489): the page's marker is a 16 px circle in a 24 px
      // target, the Discussion title's number an 18 px circle. They share typeface, weight and alignment.
      for (const key of [
        'font-family',
        'font-weight',
        'align-items',
        'justify-items',
        'letter-spacing',
        'border-radius',
      ])
        expect(panelMetrics[key], key).toBe(metrics[key]);
      expect(panelMetrics).toMatchObject({
        width: '18px',
        height: '18px',
        'font-size': '11px',
        'font-weight': '600',
        'align-items': 'center',
        'justify-items': 'center',
      });
      expect(metrics).toMatchObject({
        width: '24px',
        height: '24px',
        padding: '4px',
        'font-size': '10px',
        'font-weight': '600',
        'align-items': 'center',
        'justify-items': 'center',
      });
      expect(
        await readFrameStyle(page.frameLocator('#ask-page-fixture iframe'), (body) => {
          const node = [...body.ownerDocument.querySelectorAll('[data-colab-thread]')].find(
            (candidate) => candidate.textContent?.trim() === '1',
          );
          if (!node?.isConnected) return undefined;
          return {
            children: node.children.length,
            before: getComputedStyle(node, '::before').content,
            after: getComputedStyle(node, '::after').content,
          };
        }),
      ).toEqual({ children: 0, before: 'none', after: 'none' });
      // Chat's turns and composer are the shared chat components (#7026), not these.
      await sharedAgentByline(thread);
      await page.screenshot({ path: `${captures}/unified-annotation-${width}-${theme}.png` });
      expect(await run(page, 'proof')).toMatchObject({ sends: [], actions: [] });
    });
  }

for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    test(`a new annotation keeps pending feedback and opens the confirmed discussion at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto('/');
      await run(page, 'mount', {
        agents: [{ ...destination(), agentName: 'alpha' }],
        observeSend: true,
      });
      await page
        .frameLocator('#ask-page-fixture iframe')
        .locator('#selected')
        .evaluate((node) => {
          const range = node.ownerDocument.createRange();
          range.selectNodeContents(node);
          const selection = node.ownerDocument.getSelection()!;
          selection.removeAllRanges();
          selection.addRange(range);
          node.ownerDocument.dispatchEvent(new Event('selectionchange'));
        });
      await page.getByRole('button', { name: 'Annotate', exact: true }).click();
      const dialog = page.getByRole('dialog', { name: 'Annotate selection', exact: true });
      const input = dialog.getByRole('combobox', { name: 'Message', exact: true });
      await input.pressSequentially('@alpha Keep this turn in place.');
      await run(page, 'holdReply');
      await dialog.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/ }).click();
      await expect(dialog.getByTestId('comment-echo')).toBeVisible();
      const pending = dialog.getByTestId('comment-echo');
      await expect(pending).toContainText('Keep this turn in place.');
      await expect(dialog.locator('.annotation-compose')).toBeVisible();
      await page.screenshot({ path: capturePath(`send-annotation-pending-${width}-${theme}.png`) });
      await run(page, 'releaseReply');
      const thread = discussionThread(page);
      await expect(thread.getByTestId('comment-entry')).toHaveCount(1);
      await expect(thread.getByTestId('comment-entry')).toContainText('Keep this turn in place.');
      await expect(thread.getByRole('combobox', { name: 'Message', exact: true })).toBeVisible();
      await expect(dialog).toHaveCount(0);
      await expect(page.getByTestId('comment-echo')).toHaveCount(0);
      await page.screenshot({ path: capturePath(`send-annotation-settled-${width}-${theme}.png`) });
    });
