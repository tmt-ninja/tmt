import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { expect, test, type Locator } from '@playwright/test';
import { pageAction } from '../test/page-actions.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { recordBlocksResults } from './harness/blocks-results.js';
import {
  createPage,
  freePort,
  openChat,
  pairedMachine,
  revokeMachine,
  run,
} from './harness/ask.js';
import type { AcceptanceWorld } from './harness/world.js';
import { pageTest } from './harness/page-journey.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { until } from './harness/process.js';
import { OUTLINE_STRIP_WIDTH } from '../src/frame-geometry.js';
import { text } from '../src/strings.js';
import { commentsClose, commentsRegion, discussionThread } from '../test/comments-region.js';
import { topmostAtViewerCorner } from '../test/layer-order.js';
import { capturePath } from '../e2e/captures.js';
import { backToPageList, showAllPages } from '../test/home-list.js';

test.afterEach(disposeActiveWorlds);

/** A new thread's window (m3's card, #7089) shows, and its history region carries the name that
 * assistive technology reads. That region is still empty, so it has no box of its own to be
 * visible: the window is what shows. */
async function expectNewWindow(window: Locator, name: string) {
  await expect(window).toBeVisible();
  await expect(window.getByRole('region', { name, exact: true })).toHaveCount(1);
}

/** The platform's key to the end of a block's text, past every line: a click puts the caret where
 * it lands (#6742), so a case that types at the end goes there first. */
const textEnd = process.platform === 'darwin' ? 'Meta+ArrowDown' : 'Control+End';

async function selectBlockByFocus(block: Locator) {
  await block.focus();
  await expect(block).toBeFocused();
  await expect(block).toHaveAttribute('data-selected', '');
}

test('copied block deep link scrolls to and highlights the admitted block', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'block-deep-link-owner');
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli(['page', 'create', '--title', 'Block deep links', '--no-open']);
    const insert = (type: string, value: string) =>
      cli(['block', 'insert', created.pageId, '--type', type, '--text', value])
        .blockIds[0] as string;
    const first = insert('heading', 'Before the fold');
    for (let index = 1; index <= 24; index++) insert('paragraph', `Context ${index}`);
    const blockId = insert('heading', 'Reference target');
    for (let index = 1; index <= 4; index++) insert('paragraph', `Closing note ${index}`);
    const selector = (id: string) => `.structured-page-stage [data-block-id="${id}"]`;
    let href = '';
    for (const width of [1440, 390]) {
      for (const theme of ['light', 'dark'] as const) {
        const page = await browser.context.newPage();
        await page.setViewportSize({ width, height: 800 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await page.addInitScript(() => {
          let link = '';
          Object.defineProperty(navigator, 'clipboard', {
            configurable: true,
            value: {
              writeText: async (value: string) => {
                link = value;
              },
              readText: async () => link,
            },
          });
        });
        await page.goto(new URL(created.path, `${door.address}/`).href);
        const target = page.locator(selector(blockId));
        await expect(target).toHaveText('Reference target');
        await expect(target).not.toBeInViewport();
        await target.scrollIntoViewIfNeeded();
        await target.hover();
        await target.getByRole('button', { name: 'Block actions', exact: true }).click();
        const copy = page.getByRole('menuitem', { name: 'Copy link to block', exact: true });
        await expect(copy).toBeVisible();
        await page.screenshot({ path: capturePath(`block-link-menu-${width}-${theme}.png`) });
        await copy.click();
        href = await page.evaluate(() => navigator.clipboard.readText());
        const url = new URL(href);
        expect(href).toBe(url.href);
        expect(url.origin).toBe(new URL(door.address).origin);
        expect(url.username + url.password).toBe('');
        expect(url.href).not.toMatch(/[?&#](?:seed|token|cap)=/u);
        expect(url.href).toMatch(new RegExp(`[?&#]anchor=block-${blockId}$`));
        if (width === 1440 && theme === 'light') {
          await openChat(page);
          const chat = page.getByTestId('chat-panel');
          const composer = chat.getByRole('combobox', { name: 'Message', exact: true });
          await composer.focus();
          await composer.evaluate(async (node) => {
            const data = new DataTransfer();
            data.setData('text/plain', await navigator.clipboard.readText());
            node.dispatchEvent(
              new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
            );
          });
          const chip = composer.locator('[data-block-reference]');
          await expect(chip).toHaveCount(1);
          await expect(chip).toHaveAttribute('data-block-reference', blockId);
          await expect(chip).toHaveAttribute('data-state', 'live');
          await expect(chip).toHaveText('Reference target');
          await expect(chip).toHaveAccessibleName('Jump to Reference target');
          await expect(chip.locator('svg[aria-hidden="true"]')).toHaveCount(1);
          await expect(chat.getByTestId('comment-entry')).toHaveCount(0);
          await page.screenshot({ path: capturePath('block-link-copy-paste-1440-light.png') });
        }
        await page.goto(href);
        await expect(target).toHaveAttribute('data-arrived', '');
        await expect(target).toBeInViewport();
        await expect(page.locator(selector(first))).not.toBeInViewport();
        await page.screenshot({ path: capturePath(`block-link-arrival-${width}-${theme}.png`) });
        await expect(target).not.toHaveAttribute('data-arrived', '');
        await page.close();
      }
    }
    cli(['block', 'delete', created.pageId, blockId]);
    const stale = await browser.context.newPage();
    await stale.goto(href);
    await expect(stale.locator(selector(first))).toBeInViewport();
    await expect(stale.locator('.structured-page-stage [data-arrived]')).toHaveCount(0);
    await stale.close();
  });
});

test('the mounted page bar uses the shell padding and the collapsed outline shows progress', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'shell-polish-owner');
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const outline = cli(['page', 'create', '--title', 'Shell polish', '--no-open']);
    const plain = cli(['page', 'create', '--title', 'Plain page', '--no-open']);
    const insert = (type: string, label: string, props = {}) =>
      cli([
        'block',
        'insert',
        outline.pageId,
        '--type',
        type,
        '--text',
        label,
        '--props',
        JSON.stringify(props),
      ]);
    insert('heading', 'Partial', { level: 2 });
    insert('todo', 'First of three', { checked: true });
    insert('todo', 'Second of three');
    insert('todo', 'Third of three');
    insert('heading', 'Complete', { level: 2 });
    insert('todo', 'Complete task', { checked: true });
    insert('heading', 'Plain heading', { level: 2 });
    insert('heading', 'Two thirds', { level: 2 });
    insert('todo', 'First approved', { checked: true });
    insert('todo', 'Second approved', { checked: true });
    insert('todo', 'One left');
    const waiting = insert('heading', 'Waiting section', { level: 2 }).blockIds[0];
    insert('todo', 'Follow up');
    // Waiting because no one has answered it (#6997): nothing in its props says so.
    insert('question', 'Approve the release?', {
      kind: 'single',
      choices: ['Approve', 'Revisit'],
      other: false,
      description: 'Every item above is checked. Revisit sends it back to the team.',
    });
    // Room to scroll the heading past the bar at 1000×900: without it the page ends a pixel short
    // on macOS fonts (979px, the heading's foot one pixel below the bar's), so the pill never joins.
    for (let note = 1; note <= 6; note++) insert('paragraph', `Closing note ${note}.`);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const bar = page.locator('.tmt-ui-topbar');
    const stage = page.locator('.structured-page-stage');
    const rail = page.locator('.tmt-ui-shell > .tmt-ui-rail');
    const openPage = (path: string) => page.goto(new URL(path, door.origin).href);

    for (const created of [plain, outline]) {
      await openPage(created.path);
      await expect(stage).toBeVisible();
      // At rest the bar leaves the title and its number to the page's heading (#6997, D3); the
      // bar's first item, the pill (#7026), still starts at the shell padding.
      await expect(bar.locator('button.colab-work-number')).toBeHidden();
      await expect
        .poll(() =>
          bar.evaluate((node) => {
            const start = Math.min(
              ...[...node.querySelectorAll('*')]
                // The edge meter spans the whole bar, under its items.
                .filter((item) => !item.closest('.page-bar-edge'))
                .map((item) => item.getBoundingClientRect())
                .filter((box) => box.width > 0 && box.height > 0)
                .map((box) => box.left),
            );
            return (
              start -
              node.getBoundingClientRect().left -
              Number.parseFloat(getComputedStyle(node).paddingInlineStart)
            );
          }),
        )
        .toBe(0);
      // The title row, including its owner icon tile, starts at the block text inset.
      await expect
        .poll(() =>
          stage.evaluate((node) => {
            const bodyTitle = document.querySelector('.page-mobile-title .page-title-row')!;
            return bodyTitle.getBoundingClientRect().left - node.getBoundingClientRect().left;
          }),
        )
        .toBe(56);
    }

    // The bar's pill opens the menu; nothing is drawn beside the page (#7026).
    await expect(bar.getByRole('button', { name: /^tmt · / })).toBeVisible();
    await expect(rail).toBeHidden();
    const strip = page.locator('.page-outline-strip');
    // A short bar per heading, filled to its section's share (#6953): the waiting section keeps its
    // real share with a "?" beside it (#6997), a plain heading a thin rule.
    const bars = strip.locator('.page-outline-bar');
    await expect(bars).toHaveCount(5);
    const share = (at: number) =>
      bars.nth(at).evaluate((node) => node.style.getPropertyValue('--page-outline-share'));
    await expect(bars.nth(0)).toHaveAttribute('data-current', '');
    expect(parseFloat(await share(0))).toBeCloseTo(100 / 3, 3);
    expect(await share(1)).toBe('100%');
    await expect(bars.nth(2)).toHaveAttribute('data-plain', '');
    expect(parseFloat(await share(3))).toBeCloseTo(200 / 3, 3);
    await expect(bars.nth(3)).toHaveCSS('width', '20px');
    await expect(bars.nth(4)).not.toHaveAttribute('data-tone');
    expect(await share(4)).toBe('0%');
    await expect(bars.nth(4).locator('.page-outline-ask')).toHaveText('?');
    await expect(strip.locator('.page-outline-ask')).toHaveCount(1);
    await expect(bars.nth(4)).toBeVisible();
    // The page's own status no longer says Needs you for a waiting question (#6997): the outline
    // carries it, and the status names the rest of the page's work.
    const status = page.locator('.page-mobile-title:visible .page-meta-state');
    await expect(status).toHaveAttribute('data-state', /^(?!needs-you$|unknown$|unchecked$).+/);
    await expect(status).not.toContainText('Needs you');
    await strip.hover();
    const list = page.locator('.page-outline-float');
    await expect(list.getByRole('button', { name: /Complete/ })).toBeVisible();
    await expect(list.locator('.page-outline-waiting')).toHaveText(/1 question waits on you/);
    await expect(
      list.getByRole('button', { name: /Waiting section/ }).locator('.page-outline-questions'),
    ).toContainText('? 1');
    await page.mouse.move(600, 500);
    await expect(list).toBeHidden();
    await strip.focus();
    await expect(list).toBeVisible();
    await list.getByRole('button', { name: /Waiting section/ }).press('Enter');
    await expect(bars.nth(4)).toHaveAttribute('data-current', '');
    await expect(stage.locator(`[data-block-id="${waiting}"]`)).toBeFocused();
    await expect(list).toBeHidden();

    const ticket = await page.locator('.page-mobile-title .colab-work-number').allTextContents();
    const sectionState = await status.getAttribute('title');
    const joinedName = ['TMT menu', ...ticket, 'Shell polish', sectionState, '4/8']
      .filter(Boolean)
      .join(' · ');
    for (const [width, height] of [
      [1000, 900],
      [390, 844],
    ] as const) {
      await page.setViewportSize({ width, height });
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      const joined = bar.getByRole('button', { name: joinedName, exact: true });
      await expect(joined).toBeVisible();
      await expect(joined).toHaveAttribute('aria-expanded', 'false');
    }
    await expect(bars).toHaveCount(0);
  });
});

test('Structured page chrome keeps the live count and title readable at desktop and phone widths', async () => {
  await withWorld(async (world) => {
    const author = await world.startAgent('release-board-author');
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-chrome-owner');
    const cli = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const title = 'GUI 工作討論板：版面、手機與發佈驗收 Structured page release checklist';
    const created = JSON.parse(
      run(
        world,
        world.binaries.colab,
        ['page', 'create', '--title', title, '--project', 'spec', '--no-open', '--json'],
        undefined,
        author.pane,
      ),
    );
    cli(['page', 'icon', created.pageId, '🎨']);
    const blocks = [
      ...['新設計（合併規格）', '預設工作頁', '發佈驗收'].flatMap((heading, section) => [
        { op: 'insert', type: 'heading', text: heading, props: { level: 2 } },
        ...Array.from({ length: 6 }, (_, index) => ({
          op: 'insert',
          type: 'todo',
          text:
            section === 0 && index === 0
              ? 'Review the section heading and to-do alignment on a narrow screen, with the completed text continuing over more than one line.'
              : `確認設計與驗收項目 ${section * 6 + index + 1}`,
          props: { checked: section === 0 && index < 2 },
        })),
      ]),
      { op: 'insert', type: 'heading', text: '補充說明', props: { level: 2 } },
      { op: 'insert', type: 'paragraph', text: 'Keep each team’s work on its own page.' },
    ];
    cli(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify(blocks.map((block) => ({ ...block, id: crypto.randomUUID() }))),
    );

    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' });
    await page.goto(new URL(created.path, door.origin).href);
    const titleRow = page.locator('.page-mobile-title:visible .page-title-row');
    const meta = page.locator('.page-mobile-title:visible .page-meta-line');
    const stage = page.locator('.structured-page-stage');
    const shellBar = page.locator('.tmt-ui-shell-bar');
    await expect(meta.locator('.page-meta-owner')).toHaveText('Owner Unassigned');
    await (await pageAction(page, 'About this page')).click();
    await expect(page.locator('.page-attribution dt').first()).toHaveText('Creator');
    await expect(page.locator('.page-attribution dd').first()).toHaveText(author.name);
    await page.getByRole('button', { name: 'Close About this page', exact: true }).click();
    await expect(meta.locator('.page-meta-count')).toHaveText('2/18');
    await expect(meta.locator('.page-meta-state')).toBeVisible();
    await expect(meta.locator('.page-meta-label.tmt-ui-chip')).toHaveText('#spec');
    await expect(shellBar).toHaveAttribute('data-flat-topbar', 'flat');
    // The meta row's chip names the project; the bar has no project crumb (Ben, 12-02).
    const crumb = shellBar.locator('.colab-crumb-group, .colab-path-project');
    await expect(crumb).toHaveCount(0);
    const ticket = await titleRow.locator('.colab-work-number').allTextContents();
    const state = await meta.locator('.page-meta-state').getAttribute('title');
    // The page's author is a plain fixture agent: Remote reports its activity as unknown, and the
    // pill names that state after the identity (#7157).
    const joinedName = [
      'TMT menu',
      ...ticket,
      title,
      state,
      '2/18',
      'release-board-author is in an unknown state',
    ]
      .filter(Boolean)
      .join(' · ');
    const shell = page.locator('.tmt-ui-shell').filter({ has: shellBar });
    await expect(stage.locator('.structured-section-count')).toHaveText(['2/6', '0/6', '0/6']);
    await expect(stage.locator('.structured-section-heading .tmt-ui-progress-bar')).toHaveCount(0);
    await expect(
      shellBar.locator('.page-bar-edge, .page-bar-status, .page-bar-labels'),
    ).toHaveCount(0);

    for (const width of [1440, 390]) {
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme });
        await page.evaluate(() => window.scrollTo(0, 0));
        await expect(shellBar.locator('.page-icon-bar')).toHaveCount(0);
        await expect(
          shellBar.locator('.colab-crumb-group > .colab-title-divider:last-child'),
        ).toBeHidden();
        if (width === 390) {
          await expect(shellBar.locator('.tmt-ui-topbar-title-current')).toBeHidden();
          await expect(titleRow.getByRole('heading', { name: title })).toBeVisible();
          const copy = titleRow.getByRole('button', { name: 'SPEC-1', exact: true });
          await expect(copy).toBeVisible();
          await expect(copy).toHaveAccessibleDescription('Copy work number');
          const outline = page.locator('.structured-layout > .page-outline');
          await expect(outline).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
          await expect(outline).toHaveCSS('border-top-width', '0px');
          await expect(outline).toHaveCSS('border-bottom-width', '0px');
          await expect(outline.locator('.page-outline-phone')).toBeVisible();
          await expect(outline.locator('.page-outline-count .tmt-ui-progress-bar')).toBeVisible();
          await expect(outline.locator('.page-outline-chevron')).toBeVisible();
        }
        const heading = titleRow.locator('h1');
        const titleBox = (await heading.boundingBox())!;
        // The meta line's text starts under the tile; the line itself starts one hidden dot early
        // (#7305), so measure its first item's content.
        const metaBox = (await meta
          .locator(':scope > .page-meta-item:first-child > .page-meta-separator + *')
          .boundingBox())!;
        const tile = (await titleRow.locator('.page-icon-tile').boundingBox())!;
        expect(Math.abs(tile.x - metaBox.x)).toBeLessThanOrEqual(1);
        expect(Math.abs(titleBox.x - tile.x - tile.width - 16)).toBeLessThanOrEqual(1);
        expect(titleBox.x + titleBox.width).toBeLessThanOrEqual(width);
        expect(tile.width).toBe(width === 390 ? 48 : 64);
        await expect(shellBar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
        expect(await shellBar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe(
          'none',
        );
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
        const checked = stage.locator('.tmt-block-todo[data-checked]').first();
        const checkedText = checked.locator('.tmt-block-todo-text');
        await expect(checkedText).toHaveCSS('text-decoration-line', 'line-through');
        const line = await checkedText.evaluate((node) => {
          const range = document.createRange();
          range.selectNodeContents(node);
          const rows = [...range.getClientRects()];
          const first = rows[0]!;
          const control = node.parentElement!.querySelector('.tmt-ui-checkbox')!;
          const box = control.getBoundingClientRect();
          return {
            lines: new Set(rows.map((row) => row.top)).size,
            centerGap: Math.abs(first.top + first.height / 2 - box.top - box.height / 2),
          };
        });
        expect(line.centerGap).toBeLessThanOrEqual(3);
        if (width === 390) expect(line.lines).toBeGreaterThan(1);
        if (process.env.COLAB_CAPTURE_DIR)
          await page.screenshot({ path: capturePath(`structured-n1-${width}-${colorScheme}.png`) });
        await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
        const pill = shellBar.getByRole('button', { name: joinedName, exact: true });
        await expect(pill.locator('.tmt-ui-shell-pill-title')).toHaveText(title);
        await expect(pill.locator('.tmt-ui-shell-pill-count')).toHaveText('2/18');
        await expect(shellBar.locator('.tmt-ui-topbar-title')).toBeHidden();
        // Scrolled, the bar stays bare (Ben, 12-02): content passes under it, and only the pill
        // keeps its own opaque fill.
        await expect(shellBar).toHaveAttribute('data-flat-topbar', 'flat');
        await expect(shellBar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
        await expect(shellBar.locator('.tmt-ui-topbar')).toHaveCSS(
          'background-color',
          'rgba(0, 0, 0, 0)',
        );
        await expect(shellBar.locator('.tmt-ui-shell-open')).toHaveCSS(
          'background-color',
          /^rgb\(/u,
        );
        await expect(crumb).toHaveCount(0);
        // Nothing else hangs from the scrolled bar either: no phone sub-row, no edge meter.
        await expect(page.locator('.page-bar-subrow')).toBeHidden();
        await expect(page.locator('.page-bar-edge')).toHaveCount(0);
        // The page's More menu is the rail's last control, the phone bar's too (Ben, 12-02).
        await expect(shellBar.getByRole('button', { name: text.more, exact: true })).toHaveCount(0);
        await expect(
          page
            .getByRole('group', { name: text.pageTools, exact: true })
            .getByRole('button', { name: text.more, exact: true }),
        ).toBeVisible();
        const paper = await shell.evaluate((node) => getComputedStyle(node).backgroundColor);
        expect(paper).toMatch(/^rgb\(/u);
        if (width === 390)
          await expect(page.locator('.structured-layout > .page-outline')).toHaveCSS(
            'background-color',
            paper,
          );
        expect(await shellBar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe(
          'none',
        );
        if (process.env.COLAB_CAPTURE_DIR)
          await page.screenshot({
            path: capturePath(`structured-n1-scrolled-${width}-${colorScheme}.png`),
          });
      }
    }

    // The same shell uses a bare surface on Settings and when returning to Colab.
    await page.setViewportSize({ width: 1440, height: 900 });
    await shellBar.evaluate((node) => node.setAttribute('data-surface-test', 'same-shell'));
    await shellBar.locator('.tmt-ui-shell-open').click();
    await page.getByRole('link', { name: 'TMT settings', exact: true }).click();
    await expect(page.locator('#tmt-settings-page')).toBeVisible();
    await expect(shellBar).toHaveAttribute('data-surface-test', 'same-shell');
    await expect(shellBar).not.toHaveAttribute('data-flat-topbar');
    await expect(shellBar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    await expect(shellBar.locator('.tmt-ui-topbar')).toHaveCSS(
      'background-color',
      'rgba(0, 0, 0, 0)',
    );
    // The shell top bar stays flat (no resting hairline) on every route (#7113).
    expect(await shellBar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe(
      'none',
    );

    await page.goBack();
    await expect(titleRow).toBeVisible();
    await page.evaluate(() => window.scrollTo(0, 0));
    await expect(shellBar).toHaveAttribute('data-surface-test', 'same-shell');
    await expect(shellBar).toHaveAttribute('data-flat-topbar', 'flat');
  });
});

test('the collapsed desktop board uses one centered column for all block types and its heading', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'desktop-column-owner');
    const cli = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const created = cli(['page', 'create', '--title', '交付流程｜設計審查', '--no-open']);
    const page = await browser.context.newPage();
    const png = path.join(world.root, 'release-preview.png');
    const preview = await page.evaluate(() => {
      const canvas = document.createElement('canvas');
      canvas.width = 1200;
      canvas.height = 160;
      const ctx = canvas.getContext('2d')!;
      ctx.scale(canvas.width / 720, 1);
      ctx.fillStyle = '#eeefeb';
      ctx.fillRect(0, 0, 720, 160);
      ['Ready', 'In review', 'Next'].forEach((label, i) => {
        const x = 16 + i * 232;
        ctx.fillStyle = '#fff';
        ctx.fillRect(x, 16, 224, 128);
        ctx.fillStyle = '#333830';
        ctx.font = '18px system-ui';
        ctx.fillText(label, x + 14, 53);
        ctx.font = 'bold 32px system-ui';
        ctx.fillText(String([8, 3, 2][i]), x + 14, 105);
      });
      return canvas.toDataURL('image/png').split(',')[1]!;
    });
    fs.writeFileSync(png, Buffer.from(preview, 'base64'));
    const { attachment } = cli(['attachment', 'attach', created.pageId, png]);

    const types = [
      'callout',
      'todo',
      'heading',
      'paragraph',
      'list',
      'question',
      'table',
      'mockup',
      'image',
    ] as const;
    const ids = Object.fromEntries(types.map((type) => [type, crypto.randomUUID()]));
    const block = (type: (typeof types)[number], text?: string, props?: object) => ({
      op: 'insert',
      id: ids[type],
      type,
      ...(text === undefined ? {} : { text }),
      ...(props === undefined ? {} : { props }),
    });
    const markup =
      '<main id="release-preview" style="font:16px system-ui;padding:16px;background:#eeefeb;color:#333830"><h2>Release overview</h2><p>Ready · 8　 In review · 3　 Next · 2</p></main>';
    cli(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify([
        block('callout', '表格列出驗收責任，預覽顯示發佈後的頁面。', {
          tone: 'waiting',
          heading: '發佈前確認',
        }),
        block('todo', '核對工作清單與負責人', { checked: true }),
        block('heading', '設計摘要', { level: 2 }),
        block(
          'paragraph',
          '本次調整希望讓使用者在同一個畫面核對工作狀態、責任分工和發佈進度。瀏覽頁面時，標題和重要資訊應先出現在閱讀起點，表格也要保有足夠寬度，讓欄名和內容可以一起辨識。',
        ),
        block('list', '確認手機版欄位順序'),
        block('question', '是否核准這次發佈？', {
          kind: 'short',
          description: '所有檢查都已通過。核准後今天發佈，否則延到下週一。',
        }),
        block('table', undefined, {
          columns: [
            { id: 'item', name: '項目' },
            { id: 'owner', name: '負責人' },
            { id: 'status', name: '狀態' },
          ],
        }),
        {
          op: 'table',
          id: ids.table,
          action: 'add-row',
          row: crypto.randomUUID(),
          cells: { item: '工作清單', owner: '設計', status: '已完成' },
        },
        {
          op: 'table',
          id: ids.table,
          action: 'add-row',
          row: crypto.randomUUID(),
          cells: { item: '發佈預覽', owner: '前端', status: '待驗收' },
        },
        block('mockup', undefined, { markup, preset: 'custom', width: 960 }),
        block('image', undefined, {
          layout: 'single',
          images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt: '發佈預覽' }],
        }),
      ]),
    );

    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'light' });
    await page.goto(new URL(created.path, door.origin).href);
    const shell = page.locator('.tmt-ui-shell');
    const stage = page.locator('.structured-page-stage[data-shell-content-column]');
    await expect(stage).toBeVisible();
    // The menu is closed: nothing is drawn beside the page (#7026).
    await expect(shell).not.toHaveAttribute('data-nav-open');
    await expect(
      stage.frameLocator('.tmt-block-mockup-viewport iframe').getByText('Release overview'),
    ).toBeVisible();
    await expect(stage.getByRole('img', { name: '發佈預覽' })).toBeVisible();
    const previewFrame = stage.locator('.tmt-block-mockup-viewport iframe');
    const previewSurface = previewFrame.contentFrame().locator('#release-preview');
    const fullSize = stage.getByRole('button', { name: 'Full screen', exact: true });
    for (const id of Object.values(ids))
      await expect(
        stage.locator(`[data-block-id="${id}"] > .structured-comment-action button`),
      ).toBeAttached();

    for (const width of [1440, 1280, 1512, 1920, 2560]) {
      await page.setViewportSize({ width, height: 1000 });
      await expect(shell.locator('.page-outline[data-strip]')).toBeVisible();
      const rects = await page.evaluate(async (ids) => {
        await new Promise(requestAnimationFrame);
        await new Promise(requestAnimationFrame);
        const edges = (element: Element) => {
          const box = element.getBoundingClientRect();
          return { left: box.left, right: box.right };
        };
        const edge = (selector: string) => edges(document.querySelector(selector)!);
        const blocks = Object.fromEntries(
          Object.entries(ids).map(([kind, id]) => {
            const node = document.querySelector(`[data-block-id="${id}"]`)!;
            const rect = edges(node);
            const style = getComputedStyle(node);
            return [
              kind,
              {
                left: rect.left + parseFloat(style.paddingLeft),
                right: rect.right - parseFloat(style.paddingRight),
                commentLeft: edges(
                  node.querySelector(':scope > .structured-comment-action button')!,
                ).left,
              },
            ];
          }),
        );
        return {
          workspace: edge('.workspace:has(.structured-layout)'),
          rail: edge('.tmt-side-rail'),
          strip: edge('.structured-layout > .page-outline[data-strip]'),
          stage: edge('.structured-page-stage[data-shell-content-column]'),
          titleRow: edge('.page-mobile-title .page-title-row'),
          title: edge('.page-mobile-title h1'),
          tile: edge('.page-mobile-title .page-icon-tile'),
          crumbPrefixCount: document.querySelectorAll('.tmt-ui-topbar-title-prefix').length,
          // The image's frame, the mockup block's frame (#7310), is its visible edge.
          image: edge('.structured-page-stage .tmt-block-images figure > button'),
          blocks,
        };
      }, ids);
      const frame = (await previewFrame.boundingBox())!;
      const surface = (await previewSurface.boundingBox())!;
      // Ben measured the column at 1512 (#7194).
      if (process.env.COLAB_CAPTURE_DIR && (width === 1440 || width === 1512)) {
        await page.screenshot({
          path: capturePath(`column-board-${width}-light.png`),
          fullPage: true,
        });
        await test.info().attach(`board-column-rects-${width}.json`, {
          body: JSON.stringify(rects),
          contentType: 'application/json',
        });
      }
      const {
        workspace,
        rail,
        stage: track,
        strip,
        titleRow,
        title,
        tile,
        crumbPrefixCount,
        image,
        blocks,
      } = rects;
      const near = (actual: number, target: number, what: string) =>
        expect
          .soft(Math.abs(actual - target), `${width}px ${what}: ${actual} vs ${target}`)
          .toBeLessThanOrEqual(1);
      near(strip.left, workspace.left + 16, 'strip left padding');
      near(strip.right - strip.left, OUTLINE_STRIP_WIDTH, 'strip width');
      near(track.right - track.left, 960, 'stage width');
      // The title keeps the full stage. Each block’s content ends before the 28 px comment lane.
      const content = { left: track.left + 56, right: track.right - 28 };
      // That content is centred between the screen's left edge and the side rail (Ben, #7194):
      // its two gutters are equal.
      expect
        .soft(content.left, `${width}px gutter left of the content, and right of it to the rail`)
        .toBe(rail.left - content.right);
      for (const [type, box] of Object.entries(blocks)) {
        near(box.left, content.left, `${type} left`);
        near(box.right, content.right, `${type} right`);
        near(box.commentLeft, content.right + 4, `${type} comment lane start`);
      }
      // The title, icon and blocks start at the same reading gutter.
      expect(titleRow.left).toBe(content.left);
      near(titleRow.right, track.right, 'title row end');
      expect(tile.left).toBe(content.left);
      near(tile.right - tile.left, 64, 'icon tile width');
      near(title.left, tile.right + 16, 'H1 start after the icon tile');
      near(title.right, track.right, 'H1 end');
      // A projectless top-level page renders no crumb prefix (#7113); the exact pill-to-crumb gap
      // (#7084) is asserted below on a page in a project.
      expect.soft(crumbPrefixCount, `${width}px no crumb prefix`).toBe(0);
      near(image.left, content.left, 'image frame left');
      near(image.right, content.right, 'image frame right');
      // The mockup's card is the column's (its block edges above); the stage sits in its well, the
      // 1px rule and the 16px inset in from each side, and the page paints the whole stage (#7244).
      near(frame.x, content.left + 17, 'mockup frame left');
      near(frame.x + frame.width, content.right - 17, 'mockup frame right');
      near(surface.x, frame.x, 'mockup paint left');
      near(surface.x + surface.width, frame.x + frame.width, 'mockup paint right');
      await expect.soft(fullSize).toBeVisible();
      if (process.env.COLAB_CAPTURE_DIR) {
        console.log('BOARD_COLUMN', width, JSON.stringify(rects));
      }
    }
    await page.setViewportSize({ width: 1440, height: 1000 });
    await fullSize.click();
    const dialog = page.getByRole('dialog', { name: 'tmt-gui mockup at full size' });
    await expect(dialog).toBeVisible();
    await expect
      .poll(async () =>
        Math.round((await dialog.locator('.tmt-block-mockup-stage').boundingBox())!.width),
      )
      .toBe(960);
    await expect(dialog.frameLocator('iframe').getByText('Release overview')).toBeVisible();
    if (process.env.COLAB_CAPTURE_DIR) {
      await page.screenshot({ path: capturePath('column-mockup-full-size-1440-light.png') });
    }
    await page.keyboard.press('Escape');
    await expect(dialog).toHaveCount(0);
    await expect(fullSize).toBeFocused();

    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'dark' });
    await page.reload();
    await expect(shell.getByRole('button', { name: /^tmt · / })).toBeVisible();
    await expect(stage.getByRole('img', { name: '發佈預覽' })).toBeVisible();
    await expect(shell.locator('.page-outline[data-strip]')).toHaveCount(0);
    await expect(
      stage.frameLocator('.tmt-block-mockup-viewport iframe').getByText('Release overview'),
    ).toBeVisible();
  });
});

for (const media of ['image', 'mockup'] as const) {
  test(`a 390px ${media} keeps its native preview width in the desktop column`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, 'natural-size-preview-owner');
      const cli = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const created = cli(['page', 'create', '--title', 'Phone preview', '--no-open']);
      const page = await browser.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'light' });
      let props: object;
      if (media === 'image') {
        const png = path.join(world.root, 'phone-crop.png');
        const preview = await page.evaluate(() => {
          const canvas = document.createElement('canvas');
          canvas.width = 390;
          canvas.height = 160;
          const ctx = canvas.getContext('2d')!;
          ctx.fillStyle = '#eeefeb';
          ctx.fillRect(0, 0, 390, 160);
          ctx.fillStyle = '#333830';
          ctx.font = '18px system-ui';
          ctx.fillText('Phone preview', 16, 30);
          return canvas.toDataURL('image/png').split(',')[1]!;
        });
        fs.writeFileSync(png, Buffer.from(preview, 'base64'));
        const { attachment } = cli(['attachment', 'attach', created.pageId, png]);
        props = {
          layout: 'single',
          images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt: 'Phone crop' }],
        };
      } else {
        props = {
          markup:
            '<style>body{margin:0;background:#eef0ed;color:#253429;font:16px system-ui}main{padding:24px}article{background:white;border-radius:12px;padding:16px;margin-top:12px}</style>' +
            '<main><h2>Phone mockup</h2><article>Review release notes</article><article>Publish the checklist</article></main>',
          // A legacy height: the stage takes its content's height instead (#7244).
          preset: '390',
          height: 390,
        };
      }
      cli(['block', 'insert', created.pageId, '--type', media, '--props', JSON.stringify(props)]);
      await page.goto(new URL(created.path, door.origin).href);
      const stage = page.locator('.structured-page-stage[data-shell-content-column]');
      await expect(stage).toBeVisible();
      await expect(page.locator('.tmt-ui-shell')).not.toHaveAttribute('data-nav-open');
      await expect(stage).toHaveCSS('width', '960px');
      if (media === 'image') {
        const image = stage.getByRole('img', { name: 'Phone crop' });
        await expect(image).toBeVisible();
        await expect
          .poll(() => image.evaluate((node: HTMLImageElement) => node.naturalWidth))
          .toBe(390);
        await expect(image).toHaveCSS('width', '390px');
        await expect(image).toHaveCSS('height', '160px');
      } else {
        const viewport = stage.locator('.tmt-block-mockup-viewport');
        const mockupStage = viewport.locator('.tmt-block-mockup-stage');
        const frame = viewport.locator('iframe');
        await expect(frame.contentFrame().getByText('Phone mockup')).toBeVisible();
        await expect(viewport.locator('.tmt-block-mockup-frame')).not.toHaveAttribute('aria-busy');
        await expect
          .poll(async () => {
            const [rendered, box, clipped] = await Promise.all([
              frame.boundingBox(),
              mockupStage.boundingBox(),
              viewport.boundingBox(),
            ]);
            const content = await frame
              .contentFrame()
              .locator('main')
              .evaluate((node) => node.getBoundingClientRect().height);
            return {
              width: rendered?.width,
              fitsContent: rendered?.height === Math.ceil(content),
              sameBox: JSON.stringify(rendered) === JSON.stringify(box),
              noGutter: JSON.stringify(clipped) === JSON.stringify(box),
            };
          })
          .toEqual({ width: 390, fitsContent: true, sameBox: true, noGutter: true });
        // The phone stage sits in the middle of its well (#7244).
        const well = (await stage.locator('.tmt-block-mockup-well').boundingBox())!;
        const drawn = (await frame.boundingBox())!;
        expect(
          Math.abs(drawn.x - well.x - (well.x + well.width - drawn.x - drawn.width)),
        ).toBeLessThanOrEqual(1);
        await stage.getByRole('button', { name: 'Full screen', exact: true }).click();
        const dialog = page.getByRole('dialog', { name: 'tmt-gui mockup at full size' });
        await expect(dialog).toBeVisible();
        await expect(dialog.locator('.tmt-block-mockup-stage')).toHaveCSS('width', '390px');
        await page.keyboard.press('Escape');
        await expect(dialog).toHaveCount(0);
      }
      if (process.env.COLAB_CAPTURE_DIR) {
        await page.screenshot({
          path: capturePath(`column-native-${media}-390.png`),
          animations: 'disabled',
        });
      }
    });
  });
}

test('the closed menu leaves Colab columns the whole width on wide routes and on a phone', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'collapsed-route-owner');
    const html = createPage(world, 'HTML reading column', '<h1>Column marker</h1>');
    const page = await owner.context.newPage();
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const shell = page.locator('.tmt-ui-shell');
    const rail = shell.locator('nav.tmt-ui-rail');
    const open = shell.locator('.tmt-ui-shell-open');
    const main = shell.locator('.tmt-ui-shell-main');
    for (const [route, column] of [
      [html.path, '.html-shell-column'],
      ['/colab/', '.work-frame[data-work-home]'],
      ['/colab/work/list', 'section[data-page-list]'],
      ['/colab/templates', '.templates-page'],
      ['/colab/settings', '.colab-settings'],
      ['/design/', '.design-workspace'],
    ] as const) {
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.goto(new URL(route, door.origin).href);
      const boundary = main.locator(column);
      await expect(boundary).toHaveAttribute('data-shell-content-column');
      // The pill leads the bar and the menu floats, so the page starts at the window's edge (#7026).
      await expect(open).toBeVisible();
      await expect(rail).toBeHidden();
      await expect.poll(async () => (await main.boundingBox())?.x).toBe(0);
      const contentStart = await boundary.evaluate(
        (element) =>
          element.getBoundingClientRect().left +
          (element.getAttribute('data-shell-content-column') === 'padded'
            ? Number.parseFloat(getComputedStyle(element).paddingLeft)
            : 0),
      );
      // The closed menu reserves no lane (#7026), so each column is centred in the whole main
      // area: its left edge is the centred column's x. An HTML page's content then starts where its
      // padding centres the 1280px reading width beside the outline lane.
      const layout = await boundary.evaluate((element) => {
        const box = element.getBoundingClientRect();
        const area = element.closest('.tmt-ui-shell-main')!.getBoundingClientRect();
        return {
          left: box.left - area.left,
          centred: (area.width - box.width) / 2,
          box: box.left,
          width: area.width,
          lane: parseFloat(getComputedStyle(element).getPropertyValue('--colab-lane')),
        };
      });
      expect(Math.abs(layout.left - layout.centred), `${route} centred`).toBeLessThanOrEqual(1);
      if (route === html.path)
        expect(
          Math.abs(
            contentStart - layout.box - Math.max(16, (layout.width - layout.lane - 1280) / 2),
          ),
          'HTML reading column start',
        ).toBeLessThanOrEqual(1);
      if (route === html.path) {
        const heading = page
          .frameLocator('.frame-host iframe')
          .getByRole('heading', { name: 'Column marker' });
        await expect(heading).toBeVisible();
        expect((await heading.boundingBox())!.width).toBe(1280);
      }
      await page.setViewportSize({ width: 390, height: 844 });
      // A phone has the same pill and the same closed menu.
      await expect(open).toHaveAccessibleName(/^tmt · /);
      await expect(open).toBeVisible();
      await expect(rail).toBeHidden();
    }
  });
});

test('a phone block image viewer fits the viewport and its controls can be clicked', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'phone-image-owner');
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli(['page', 'create', '--title', 'Phone image', '--no-open']);
    cli([
      'block',
      'insert',
      created.pageId,
      '--type',
      'paragraph',
      '--text',
      'The sketch follows.',
    ]);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(new URL(created.path, door.origin).href);
    await expect(page.getByText('The sketch follows.')).toBeVisible();
    const png = path.join(world.root, 'sketch.png');
    fs.writeFileSync(
      png,
      Buffer.from(
        'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEklEQVR4nGP4z8DwnwEJMOAQBACsjQf5o4qoqgAAAABJRU5ErkJggg==',
        'base64',
      ),
    );
    const { attachment } = cli(['attachment', 'attach', created.pageId, png]);
    cli([
      'block',
      'insert',
      created.pageId,
      '--type',
      'image',
      '--props',
      JSON.stringify({
        layout: 'single',
        images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt: 'Release sketch' }],
      }),
    ]);
    await expect(page.getByRole('img', { name: 'Release sketch' })).toBeVisible();
    const opener = page.getByRole('button', { name: 'Image 1: open viewer' });
    for (const method of ['pointer', 'keyboard']) {
      if (method === 'pointer') await opener.click();
      else await opener.press('Enter');
      const viewer = page.getByRole('dialog', { name: 'Release sketch' });
      await expect(viewer).toBeInViewport({ ratio: 0.99 });
      await viewer.getByRole('button', { name: 'Zoom in' }).click();
      await page.keyboard.press('Escape');
      await expect(viewer).toBeHidden();
      await expect(opener).toBeFocused();
    }

    const block = opener.locator('xpath=ancestor::*[@data-block-id][1]');
    const viewer = page.getByRole('dialog', { name: 'Release sketch' });
    await page.keyboard.press('Tab');
    await selectBlockByFocus(block);
    await opener.press('Space');
    await expect(viewer).toBeVisible();
    const zoom = viewer.getByRole('button', { name: 'Zoom in' });
    await zoom.press('Space');
    await expect(viewer.getByText('125%')).toBeVisible();
    await zoom.press('Enter');
    await expect.soft(viewer.getByText('150%')).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(viewer).toBeHidden();

    await selectBlockByFocus(block);
    await opener.press('Enter');
    await expect(viewer).toBeVisible();
  });
});

// Ben (#7193): a block's full-screen image viewer paints above the open side panel, not under it.
for (const width of [1440, 390])
  test(`a block image viewer paints above the open side panel at ${width} (#7193)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, `viewer-layer-${width}`);
      const cli = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const created = cli(['page', 'create', '--title', 'Viewer layer', '--no-open']);
      cli(['block', 'insert', created.pageId, '--type', 'paragraph', '--text', 'The sketch.']);
      const page = await browser.context.newPage();
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await page.goto(new URL(created.path, door.origin).href);
      await expect(page.getByText('The sketch.')).toBeVisible();
      const png = path.join(world.root, 'sketch.png');
      fs.writeFileSync(
        png,
        Buffer.from(
          'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEklEQVR4nGP4z8DwnwEJMOAQBACsjQf5o4qoqgAAAABJRU5ErkJggg==',
          'base64',
        ),
      );
      const { attachment } = cli(['attachment', 'attach', created.pageId, png]);
      cli([
        'block',
        'insert',
        created.pageId,
        '--type',
        'image',
        '--props',
        JSON.stringify({
          layout: 'single',
          images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt: 'Release sketch' }],
        }),
      ]);
      await expect(page.getByRole('img', { name: 'Release sketch' })).toBeVisible();
      await page
        .locator('.tmt-side-rail')
        .getByRole('button', { name: /^Comments/ })
        .click();
      await expect(page.locator('.tmt-side-panel[aria-label="Page panel"]')).toBeVisible();
      await page.getByRole('button', { name: 'Image 1: open viewer' }).press('Enter');
      const viewer = page.getByRole('dialog', { name: 'Release sketch' });
      await expect(viewer).toBeVisible();
      expect(await viewer.evaluate(topmostAtViewerCorner)).toBe('viewer');
    });
  });

// Ben (12-02): a Colab page reserves no bar background and names no project in the bar, on HTML
// pages as on block pages; scrolled, the title joins the pill; the page's More menu is the side
// rail's last control.
test('an HTML page in a project has a bare bar, no project crumb and More on the rail', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'bare-bar-owner');
    const created = JSON.parse(
      run(
        world,
        world.binaries.colab,
        [
          'page',
          'create',
          '--html',
          '--reason',
          'Exercise the HTML page bar',
          '--title',
          'Bare bar page',
          '--layout',
          'column',
          '--project',
          'Launch',
          '--file',
          '-',
          '--no-open',
          '--json',
        ],
        `<h1>Bare bar page</h1>${'<p>A line of reading text.</p>'.repeat(120)}`,
      ),
    ) as { path: string };
    const page = await browser.context.newPage();
    const shellBar = page.locator('.tmt-ui-shell-bar');
    const rail = page.getByRole('group', { name: text.pageTools, exact: true });
    const expectBare = async () => {
      await expect(shellBar).toHaveAttribute('data-flat-topbar', 'flat');
      await expect(shellBar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
      await expect(shellBar.locator('.tmt-ui-topbar')).toHaveCSS(
        'background-color',
        'rgba(0, 0, 0, 0)',
      );
      expect(await shellBar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe(
        'none',
      );
      await expect(shellBar.locator('.tmt-ui-shell-open')).toHaveCSS('background-color', /^rgb\(/u);
      await expect(shellBar.locator('.colab-crumb-group, .colab-path-project')).toHaveCount(0);
      await expect(shellBar.getByRole('button', { name: text.more, exact: true })).toHaveCount(0);
      await expect(rail.getByRole('button', { name: text.more, exact: true })).toBeVisible();
    };
    for (const width of [1440, 390])
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
        await page.goto(new URL(created.path, door.origin).href);
        await expect(page.frameLocator('iframe').first().locator('h1')).toHaveText('Bare bar page');
        await expectBare();
        const pillTitle = shellBar.locator('.tmt-ui-shell-pill-title');
        await expect(pillTitle).toHaveCount(0);
        // At rest the title's meta line names the #label, on a phone as on a desktop, as on a page
        // of blocks (#7305): the bar holds no second row.
        const subrow = page.locator('.page-bar-subrow');
        await expect(subrow).toHaveCount(0);
        await expect(page.locator('.page-mobile-title:visible .page-meta-labels')).toContainText(
          '#Launch',
        );
        if (process.env.COLAB_CAPTURE_DIR)
          await page.screenshot({ path: capturePath(`bare-bar-html-${width}-${colorScheme}.png`) });
        // A settled scroll, once the frame has grown to its content: a wheel's smooth scroll would
        // still be moving at the capture.
        await expect
          .poll(() =>
            page.evaluate(() => {
              window.scrollTo(0, 900);
              return window.scrollY;
            }),
          )
          .toBe(900);
        await expectBare();
        // Scrolled, the title joins the opaque pill as on a block page (lead, 12-02): the bar's own
        // title row, which has no backing, leaves, so nothing unbacked sits over the page.
        await expect(pillTitle).toHaveText('Bare bar page');
        await expect(shellBar.locator('.tmt-ui-topbar-title')).toBeHidden();
        // Scrolled, that row and the edge meter step away too (lead, 12-02): the pill's status dot
        // stands for them, and the chrome ends at the bar's own foot.
        await expect(subrow).toBeHidden();
        await expect(page.locator('.page-bar-edge')).toHaveCount(0);
        await expect
          .poll(() =>
            page.evaluate(() =>
              getComputedStyle(document.documentElement)
                .getPropertyValue('--colab-bar-subrow')
                .trim(),
            ),
          )
          .toBe('0px');
        if (process.env.COLAB_CAPTURE_DIR)
          await page.screenshot({
            path: capturePath(`bare-bar-html-scrolled-${width}-${colorScheme}.png`),
          });
      }
  });
});

test('the floating menu leaves the outline strip and the page in place', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'live-outline-owner');
    const cli = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const created = cli(['page', 'create', '--title', 'Live outline', '--no-open']);
    cli(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify(
        ['Overview', 'Details', 'Closeout'].map((title) => ({
          op: 'insert',
          id: crypto.randomUUID(),
          type: 'heading',
          text: title,
          props: { level: 2 },
        })),
      ),
    );
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(new URL(created.path, door.origin).href);
    await page.mouse.move(720, 450);
    const shell = page.locator('.tmt-ui-shell');
    const outline = page.getByRole('navigation', { name: 'Page outline' });
    const strip = outline.and(page.locator('[data-strip]'));
    // The menu floats (#7026): the outline is its strip from the start.
    await expect(shell).not.toHaveAttribute('data-nav-open');
    await expect(strip).toBeVisible();
    const stage = page.locator('.structured-page-stage');
    const before = await stage.boundingBox();
    // The bar's pill floats the whole menu, with Colab's own rows, over a page that stays put.
    const head = shell.getByRole('button', { name: /^tmt · / });
    await head.press('Enter');
    await expect(shell).toHaveAttribute('data-nav-open', '');
    const floated = shell.locator('nav.tmt-ui-rail');
    await expect(floated.locator('a.tmt-ui-rail-item[data-id="colab"]')).toHaveText('Work');
    await expect(floated.locator('a[data-id="all"]')).toHaveCount(0);
    await expect(
      floated.locator('.tmt-ui-module-menu-label', { hasText: 'Templates' }),
    ).toBeVisible();
    expect(await stage.boundingBox()).toEqual(before);
    await expect(strip).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(shell).not.toHaveAttribute('data-nav-open');
    await expect(head).toBeFocused();
    expect(await stage.boundingBox()).toEqual(before);
    await expect(outline).toBeVisible();
  });
});

test('Enter opens table column actions and renames the column after escaping a cell edit', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'table-menu-owner');
    const cli = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const created = cli(['page', 'create', '--title', 'Table menu', '--no-open']);
    const table = crypto.randomUUID();
    const row = crypto.randomUUID();
    cli(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify([
        {
          op: 'insert',
          id: table,
          type: 'table',
          props: { columns: [{ id: 'state', name: 'State' }] },
        },
        { op: 'table', id: table, action: 'add-row', row, cells: { state: 'Open' } },
      ]),
    );
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, door.origin).href);
    const block = page.locator(`[data-block-id="${table}"]`);
    await block.getByText('Open', { exact: true }).click();
    const editor = page.locator('[contenteditable="true"]');
    await editor.press(textEnd);
    await editor.pressSequentially(' now');
    await editor.press('Escape');
    await expect(block).toHaveAttribute('data-selected', '');
    await expect(block).toContainText('Open now');
    const actions = block.getByRole('button', { name: 'Column actions: State' });
    await actions.focus();
    await page.keyboard.press('Enter');
    const rename = page.getByRole('menuitem', { name: 'Rename', exact: true });
    await expect(rename).toBeFocused();
    await page.keyboard.press('Enter');
    const name = block.getByRole('textbox', { name: 'Column name' });
    await expect(name).toBeFocused();
    await page.keyboard.type('Status');
    await page.keyboard.press('Enter');
    await expect
      .poll(() => {
        const listed = cli(['block', 'ls', created.pageId]).blocks;
        return {
          title: listed.find((item: { id: string }) => item.id === table)?.props.columns[0].name,
          content: listed.find((item: { id: string }) => item.id === row)?.cells.state.s,
        };
      })
      .toEqual({ title: 'Status', content: 'Open now' });
  });
});

test('keyboard activation stays on selected mockup controls', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'mockup-keyboard-owner');
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli(['page', 'create', '--title', 'Preview controls', '--no-open']);
    const {
      blockIds: [id],
    } = cli([
      'block',
      'insert',
      created.pageId,
      '--type',
      'mockup',
      '--props',
      // Markup that reads a theme token, so its Light, Dark and Both are on (#7244).
      JSON.stringify({
        markup: '<p style="color:var(--tmt-ui-color-text)">Release sketch</p>',
        preset: '390',
      }),
    ]);
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, door.origin).href);
    const block = page.locator(`[data-block-id="${id}"]`);
    await selectBlockByFocus(block);
    // The toolbar always shows (#7244): its controls answer keys, and the block stays selected.
    const dark = block.getByRole('button', { name: 'Dark', exact: true });
    await dark.press('Space');
    await expect(dark).toHaveAttribute('aria-pressed', 'true');
    const wide = block.getByRole('button', { name: '1440', exact: true });
    await wide.press('Enter');
    await expect(wide).toHaveAttribute('aria-pressed', 'true');
    await expect(block).toHaveAttribute('data-selected', '');
  });
});

test('keyboard activation of a selected block mention opens its destination', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'mention-keyboard-owner');
    const cli = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const source = cli(['page', 'create', '--title', 'Mention source', '--no-open']);
    const destination = cli(['page', 'create', '--title', 'Mention destination', '--no-open']);
    const {
      blockIds: [target],
    } = cli([
      'block',
      'insert',
      destination.pageId,
      '--type',
      'paragraph',
      '--text',
      'Release notes',
    ]);
    const id = crypto.randomUUID();
    const label = 'Read release notes';
    cli(
      ['block', 'batch', source.pageId, '--file', '-'],
      JSON.stringify([
        { op: 'insert', id, type: 'paragraph', text: label },
        {
          op: 'text',
          id,
          format: {
            from: 0,
            to: label.length,
            mark: 'block',
            value: `${destination.pageId}/${target}`,
          },
        },
      ]),
    );
    const page = await browser.context.newPage();
    await page.goto(new URL(source.path, door.origin).href);
    const block = page.locator(`[data-block-id="${id}"]`);
    await selectBlockByFocus(block);
    const link = block.getByRole('link', { name: label });
    const sourceUrl = page.url();
    await link.press('Space');
    await expect(link).toBeFocused();
    await expect(page).toHaveURL(sourceUrl);
    await link.press('Enter');
    await expect(page.locator(`[data-block-id="${target}"]`)).toBeInViewport();
  });
});

const tokens = JSON.parse(
  fs.readFileSync(new URL('../../../../../design/tokens/tokens.json', import.meta.url), 'utf8'),
).browser;
const rgb = (hex: string) =>
  `rgb(${[1, 3, 5].map((at) => parseInt(hex.slice(at, at + 2), 16)).join(', ')})`;

test('an agent writes inline Markdown and spans with the CLI; the page and its export draw the marks from tokens (#7218)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'inline-marks-owner');
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli(['page', 'create', '--title', 'Release board', '--no-open']);
    const hues = ['grey', 'brown', 'orange', 'yellow', 'green', 'blue', 'purple', 'pink', 'red'];
    const insert = (type: string, text: string, ...extra: string[]) =>
      cli(['block', 'insert', created.pageId, '--type', type, '--text', text, ...extra])
        .blockIds[0];
    insert('heading', 'Ship **Friday**', '--props', '{"level":2}');
    const status = insert(
      'paragraph',
      'Ship **Friday**, _maybe_ ~~Thursday~~: see [the plan](https://example.com/plan), run `tmt colab serve`, [blocked]{.color-red .highlight-red} and [check]{.underline .highlight-yellow}. Kept: snake_case and 2 * 3.',
    );
    const colors = insert('paragraph', hues.map((hue) => `[${hue}]{.color-${hue}}`).join(' '));
    const highlights = insert(
      'paragraph',
      hues.map((hue) => `[${hue}]{.highlight-${hue}}`).join(' '),
    );
    const todo = insert('todo', '[Review]{.highlight-green} the **export**');
    const literal = insert('paragraph', 'Literal **stars** stay.', '--no-markdown');
    // The store holds the text without delimiters and the marks on it.
    const stored = cli(['block', 'get', created.pageId, status]).block.text;
    expect(stored.s).toBe(
      'Ship Friday, maybe Thursday: see the plan, run tmt colab serve, blocked and check. Kept: snake_case and 2 * 3.',
    );
    expect(cli(['block', 'get', created.pageId, literal]).block.text.s).toBe(
      'Literal **stars** stay.',
    );
    // A colour that is not a palette name is refused with the batch.
    expect(() =>
      cli([
        'block',
        'text',
        created.pageId,
        status,
        '--mark',
        'color',
        '--value',
        '#ff0000',
        '--from',
        '0',
        '--to',
        '4',
      ]),
    ).toThrow(/COLAB_INPUT_INVALID/);
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, door.origin).href);
    const block = page.locator(`[data-block-id="${status}"]`);
    await expect(block.locator('strong')).toHaveText('Friday');
    await expect(block.locator('em')).toHaveText('maybe');
    await expect(block.locator('s')).toHaveText('Thursday');
    await expect(block.getByRole('link', { name: 'the plan' })).toHaveAttribute(
      'href',
      'https://example.com/plan',
    );
    await expect(block.locator('code')).toHaveText('tmt colab serve');
    await expect(block.locator('u')).toHaveText('check');
    await expect(page.locator(`[data-block-id="${literal}"]`)).toHaveText(
      'Literal **stars** stay.',
    );
    await expect(page.locator(`[data-block-id="${colors}"] [data-color]`)).toHaveText(hues);
    await expect(page.locator(`[data-block-id="${highlights}"] mark`)).toHaveText(hues);
    await expect(page.locator(`[data-block-id="${todo}"] mark`)).toHaveText('Review');
    const blocked = block.locator('[data-color="red"]');
    // The export writes names, never values, and Colab draws them from the same tokens.
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'inline-marks-export-'));
    const exported = cli(['export', created.pageId, '--dir', out]);
    const html = fs.readFileSync(path.join(exported.directory as string, 'page.html'), 'utf8');
    expect(html).toContain(
      '<mark data-highlight="red"><span data-color="red">blocked</span></mark>',
    );
    expect(html).toContain('<s>Thursday</s>');
    expect(html).toContain('<u>check</u>');
    expect(html).not.toMatch(/style="[^"]*color/);
    const copy = createPage(world, 'Release board export', html);
    const exportPage = await browser.context.newPage();
    await exportPage.goto(new URL(copy.path, door.origin).href);
    const frame = exportPage.frameLocator('iframe');
    await expect(frame.locator('s')).toHaveText('Thursday');
    for (const width of [1440, 390])
      for (const colorScheme of ['light', 'dark'] as const) {
        for (const view of [page, exportPage]) {
          await view.setViewportSize({ width, height: 900 });
          await view.emulateMedia({ colorScheme });
        }
        await expect(blocked).toHaveCSS('color', rgb(tokens.color['mark-red'][colorScheme]));
        await expect(blocked.locator('xpath=ancestor::mark[1]')).toHaveCSS(
          'background-color',
          rgb(tokens.surface['highlight-red'][colorScheme]),
        );
        await expect(frame.locator('[data-color="red"]', { hasText: 'blocked' })).toHaveCSS(
          'color',
          rgb(tokens.color['mark-red'][colorScheme]),
        );
        await expect(frame.locator('mark[data-highlight="red"]', { hasText: 'blocked' })).toHaveCSS(
          'background-color',
          rgb(tokens.surface['highlight-red'][colorScheme]),
        );
        if (process.env.COLAB_CAPTURE_DIR) {
          await page.screenshot({
            path: capturePath(`inline-marks-page-${width}-${colorScheme}.png`),
            fullPage: true,
          });
          await exportPage.screenshot({
            path: capturePath(`inline-marks-export-${width}-${colorScheme}.png`),
            fullPage: true,
          });
        }
      }
  });
});

test('CLI quote and divider markers and an explicit Toggle draw in the page and its export (#7104)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'document-blocks-owner');
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const { pageId, path: pagePath } = cli([
      'page',
      'create',
      '--title',
      'Document blocks',
      '--no-open',
    ]);
    const insert = (kind: string, ...args: string[]) =>
      cli(['block', 'insert', pageId, '--type', kind, ...args]).blockIds[0] as string;
    const quote = insert('paragraph', '--text', '> **Quoted** text');
    const divider = insert('paragraph', '--text=---');
    const edited = insert('paragraph', '--text', 'Replace this');
    const literal = insert('paragraph', '--text', '> Literal', '--no-markdown');
    const toggle = insert(
      'card',
      '--props',
      '{"title":"Additional context","collapsible":true,"collapsed":true}',
    );
    const child = insert('paragraph', '--parent', toggle, '--text', 'Nested detail');
    const page = await owner.context.newPage();
    await page.goto(new URL(pagePath, door.origin).href);
    const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
    await expect(block(quote).locator('blockquote strong')).toHaveText('Quoted');
    await expect(block(divider).getByRole('separator')).toHaveCount(1);
    await expect(block(literal)).toHaveText('> Literal');
    await expect(block(edited)).toHaveText('Replace this');
    cli(['block', 'text', pageId, edited, '--find', 'Replace this', '--replace=---']);
    await expect(block(edited).getByRole('separator')).toHaveCount(1);
    await page.reload();
    await expect(block(edited).getByRole('separator')).toHaveCount(1);
    const summary = block(toggle).locator('summary');
    await expect(summary).toHaveText('Additional context');
    await expect(block(child)).toBeHidden();
    await summary.focus();
    await summary.press('Enter');
    await expect(block(child)).toBeVisible();

    const output = fs.mkdtempSync(path.join(world.root, 'document-blocks-export-'));
    const exported = cli(['export', pageId, '--dir', output]);
    const html = fs.readFileSync(path.join(exported.directory as string, 'page.html'), 'utf8');
    expect(html).toContain('<blockquote><strong>Quoted</strong> text</blockquote>');
    expect(html.match(/<hr>/g)).toHaveLength(2);
    expect(html).toContain(
      '<details class="tmt-ui-disclosure"><summary>Additional context</summary>',
    );
    const copy = createPage(world, 'Document blocks export', html);
    const exportPage = await owner.context.newPage();
    await exportPage.goto(new URL(copy.path, door.origin).href);
    const frame = exportPage.frameLocator('iframe');
    await expect(frame.locator('blockquote')).toHaveText('Quoted text');
    await expect(frame.locator('hr')).toHaveCount(2);
    await expect(frame.locator('details summary')).toHaveText('Additional context');

    for (const width of [1440, 390]) {
      for (const theme of ['light', 'dark'] as const) {
        for (const view of [page, exportPage]) {
          await view.setViewportSize({ width, height: 900 });
          await view.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        }
        // Wait for the requested palette to reach the iframe before capturing it.
        const ink = rgb(tokens.color.text[theme]);
        await expect(block(quote).locator('blockquote')).toHaveCSS('color', ink);
        await expect(frame.locator('blockquote')).toHaveCSS('color', ink);
        await expect(frame.locator('body')).toHaveCSS(
          'background-color',
          rgb(tokens.surface.paper[theme]),
        );
        if (process.env.COLAB_CAPTURE_DIR) {
          await page.screenshot({ path: capturePath(`7104-native-${width}-${theme}.png`) });
          await exportPage.screenshot({ path: capturePath(`7104-export-${width}-${theme}.png`) });
        }
      }
    }
  });
});

test('keyboard activation of a selected to-do preserves checkbox behavior', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'todo-keyboard-owner');
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli(['page', 'create', '--title', 'Keyboard checklist', '--no-open']);
    const {
      blockIds: [id],
    } = cli(['block', 'insert', created.pageId, '--type', 'todo', '--text', 'Tag the release']);
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, door.origin).href);
    const block = page.locator(`[data-block-id="${id}"]`);
    await selectBlockByFocus(block);
    const checkbox = block.getByRole('checkbox', { name: 'Tag the release' });
    await checkbox.press('Space');
    await expect(checkbox).toBeChecked();
    await checkbox.press('Enter');
    await expect(checkbox).toBeFocused();
    await expect(checkbox).toBeChecked();
    await expect(block.locator('[contenteditable="true"]')).toHaveCount(0);
    await checkbox.press('Space');
    await expect(checkbox).not.toBeChecked();
  });
});

pageTest(
  'keyboard entry and line breaks still work in a selected code block',
  async ({ runPage }) => {
    await runPage(async (world, sharedDoor) => {
      const door = sharedDoor ?? (await startDoor(world, await freePort()));
      const browser = await pairBrowser(world, 'code-keyboard-owner');
      const cli = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const created = cli(['page', 'create', '--title', 'Keyboard code', '--no-open']);
      const {
        blockIds: [id],
      } = cli(['block', 'insert', created.pageId, '--type', 'code', '--text', 'one']);
      const page = await browser.context.newPage();
      await page.goto(new URL(created.path, door.origin).href);
      const block = page.locator(`[data-block-id="${id}"]`);
      await selectBlockByFocus(block);
      await page.keyboard.press('Enter');
      const editor = block.locator('[contenteditable="true"]');
      await expect(editor).toBeFocused();
      await editor.press(textEnd);
      await editor.press('Enter');
      await page.keyboard.type('two words');
      await editor.press('Escape');
      await expect
        .poll(() => cli(['block', 'get', created.pageId, id]).block.text?.s)
        .toBe('one\ntwo words');
    });
  },
);

test('open --block scrolls the loopback door to the exact heading and to-do', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'block-link-reader');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId } = JSON.parse(
      run(world, colab, ['page', 'create', '--title', 'Block links', '--no-open', '--json']),
    ) as { pageId: string };
    const insert = (kind: string, label: string) =>
      (
        JSON.parse(
          run(world, colab, ['block', 'insert', pageId, '--type', kind, '--text', label, '--json']),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
    const spacer = 'This paragraph keeps the next block below the fold. '.repeat(100);
    insert('paragraph', spacer);
    const heading = insert('heading', 'Release');
    insert('paragraph', spacer);
    const todo = insert('todo', 'Ship the release');
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 390, height: 850 });
    const target = (id: string) => page.locator(`[data-block-id="${id}"]`);
    const plain = JSON.parse(run(world, colab, ['open', pageId, '--json'])) as { link: string };
    await page.goto(plain.link);
    await expect(target(heading)).toBeAttached();
    await expect(target(todo)).toBeAttached();
    await expect(target(heading)).not.toBeInViewport();
    await expect(target(todo)).not.toBeInViewport();
    for (const [block, other] of [
      [heading, todo],
      [todo, heading],
    ] as const) {
      const { link, opened } = JSON.parse(
        run(world, colab, ['open', pageId, '--block', block, '--json']),
      ) as { link: string; opened: boolean };
      expect(opened).toBe(false);
      expect(new URL(link).origin).toBe(new URL(door.address).origin);
      await page.goto(link);
      await expect(target(block)).toBeInViewport();
      await expect(target(other)).not.toBeInViewport();
    }
  });
});

// Only the built app leaves Mermaid's other diagrams, layouts and KaTeX out and groups the five
// kinds into one chunk (#6746): the component specs run Mermaid whole, so this case reads the app
// the binary serves.
test('the served app draws the five kinds from its slimmed Mermaid and refuses the rest', async () => {
  await withWorld(async (world) => {
    await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'diagram-reader');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId } = JSON.parse(
      run(world, colab, ['page', 'create', '--title', 'Diagrams', '--no-open', '--json']),
    ) as { pageId: string };
    const insert = (title: string, source: string) =>
      (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            pageId,
            '--type',
            'diagram',
            '--props',
            JSON.stringify({ title }),
            '--text',
            source,
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
    const across = insert('Across', 'flowchart LR\n  A[Build] --> B{Green?}\n  B -->|yes| C[Ship]');
    const down = insert('Down', 'graph TD\n  A[Plan] --> B[Review]');
    const sequence = insert('Sequence', 'sequenceDiagram\n  Agent->>Colab: write');
    const state = insert(
      'State',
      [
        'stateDiagram-v2',
        '  [*] --> 收起',
        '  收起 --> 面板打開: 點 Chat/留言',
        '  面板打開 --> 面板打開: 點另一顆或切分頁',
        '  面板打開 --> 收起: 再點同一顆 / Esc / ✕',
        '  收起 --> 留言新串: 選一段文字按 留言',
        '  留言新串 --> 面板打開: 送出或取消',
        '  收起 --> 已送出整理請求: 點 整理待辦',
        '  已送出整理請求 --> 面板打開: 自動切到 Chat 看回覆',
      ].join('\n'),
    );
    const gantt = insert('Gantt', 'gantt\n  dateFormat YYYY-MM-DD\n  Design :a1, 2026-12-01, 3d');
    const classes = insert('Classes', 'classDiagram\n  Animal <|-- Duck');
    expect(() => insert('Pie', 'pie\n  "A": 1')).toThrow(/"code":"diagram-kind"/);
    const math = insert('Math', 'flowchart LR\n  A["$$x^2$$"] --> B[Done]');
    const page = await browser.context.newPage();
    const { link } = JSON.parse(run(world, colab, ['open', pageId, '--json'])) as { link: string };
    const styleViolations: string[] = [];
    page.on('console', (message) => {
      if (/Content Security Policy/i.test(message.text()) && /style-src/.test(message.text()))
        styleViolations.push(message.text());
    });
    await page.addInitScript(() => {
      const fonts: Record<string, string> = {};
      Object.assign(window, { diagramMeasurementFonts: fonts });
      const prototype = SVGGraphicsElement.prototype;
      const measure = prototype.getBBox;
      prototype.getBBox = function (options) {
        const drawing = this.closest('svg[id^="diagram-"]');
        if (drawing && drawing.parentElement?.id === `d${drawing.id}`)
          fonts[drawing.id] = getComputedStyle(drawing).fontSize;
        return measure.call(this, options);
      };
    });
    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.goto(link);
    const drawing = (id: string) =>
      page.locator(`[data-block-id="${id}"] .structured-diagram-drawing svg`);
    await expect(drawing(across)).toContainText('Ship', { timeout: 30_000 });
    await expect(drawing(down)).toContainText('Review');
    // The four other kinds draw from the one lazy diagram chunk the build keeps.
    await expect(drawing(sequence)).toContainText('Colab', { timeout: 30_000 });
    await expect(drawing(state)).toContainText('自動切到 Chat 看回覆');
    await expect(drawing(gantt)).toContainText('Design');
    await expect(drawing(classes)).toContainText('Duck');
    // The math label stays literal SVG text in the served bundle without KaTeX.
    await expect(drawing(math)).toContainText('$$x^2$$');

    for (const theme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.reload();
      for (const [kind, id, selector] of [
        ['flow', across, 'path.flowchart-link'],
        ['state', state, 'path.transition'],
        ['sequence', sequence, '.messageLine0'],
        ['gantt', gantt, 'rect.task'],
        ['class', classes, 'path.relation'],
      ] as const) {
        const mark = drawing(id).locator(selector).first();
        await expect(mark).toBeAttached({ timeout: 30_000 });
        const paint = await mark.evaluate((node) => {
          const { fill, stroke } = getComputedStyle(node);
          return { fill, stroke };
        });
        const styles = await drawing(id).evaluate((node) => ({
          stylesheet: node.querySelector('style')?.textContent?.length ?? 0,
          measurementFont: (
            window as typeof window & { diagramMeasurementFonts: Record<string, string> }
          ).diagramMeasurementFonts[node.id],
          id: node.id,
        }));
        expect.soft(styles.measurementFont, `${kind} ${theme} measurement font`).toBe('16px');
        if (process.env.COLAB_CAPTURE_DIR) {
          console.log('MERMAID_PAINT', JSON.stringify({ kind, theme, styles, paint }));
          await drawing(id).screenshot({
            path: capturePath(`mermaid-${kind}-1440-${theme}.png`),
            animations: 'disabled',
          });
        }
        expect.soft(paint.stroke, `${kind} ${theme} stroke`).not.toBe('none');
        if (kind === 'gantt')
          expect.soft(paint.fill, `Gantt ${theme} task`).not.toBe('rgb(0, 0, 0)');
        else if (kind !== 'sequence') expect.soft(paint.fill, `${kind} ${theme} edge`).toBe('none');
      }
      const flowNode = drawing(across).locator('g.node').filter({ hasText: 'Build' });
      const padding = await flowNode.evaluate((node) => {
        const label = node.querySelector('text')!.getBoundingClientRect();
        const shape = node.querySelector('rect.label-container')!.getBoundingClientRect();
        return Math.min(
          label.left - shape.left,
          label.top - shape.top,
          shape.right - label.right,
          shape.bottom - label.bottom,
        );
      });
      expect.soft(padding, `flow ${theme} label inside its shape`).toBeGreaterThan(0);
      const actor = drawing(sequence).locator('text.actor').first();
      const alignment = await actor.evaluate((node) => {
        const label = node.getBoundingClientRect();
        const actor = node.parentElement!.querySelector('rect.actor')!.getBoundingClientRect();
        return {
          anchor: getComputedStyle(node).textAnchor,
          xOffset: Math.abs(label.left + label.width / 2 - (actor.left + actor.width / 2)),
        };
      });
      expect.soft(alignment.anchor, `sequence ${theme} actor alignment`).toBe('middle');
      expect.soft(alignment.xOffset, `sequence ${theme} actor centering`).toBeLessThan(1);
    }
    if (process.env.COLAB_CAPTURE_DIR)
      console.log('MERMAID_STYLE_CSP', JSON.stringify(styleViolations.slice(0, 5)));
  });
});

test('a diagram report shows the recipient and waits for a trusted Send (#7025)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const creator = await world.startAgent('diagram-creator');
    const other = await world.startAgent('diagram-other');
    const browser = await pairBrowser(world, 'diagram-report-owner', { talk: true });
    const cli = (args: string[], pane?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], '', pane));

    for (const authored of [true, false]) {
      const created = cli(
        [
          'page',
          'create',
          '--title',
          authored ? 'Creator report' : 'Unassigned report',
          '--no-open',
        ],
        authored ? creator.pane : undefined,
      );
      const {
        blockIds: [id],
      } = cli([
        'block',
        'insert',
        created.pageId,
        '--type',
        'diagram',
        '--text',
        'flowchart LR\n  A[',
      ]);
      const page = await browser.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.emulateMedia({ colorScheme: 'light' });
      await page.goto(new URL(created.path, `${door.address}/`).href);
      const block = page.locator(`[data-block-id="${id}"]`);
      const tell = block.getByRole('button', {
        name: authored ? 'Tell diagram-creator' : 'Tell an agent',
        exact: true,
      });
      await expect(tell).toBeVisible({ timeout: 30_000 });
      const problem = block.getByRole('alert');
      await expect(problem).toContainText('Line 2: the diagram ends before this is closed.');
      await expect(problem.locator('.structured-diagram-message').first()).toContainText('^');
      await expect(tell).toHaveAttribute('data-variant', 'secondary');
      await expect(tell).toHaveAttribute('data-presentation', 'compact');
      const leftDelta = await tell.evaluate((button) => {
        const heading = button.closest('[role="alert"]')!.querySelector('strong')!;
        return Math.abs(button.getBoundingClientRect().left - heading.getBoundingClientRect().left);
      });
      expect(leftDelta).toBeLessThanOrEqual(1);
      if (authored && process.env.COLAB_CAPTURE_DIR) {
        for (const theme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
          await page.reload();
          await expect(problem).toContainText('Line 2: the diagram ends before this is closed.');
          await block.screenshot({ path: capturePath(`diagram-report-1440-${theme}.png`) });
        }
      }
      const window = page.getByRole('dialog', { name: 'Annotate selection' });
      await tell.dispatchEvent('click');
      await expect(window).toHaveCount(0);
      expect(creator.received()).toHaveLength(authored ? 0 : 1);
      expect(other.received()).toHaveLength(0);

      await tell.click();
      await expect(window).toBeVisible();
      const input = window.getByRole('combobox', { name: 'Message' });
      await expect(input).toContainText('This diagram could not be drawn');
      // A new thread's window is m3's card: its primary is Comment, with or without a recipient
      // (#7089); the recipient line says who is asked.
      const send = window.getByRole('button', { name: 'Comment', exact: true });
      if (authored) {
        await expect(input).toContainText('@diagram-creator');
        await expect(send).toBeEnabled();
      } else {
        await expect(send).toBeDisabled();
        await expect(input).not.toContainText('@diagram-creator');
        await page
          .getByRole('option', { name: /diagram-other/ })
          .first()
          .click();
        await expect(input).toContainText('@diagram-other');
        await expect(send).toBeEnabled();
      }
      expect(creator.received()).toHaveLength(authored ? 0 : 1);
      expect(other.received()).toHaveLength(0);
      await send.click();
      const recipient = authored ? creator : other;
      await until(() => recipient.received().length === 1, 'the report reached the chosen agent');
      expect(recipient.received()[0]).toMatchObject({
        identityId: recipient.id,
        message: expect.stringContaining('This diagram could not be drawn'),
      });
      await page.close();
    }
    expect(creator.received()).toHaveLength(1);
    expect(other.received()).toHaveLength(1);
  });
});

test('a replacement owner pairing offers the old device’s kept typing without sending it', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const original = await pairBrowser(world, 'draft-original');
    const oldId = pairedMachine(world, original.name).clientId;
    const colab = world.binaries.colab;
    world.linkExtensions();
    const create = JSON.parse(
      run(world, colab, ['page', 'create', '--title', 'Re-pair draft', '--no-open', '--json']),
    ) as { pageId: string; path: string };
    run(world, colab, ['share', 'mode', create.pageId, 'link', '--yes', '--json']);
    const { readerPath } = JSON.parse(
      run(world, colab, ['share', 'link', 'add', create.pageId, '--yes', '--json']),
    ) as { readerPath: string };
    const id = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          create.pageId,
          '--type',
          'paragraph',
          '--text',
          'Before',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const savedText = () =>
      (
        JSON.parse(run(world, colab, ['block', 'get', create.pageId, id, '--json'])) as {
          block: { base: string };
        }
      ).block.base;
    const address = new URL(create.path, `${door.address}/`).href;
    const selector = `[data-block-id="${id}"]`;
    const page = await original.context.newPage();
    await page.goto(address);
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    await restartColab(world, door, async () => {
      await expect(page.locator('.page-attention[data-attention="reconnecting"]')).toBeVisible({
        timeout: 30_000,
      });
      await page.evaluate((id) => {
        window.addEventListener('colab:block-draft-durable', (event) => {
          if ((event as CustomEvent<{ id: string }>).detail.id === id)
            document.documentElement.dataset.testDraftKept = 'true';
        });
      }, id);
      const block = page.locator(selector);
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.insertText(' kept through pairing');
      await expect(page.locator('html')).toHaveAttribute('data-test-draft-kept', 'true');
      await page.close();
      revokeMachine(world, original.name);
    });
    const fresh = await pairBrowser(world, 'draft-replacement', { reuse: original });
    expect(pairedMachine(world, fresh.name).clientId).not.toBe(oldId);
    const reopened = await fresh.context.newPage();
    await reopened.goto(address);
    const notice = reopened.getByRole('status').filter({ hasText: text.blockEdit.restored });
    await expect(notice).toHaveCount(1, { timeout: 30_000 });
    await expect(reopened.locator(selector)).toHaveAttribute('aria-label', 'paragraph: Before');
    await expect(notice).toContainText('Before kept through pairing');
    expect(savedText()).toBe('Before');
    // The same profile holds the sealed draft. Opening the link reader must not offer it.
    const reader = await fresh.context.newPage();
    await reader.goto(new URL(readerPath, address).href);
    const rendered = reader.frameLocator('main iframe');
    await expect(rendered.getByText('Before', { exact: true })).toBeVisible({ timeout: 30_000 });
    await expect(rendered.getByText('Before kept through pairing', { exact: true })).toHaveCount(0);
    await expect(
      reader.getByRole('status').filter({ hasText: text.blockEdit.restored }),
    ).toHaveCount(0);
    await reader.close();
    await expect(notice).toHaveCount(1);
    const mutations = await notice.evaluateHandle((shown) => {
      const evidence = { withdrawn: false, offers: 1 };
      new MutationObserver((records) => {
        for (const record of records)
          for (const removed of record.removedNodes)
            if (removed === shown || removed.contains(shown)) evidence.withdrawn = true;
      }).observe(document.body, { childList: true, subtree: true });
      window.addEventListener('colab:block-drafts-offered', (event) => {
        if ((event as CustomEvent<{ count: number }>).detail.count > 0) evidence.offers++;
      });
      return evidence;
    });
    const keep = notice.getByRole('button', { name: text.blockEdit.keepRestored });
    const discard = notice.getByRole('button', { name: text.blockDelete.discard });
    for (let reconnect = 0; reconnect < 2; reconnect++) {
      await restartColab(world, door, async () => {
        await expect(
          reopened.locator('.page-attention[data-attention="reconnecting"]'),
        ).toBeVisible({ timeout: 30_000 });
        await expect(notice).toBeVisible();
        await expect(keep).toBeDisabled();
        await expect(discard).toBeDisabled();
      });
      await expect(reopened.locator('.page-connection .status-label')).toHaveText('Live', {
        timeout: 30_000,
      });
      await expect(keep).toBeEnabled();
      await expect(discard).toBeEnabled();
    }
    expect(await mutations.jsonValue()).toEqual({ withdrawn: false, offers: 1 });

    // A real epoch advance replaces the mounted binding while the same owner and draft persist.
    const epoch = () =>
      BigInt(JSON.parse(run(world, colab, ['show', create.pageId, '--json'])).page.epoch as string);
    const temporaryLink = JSON.parse(
      run(world, colab, ['share', 'link', 'add', create.pageId, '--yes', '--json']),
    ) as { linkId: string };
    const beforeEpoch = epoch();
    run(world, colab, [
      'share',
      'link',
      'remove',
      create.pageId,
      temporaryLink.linkId,
      '--yes',
      '--json',
    ]);
    expect(epoch()).toBe(beforeEpoch + 1n);
    const epochMarker = 'Published after the epoch advance';
    run(world, colab, [
      'block',
      'insert',
      create.pageId,
      '--type',
      'paragraph',
      '--text',
      epochMarker,
      '--json',
    ]);
    await expect(reopened.getByText(epochMarker, { exact: true })).toBeVisible({ timeout: 30_000 });
    await expect(reopened.locator('.page-connection .status-label')).toHaveText('Live');
    await expect(notice).toHaveCount(1);
    await expect(keep).toBeEnabled();
    await expect(discard).toBeEnabled();
    expect(await mutations.jsonValue()).toEqual({ withdrawn: false, offers: 1 });
    expect(savedText()).toBe('Before');
    await mutations.dispose();
    await notice.getByRole('button', { name: 'Keep and continue' }).click();
    await expect.poll(savedText, { timeout: 30_000 }).toBe('Before kept through pairing');
    await reopened.reload();
    await expect(reopened.locator(selector)).toHaveText('Before kept through pairing');
    await expect(notice).toHaveCount(0);
  });
});

// #6005: a structured page made and changed by the CLI draws in the browser from the fold, and the
// person's typing goes out as a block batch that merges with an agent's edit of the same block.
test('a structured page draws CLI blocks and keeps typing and an agent edit of the same block', async () => {
  test.setTimeout(360_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-author');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Structured',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const insert = (type: string, text: string) =>
      (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            created.pageId,
            '--type',
            type,
            '--text',
            text,
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
    insert('heading', 'Plan');
    const paragraph = insert('paragraph', 'Ship the stack.');
    const textNow = () =>
      (
        JSON.parse(run(world, colab, ['block', 'get', created.pageId, paragraph, '--json'])) as {
          block: { base: string };
        }
      ).block.base;

    let page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    await expect(page.getByRole('heading', { name: 'Plan', exact: true })).toBeVisible();
    let block = page.locator(`[data-block-id="${paragraph}"]`);
    await expect(block).toHaveText('Ship the stack.');
    // At rest no block holds an editor.
    await expect(page.locator('[contenteditable="true"]')).toHaveCount(0);

    await block.click();
    const editor = block.locator('[contenteditable="true"]');
    await editor.press(textEnd);
    await editor.pressSequentially(' Today.', { delay: 40 });
    // The person's typing reaches the page as a block batch.
    await expect.poll(textNow, { timeout: 30_000 }).toBe('Ship the stack. Today.');

    // An agent changes the start of the same block while the person types at its end.
    await editor.pressSequentially(' Then', { delay: 40 });
    run(world, colab, [
      'block',
      'text',
      created.pageId,
      paragraph,
      '--find',
      'Ship',
      '--replace',
      'Merge',
      '--json',
    ]);
    await editor.pressSequentially(' rest.', { delay: 40 });
    const merged = 'Merge the stack. Today. Then rest.';
    await expect(editor).toHaveText(merged, { timeout: 30_000 });
    await expect.poll(textNow, { timeout: 30_000 }).toBe(merged);

    // #6741: a phone may background and discard the tab while typing is pending.
    const expected = `${merged} background`;
    const address = new URL(created.path, `${door.address}/`).href;
    await page.setViewportSize({ width: 390, height: 900 });
    const cdp = await browser.context.newCDPSession(page);
    await cdp.send('Emulation.setCPUThrottlingRate', { rate: 6 });
    const other = await browser.context.newPage();
    await page.bringToFront();
    await block.click();
    await block.locator('[contenteditable="true"]').press(textEnd);
    await page.evaluate((id) => {
      const state = window as Window & { inputSerial?: number; durableSerial?: number };
      state.inputSerial = 0;
      state.durableSerial = 0;
      document.addEventListener(
        'input',
        (event) => {
          if (event.isTrusted) state.inputSerial!++;
        },
        true,
      );
      window.addEventListener('colab:block-draft-durable', (event) => {
        if ((event as CustomEvent<{ id: string }>).detail.id === id)
          state.durableSerial = state.inputSerial;
      });
    }, paragraph);
    await page.keyboard.type(' background');
    await other.bringToFront();
    await expect
      .poll(
        () =>
          page.evaluate(() => {
            const state = window as Window & { inputSerial?: number; durableSerial?: number };
            return !!state.inputSerial && state.inputSerial === state.durableSerial;
          }),
        { timeout: 30_000 },
      )
      .toBe(true);
    await page.close();
    page = await browser.context.newPage();
    await page.setViewportSize({ width: 390, height: 900 });
    await page.goto(address);
    await other.close();
    block = page.locator(`[data-block-id="${paragraph}"]`);
    const notice = page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
    await expect
      .poll(
        async () => (await block.textContent())?.includes(expected) || (await notice.isVisible()),
        { timeout: 30_000 },
      )
      .toBe(true);
    if (await notice.isVisible())
      await notice.getByRole('button', { name: 'Keep and continue' }).click();
    await expect(block).toContainText(expected);
    await expect.poll(textNow, { timeout: 30_000 }).toBe(expected);

    // Create a same-document list history entry while the server is reachable.
    await backToPageList(page);
    const listAddress = page.url();
    await showAllPages(page);
    await page
      .locator(`[data-page-id="${created.pageId}"]`)
      .getByRole('link', { name: 'Structured', exact: true })
      .click();
    await expect(block).toContainText(expected);

    // Keep a draft while the serve is down; a concurrent CLI edit must survive its recovery.
    // The error view also probes the serve on its own and would bring the list back before a press
    // could (#7294). Refuse only that probe (its fetch alone asks for redirect: 'error'), so the
    // list can come back only through Try again and this case proves the button recovers.
    await page.evaluate(() => {
      const original = window.fetch;
      const held = Object.assign(window, { heldMountProbes: 0, originalFetch: original });
      window.fetch = (input, init) =>
        String(input instanceof Request ? input.url : input).endsWith('/api/session') &&
        init?.redirect === 'error'
          ? (held.heldMountProbes++, Promise.reject(new TypeError('mount probe held')))
          : original(input, init);
    });
    await block.click();
    await block.locator('[contenteditable="true"]').press(textEnd);
    await restartColab(world, door, async () => {
      await page.keyboard.type(' unsent');
      await expect(block).toContainText(`${expected} unsent`);
      await page.goBack();
      await expect(page).toHaveURL(listAddress);
      await expect(
        page.getByRole('alert').getByRole('heading', { name: 'Page unavailable', exact: true }),
      ).toBeVisible();
      run(world, colab, [
        'block',
        'text',
        created.pageId,
        paragraph,
        '--find',
        'Merge',
        '--replace',
        'Reviewed',
        '--json',
      ]);
    });
    await expect
      .poll(() =>
        page.evaluate(() => (window as unknown as { heldMountProbes: number }).heldMountProbes),
      )
      .toBeGreaterThan(0);
    await page.getByRole('button', { name: 'Try again', exact: true }).click();
    await expect(page.getByRole('tab', { name: /^All, \d+\+?$/ })).toBeVisible({ timeout: 30_000 });
    await page.evaluate(() => {
      window.fetch = (window as unknown as { originalFetch: typeof fetch }).originalFetch;
    });
    await showAllPages(page);
    await page.getByRole('link', { name: 'Structured', exact: true }).click();
    const restored = page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
    await expect(restored).toBeVisible({ timeout: 30_000 });
    expect(textNow()).toContain('Reviewed');
    expect(textNow()).not.toContain(' unsent');
    const captureDir = process.env.COLAB_6741_CAPTURE_DIR;
    if (captureDir) {
      fs.mkdirSync(captureDir, { recursive: true });
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const theme of ['light', 'dark']) {
          await page.evaluate((value) => {
            document.documentElement.dataset.theme = value;
          }, theme);
          await page.screenshot({ path: path.join(captureDir, `${width}-${theme}-restored.png`) });
        }
      }
    }
    await restored.getByRole('button', { name: 'Keep and continue' }).click();
    await expect
      .poll(textNow, { timeout: 30_000 })
      .toBe(`${expected.replace('Merge', 'Reviewed')} unsent`);
    await page.reload();
    await expect(
      page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' }),
    ).toHaveCount(0);
    await expect(block).toContainText(`${expected.replace('Merge', 'Reviewed')} unsent`);
  });
});

for (const departure of ['reload', 'navigate'] as const) {
  test(`#6741 block typing survives immediate ${departure}`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, `block-recovery-${departure}`);
      const colab = world.binaries.colab;
      const created = JSON.parse(
        run(world, colab, [
          'page',
          'create',
          '--title',
          'Recovery',
          '--structured',
          '--json',
          '--no-open',
        ]),
      ) as { pageId: string; path: string };
      const paragraph = (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            created.pageId,
            '--type',
            'paragraph',
            '--text',
            'Plan',
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
      const page = await browser.context.newPage();
      await page.goto(new URL(created.path, `${door.address}/`).href);
      const block = page.locator(`[data-block-id="${paragraph}"]`);
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.evaluate((id) => {
        const state = window as Window & { inputSerial?: number; durableSerial?: number };
        state.inputSerial = 0;
        state.durableSerial = 0;
        document.addEventListener(
          'input',
          (event) => {
            if (event.isTrusted) state.inputSerial!++;
          },
          true,
        );
        window.addEventListener('colab:block-draft-durable', (event) => {
          if ((event as CustomEvent<{ id: string }>).detail.id === id)
            state.durableSerial = state.inputSerial;
        });
      }, paragraph);
      let savedRecord: { key: string; value: unknown } | undefined;
      let guarded = false;
      page.on('dialog', async (dialog) => {
        expect(dialog.type()).toBe('beforeunload');
        guarded = true;
        await dialog.dismiss();
      });
      await page.keyboard.type(' publish Friday');
      if (departure === 'reload') {
        await expect
          .poll(
            () =>
              page.evaluate(() => {
                const state = window as Window & { inputSerial?: number; durableSerial?: number };
                return !!state.inputSerial && state.durableSerial === state.inputSerial;
              }),
            { timeout: 5_000 },
          )
          .toBe(true);
        const beforeReload = (
          JSON.parse(run(world, colab, ['block', 'get', created.pageId, paragraph, '--json'])) as {
            block: { base: string };
          }
        ).block.base;
        expect(beforeReload).toBe('Plan');
        // Capture the real sealed recovery record while the server still has the old text.
        savedRecord = await page.evaluate(async (pageId) => {
          const database = await new Promise<IDBDatabase>((resolve, reject) => {
            const request = indexedDB.open('tmt-colab', 1);
            request.onsuccess = () => resolve(request.result);
            request.onerror = () => reject(request.error);
          });
          try {
            const store = database.transaction('keys').objectStore('keys');
            const keys = await new Promise<IDBValidKey[]>((resolve, reject) => {
              const request = store.getAllKeys();
              request.onsuccess = () => resolve(request.result);
              request.onerror = () => reject(request.error);
            });
            const key = keys.find(
              (item) =>
                typeof item === 'string' &&
                /^(owner-)?block-drafts:/.test(item) &&
                item.endsWith(`:${pageId}`),
            );
            if (typeof key !== 'string') throw new Error('Missing sealed block draft');
            const value = await new Promise<unknown>((resolve, reject) => {
              const request = database.transaction('keys').objectStore('keys').get(key);
              request.onsuccess = () => resolve(request.result);
              request.onerror = () => reject(request.error);
            });
            return { key, value };
          } finally {
            database.close();
          }
        }, created.pageId);
        await page.reload();
        expect(guarded).toBe(false);
      } else {
        await backToPageList(page);
        await showAllPages(page);
        await page.getByRole('link', { name: 'Recovery', exact: true }).click();
      }
      const notice = page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
      await expect
        .poll(
          async () =>
            (await block.textContent())?.includes('Plan publish Friday') ||
            (await notice.isVisible()),
          { timeout: 30_000 },
        )
        .toBe(true);
      if (await notice.isVisible())
        await notice.getByRole('button', { name: 'Keep and continue' }).click();
      await expect(block).toContainText('Plan publish Friday');
      await expect
        .poll(
          () =>
            (
              JSON.parse(
                run(world, colab, ['block', 'get', created.pageId, paragraph, '--json']),
              ) as { block: { base: string } }
            ).block.base,
          { timeout: 30_000 },
        )
        .toBe('Plan publish Friday');
      if (savedRecord) {
        // Restore the actual encrypted record for a block deleted elsewhere, then fail its clear.
        run(world, colab, ['block', 'delete', created.pageId, paragraph, '--json']);
        await page.evaluate(async ({ key, value }) => {
          const database = await new Promise<IDBDatabase>((resolve, reject) => {
            const request = indexedDB.open('tmt-colab', 1);
            request.onsuccess = () => resolve(request.result);
            request.onerror = () => reject(request.error);
          });
          try {
            await new Promise<void>((resolve, reject) => {
              const transaction = database.transaction('keys', 'readwrite');
              transaction.objectStore('keys').put(value, key);
              transaction.oncomplete = () => resolve();
              transaction.onerror = () => reject(transaction.error);
              transaction.onabort = () => reject(transaction.error);
            });
          } finally {
            database.close();
          }
        }, savedRecord);
        await page.reload();
        const deleted = page
          .getByRole('status')
          .filter({ hasText: 'This block was deleted while you were editing it.' });
        await expect(deleted).toBeVisible();
        await page.evaluate((key) => {
          const original = IDBObjectStore.prototype.put;
          (window as Window & { restoreDraftPut?: () => void }).restoreDraftPut = () => {
            IDBObjectStore.prototype.put = original;
          };
          IDBObjectStore.prototype.put = function (value, recordKey) {
            if (recordKey === key) throw new Error('Simulated local storage failure');
            return original.call(this, value, recordKey);
          };
        }, savedRecord.key);
        await deleted.getByRole('button', { name: 'Discard', exact: true }).click();
        await expect(
          page.getByRole('status').filter({ hasText: 'Your last change was not applied.' }),
        ).toBeVisible();
        await expect(deleted).toBeVisible();
        await page.evaluate(() => {
          const restore = (window as Window & { restoreDraftPut?: () => void }).restoreDraftPut;
          if (!restore) throw new Error('Missing draft storage restore hook');
          restore();
        });
        await deleted.getByRole('button', { name: 'Discard', exact: true }).click();
        await expect(deleted).toHaveCount(0);
      }
    });
  });
}

// #6749: a phone join that lands while the split before it is still being saved. A reload offered
// the split's half ("First half "), and Keep put it back over the joined paragraph. Only the
// page's draft store is held, through its lock, as a slow phone's is.
test('a reload after a landed join offers no stale draft, and still offers one newer than the page', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-join');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Join with Backspace',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const first = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'First half Second half',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const texts = () =>
      (
        JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
          blocks: { depth: number; text?: { s: string } }[];
        }
      ).blocks
        .filter((block) => block.depth === 0 && block.text)
        .map((block) => block.text!.s);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 390, height: 844 });
    const address = new URL(created.path, `${door.address}/`).href;
    await page.goto(address);
    const block = page.locator(`[data-block-id="${first}"]`);
    await expect(block).toHaveText('First half Second half', { timeout: 30_000 });
    const notice = page.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
    // Leaving with a draft on its way asks first; this person leaves.
    page.on('dialog', (dialog) => void dialog.accept());
    await page.evaluate(() => {
      const locks = navigator.locks;
      const request = locks.request.bind(locks);
      const gate = { hold: true, held: [] as (() => void)[], done: 0 };
      (window as Window & { draftGate?: typeof gate }).draftGate = gate;
      Object.defineProperty(locks, 'request', {
        value: (name: string, callback: LockGrantedCallback<unknown>) => {
          if (!name.startsWith('owner-block-drafts:') || !gate.hold) return request(name, callback);
          return new Promise<void>((resolve) => gate.held.push(resolve))
            .then(() => request(name, callback))
            .finally(() => gate.done++);
        },
      });
    });
    await block.click();
    const editor = block.locator('[contenteditable="true"]');
    await editor.press('Home');
    for (let i = 0; i < 'First half '.length; i++) await editor.press('ArrowRight');
    await editor.press('Enter');
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['First half ', 'Second half']);
    const gate = () =>
      page.evaluate(() => {
        const gate = (window as Window & { draftGate?: { held: unknown[]; done: number } })
          .draftGate!;
        return { held: gate.held.length, done: gate.done };
      });
    // The split's saves are queued behind the slow store.
    const split = (await gate()).held;
    expect(split).toBeGreaterThan(0);
    const second = page.locator('[contenteditable="true"]');
    await expect(second).toHaveText('Second half');
    await second.press('Backspace');
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['First half Second half']);
    // The split's saves finish now and the join's still wait: the store holds "First half ".
    await page.evaluate((count) => {
      const gate = (window as Window & { draftGate?: { held: (() => void)[] } }).draftGate!;
      for (const release of gate.held.splice(0, count)) release();
    }, split);
    await expect.poll(async () => (await gate()).done).toBe(split);
    // What the reload offers, once it has read the page's stored drafts.
    await page.addInitScript(() => {
      window.addEventListener('colab:block-drafts-offered', (event) => {
        (window as Window & { offered?: number }).offered = (
          event as CustomEvent<{ count: number }>
        ).detail.count;
      });
    });
    const offered = async () =>
      (
        await page.waitForFunction(
          () => {
            const count = (window as Window & { offered?: number }).offered;
            return count === undefined ? undefined : { count };
          },
          undefined,
          { timeout: 30_000 },
        )
      ).jsonValue();
    await page.reload();
    await expect(block).toHaveText('First half Second half', { timeout: 30_000 });
    expect(await offered()).toEqual({ count: 0 });
    await expect(notice).toHaveCount(0);
    expect(texts()).toEqual(['First half Second half']);

    // A draft newer than the page is still offered: typed while the serve is down, kept over a
    // reload there, and offered once the page is back. The edit starts after the page says it is
    // reconnecting, as a person would meet it (#6795); before, it opened only when the click beat
    // the page to the dropped connection.
    await page.evaluate(() => {
      window.addEventListener('colab:block-draft-durable', () => {
        (window as Window & { durable?: boolean }).durable = true;
      });
    });
    await restartColab(world, door, async () => {
      // At phone width the bar says it in the title's place.
      await expect(page.locator('.colab-topbar-phone-title')).toBeVisible({ timeout: 30_000 });
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(' later');
      await page.waitForFunction(() => (window as Window & { durable?: boolean }).durable);
      await page.reload();
    });
    await page.reload();
    await expect(notice).toBeVisible({ timeout: 30_000 });
    expect(await offered()).toEqual({ count: 1 });
    await notice.getByRole('button', { name: 'Keep and continue' }).click();
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['First half Second half later']);
  });
});

test('a page of blocks keeps typing while Colab is stopped, says so, and sends it once on reconnect (#6795)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-held');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Offline typing',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const insert = (text: string) =>
      (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            created.pageId,
            '--type',
            'paragraph',
            '--text',
            text,
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
    const kept = insert('First half Second half');
    const gone = insert('Other block');
    const texts = () =>
      (
        JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
          blocks: { depth: number; deleted?: boolean; text?: { s: string } }[];
        }
      ).blocks
        .filter((block) => block.depth === 0 && block.text && !block.deleted)
        .map((block) => block.text!.s);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const first = page.locator(`[data-block-id="${kept}"]`);
    const second = page.locator(`[data-block-id="${gone}"]`);
    await expect(first).toHaveText('First half Second half', { timeout: 30_000 });
    const status = page.locator('.page-attention[data-attention="reconnecting"]');
    const label = page.locator('.page-connection .status-label');
    await expect(label).toHaveText('Live', { timeout: 30_000 });
    await expect(status).toHaveCount(0);
    await page.evaluate(() => {
      window.addEventListener('colab:block-draft-durable', () => {
        const w = window as Window & { durable?: number };
        w.durable = (w.durable ?? 0) + 1;
      });
    });
    const durable = (count: number) =>
      page.waitForFunction(
        (count) => ((window as Window & { durable?: number }).durable ?? 0) >= count,
        count,
      );
    await restartColab(world, door, async () => {
      // The person is told, once to assistive technology, and keeps typing.
      await expect(status).toHaveText('◐Reconnecting… what you type is kept', { timeout: 30_000 });
      await expect(page.locator('.connection-announcement')).toHaveText(
        'Reconnecting… what you type is kept',
      );
      await first.click();
      await first.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(' later');
      await durable(1);
      await second.click();
      await second.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(' too');
      await durable(2);
      expect(texts()).toEqual(['First half Second half', 'Other block']);
      // Meanwhile the page changes elsewhere: a word of the first block, and the second is deleted.
      run(world, colab, [
        'block',
        'text',
        created.pageId,
        kept,
        '--find',
        'First',
        '--replace',
        'Primo',
      ]);
      run(world, colab, ['block', 'delete', created.pageId, gone]);
    });
    await expect(label).toHaveText('Live', { timeout: 60_000 });
    await expect(status).toHaveCount(0);
    // The first block's typing lands once, merged with the change made meanwhile.
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['Primo half Second half later']);
    // The second block's typing has no block to land in: the page offers it back in its place, as
    // for any block deleted while it was being edited, never dropping it.
    const offer = page
      .getByRole('status')
      .filter({ hasText: 'This block was deleted while you were editing it.' });
    await expect(offer).toBeVisible({ timeout: 30_000 });
    await expect(second).toContainText('Other block too');
    await offer.getByRole('button', { name: 'Keep as a new block' }).click();
    await expect
      .poll(texts, { timeout: 30_000 })
      .toEqual(['Primo half Second half later', 'Other block too']);
  });
});

test('typing kept while Colab is stopped survives the page being archived meanwhile, and lands once when it is restored (#6795, #6820)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-held-archived');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Archived meanwhile',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const id = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Before',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const texts = () =>
      (
        JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
          blocks: { depth: number; text?: { s: string } }[];
        }
      ).blocks
        .filter((block) => block.depth === 0 && block.text)
        .map((block) => block.text!.s);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${id}"]`);
    await expect(block).toHaveText('Before', { timeout: 30_000 });
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
      timeout: 30_000,
    });
    await page.evaluate(() => {
      window.addEventListener('colab:block-draft-durable', () => {
        (window as Window & { durable?: boolean }).durable = true;
      });
    });
    await restartColab(world, door, async () => {
      await expect(page.locator('.page-attention[data-attention="reconnecting"]')).toBeVisible({
        timeout: 30_000,
      });
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(' after');
      await page.waitForFunction(() => (window as Window & { durable?: boolean }).durable);
      run(world, colab, ['archive', created.pageId]);
    });
    // Back, but archived: the text cannot land, and the page says it is kept, not lost. The page
    // draws what it holds, not the text that has not landed (#6820).
    await expect(page.locator('.page-attention[data-attention="archived"]')).toBeVisible({
      timeout: 60_000,
    });
    await expect(
      page.getByText(`${text.archiveAnnouncement} ${text.archivedDraftsKept}`),
    ).toBeVisible({ timeout: 30_000 });
    await expect(block).toHaveText('Before');
    // Wherever the person has scrolled, the block line says where the text went.
    await expect(page.getByText(text.blockEdit.kept)).toBeVisible();
    expect(texts()).toEqual(['Before']);
    // Restored: the kept text lands once by itself, so nothing is left to choose. The page offers
    // what is still unlanded only after its own sends settle, so it never shows an offer and
    // withdraws it (#6820).
    await page.evaluate(() => {
      const w = window as Window & { offers?: number[] };
      w.offers = [];
      window.addEventListener('colab:block-drafts-offered', (event) =>
        w.offers!.push((event as CustomEvent<{ count: number }>).detail.count),
      );
    });
    run(world, colab, ['unarchive', created.pageId]);
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
      timeout: 60_000,
    });
    await page.waitForFunction(
      () => ((window as Window & { offers?: number[] }).offers ?? []).length > 0,
    );
    await expect.poll(texts, { timeout: 30_000 }).toEqual(['Before after']);
    await expect(page.getByRole('status').filter({ hasText: text.blockEdit.restored })).toHaveCount(
      0,
    );
    await expect(block).toHaveText('Before after');
    // The status region says what is true now.
    await expect(page.locator('.archive-announcement')).toHaveText(text.restoreAnnouncement);
  });
});

test('typing whose block is deleted while the page is archived is offered once it is restored, and stays until chosen (#6820)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-held-archived-gone');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Archived and deleted meanwhile',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const id = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Before',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const texts = () =>
      (
        JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
          blocks: { depth: number; text?: { s: string } }[];
        }
      ).blocks
        .filter((block) => block.depth === 0 && block.text)
        .map((block) => block.text!.s);
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${id}"]`);
    await expect(block).toHaveText('Before', { timeout: 30_000 });
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
      timeout: 30_000,
    });
    await page.evaluate(() => {
      window.addEventListener('colab:block-draft-durable', () => {
        (window as Window & { durable?: boolean }).durable = true;
      });
    });
    await restartColab(world, door, async () => {
      await expect(page.locator('.page-attention[data-attention="reconnecting"]')).toBeVisible({
        timeout: 30_000,
      });
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(' after');
      await page.waitForFunction(() => (window as Window & { durable?: boolean }).durable);
      run(world, colab, ['block', 'delete', created.pageId, id]);
      run(world, colab, ['archive', created.pageId]);
    });
    await expect(page.locator('.page-attention[data-attention="archived"]')).toBeVisible({
      timeout: 60_000,
    });
    expect(texts()).toEqual([]);
    await page.evaluate(() => {
      const w = window as Window & { offers?: number[] };
      w.offers = [];
      window.addEventListener('colab:block-drafts-offered', (event) =>
        w.offers!.push((event as CustomEvent<{ count: number }>).detail.count),
      );
    });
    run(world, colab, ['unarchive', created.pageId]);
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
      timeout: 60_000,
    });
    // The typing has no block to land in: once the page's own sends settle it is offered in its
    // place, and the offer stays through a later change to the page until the person chooses.
    const offer = page.getByRole('status').filter({ hasText: text.blockDelete.draft });
    await expect(offer).toBeVisible({ timeout: 30_000 });
    // As for any block deleted while it was being edited, the kept text draws in its place.
    await expect(block).toContainText('Before after');
    run(world, colab, [
      'block',
      'insert',
      created.pageId,
      '--type',
      'paragraph',
      '--text',
      'Later',
    ]);
    await expect(page.getByText('Later', { exact: true })).toBeVisible({ timeout: 30_000 });
    await expect(offer).toBeVisible();
    expect(texts()).toEqual(['Later']);
    await offer.getByRole('button', { name: text.blockDelete.keep }).click();
    await expect
      .poll(texts, { timeout: 30_000 })
      .toEqual(expect.arrayContaining(['Later', 'Before after']));
    expect(texts()).toHaveLength(2);
    await expect(offer).toHaveCount(0);
  });
});

test('#6741 warns before leaving while a draft write is pending', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'block-draft-guard');
    const colab = world.binaries.colab;
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Guard',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const paragraph = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Plan',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${paragraph}"]`);
    await block.click();
    await block.locator('[contenteditable="true"]').press(textEnd);
    await page.evaluate(() => {
      const locks = navigator.locks;
      const request = locks.request.bind(locks);
      let release!: () => void;
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      (window as Window & { releaseDraftWrite?: () => void }).releaseDraftWrite = release;
      Object.defineProperty(locks, 'request', {
        value: (name: string, callback: LockGrantedCallback<unknown>) =>
          name.startsWith('block-drafts:')
            ? held.then(() => request(name, callback))
            : request(name, callback),
      });
    });
    let warned = false;
    const navigations: string[] = [];
    page.on('framenavigated', (frame) => {
      if (frame === page.mainFrame()) navigations.push(frame.url());
    });
    page.on('dialog', async (dialog) => {
      expect(dialog.type()).toBe('beforeunload');
      warned = true;
      await dialog.dismiss();
    });
    await page.keyboard.type(' Friday');
    const diagnostic = async (stage: string) => {
      const dom = await page.evaluate((id) => {
        const block = document.querySelector(`[data-block-id="${id}"]`);
        const editor = block?.querySelector('[contenteditable="true"]');
        const active = document.activeElement;
        return {
          url: location.href,
          block: block?.textContent,
          editor: editor?.textContent,
          active: active?.outerHTML.slice(0, 300),
        };
      }, paragraph);
      const server = (
        JSON.parse(run(world, colab, ['block', 'get', created.pageId, paragraph, '--json'])) as {
          block: { base: string };
        }
      ).block.base;
      console.log(`#6741 case B ${stage} ${JSON.stringify({ dom, server, navigations })}`);
    };
    await diagnostic('before-dismissal');
    try {
      await page.reload({ timeout: 10_000 });
    } catch (error) {
      if (!warned) throw error;
    }
    expect(warned).toBe(true);
    await diagnostic('after-dismissal');
    await expect(block).toContainText('Plan Friday');
    await page.evaluate(() =>
      (window as Window & { releaseDraftWrite?: () => void }).releaseDraftWrite?.(),
    );
    await expect
      .poll(
        () =>
          (
            JSON.parse(
              run(world, colab, ['block', 'get', created.pageId, paragraph, '--json']),
            ) as { block: { base: string } }
          ).block.base,
        { timeout: 30_000 },
      )
      .toBe('Plan Friday');
  });
});

// #6449: the comment remains anchored after a real page reload. #6611: text selected in a block
// offers Annotate as on an HTML page. Comment on block can annotate a block without text.
pageTest('a comment on a structured block survives reopening', async ({ runPage }) => {
  await runPage(async (world, sharedDoor) => {
    const door = sharedDoor ?? (await startDoor(world, await freePort()));
    const browser = await pairBrowser(world, 'block-comment');
    world.linkExtensions();
    const colab = world.binaries.colab;
    const created = JSON.parse(
      run(
        world,
        colab,
        [
          'page',
          'create',
          '--title',
          'Review notes',
          '--html',
          '--reason',
          'Exercise the HTML source path',
          '--layout',
          'column',
          '--file',
          '-',
          '--json',
          '--no-open',
        ],
        '<p>Legacy review page.</p>',
      ),
    ) as { pageId: string; path: string };
    run(world, colab, ['page', 'convert', created.pageId, '--yes', '--json']);
    const paragraph = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Review this release before launch.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const duplicate = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'Review this release before launch.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const mockup = crypto.randomUUID();
    run(
      world,
      colab,
      ['block', 'batch', created.pageId, '--file', '-', '--json'],
      JSON.stringify([
        {
          op: 'insert',
          id: mockup,
          type: 'mockup',
          parent: 'root',
          after: duplicate,
          props: { markup: '<p>Mockup</p>' },
        },
      ]),
    );
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${paragraph}"]`);
    await expect(block).toContainText('Review this release before launch.');
    // A person selects with the pointer (#6636): a drag across words of a block at rest selects
    // that text, not the block, and offers Annotate quoting exactly the dragged words.
    const dragAcross = async (phrase: string) => {
      const words = await block.evaluate((node, phrase) => {
        const text = [...node.querySelectorAll('*')]
          .flatMap((element) => [...element.childNodes])
          .find(
            (child) => child.nodeType === Node.TEXT_NODE && child.textContent?.includes(phrase),
          )!;
        const range = document.createRange();
        const start = text.textContent!.indexOf(phrase);
        range.setStart(text, start);
        range.setEnd(text, start + phrase.length);
        const rects = range.getClientRects();
        const first = rects[0]!;
        const last = rects[rects.length - 1]!;
        return {
          x1: first.left + 1,
          y1: first.top + first.height / 2,
          x2: last.right - 1,
          y2: last.top + last.height / 2,
        };
      }, phrase);
      await page.mouse.move(words.x1, words.y1);
      await page.mouse.down();
      await page.mouse.move(words.x2, words.y2, { steps: 12 });
      await page.mouse.up();
    };
    await dragAcross('this release');
    await expect(block).not.toHaveAttribute('data-selected');
    await expect(page.locator('[contenteditable="true"]')).toHaveCount(0);
    await page.getByRole('button', { name: 'Annotate', exact: true }).click();
    const dragged = page.getByRole('dialog', { name: 'Annotate selection' });
    await expectNewWindow(dragged, 'Annotate the selection');
    expect(
      await page.evaluate(() =>
        [...(CSS.highlights.get('colab-annotating') ?? [])].map((range) => range.toString()),
      ),
    ).toEqual(['this release']);
    await page.keyboard.press('Escape');
    await expect(dragged).toHaveCount(0);
    // The control leaves with its window instead of staying where the selection was (#6636).
    await expect(page.getByRole('button', { name: 'Annotate', exact: true })).toHaveCount(0);
    // The keyboard path selects the same way.
    await block.getByText('Review this release before launch.').click();
    await page.keyboard.press(textEnd);
    for (const _ of 'launch.') await page.keyboard.press('Shift+ArrowLeft');
    await page.getByRole('button', { name: 'Annotate', exact: true }).click();
    const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
    // Titled and marked as an HTML page's selection: the quoted text stays marked while it is open.
    await expectNewWindow(annotation, 'Annotate the selection');
    expect(
      await page.evaluate(() => {
        const marked = [...(CSS.highlights.get('colab-annotating') ?? [])];
        return marked.map((range) => range.toString());
      }),
    ).toEqual(['launch.']);
    const message = 'Please check this block.';
    const composer = annotation.getByRole('combobox', { name: 'Message' });
    await composer.fill(message);
    await annotation
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    // Once the first comment is admitted, the composer hands off to the saved Discussion.
    const discussion = discussionThread(page);
    await expect(
      discussion.getByTestId('comment-entry').getByText(message, { exact: true }),
    ).toBeVisible();
    await expect(annotation).toHaveCount(0);
    await expect(commentsRegion(page).getByRole('combobox', { name: 'Message' })).toHaveText('');
    // Wait for the admitted thread before navigating away.
    await expect(block.getByRole('button', { name: 'Open comment 1' })).toBeAttached();
    await expect(
      page
        .locator(`[data-block-id="${duplicate}"]`)
        .getByRole('button', { name: 'Open comment 1' }),
    ).toHaveCount(0);
    await page.reload();
    await block.getByRole('button', { name: 'Open comment 1' }).click();
    await expect(
      page.getByTestId('comments-panel').getByTestId('comment-entry').getByText(message, {
        exact: true,
      }),
    ).toBeVisible();
    await commentsClose(page, 'discussion').click();
    await expect(page.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(0);
    // The same drag quotes the selected text at phone width.
    await page.setViewportSize({ width: 390, height: 844 });
    await dragAcross('release before');
    await page.getByRole('button', { name: 'Annotate', exact: true }).click();
    const narrow = page.getByRole('dialog', { name: 'Annotate selection' });
    await expectNewWindow(narrow, 'Annotate the selection');
    await expect(narrow.locator('.annotation-quote')).toHaveText('release before');
    await page.keyboard.press('Escape');
    await expect(narrow).toHaveCount(0);
    await page.setViewportSize({ width: 1280, height: 900 });
    const preview = page.locator(`[data-block-id="${mockup}"]`);
    await preview.hover();
    await preview.getByRole('button', { name: 'Comment on block', exact: true }).click();
    const mockupComment = page.getByRole('dialog', { name: 'Annotate selection' });
    await expectNewWindow(mockupComment, 'Annotate the block');
    await mockupComment.getByRole('combobox', { name: 'Message' }).fill('Review this mockup.');
    await mockupComment
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect(preview.getByRole('button', { name: 'Open comment 2' })).toBeAttached();
    await page.reload();
    // The preview keeps to the text column, so its marker sits at the column's edge, where the
    // comments card the reload restores covers it: close the card first, as for comment 1.
    await commentsClose(page, 'discussion').click();
    await preview.getByRole('button', { name: 'Open comment 2' }).click();
    await expect(page.getByText('Review this mockup.', { exact: true })).toBeVisible();
    const threads = JSON.parse(run(world, colab, ['threads', created.pageId, '--json']))
      .threads as {
      id: string;
      anchor: { block?: string; quote?: { exact: string } } | null;
    }[];
    expect(threads.map((thread) => thread.anchor?.block).sort()).toEqual(
      [paragraph, mockup].sort(),
    );
    // The selection's text is the quote; the editor kept its text.
    expect(threads.find((thread) => thread.anchor?.block === paragraph)?.anchor?.quote?.exact).toBe(
      'launch.',
    );
    await expect(block).toContainText('Review this release before launch.');
    const target = threads.find((thread) => thread.anchor?.block === mockup)!;
    run(world, colab, ['page', 'convert', created.pageId, '--revert', '--yes', '--json']);
    await page.reload();
    await expect(page.locator('iframe')).toBeVisible();
    // The reload restores Comments on the thread the address names (#t=), as it did above.
    await expect(commentsRegion(page)).toBeVisible();
    await expect(page.getByText('Review this mockup.', { exact: true })).toBeVisible();
    const after = JSON.parse(run(world, colab, ['threads', created.pageId, '--json'])) as {
      threads: { id: string; anchor: { block?: string } | null; resolved: boolean }[];
    };
    expect(after.threads.find((thread) => thread.id === target.id)?.anchor?.block).toBe(mockup);
    run(world, colab, ['threads', 'resolve', created.pageId, target.id, '--json']);
    const resolved = JSON.parse(run(world, colab, ['threads', created.pageId, '--json'])) as {
      threads: { id: string; resolved: boolean }[];
    };
    expect(resolved.threads.find((thread) => thread.id === target.id)?.resolved).toBe(true);
    run(world, colab, ['threads', 'reopen', created.pageId, target.id, '--json']);
    const reopened = JSON.parse(run(world, colab, ['threads', created.pageId, '--json'])) as {
      threads: { id: string; resolved: boolean }[];
    };
    expect(reopened.threads.find((thread) => thread.id === target.id)?.resolved).toBe(false);
  });
});

for (const width of [1440, 1280]) {
  test(`the Comment gutter accepts a real pointer crossing at ${width} beside the collapsed rail`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const cli = (args: string[], input?: string) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
      const created = cli([
        'page',
        'create',
        '--title',
        'Comment pointer crossing',
        '--structured',
        '--no-open',
      ]);
      const id = crypto.randomUUID();
      const sentence = 'Review the release checklist.';
      cli(
        ['block', 'batch', created.pageId, '--file', '-'],
        JSON.stringify([
          {
            op: 'insert',
            type: 'heading',
            id: crypto.randomUUID(),
            text: 'First heading',
            props: { level: 2 },
          },
          { op: 'insert', type: 'todo', id, text: sentence },
          {
            op: 'insert',
            type: 'todo',
            id: crypto.randomUUID(),
            text: 'Update the release notes.',
          },
        ]),
      );
      const owner = await pairBrowser(world, 'comment-pointer-owner');
      const page = await owner.context.newPage();
      // A ResizeObserver loop is reported to the window's error event, never thrown.
      await page.addInitScript(() => {
        const loops: string[] = [];
        (window as unknown as { resizeLoops: string[] }).resizeLoops = loops;
        addEventListener('error', (event) => {
          if (/ResizeObserver/.test(event.message)) loops.push(event.message);
        });
      });
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await page.goto(new URL(created.path, door.origin).href);
      await expect(page.locator('.tmt-ui-shell')).not.toHaveAttribute('data-nav-open');
      const block = page.locator(`[data-block-id="${id}"]`);
      const label = block.locator('.tmt-block-todo-text');
      await expect(label).toContainText(sentence);
      const origin = await label.evaluate((node, sentence) => {
        const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
        for (let run = walker.nextNode(); run; run = walker.nextNode()) {
          if (run.textContent?.trim() !== sentence) continue;
          const range = document.createRange();
          range.selectNodeContents(run);
          const first = range.getClientRects()[0]!;
          return { x: first.x + Math.min(10, first.width / 2), y: first.y + first.height / 2 };
        }
        throw new Error('To-do text has no rendered run');
      }, sentence);
      await page.mouse.move(origin.x, origin.y);
      const action = block.getByRole('button', { name: 'Comment on block', exact: true });
      const slot = block.locator('.structured-comment-action');
      await expect(slot).toHaveCSS('opacity', '1');
      await expect(action).toBeVisible();
      const target = (await action.boundingBox())!;
      const textEnd = await block.evaluate((node) => {
        const box = node.getBoundingClientRect();
        return box.right - parseFloat(getComputedStyle(node).paddingInlineEnd);
      });
      expect(target.x - textEnd, 'Comment starts 4 px after the text').toBeCloseTo(4, 0);
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({
          path: capturePath(`6952-todo-${width}.png`),
        });
      const destination = { x: target.x + target.width / 2, y: target.y + target.height / 2 };
      // Sample the last 55 px at pixel resolution so a narrow dead gap cannot be skipped.
      const approach = destination.x - 55;
      const approachY =
        origin.y +
        (destination.y - origin.y) * ((approach - origin.x) / (destination.x - origin.x));
      await page.mouse.move(approach, approachY, { steps: 20 });
      await page.mouse.move(destination.x, destination.y, { steps: 55 });
      await page.mouse.down();
      await page.mouse.up();
      await expectNewWindow(
        page.getByRole('dialog', { name: 'Annotate selection' }),
        'Annotate the block',
      );
      // Escape puts the draft window away and restores focus to the block.
      const composer = page.getByRole('dialog', { name: 'Annotate selection' });
      const message = composer.getByRole('combobox', { name: 'Message' });
      await message.fill('Gutter check');
      if (width === 1440) {
        await message.press('Escape');
        await expect(composer).toHaveCount(0);
        await expect(commentsRegion(page)).toBeVisible();
        await expect(block).toBeFocused();
        // Outside Selection mode the restored block owns its next Escape. Close the panel
        // explicitly before exercising the gutter again; the keyboard-only case checks the ladder.
        await commentsClose(page, 'discussion').click();
        await expect(commentsRegion(page)).toHaveCount(0);
        await page.mouse.move(origin.x, origin.y);
        await action.click();
        await expect(message).toHaveText('Gutter check');
      }
      // Publishing a marker keeps the text measure and moves the next action below the marker.
      await composer
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      const marker = block.getByRole('button', { name: 'Open comment 1' });
      await expect(marker).toBeAttached();
      await expect(composer).toHaveCount(0);
      await expect(discussionThread(page).getByTestId('comment-entry')).toContainText(
        'Gutter check',
      );
      // The saved thread has already taken over from the selection. Escape closes its panel.
      await page.keyboard.press('Escape');
      await expect(commentsRegion(page)).toHaveCount(0);
      await page.mouse.move(origin.x, origin.y);
      await expect(slot).toHaveCSS('opacity', '1');
      // The panel can leave the DOM before the lane finishes measuring the restored column.
      await expect.poll(async () => (await marker.boundingBox())?.x).toBeCloseTo(target.x, 0);
      const markerBox = (await marker.boundingBox())!;
      await expect
        .poll(async () => (await action.boundingBox())?.y)
        .toBeCloseTo(markerBox.y + markerBox.height, 0);
      expect((await action.boundingBox())!.x).toBeCloseTo(target.x, 0);
      const markedTextEnd = await block.evaluate((node) => {
        const box = node.getBoundingClientRect();
        return box.right - parseFloat(getComputedStyle(node).paddingInlineEnd);
      });
      expect(markedTextEnd).toBeCloseTo(textEnd, 0);
      if (width !== 1280) return;
      // No geometry feedback during width changes: the lane remains stable across animation frames.
      const plain = page.locator('.tmt-block').filter({ hasText: 'Update the release notes.' });
      await expect(plain).toBeAttached();
      const plainAction = plain.locator('.structured-comment-action');
      const laneOffset = (node: HTMLElement) => {
        const row = node.parentElement!;
        const contentEnd =
          row.getBoundingClientRect().right - parseFloat(getComputedStyle(row).paddingInlineEnd);
        return node.getBoundingClientRect().left - contentEnd;
      };
      for (const at of [901, 1024, 1280, 1440, 1600]) {
        await page.setViewportSize({ width: at, height: 900 });
        // Wait for the ResizeObserver-owned lane to apply the new measure, then check that it
        // stays there on successive animation frames.
        await expect.poll(() => plainAction.evaluate(laneOffset)).toBeCloseTo(4, 0);
        const frames: number[] = [];
        for (let frame = 0; frame < 4; frame++) {
          await page.evaluate(() => new Promise(requestAnimationFrame));
          frames.push(await plainAction.evaluate(laneOffset));
        }
        for (const offset of frames) expect(offset, `lane at ${at}px`).toBeCloseTo(4, 0);
      }
      expect(
        await page.evaluate(() => (window as unknown as { resizeLoops: string[] }).resizeLoops),
      ).toEqual([]);
    });
  });
}

test('whole-block comments open from the gutter and grip without selecting text', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'whole-block-comment');
    world.linkExtensions();
    const cli = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const created = cli([
      'page',
      'create',
      '--title',
      'Release review',
      '--structured',
      '--no-open',
    ]);
    const paragraph = crypto.randomUUID();
    const card = crypto.randomUUID();
    const table = crypto.randomUUID();
    const row = crypto.randomUUID();
    cli(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify([
        { op: 'insert', id: paragraph, type: 'paragraph', text: 'Review the release checklist.' },
        { op: 'insert', id: card, type: 'card', props: { title: 'Release details' } },
        {
          op: 'insert',
          id: table,
          parent: card,
          type: 'table',
          props: { columns: [{ id: 'status', name: 'Status' }] },
        },
        { op: 'table', id: table, action: 'add-row', row, cells: { status: 'Ready' } },
      ]),
    );
    const page = await browser.context.newPage();
    // The full-width image needs a clear gutter beside the desktop stage, which the
    // always-collapsed rail (#6997) leaves.
    await page.setViewportSize({ width: 1440, height: 960 });
    await page.goto(new URL(created.path, door.origin).href);
    await expect(page.getByText('Review the release checklist.')).toBeVisible();
    async function insertImage(alt: string, width: number, height: number) {
      const png = path.join(world.root, `${alt}.png`);
      const sketch = await page.evaluate(
        ({ width, height }) => {
          const canvas = document.createElement('canvas');
          canvas.width = width;
          canvas.height = height;
          const context = canvas.getContext('2d')!;
          context.fillStyle = '#eeefeb';
          context.fillRect(0, 0, width, height);
          return canvas.toDataURL('image/png').split(',')[1]!;
        },
        { width, height },
      );
      fs.writeFileSync(png, Buffer.from(sketch, 'base64'));
      const { attachment } = cli(['attachment', 'attach', created.pageId, png]);
      return cli([
        'block',
        'insert',
        created.pageId,
        '--type',
        'image',
        '--props',
        JSON.stringify({
          layout: 'single',
          images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt }],
        }),
      ]).blockIds[0] as string;
    }

    const image = await insertImage('Release sketch', 1200, 160);
    const preview = page.getByRole('img', { name: 'Release sketch' });
    await expect(preview).toBeVisible();
    // The image's frame fills the column; the image sits inside its inset (#7310).
    const framed = preview.locator('xpath=..');
    await expect.poll(async () => (await framed.boundingBox())?.width).toBeCloseTo(876, 0);

    const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
    const action = (id: string) =>
      block(id).getByRole('button', { name: 'Comment on block', exact: true });
    const handle = (id: string) =>
      block(id).getByRole('button', { name: 'Block actions', exact: true });
    const menu = page.getByRole('menu', { name: 'Block actions' });
    const comment = menu.getByRole('menuitem', { name: 'Comment', exact: true });
    const composer = page.getByRole('dialog', { name: 'Annotate selection' });
    const shot = async (name: string) => {
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(name), animations: 'disabled' });
    };
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await page.mouse.move(0, 0);
      await shot(`6917-resting-1440-${colorScheme}.png`);
      for (const [kind, id] of [
        ['paragraph', paragraph],
        ['table', table],
        ['image', image],
      ] as const) {
        const before = await block(id).boundingBox();
        await block(id).hover();
        const button = action(id);
        await expect(button).toBeInViewport();
        await expect(button.locator('xpath=../..')).toHaveCSS('opacity', '1');
        if (kind === 'paragraph') {
          const paragraphText = 'Review the release checklist.';
          await expect(button).toHaveAccessibleDescription(text.blockActions.commentHelp);
          await expect(block(id)).toHaveText(paragraphText);
          const quote = await block(id).evaluate((element) => {
            const range = document.createRange();
            range.selectNodeContents(element);
            return range.toString();
          });
          expect(quote).toBe(paragraphText);
        }
        const [body, control, column] = await Promise.all([
          block(id).boundingBox(),
          button.boundingBox(),
          page.locator('.tmt-block-doc[data-comment-lane]').boundingBox(),
        ]);
        expect(body?.width).toBe(before?.width);
        // Unlike a full-width paragraph, a table or image row may end before the shared lane.
        expect(control!.x).toBeCloseTo(column!.x + column!.width - 24, 0);
        await shot(`6917-${kind}-1440-${colorScheme}.png`);
        if (kind === 'paragraph' && colorScheme === 'light') {
          await button.hover();
          const tooltip = page.locator('.tmt-ui-icon-action-tooltip:popover-open');
          await expect(tooltip).toHaveText(text.blockActions.commentHelp);
          expect(
            await tooltip.evaluate((node) => node.closest('[data-block-id], [contenteditable]')),
          ).toBeNull();
        }
      }
    }
    // The full-width block takes the pointer beyond the document edge on its way to the button.
    await block(image).hover();
    const [imageBox, imageAction] = await Promise.all([
      block(image).boundingBox(),
      action(image).boundingBox(),
    ]);
    const crossingY = imageAction!.y + imageAction!.height / 2;
    const crossingX = imageAction!.x + imageAction!.width / 2;
    expect(crossingY).toBeGreaterThan(imageBox!.y);
    expect(crossingY).toBeLessThan(imageBox!.y + imageBox!.height);
    await page.mouse.move(imageBox!.x + imageBox!.width - 20, crossingY);
    await page.mouse.move(crossingX, crossingY, { steps: 42 });
    await page.mouse.down();
    await page.mouse.up();
    await expectNewWindow(composer, 'Annotate the block');
    // A new thread's window closes by its own label (#7026).
    await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
    await expect(composer).toHaveCount(0);
    async function send(body: string, id: string, ordinal: number) {
      await expectNewWindow(composer, 'Annotate the block');
      await composer.getByRole('combobox', { name: 'Message' }).fill(body);
      await composer
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      await expect(
        block(id).getByRole('button', { name: `Open comment ${ordinal}` }),
      ).toBeAttached();
      await page.keyboard.press('Escape');
      await expect(composer).toHaveCount(0);
    }

    await block(paragraph).hover();
    await handle(paragraph).click();
    await comment.click();
    await send('Paragraph review', paragraph, 1);

    await selectBlockByFocus(block(table));
    await page.keyboard.press('Shift+F10');
    await page.keyboard.press('Home');
    await expect(menu).toHaveAttribute('aria-activedescendant', 'block-action-comment');
    await page.keyboard.press('Enter');
    await send('Table review', table, 2);

    // The otherwise visually hidden desktop button is keyboard reachable and opens the same path.
    await page.mouse.move(0, 0);
    await selectBlockByFocus(block(image));
    await page.keyboard.press('Tab');
    await expect(action(image)).toBeFocused();
    await page.keyboard.press('Enter');
    await expectNewWindow(composer, 'Annotate the block');
    // A new thread's window closes by its own label (#7026).
    await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
    await expect(composer).toHaveCount(0);
    // Comments stays open once the window goes (#7026); a phone's sheet would lie over the page.
    await commentsClose(page, 'discussion').click();
    await expect(commentsRegion(page)).toHaveCount(0);

    await page.setViewportSize({ width: 390, height: 844 });
    await expect(action(image)).toHaveCount(0);
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await selectBlockByFocus(block(image));
      await handle(image).click();
      await expect(comment).toBeVisible();
      await shot(`6917-menu-390-${colorScheme}.png`);
      await comment.click();
      await expectNewWindow(composer, 'Annotate the block');
      await shot(`6917-composer-390-${colorScheme}.png`);
      if (colorScheme === 'dark') await send('Image review', image, 3);
      else {
        await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
        await expect(composer).toHaveCount(0);
        await commentsClose(page, 'discussion').click();
        await expect(commentsRegion(page)).toHaveCount(0);
      }
    }

    const threads = cli(['threads', created.pageId]).threads as {
      anchor: { block: string; quote?: { exact: string } };
    }[];
    expect(threads.map(({ anchor }) => [anchor.block, anchor.quote?.exact])).toEqual(
      expect.arrayContaining([
        [paragraph, 'Review the release checklist.'],
        [table, undefined],
        [image, undefined],
      ]),
    );
    expect(threads).toHaveLength(3);
    await page.reload();
    for (const [id, ordinal] of [
      [paragraph, 1],
      [table, 2],
      [image, 3],
    ] as const) {
      await expect(
        block(id).getByRole('button', { name: `Open comment ${ordinal}` }),
      ).toBeAttached();
    }

    await page.setViewportSize({ width: 1440, height: 960 });
    const smallImage = await insertImage('Status dot', 2, 2);
    const dot = block(smallImage).getByRole('img', { name: 'Status dot' });
    await expect(dot).toHaveCSS('width', '2px');
    await expect(dot).toHaveCSS('height', '2px');
    await dot.hover();
    const dotComment = action(smallImage);
    await expect(dotComment.locator('xpath=../..')).toHaveCSS('opacity', '1');
    await dotComment.click();
    await expectNewWindow(composer, 'Annotate the block');
    // A new thread's window closes by its own label (#7026).
    await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
    await expect(composer).toHaveCount(0);
  });
});

// #6611: an agent's edit never moves a person's typing out of the Chat composer, even with a
// block selected on the page before they moved there.
test('an agent edit keeps focus in Chat and never moves it into the page', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'chat-focus', { talk: true });
    world.linkExtensions();
    const colab = world.binaries.colab;
    const created = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Focus',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const id = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'First block.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${id}"]`);
    await block.getByText('First block.').click();
    await page.keyboard.press('Escape');
    await expect(block).toBeFocused();
    await openChat(page);
    const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
    await input.click();
    await page.keyboard.type('hello ');
    run(world, colab, [
      'block',
      'text',
      created.pageId,
      id,
      '--find',
      'First',
      '--replace',
      'Second',
      '--json',
    ]);
    await expect(block).toContainText('Second block.');
    await expect(input).toBeFocused();
    await page.keyboard.type('there');
    await expect.poll(() => input.innerText()).toBe('hello there');
    await expect(page.locator('[data-block-id]')).toHaveText(['Second block.']);
    // Focus the person left on the empty page is not taken by the selected block either: a key
    // after the agent's next edit changes nothing on the page.
    await page
      .locator('.tmt-side-panel[aria-label="Page panel"]')
      .getByRole('button', { name: 'Close (Esc)', exact: true })
      .click();
    await block.getByText('Second block.').click();
    await page.keyboard.press('Escape');
    await expect(block).toBeFocused();
    const empty = (await page.locator('.structured-page-stage').boundingBox())!;
    await page.mouse.click(empty.x + empty.width / 2, empty.y + empty.height + 120);
    await expect(block).not.toBeFocused();
    run(world, colab, [
      'block',
      'text',
      created.pageId,
      id,
      '--find',
      'Second',
      '--replace',
      'Third',
      '--json',
    ]);
    await expect(block).toContainText('Third block.');
    await expect(block).not.toBeFocused();
    await page.keyboard.press('Backspace');
    await page.keyboard.type('x');
    await expect(page.locator('[data-block-id]')).toHaveText(['Third block.']);
  });
});

// #6005's done condition: a person writes and rearranges a page in the browser, and edits its
// table, while an agent edits the same page through the CLI; both land, and the page the CLI reads
// back is the page the browser draws.
test('a person writes, rearranges and edits a table while an agent edits the same page', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-together');
    const colab = world.binaries.colab;
    world.linkExtensions();
    // Block and row IDs are UUIDs, as the serve requires.
    const id = Object.fromEntries(
      ['plan', 'first', 'second', 'work', 'w1', 'w2', 'w3', 'note'].map((key) => [
        key,
        crypto.randomUUID(),
      ]),
    ) as Record<'plan' | 'first' | 'second' | 'work' | 'w1' | 'w2' | 'w3' | 'note', string>;
    const { pageId, path } = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Together',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const batch = (ops: unknown[]) =>
      run(world, colab, ['block', 'batch', pageId, '--file', '-', '--json'], JSON.stringify(ops));
    batch([
      {
        op: 'insert',
        id: id.plan,
        type: 'heading',
        parent: 'root',
        text: 'Plan',
        props: { level: 2 },
      },
      {
        op: 'insert',
        id: id.first,
        type: 'paragraph',
        parent: 'root',
        after: id.plan,
        text: 'First step.',
      },
      {
        op: 'insert',
        id: id.second,
        type: 'paragraph',
        parent: 'root',
        after: id.first,
        text: 'Second step.',
      },
      {
        op: 'insert',
        id: id.work,
        type: 'table',
        parent: 'root',
        after: id.second,
        props: {
          label: 'Work',
          columns: [
            { id: 'task', name: 'Task' },
            { id: 'state', name: 'State' },
          ],
        },
      },
      { op: 'table', id: id.work, action: 'add-row', row: id.w1, cells: { task: 'Model' } },
      { op: 'table', id: id.work, action: 'add-row', row: id.w2, cells: { task: 'Menus' } },
    ]);
    type Listed = {
      id: string;
      type: string;
      depth: number;
      text?: { s: string };
      cells?: Record<string, { s: string }>;
      props?: { columns?: { id: string; name: string }[] };
    };
    const listed = () =>
      (JSON.parse(run(world, colab, ['block', 'ls', pageId, '--json'])) as { blocks: Listed[] })
        .blocks;
    const texts = () =>
      listed()
        .filter((block) => block.depth === 0 && block.text)
        .map((block) => block.text!.s);
    const table = () => {
      const blocks = listed();
      return {
        columns: blocks.find((block) => block.id === id.work)!.props!.columns!.map((c) => c.name),
        rows: blocks
          .filter((block) => block.type === 'row')
          .map((row) =>
            Object.fromEntries(Object.entries(row.cells ?? {}).map(([key, cell]) => [key, cell.s])),
          ),
      };
    };

    const page = await browser.context.newPage();
    recordBlocksResults(page);
    await page.goto(new URL(path, `${door.address}/`).href);
    const second = page.locator(`[data-block-id="${id.second}"]`);
    await expect(second).toHaveText('Second step.');

    // The person writes at the end of a block and starts a new one with Enter.
    await second.click();
    const editor = page.locator('[contenteditable="true"]');
    await editor.press(textEnd);
    await editor.pressSequentially(' Now.', { delay: 40 });
    // Meanwhile the agent adds a note under the heading and fills a cell.
    batch([
      {
        op: 'insert',
        id: id.note,
        type: 'paragraph',
        parent: 'root',
        after: id.plan,
        text: 'Agent note.',
      },
      { op: 'table', id: id.work, action: 'set-cell', row: id.w1, column: 'state', text: 'done' },
    ]);
    await editor.press('Enter');
    await editor.pressSequentially('Third step.', { delay: 40 });
    await expect
      .poll(texts, { timeout: 30_000 })
      .toEqual(['Plan', 'Agent note.', 'First step.', 'Second step. Now.', 'Third step.']);

    // The person rearranges: Esc selects the block, and ⌥⇧↑ moves it above the first step.
    await editor.press('Escape');
    await page.locator(`[data-block-id="${id.second}"]`).click();
    await page.keyboard.press('Escape');
    await expect(second).toHaveAttribute('data-selected', '');
    await page.keyboard.press('Alt+Shift+ArrowUp');
    await expect
      .poll(texts, { timeout: 30_000 })
      .toEqual(['Plan', 'Agent note.', 'Second step. Now.', 'First step.', 'Third step.']);

    // The table: the person fills a cell and adds a column while the agent adds a row.
    const work = page.locator(`[data-block-id="${id.work}"]`);
    await expect(work.locator('tbody tr').first()).toContainText('done');
    await work.locator('tbody tr').nth(1).locator('td').first().click();
    await editor.pressSequentially('open', { delay: 40 });
    batch([{ op: 'table', id: id.work, action: 'add-row', row: id.w3, cells: { task: 'Review' } }]);
    await editor.press('Escape');
    await work.getByRole('button', { name: 'Column actions: State' }).click();
    await page.getByRole('menuitem', { name: 'Add a column after' }).click();
    const name = work.getByRole('textbox', { name: 'Column name' });
    await name.fill('Owner');
    await name.press('Enter');
    await expect.poll(table, { timeout: 30_000 }).toEqual({
      columns: ['Task', 'State', 'Owner'],
      rows: [
        { task: 'Model', state: 'done' },
        { task: 'Menus', state: 'open' },
        { task: 'Review' },
      ],
    });

    // The browser draws the page the CLI reads back.
    const drawn = page.locator('[data-block-id]');
    await expect(drawn).toHaveText([
      'Plan',
      'Agent note.',
      'Second step. Now.',
      'First step.',
      'Third step.',
      /Task.*State.*Owner.*Model.*done.*Menus.*open.*Review/,
    ]);
    // A batch of the person's that the page could not get through (#6220) shows its notice.
    await expect(page.getByRole('status').filter({ hasText: 'not saved' })).toHaveCount(0);

    // A long cell typed at full speed, then Esc and a reload at once: the page holds it all, and
    // nothing typed on the way is offered back, neither part of this cell nor the keys the Enter
    // above moved to the new block (#6795).
    const long = ` ${'abcdefgh'.repeat(18)}`;
    // The row's first column is its header cell: Owner is the second data cell.
    await work.locator('tbody tr').first().locator('td').nth(1).click();
    await editor.press(textEnd);
    await page.keyboard.type(long);
    await editor.press('Escape');
    await page.addInitScript(() => {
      window.addEventListener('colab:block-drafts-offered', () => {
        (window as Window & { offered?: boolean }).offered = true;
      });
    });
    await page.reload();
    await expect(work.locator('tbody tr').first()).toContainText(long.trim(), { timeout: 30_000 });
    await page.waitForFunction(() => (window as Window & { offered?: boolean }).offered);
    await expect(page.getByText(text.blockEdit.restored)).toHaveCount(0);
    await expect
      .poll(() => Object.values(table().rows[0]!).some((cell) => cell.trim() === long.trim()))
      .toBe(true);
  });
});

// #6005 image step: an agent attaches a file and inserts an image naming it; the browser draws it
// through the page's authorized read; a delete keeps the file, so undo draws it again.
test('an attached image draws on a page of blocks and comes back on undo', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-image');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId, path: pagePath } = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Images',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    run(world, colab, [
      'block',
      'insert',
      pageId,
      '--type',
      'paragraph',
      '--text',
      'The sketch follows.',
      '--json',
    ]);
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'structured-image-'));
    // The serve reaches the page's object channel once a browser has opened it.
    const page = await browser.context.newPage();
    await page.goto(new URL(pagePath, `${door.address}/`).href);
    await expect(page.getByText('The sketch follows.')).toBeVisible({ timeout: 30_000 });
    try {
      // A 2x2 PNG.
      const file = path.join(out, 'sketch.png');
      fs.writeFileSync(
        file,
        Buffer.from(
          'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEklEQVR4nGP4z8DwnwEJMOAQBACsjQf5o4qoqgAAAABJRU5ErkJggg==',
          'base64',
        ),
      );
      const attached = JSON.parse(
        run(world, colab, ['attachment', 'attach', pageId, file, '--json']),
      ) as { attachment: { attachmentId: string } };
      const reference = `colab-attachment:${attached.attachment.attachmentId}`;
      const image = (
        JSON.parse(
          run(world, colab, [
            'block',
            'insert',
            pageId,
            '--type',
            'image',
            '--props',
            JSON.stringify({ images: [{ src: reference, alt: 'Sketch' }], layout: 'single' }),
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;

      const block = page.locator(`[data-block-id="${image}"]`);
      const drawn = block.getByRole('img', { name: 'Sketch' });
      await expect(drawn).toBeVisible({ timeout: 30_000 });
      await expect(drawn).toHaveAttribute('src', /^blob:/);
      const url = (await drawn.getAttribute('src'))!;
      const decodes = () =>
        page.evaluate(async (src) => {
          const image = new Image();
          image.src = src;
          return image.decode().then(
            () => true,
            () => false,
          );
        }, url);
      expect(await decodes()).toBe(true);
      // An agent's insert draws the block without selecting it.
      expect(await block.getAttribute('aria-label')).toBe('image');
      await expect
        .poll(() => drawn.evaluate((node) => (node as HTMLImageElement).naturalWidth))
        .toBe(2);

      // Delete from the block menu, then Undo: the file stayed on the page, so it draws again.
      await block.hover();
      await page.getByRole('button', { name: 'Block actions' }).click();
      await page
        .getByRole('menu', { name: 'Block actions' })
        .getByRole('menuitem', { name: /Delete/ })
        .click();
      await expect(block).toHaveCount(0);
      const listed = () =>
        (
          JSON.parse(run(world, colab, ['block', 'ls', pageId, '--all', '--json'])) as {
            blocks: { id: string; deleted?: unknown }[];
          }
        ).blocks.find((entry) => entry.id === image);
      await expect.poll(() => listed()?.deleted !== undefined, { timeout: 30_000 }).toBe(true);
      // The deleted block still keeps the file: the serve reads it out, verified.
      const kept = JSON.parse(
        run(world, colab, [
          'attachment',
          'read',
          pageId,
          attached.attachment.attachmentId,
          '--output',
          out,
          '--json',
        ]),
      ) as { path: string };
      expect(fs.readFileSync(kept.path)).toEqual(fs.readFileSync(file));
      await page.getByRole('button', { name: 'Undo' }).click();
      await expect(drawn).toHaveAttribute('src', url, { timeout: 30_000 });
      await expect.poll(() => listed()?.deleted, { timeout: 30_000 }).toBeUndefined();
      revokeMachine(world, 'structured-image');
      await expect(page.locator('.tmt-ui-notice')).toContainText(text.failurePairingRemoved, {
        timeout: 90_000,
      });
      await expect(drawn).toHaveCount(0);
      expect(await decodes()).toBe(false);
      await page.close();
    } finally {
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

// #6202: a person drops an image and pastes a text file onto a page of blocks; each uploads, and
// one batch inserts its block and lists the file, so the CLI reads both back byte for byte. A
// delete in the browser keeps the file listed, so Undo draws the card again.
test('a dropped image and a pasted file upload, list and come back on undo', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-files');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId, path: pagePath } = JSON.parse(
      run(world, colab, [
        'page',
        'create',
        '--title',
        'Files',
        '--structured',
        '--json',
        '--no-open',
      ]),
    ) as { pageId: string; path: string };
    const anchor = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          pageId,
          '--type',
          'paragraph',
          '--text',
          'Files follow.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'structured-files-'));
    const page = await browser.context.newPage();
    await page.goto(new URL(pagePath, `${door.address}/`).href);
    await expect(page.getByText('Files follow.')).toBeVisible({ timeout: 30_000 });
    try {
      // A 2x2 PNG, and a text file whose name claims an image: its bytes decide it is a file card.
      const png = Buffer.from(
        'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEklEQVR4nGP4z8DwnwEJMOAQBACsjQf5o4qoqgAAAABJRU5ErkJggg==',
        'base64',
      );
      const notes = Buffer.from('Ship the stack.\n');
      const add = (how: 'drop' | 'paste', name: string, bytes: Buffer, type: string) =>
        page.evaluate(
          ({ how, name, data, type, anchor }) => {
            const transfer = new DataTransfer();
            const raw = Uint8Array.from(atob(data), (char) => char.charCodeAt(0));
            transfer.items.add(new File([raw], name, { type }));
            const block = document.querySelector(`[data-block-id="${anchor}"]`)!;
            const target =
              how === 'paste' ? (block.querySelector('[contenteditable="true"]') ?? block) : block;
            target.dispatchEvent(
              how === 'paste'
                ? new ClipboardEvent('paste', {
                    clipboardData: transfer,
                    bubbles: true,
                    cancelable: true,
                  })
                : new DragEvent('drop', {
                    dataTransfer: transfer,
                    bubbles: true,
                    cancelable: true,
                  }),
            );
          },
          { how, name, data: bytes.toString('base64'), type, anchor },
        );
      type Listed = {
        id: string;
        type: string;
        props: Record<string, unknown>;
        deleted?: unknown;
      };
      const listed = () =>
        (
          JSON.parse(run(world, colab, ['block', 'ls', pageId, '--all', '--json'])) as {
            blocks: Listed[];
          }
        ).blocks;
      const reference = (block: Listed) =>
        String(
          (block.props.images as { src: string }[] | undefined)?.[0]?.src ??
            (block.props.files as { href: string }[])[0]!.href,
        ).slice('colab-attachment:'.length);
      const readBack = (block: Listed) =>
        fs.readFileSync(
          (
            JSON.parse(
              run(world, colab, [
                'attachment',
                'read',
                pageId,
                reference(block),
                '--output',
                out,
                '--json',
              ]),
            ) as { path: string }
          ).path,
        );

      await add('drop', 'sketch.png', png, 'image/png');
      const image = page.locator('[data-block-id]').getByRole('img', { name: 'sketch.png' });
      try {
        await expect(image).toBeVisible({ timeout: 30_000 });
      } catch (error) {
        // #6274: say which stage the drop stopped at (ignored, tile drawn, upload failed, batch
        // not listed), bounded to one line, then fail as before.
        const diagnostic = await page
          .locator('[data-block-file-failure]')
          .first()
          .getAttribute('data-block-file-failure', { timeout: 500 })
          .catch(() => null);
        if (diagnostic)
          await test.info().attach('colab-block-file-failure', {
            body: diagnostic,
            contentType: 'application/json',
          });
        const view = await page.evaluate((anchor) => {
          const block = document.querySelector(`[data-block-id="${anchor}"]`);
          return {
            anchorFound: !!block,
            anchorReadonly: !!block?.hasAttribute('data-readonly'),
            tiles: document.querySelectorAll('.tmt-block-image-placeholder').length,
            failedTiles: document.querySelectorAll('.tmt-block-image-failed').length,
            images: document.querySelectorAll('[data-block-id] img').length,
          };
        }, anchor);
        const blocks = listed().map((block) => ({
          type: block.type,
          images: (block.props.images as unknown[] | undefined)?.length ?? 0,
          files: (block.props.files as unknown[] | undefined)?.length ?? 0,
          deleted: !!block.deleted,
        }));
        console.log(`#6274 drop diagnostics ${JSON.stringify({ view, blocks }).slice(0, 2000)}`);
        throw error;
      }
      await expect.poll(() => image.evaluate((n) => (n as HTMLImageElement).naturalWidth)).toBe(2);
      await page.getByText('Files follow.').click();
      await add('paste', 'notes.png', notes, 'image/png');
      const card = page.locator('.tmt-block-file');
      await expect(card).toContainText('notes.png', { timeout: 30_000 });
      await expect(card.locator('.tmt-block-file-size')).toHaveText('16 B');

      // The serve holds both blocks, each naming a file the page lists, with the same bytes.
      await expect
        .poll(() => listed().filter((block) => block.type === 'image').length, { timeout: 30_000 })
        .toBe(2);
      const blocks = listed();
      const files = blocks.filter((block) => block.type === 'image');
      const drawnImage = files.find((block) => Array.isArray(block.props.images))!;
      const fileCard = files.find((block) => block.props.variant === 'file')!;
      expect(readBack(drawnImage)).toEqual(png);
      expect(readBack(fileCard)).toEqual(notes);
      // Its bytes, not its name, made it a text file card.
      expect((fileCard.props.files as { type: string }[])[0]!.type).toBe('text/plain');
      // The paste went after the focused paragraph; the drop after the paragraph it landed on.
      expect(blocks.filter((block) => !block.deleted).map((block) => block.id)).toEqual([
        anchor,
        fileCard.id,
        drawnImage.id,
      ]);

      // Download asks the page's confirmation bar, then saves the file through the authorized read.
      await card.getByRole('button', { name: 'Download notes.png' }).click();
      const bar = page.getByRole('dialog', { name: 'Download attachment' });
      await expect(bar).toContainText('notes.png');
      const pending = page.waitForEvent('download');
      await bar.getByRole('button', { name: 'Download' }).click();
      const saved = await pending;
      expect(saved.suggestedFilename()).toBe('notes.png');
      expect(fs.readFileSync((await saved.path())!)).toEqual(notes);

      // Delete the card from the block menu, then Undo: the file stayed listed, so it draws again.
      const cardBlock = page.locator(`[data-block-id="${fileCard.id}"]`);
      await cardBlock.hover();
      await cardBlock.getByRole('button', { name: 'Block actions' }).click();
      await page
        .getByRole('menu', { name: 'Block actions' })
        .getByRole('menuitem', { name: /Delete/ })
        .click();
      await expect(cardBlock).toHaveCount(0);
      const state = () => listed().find((block) => block.id === fileCard.id)?.deleted;
      await expect.poll(() => state() !== undefined, { timeout: 30_000 }).toBe(true);
      expect(readBack(fileCard)).toEqual(notes);
      await page.getByRole('button', { name: 'Undo' }).click();
      await expect(card).toContainText('notes.png', { timeout: 30_000 });
      await expect.poll(state, { timeout: 30_000 }).toBeUndefined();
      await page.close();
    } finally {
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

// #6208: the @ picker opens another of the owner's pages and marks its block with the page; the serve
// admits the `<pageId>/<blockId>` value. Activating it reaches the offscreen block through the
// normal owner shell (#6749), and history keeps each entry's actual scroll position.
test('@ marks a block on another page and opens it in the viewport', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'structured-at-pages');
    const colab = world.binaries.colab;
    world.linkExtensions();
    const create = (title: string) =>
      JSON.parse(
        run(world, colab, [
          'page',
          'create',
          '--title',
          title,
          '--structured',
          '--json',
          '--no-open',
        ]),
      ) as { pageId: string; path: string };
    const insert = (pageId: string, type: string, text: string) =>
      (
        JSON.parse(
          run(world, colab, ['block', 'insert', pageId, '--type', type, '--text', text, '--json']),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
    const spacer = 'The following content stays below the fold. '.repeat(200);
    const other = create('Release checklist');
    insert(other.pageId, 'heading', 'Overview');
    insert(other.pageId, 'paragraph', spacer);
    insert(other.pageId, 'heading', 'Release steps');
    const tag = insert(other.pageId, 'todo', 'Tag the release');
    insert(other.pageId, 'paragraph', spacer);
    insert(other.pageId, 'heading', 'Follow-up');
    const here = create('Plan');
    insert(here.pageId, 'paragraph', spacer);
    const paragraph = insert(here.pageId, 'paragraph', 'See');
    const page = await browser.context.newPage();
    await page.goto(new URL(here.path, `${door.address}/`).href);
    await expect(page.getByText('See', { exact: true })).toBeVisible({ timeout: 30_000 });
    await page.getByText('See', { exact: true }).click();
    const editor = page.locator(`[data-block-id="${paragraph}"] [contenteditable="true"]`);
    await editor.press(textEnd);
    await editor.pressSequentially(' @rel', { delay: 20 });
    const menu = page.getByRole('listbox', { name: '@ mention' });
    await menu.getByRole('option', { name: 'Release checklist' }).click({ timeout: 30_000 });
    await menu.getByRole('option', { name: 'To-do: Tag the release' }).click({
      timeout: 30_000,
    });
    await expect(menu).toHaveCount(0);
    // The serve holds the mark with the other page's ID, and the HTML export names that page.
    const value = `${other.pageId}/${tag}`;
    await expect
      .poll(
        () =>
          (
            JSON.parse(run(world, colab, ['block', 'get', here.pageId, paragraph, '--json'])) as {
              block: { text?: { marks?: { mark: string; value?: string }[] } };
            }
          ).block.text?.marks?.find((mark) => mark.mark === 'block')?.value,
        { timeout: 30_000 },
      )
      .toBe(value);
    const hereUrl = new URL(here.path, door.origin).href;
    const otherUrl = new URL(other.path, door.origin).href;
    const target = page.locator(`[data-block-id="${tag}"]`);
    const mention = page.locator(`[data-block-id="${paragraph}"]`).getByRole('link');
    const direct = JSON.parse(
      run(world, colab, ['open', other.pageId, '--block', tag, '--json']),
    ) as { link: string };
    const scroll = () => page.evaluate(() => window.scrollY);
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(otherUrl);
      await expect(target).toContainText('Tag the release');
      await expect(target).not.toBeInViewport();
      await page.goto(direct.link);
      await expect(target).toBeInViewport();
      await page.goto(hereUrl);
      await expect(mention).toContainText('Tag the release');
      // The router records the document's scroll event before it snapshots a history entry.
      const sourceScroll = await mention.evaluate(async (link) => {
        const before = window.scrollY;
        await new Promise<void>((resolve) => {
          const onScroll = () => resolve();
          document.addEventListener('scroll', onScroll, { once: true });
          link.scrollIntoView({ block: 'center', behavior: 'instant' });
          if (window.scrollY === before) {
            document.removeEventListener('scroll', onScroll);
            resolve();
          }
        });
        return window.scrollY;
      });
      const sourceUrl = page.url();
      expect(sourceScroll).toBeGreaterThan(0);
      if (width === 1440) await mention.click();
      else {
        await mention.focus();
        await expect(mention).toBeFocused();
        await page.keyboard.press('Enter');
      }
      const destination = new URL(`/colab/pages/${other.pageId}`, door.origin);
      destination.searchParams.set('anchor', `block-${tag}`);
      await expect(page).toHaveURL(destination.href);
      await expect(target).toContainText('Tag the release');
      await expect(target, `mention destination at ${width}px`).toBeInViewport();
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      if (width === 390)
        await expect(outline.locator('.page-outline-toggle')).toContainText('Release steps');
      else {
        // A wide page's outline is the strip beside the always-collapsed side menu (#6997); its
        // floated list marks the section the mention landed in.
        await outline.locator('.page-outline-strip').hover();
        await expect(outline.getByRole('button', { name: /Release steps/ })).toHaveAttribute(
          'aria-current',
          'location',
        );
        await page.mouse.move(width / 2, 450);
      }

      const landing = await scroll();
      const destinationScroll = await page.evaluate(async () => {
        const scrolled = new Promise<void>((resolve) =>
          document.addEventListener('scroll', () => resolve(), { once: true }),
        );
        window.scrollBy({ top: 160, behavior: 'instant' });
        await scrolled;
        return window.scrollY;
      });
      expect(destinationScroll).toBeGreaterThan(landing);
      await page.goBack();
      await expect(page).toHaveURL(sourceUrl);
      await expect.poll(scroll).toBe(sourceScroll);
      await page.goForward();
      await expect(page).toHaveURL(destination.href);
      await expect.poll(scroll).toBe(destinationScroll);
    }
    await page.close();
  });
});

// #6194: a person writes a question in the browser on a page an agent made; the serve registers
// it, and the person's answer reaches that agent, the page's creator.
test('a question written in the browser is registered and its answer reaches the page creator', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('answer-agent', { gated: true });
    const browser = await pairBrowser(world, 'structured-question', { talk: true });
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId, path: pagePath } = JSON.parse(
      run(
        world,
        colab,
        ['page', 'create', '--title', 'Questions', '--structured', '--json', '--no-open'],
        '',
        agent.pane,
      ),
    ) as { pageId: string; path: string };
    const intro = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          pageId,
          '--type',
          'paragraph',
          '--text',
          'Before the question.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;

    const page = await browser.context.newPage();
    await page.goto(new URL(pagePath, `${door.address}/`).href);
    await page.locator(`[data-block-id="${intro}"]`).click();
    const editor = page.locator('[contenteditable="true"]');
    await editor.press(textEnd);
    await editor.press('Enter');
    await editor.press('/');
    await editor.pressSequentially('q', { delay: 20 });
    await editor.press('Enter');
    const edit = page.getByRole('group', { name: 'Edit question' });
    // The line names the creator, as words or, for the owner device, on the recipient picker.
    await expect(edit).toContainText('Answers go to');
    await expect(edit).toContainText('answer-agent');
    await edit.getByLabel('Question').fill('Which heading should we use?');
    // Enter goes on to the description, which a question is not done without (#7436).
    await edit.getByLabel('Question').press('Enter');
    await expect(edit.getByLabel('Description')).toBeFocused();
    await edit.getByRole('button', { name: 'Done' }).click();
    await expect(edit.getByRole('alert')).toContainText('Add a description');
    await page.keyboard.type('The current one wraps on a phone.');
    await edit.getByRole('button', { name: 'Add a choice' }).click();
    await page.keyboard.type('Keep it');
    await page.keyboard.press('Enter');
    await page.keyboard.type('Change it');
    await edit.getByRole('button', { name: 'Done' }).click();
    await expect(edit).toHaveCount(0);

    // The serve registered the block with the page's question registry.
    const listed = () =>
      (
        JSON.parse(run(world, colab, ['block', 'ls', pageId, '--json'])) as {
          blocks: {
            id: string;
            type: string;
            text?: { s: string };
            props: Record<string, unknown>;
          }[];
        }
      ).blocks.find((block) => block.type === 'question');
    // This tab's batches commit one after another (insert, title, each choices edit).
    await expect
      .poll(() => listed()?.props.choices, { timeout: 30_000 })
      .toEqual(['Keep it', 'Change it']);
    const question = listed()!;
    expect(question.text?.s).toBe('Which heading should we use?');
    expect(question.props.description).toBe('The current one wraps on a phone.');
    const registry = JSON.parse(run(world, colab, ['question', 'ls', pageId, '--json'])) as {
      questions: { id: string; state: string }[];
    };
    expect(registry.questions.map((entry) => entry.id)).toEqual([question.id]);

    // The answer goes to the page's creator, the agent.
    const card = page
      .locator(`[data-block-id="${question.id}"]`)
      .getByRole('group', { name: 'Which heading should we use?' });
    await card.getByLabel('Keep it', { exact: true }).check();
    await card.getByRole('button', { name: 'Send' }).click();
    await until(() => agent.received().length === 1, 'the answer reached the agent');
    const answer = agent.received()[0];
    expect(answer.identityId).toBe(agent.id);
    expect(answer.message).toContain('Answer to “Which heading should we use?”: Keep it');
    const threads = JSON.parse(run(world, colab, ['threads', pageId, '--json'])).threads as {
      comments: { questionId?: string }[];
    }[];
    expect(threads.flatMap((thread) => thread.comments.map((c) => c.questionId))).toContain(
      question.id,
    );
    await page.close();
  });
});

/** One answer is four own appends, in order: the answer, then the Ask's intent and its two states.
 * The accepted Ask's to-do is the page's first block batch. */
const lostReceipts = [
  { step: 'the answer', at: 1, landed: true },
  { step: 'the answer, never arrived', at: 1, landed: false },
  { step: 'the Ask intent', at: 2, landed: true },
  { step: 'the Ask dispatch', at: 3, landed: true },
  { step: 'the Ask outcome', at: 4, landed: true },
  { step: 'the to-do', at: 1, landed: true, batch: true },
  { step: 'the to-do, never arrived', at: 1, landed: false, batch: true },
];
for (const { step, at, landed, batch = false } of lostReceipts)
  test(`an answer whose receipt is lost is recorded and asked once on the replacement connection (${step})`, async () => {
    test.setTimeout(240_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('answer-agent');
      const browser = await pairBrowser(world, 'lost-receipt', { talk: true });
      world.linkExtensions();
      const colab = (args: string[], input = '') =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input, agent.pane));
      const created = colab(['page', 'create', '--title', 'Answers', '--structured', '--no-open']);
      const questions = ['First question', 'Second question'].map((title) => ({
        id: crypto.randomUUID(),
        title,
      }));
      colab(
        ['block', 'batch', created.pageId, '--file', '-'],
        JSON.stringify(
          questions.map(({ id, title }) => ({
            op: 'insert',
            id,
            type: 'question',
            text: title,
            props: { kind: 'single', choices: ['Yes', 'No'], description: 'Why it matters.' },
          })),
        ),
      );
      // One write of the page loses its receipt, with or without reaching the serve.
      let writes = 0;
      // Whether the page opened its replacement connection after that write was lost.
      let lost = false;
      let replaced = false;
      const page = await browser.context.newPage();
      await page.routeWebSocket(/\/sync/, (ws) => {
        const server = ws.connectToServer();
        let withheld: string | undefined;
        ws.onMessage((message) => {
          const frame = typeof message === 'string' ? JSON.parse(message) : undefined;
          if (frame?.type === 'hello' && lost) replaced = true;
          if (frame?.type === (batch ? 'blocks' : 'append') && ++writes === at) {
            withheld = batch ? frame.operationId : frame.seq;
            lost = true;
            if (!landed) return;
          }
          server.send(message);
        });
        server.onMessage((message) => {
          const frame = typeof message === 'string' ? JSON.parse(message) : undefined;
          // The status answer on the next connection has its own type, so it passes.
          if (frame?.type === 'receipt' && frame.seq === withheld) return;
          if (frame?.type === 'blocksresult' && frame.operationId === withheld) return;
          ws.send(message);
        });
      });
      await page.goto(new URL(created.path, `${door.address}/`).href);
      const answer = async ({ id }: { id: string }) => {
        const card = page.locator(`[data-block-id="${id}"]`);
        await card.getByLabel('Yes', { exact: true }).check();
        await card.getByRole('button', { name: 'Send' }).click();
        await expect(card.getByRole('button', { name: 'Change answer' })).toBeVisible({
          timeout: 45_000,
        });
        await expect(card.getByRole('alert')).toHaveCount(0);
      };
      const comments = () =>
        (
          colab(['threads', created.pageId]).threads as { comments: { questionId?: string }[] }[]
        ).flatMap((thread) => thread.comments.map((comment) => comment.questionId));
      await answer(questions[0]!);
      // Each later step waits for the replacement connection, the sign that the page gave up on the
      // lost receipt: 10 seconds for an append, 30 for a block batch.
      await expect.poll(() => replaced, { timeout: 45_000 }).toBe(true);
      await until(() => agent.received().length === 1, 'the first answer reached the agent');
      expect(comments()).toEqual([questions[0]!.id]);
      // Its to-do follows the Ask's outcome, so it also shows that the last append was settled.
      const todos = () =>
        (
          colab(['block', 'ls', created.pageId]).blocks as {
            type: string;
            text?: { s: string };
          }[]
        ).filter((block) => block.type === 'todo');
      await expect.poll(() => todos().length, { timeout: 15_000 }).toBe(1);
      expect(agent.received()).toHaveLength(1);
      expect(comments()).toEqual([questions[0]!.id]);
      // The page was never reloaded and still answers.
      await answer(questions[1]!);
      await until(() => agent.received().length === 2, 'the second answer reached the agent');
      expect(comments().sort()).toEqual(questions.map(({ id }) => id).sort());
      expect(agent.received()[0]!.message).toContain('Answer to “First question”: Yes');
      expect(agent.received()[1]!.message).toContain('Answer to “Second question”: Yes');
      await expect.poll(() => todos().length, { timeout: 45_000 }).toBe(2);
      expect(writes).toBeGreaterThan(at);
    });
  });

test('an answer stays answered, asked once, when its form read fails and the CLI edits its to-do (#7418)', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('answer-agent');
    const browser = await pairBrowser(world, 'stale-bindings', { talk: true });
    world.linkExtensions();
    const colab = (args: string[], input = '') =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input, agent.pane));
    const created = colab(['page', 'create', '--title', 'Answers', '--structured', '--no-open']);
    const ids = [crypto.randomUUID(), crypto.randomUUID()];
    colab(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify(
        ids.map((id, index) => ({
          op: 'insert',
          id,
          type: 'question',
          text: `Question ${index + 1}`,
          props: { kind: 'single', choices: ['Yes', 'No'], description: 'Why it matters.' },
        })),
      ),
    );
    const page = await browser.context.newPage();
    let failing = false;
    let refused = 0;
    let bound = 0;
    await page.route(/summary-details\/answer-bindings/, async (route) => {
      if (failing) {
        refused++;
        return route.fulfill({ status: 503 });
      }
      const response = await route.fetch();
      if ((await response.text()).includes('"answerBindings"')) bound++;
      return route.fulfill({ response });
    });
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const card = (id: string) => page.locator(`[data-block-id="${id}"]`);
    const answer = async (id: string) => {
      await card(id).getByLabel('Yes', { exact: true }).check();
      await card(id).getByRole('button', { name: 'Send' }).click();
    };
    await answer(ids[0]!);
    await until(() => agent.received().length === 1, 'the first answer reached the agent');
    await expect.poll(() => bound).toBeGreaterThan(0);
    failing = true;
    await answer(ids[1]!);
    await until(() => agent.received().length === 2, 'the second answer reached the agent');
    // The read that would name the second answer ran after the page verified it, and failed.
    await expect.poll(() => refused).toBeGreaterThan(0);
    const answered = async () => {
      for (const id of ids) {
        await expect(card(id).getByRole('button', { name: 'Change answer' })).toBeVisible();
        await expect(card(id).getByRole('button', { name: 'Send' })).toHaveCount(0);
      }
    };
    await answered();

    // The agent edits both to-dos from the CLI, as in #7418; the page shows each edit.
    const todos = () =>
      (colab(['block', 'ls', created.pageId]).blocks as { id: string; type: string }[])
        .filter((block) => block.type === 'todo')
        .map((block) => block.id);
    await expect.poll(() => todos().length, { timeout: 45_000 }).toBe(2);
    for (const id of todos()) {
      const box = page.locator(`[data-block-id="${id}"]`).getByRole('checkbox');
      colab(['block', 'props', created.pageId, id, '--set', 'checked=true']);
      await expect(box).toBeChecked();
      colab(['block', 'props', created.pageId, id, '--set', 'assignee=other-agent']);
      colab(['block', 'props', created.pageId, id, '--set', 'checked=false']);
      await expect(box).not.toBeChecked();
    }
    await answered();
    const comments = (
      colab(['threads', created.pageId]).threads as { comments: { questionId?: string }[] }[]
    ).flatMap((thread) => thread.comments.map((comment) => comment.questionId));
    expect(comments.filter(Boolean).sort()).toEqual([...ids].sort());
    expect(agent.received()).toHaveLength(2);
  });
});

test('short question answer keys cannot change the blocks on the page', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('short-answer-agent');
    const browser = await pairBrowser(world, 'short-answer-owner', { talk: true });
    world.linkExtensions();
    const colab = world.binaries.colab;
    const created = JSON.parse(
      run(
        world,
        colab,
        ['page', 'create', '--title', 'Answer keys', '--no-open', '--json'],
        '',
        agent.pane,
      ),
    );
    const title = 'What should we bring?';
    const id = crypto.randomUUID();
    const next = crypto.randomUUID();
    run(
      world,
      colab,
      ['block', 'batch', created.pageId, '--file', '-', '--json'],
      JSON.stringify([
        {
          op: 'insert',
          type: 'question',
          id,
          text: title,
          props: { kind: 'short', description: 'Background for the answer.' },
        },
        { op: 'insert', type: 'paragraph', id: next, after: id, text: 'Next passage' },
      ]),
    );
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, door.origin).href);
    const block = page.locator(`[data-block-id="${id}"]`);
    await selectBlockByFocus(block);
    await page.keyboard.press('Enter');
    const field = block.getByRole('textbox', { name: 'Your answer' });
    await expect(field).toBeFocused();
    await page.keyboard.press('Backspace');
    await expect(field).toBeFocused();
    await page.keyboard.type('Slides');
    await field.evaluate((node: HTMLTextAreaElement) => node.setSelectionRange(0, 0));
    await page.keyboard.press('Backspace');
    await page.keyboard.press('Delete');
    await expect(field).toHaveValue('lides');
    await page.keyboard.press('Shift+F10');
    await page.keyboard.press('Alt+Shift+ArrowDown');
    await expect(field).toBeFocused();
    await expect(block.getByRole('group', { name: title })).toBeVisible();
    const originalBlocks = [
      { id, type: 'question', text: { s: title } },
      { id: next, type: 'paragraph', text: { s: 'Next passage' } },
    ];
    const listed = () =>
      JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])).blocks;
    expect(listed()).toMatchObject(originalBlocks);
    await field.fill('Slides');
    await expect(block.getByRole('button', { name: 'Send', exact: true })).toBeEnabled();
    await page.keyboard.press('Enter');
    await until(() => agent.received().length === 1, 'the answer reached the agent', 30_000);
    expect(agent.received()[0]!.message).toContain(`Answer to “${title}”: Slides`);
    await page.reload();
    await expect(block.getByRole('button', { name: /Slides/ })).toBeVisible();
    // An Ask can add its own to-do, after the two original blocks.
    expect(listed().slice(0, 2)).toMatchObject(originalBlocks);
  });
});

test('built-in Other reaches the agent and survives every question read', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('other-answer-agent');
    const browser = await pairBrowser(world, 'other-answer-owner', { talk: true });
    world.linkExtensions();
    const colab = world.binaries.colab;
    const { pageId, path: pagePath } = JSON.parse(
      run(
        world,
        colab,
        ['page', 'create', '--title', 'Other answers', '--no-open', '--json'],
        '',
        agent.pane,
      ),
    );
    const cli = (args: string[], input?: string) =>
      JSON.parse(run(world, colab, [...args, '--json'], input));
    const single = crypto.randomUUID();
    const multiple = crypto.randomUUID();
    cli(
      ['block', 'batch', pageId, '--file', '-'],
      JSON.stringify([
        {
          op: 'insert',
          id: single,
          type: 'question',
          text: 'Which format?',
          props: { kind: 'single', choices: ['PDF', 'Other'], description: 'For the export.' },
        },
        {
          op: 'insert',
          id: multiple,
          after: single,
          type: 'question',
          text: 'Which days?',
          props: {
            kind: 'multiple',
            choices: ['Monday', 'Friday'],
            other: false,
            description: 'For the review meeting.',
          },
        },
      ]),
    );
    const page = await browser.context.newPage();
    await page.goto(new URL(pagePath, door.origin).href);
    const first = page.locator(`[data-block-id="${single}"]`);
    const second = page.locator(`[data-block-id="${multiple}"]`);
    const answer = async (block: Locator, value: string) => {
      await block.getByLabel('Other…', { exact: true }).check();
      await block.getByLabel('Other: your answer').fill(value);
      await block.getByRole('button', { name: 'Send', exact: true }).click();
    };
    await expect(first.getByLabel('Other', { exact: true })).toHaveCount(0);
    await expect(first.getByLabel('Other…', { exact: true })).toHaveCount(1);
    expect(cli(['block', 'get', pageId, single]).block.props.choices).toEqual(['PDF', 'Other']);
    await answer(first, 'Plain text');
    await until(() => agent.received().length === 1, 'the single Other answer', 30_000);
    expect(agent.received()[0]!.message).toContain('Answer to “Which format?”: Other: Plain text');
    await second.getByLabel('Friday', { exact: true }).check();
    await answer(second, 'Sunday afternoon');
    await until(() => agent.received().length === 2, 'the multiple Other answer', 30_000);
    const selection = 'Friday; Other: Sunday afternoon';
    expect(agent.received()[1]!.message).toContain(`Answer to “Which days?”: ${selection}`);

    const question = (id: string) =>
      cli(['question', 'ls', pageId]).questions.find((item: { id: string }) => item.id === id);
    await expect
      .poll(() => question(single))
      .toMatchObject({ state: 'answered', answer: 'Other: Plain text' });
    await expect
      .poll(() => question(multiple))
      .toMatchObject({ state: 'answered', answer: selection });
    type AnswerComment = { questionId: string; body: string };
    const comment = (threads: { comments: AnswerComment[] }[], id: string) =>
      threads.flatMap(({ comments }) => comments).find(({ questionId }) => questionId === id);
    const threads = cli(['threads', pageId]).threads;
    const recorded = comment(threads, multiple);
    expect(recorded?.body).toContain(`Answer to “Which days?”: ${selection}`);
    const { directory } = cli(['export', pageId, '--dir', world.root]);
    const exported = JSON.parse(
      fs.readFileSync(path.join(directory, 'conversations.json'), 'utf8'),
    );
    for (const id of [single, multiple])
      expect(comment(exported.threads, id)?.body).toBe(comment(threads, id)?.body);
    expect(fs.readFileSync(path.join(directory, 'conversations.md'), 'utf8')).toContain(selection);

    await page.reload();
    await expect(first.getByRole('button', { name: /Other: Plain text/ })).toBeVisible();
    await second.getByRole('button', { name: /Sunday afternoon/ }).click();
    await expect(second.getByLabel('Friday', { exact: true })).toBeChecked();
    await expect(second.getByLabel('Other…', { exact: true })).toBeChecked();
    await expect(second.getByLabel('Other: your answer')).toHaveValue('Sunday afternoon');
    await expect(second.getByRole('button', { name: 'Edit question' })).toHaveCount(0);
    cli(
      ['block', 'batch', pageId, '--file', '-'],
      JSON.stringify([{ op: 'text', id: multiple, base: 'Which days?', set: 'Which afternoon?' }]),
    );
    await expect
      .poll(() => question(multiple))
      .toMatchObject({
        state: 'open',
        earlierAnswer: { answer: selection },
      });
    await expect(second.getByText(text.questionEarlierVersion(selection))).toBeVisible();
    expect(comment(cli(['threads', pageId]).threads, multiple)?.body).toBe(recorded?.body);
  });
});

// #6749: changing an answer starts from the answer given, after a reload too, so adding a choice
// or editing a short answer keeps the rest. The change reaches the agent, and the page's verified
// record ends with the whole answer.
test('a changed answer keeps what was given: a choice added after a reload, a short answer edited', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    // The agent replies at once, so each answer reaches it in turn.
    const agent = await world.startAgent('answer-agent');
    const browser = await pairBrowser(world, 'structured-change', { talk: true });
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId, path: pagePath } = JSON.parse(
      run(
        world,
        colab,
        ['page', 'create', '--title', 'Changes', '--structured', '--json', '--no-open'],
        '',
        agent.pane,
      ),
    ) as { pageId: string; path: string };
    const days = crypto.randomUUID();
    const note = crypto.randomUUID();
    run(
      world,
      colab,
      ['block', 'batch', pageId, '--file', '-', '--json'],
      JSON.stringify([
        {
          op: 'insert',
          id: days,
          type: 'question',
          props: {
            kind: 'multiple',
            choices: ['Monday', 'Friday', 'Sunday'],
            other: false,
            description: 'For the review meeting.',
          },
          text: 'Which days work?',
        },
        {
          op: 'insert',
          id: note,
          type: 'question',
          props: { kind: 'short', description: 'For the same meeting.' },
          text: 'Anything to bring?',
        },
      ]),
    );
    // The page's verified record: the last answer comment on each question's thread.
    const recorded = (question: string) =>
      (
        JSON.parse(run(world, colab, ['threads', pageId, '--json'])) as {
          threads: { comments: { questionId?: string; body?: string; deleted?: boolean }[] }[];
        }
      ).threads
        .flatMap((thread) => thread.comments)
        .filter((comment) => comment.questionId === question && !comment.deleted)
        .at(-1)?.body;
    const page = await browser.context.newPage();
    await page.goto(new URL(pagePath, `${door.address}/`).href);
    const card = (id: string, title: string) =>
      page.locator(`[data-block-id="${id}"]`).getByRole('group', { name: title });
    const strip = (id: string) =>
      page.locator(`[data-block-id="${id}"] .tmt-block-question-answered`);

    const choices = card(days, 'Which days work?');
    await expect(choices).toBeVisible({ timeout: 30_000 });
    const question = page.locator(`[data-block-id="${days}"]`);
    await selectBlockByFocus(question);
    await page.keyboard.press('Enter');
    const monday = choices.getByLabel('Monday', { exact: true });
    await expect(monday).toBeFocused();
    await page.keyboard.press('Space');
    await expect(monday).toBeChecked();
    await choices.getByLabel('Friday', { exact: true }).press('Space');
    // Send enables a render after the first choice; a key press, unlike a click, does not wait.
    const sendChoices = choices.getByRole('button', { name: 'Send' });
    await expect(sendChoices).toBeEnabled();
    await sendChoices.press('Enter');
    await until(() => agent.received().length === 1, 'the first answer reached the agent');
    const words = card(note, 'Anything to bring?');
    await words.getByLabel('Your answer').fill('The release notes');
    await words.getByRole('button', { name: 'Send' }).click();
    await until(() => agent.received().length === 2, 'the short answer reached the agent');
    await expect.poll(() => recorded(days), { timeout: 30_000 }).toContain('Monday; Friday');
    await expect.poll(() => recorded(note), { timeout: 30_000 }).toContain('The release notes');

    // A reload draws both from the record; the change form opens with the answer given.
    await page.reload();
    await expect(strip(days)).toContainText('Monday; Friday', { timeout: 30_000 });
    await strip(days).click();
    await expect(choices.getByLabel('Monday', { exact: true })).toBeChecked();
    await expect(choices.getByLabel('Friday', { exact: true })).toBeChecked();
    await expect(choices.getByLabel('Sunday', { exact: true })).not.toBeChecked();
    await choices.getByLabel('Sunday', { exact: true }).check();
    await choices.getByRole('button', { name: 'Send' }).click();
    await until(() => agent.received().length === 3, 'the changed answer reached the agent');
    expect(agent.received()[2].message).toContain(
      'Answer to “Which days work?”: Monday; Friday; Sunday',
    );
    await expect
      .poll(() => recorded(days), { timeout: 30_000 })
      .toContain('Monday; Friday; Sunday');
    await expect(choices.getByText('Could not confirm this answer')).toHaveCount(0);

    await strip(note).click();
    const text = words.getByLabel('Your answer');
    await expect(text).toHaveValue('The release notes');
    // To the end of the answer on every platform: a macOS End scrolls a page that can scroll.
    await text.press(textEnd);
    await text.pressSequentially(' and the slides');
    await words.getByRole('button', { name: 'Send' }).click();
    await until(() => agent.received().length === 4, 'the edited short answer reached the agent');
    expect(agent.received()[3].message).toContain('The release notes and the slides');
    await expect
      .poll(() => recorded(note), { timeout: 30_000 })
      .toContain('The release notes and the slides');
    await page.close();
  });
});

// #6197: the person who owns the page picks, on the block question editor's recipient line, which
// agent receives the answers. The serve resolves the agent from the real identity store; the answer
// reaches that agent and not the page's creator, and choosing the creator again takes it back.
test('the agent picked in the question editor receives the answer, and the creator again after a clear', async () => {
  test.setTimeout(300_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const creator = await world.startAgent('question-creator', { gated: true });
    const chosen = await world.startAgent('question-chosen', { gated: true });
    const browser = await pairBrowser(world, 'structured-recipient', { talk: true });
    const colab = world.binaries.colab;
    world.linkExtensions();
    const { pageId, path: pagePath } = JSON.parse(
      run(
        world,
        colab,
        ['page', 'create', '--title', 'Recipients', '--structured', '--json', '--no-open'],
        '',
        creator.pane,
      ),
    ) as { pageId: string; path: string };
    const question = crypto.randomUUID();
    run(
      world,
      colab,
      ['block', 'batch', pageId, '--file', '-', '--json'],
      JSON.stringify([
        {
          op: 'insert',
          id: question,
          type: 'question',
          props: {
            kind: 'single',
            choices: ['Keep it', 'Change it'],
            other: false,
            description: 'The current one wraps on a phone.',
          },
          text: 'Which heading should we use?',
        },
      ]),
    );
    const recipient = () =>
      (
        JSON.parse(run(world, colab, ['question', 'ls', pageId, '--json'])) as {
          questions: { id: string; agent?: { id: string; name: string } }[];
        }
      ).questions.find((entry) => entry.id === question)?.agent;
    // Registered with no agent of its own: the page's creator receives the answers.
    expect(recipient()).toBeUndefined();

    const page = await browser.context.newPage();
    const sockets: import('@playwright/test').WebSocket[] = [];
    page.on('websocket', (socket) => sockets.push(socket));
    // Diagnostics for #7118, reported only if the creator's write does not land.
    const pageErrors: string[] = [];
    page.on('console', (message) => {
      if (message.type() === 'error') pageErrors.push(message.text());
    });
    page.on('pageerror', (error) => pageErrors.push(error.stack ?? error.message));
    await page.goto(new URL(pagePath, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${question}"]`);
    await expect(block).toBeVisible({ timeout: 30_000 });
    await expect(block.getByRole('button', { name: 'Edit question' })).toHaveCount(0);
    await selectBlockByFocus(block);
    await page.keyboard.press('Shift+F10');
    const menu = page.getByRole('menu', { name: 'Block actions' });
    await expect
      .poll(() => menu.getByRole('menuitem').evaluateAll((items) => items.map((item) => item.id)))
      .toEqual([
        'block-action-comment',
        'block-action-copy-link',
        'block-action-move-up',
        'block-action-move-down',
        'block-action-duplicate',
        'block-action-edit-question',
        'block-action-delete',
      ]);
    await page.keyboard.press('Home');
    await expect(menu).toHaveAttribute('aria-activedescendant', 'block-action-comment');
    await page.keyboard.press('Enter');
    const composer = page.getByRole('dialog', { name: 'Annotate selection' });
    await expectNewWindow(composer, 'Annotate the block');
    // A new thread's window closes by its own label (#7026).
    await composer.getByRole('button', { name: text.commentCancel, exact: true }).click();
    await expect(composer).toHaveCount(0);

    await selectBlockByFocus(block);
    await page.keyboard.press('Shift+F10');
    await page.keyboard.press('End');
    await page.keyboard.press('ArrowUp');
    await expect(menu).toHaveAttribute('aria-activedescendant', 'block-action-edit-question');
    await page.keyboard.press('Enter');
    const edit = page.getByRole('group', { name: 'Edit question' });
    await expect(edit).toContainText('Answers go to');
    const pick = edit.locator('.question-recipient-trigger');
    // Registered with no agent of its own, the question follows the page's creator.
    await expect(pick).toHaveText(`The page creator (${creator.name})`);
    await expect(pick).toBeEnabled({ timeout: 30_000 });
    await pick.click();
    const options = page.getByRole('listbox').getByRole('option');
    // The page's creator first, then the directory's agents (Remote's order).
    await expect(options.first()).toHaveText(`The page creator (${creator.name})`);
    await expect(options).toHaveCount(3);
    expect(await options.allTextContents()).toEqual(
      expect.arrayContaining([creator.name, chosen.name]),
    );
    await options.filter({ hasText: chosen.name }).click();
    // The serve resolved the identity and registered it; the editor stays open and says who.
    await expect.poll(() => recipient()?.id, { timeout: 30_000 }).toBe(chosen.id);
    expect(recipient()?.name).toBe(chosen.name);
    await expect(pick).toHaveText(chosen.name);
    await expect(edit).toBeVisible();
    await edit.getByRole('button', { name: 'Done' }).click();
    await expect(edit).toHaveCount(0);

    // The answer goes to the chosen agent, not the creator.
    const card = block.getByRole('group', { name: 'Which heading should we use?' });
    await card.getByLabel('Keep it', { exact: true }).check();
    await card.getByRole('button', { name: 'Send' }).click();
    await until(() => chosen.received().length === 1, 'the answer reached the chosen agent');
    expect(chosen.received()[0].identityId).toBe(chosen.id);
    expect(chosen.received()[0].message).toContain(
      'Answer to “Which heading should we use?”: Keep it',
    );
    expect(creator.received()).toHaveLength(0);

    // Choosing the page creator clears the question's own agent: the registry follows the creator.
    // Answering in this session keeps the card in place (#8043); Edit question lives in Block actions.
    await expect(block.getByRole('button', { name: 'Change answer' })).toBeVisible();
    await expect(block.getByRole('button', { name: 'Edit question' })).toHaveCount(0);
    await block.hover();
    await block.getByRole('button', { name: 'Block actions' }).click();
    await page.getByRole('menuitem', { name: 'Edit question', exact: true }).click();
    await expect(pick).toHaveText(chosen.name);
    // #7118: on CI the agent directory's refresh (#7087's change signal) lands between this pick
    // and its write. Make that certain: a new agent makes the answer's active observation signal a
    // refresh, whose agents.list is held until the write has gone out, as on CI.
    let release!: () => void;
    const held = new Promise<void>((resolve) => (release = resolve));
    let arrived!: () => void;
    const refresh = new Promise<void>((resolve) => (arrived = resolve));
    await page.route('**/append', async (route) => {
      const request = route.request();
      const operation = (request.headers()['content-type'] ?? '').includes('application/json')
        ? (request.postDataJSON() as { operation?: unknown }).operation
        : undefined;
      if (operation === 'agents.list') {
        arrived();
        await held;
      }
      await route.continue();
    });
    await world.startAgent('question-late', { gated: true });
    await refresh;
    await pick.click();
    // A thrown 'Invalid colab-v1 value or proof' is caught and shown as a sentence; record where it
    // was thrown, so a failure names it.
    const thrown: string[] = [];
    const debug = await page.context().newCDPSession(page);
    debug.on('Debugger.paused', (event) => {
      const data = event.data as { description?: string } | undefined;
      if (event.reason === 'exception' && /Invalid colab-v1/.test(data?.description ?? ''))
        thrown.push(
          event.callFrames
            .map(
              (frame) =>
                `${frame.functionName || '(anonymous)'} ${frame.url}:${frame.location.lineNumber + 1}:${(frame.location.columnNumber ?? 0) + 1}`,
            )
            .join('\n'),
        );
      void debug.send('Debugger.resume');
    });
    await debug.send('Debugger.enable');
    await debug.send('Debugger.setPauseOnExceptions', { state: 'all' });
    // Wait for the clear's own native reply before reading settled state in either surface.
    const clears = new Map<string, Record<string, unknown>>();
    const replies = new Map<string, Record<string, unknown>>();
    function readFrame(payload: string | Buffer): Record<string, unknown> | undefined {
      try {
        const frame: unknown = JSON.parse(String(payload));
        return typeof frame === 'object' && frame !== null && !Array.isArray(frame)
          ? (frame as Record<string, unknown>)
          : undefined;
      } catch {
        return undefined;
      }
    }
    function observeClear(socket: import('@playwright/test').WebSocket) {
      socket.on('framesent', ({ payload }) => {
        const frame = readFrame(payload);
        if (
          frame?.type !== 'metadata' ||
          frame.action !== 'question.agent' ||
          typeof frame.operationId !== 'string'
        )
          return;
        const body = frame.body as { id?: unknown } | undefined;
        if (body?.id === question && Object.keys(body).length === 1)
          clears.set(frame.operationId, frame);
      });
      socket.on('framereceived', ({ payload }) => {
        const frame = readFrame(payload);
        if (
          frame?.type === 'metadataresult' &&
          typeof frame.operationId === 'string' &&
          clears.has(frame.operationId)
        )
          replies.set(frame.operationId, frame);
      });
    }
    sockets.forEach(observeClear);
    page.on('websocket', observeClear);
    try {
      await page
        .getByRole('listbox')
        .getByRole('option', { name: `The page creator (${creator.name})`, exact: true })
        .click();
      await expect.poll(() => clears.size, { timeout: 30_000 }).toBeGreaterThan(0);
      release();
      await expect
        .poll(() => [...replies.values()].at(-1)?.state, { timeout: 30_000 })
        .toBe('committed');
      await expect(pick).toHaveText(`The page creator (${creator.name})`);
      await expect(edit.locator('.question-recipient-error')).toHaveCount(0);
      await expect.poll(() => recipient(), { timeout: 30_000 }).toBeUndefined();
    } catch (error: unknown) {
      const shown = (await edit.innerText().catch(() => '')).replace(/\s+/g, ' ');
      const diagnostic = JSON.stringify({
        requests: [...clears.values()],
        replies: [...replies.values()],
      });
      await test.info().attach('question-agent-clear', {
        body: diagnostic,
        contentType: 'application/json',
      });
      throw new Error(
        [
          error instanceof Error ? error.message : String(error),
          `Editor: ${shown}`,
          `Correlated question.agent frames: ${diagnostic}`,
          `Thrown at:\n${thrown.join('\n---\n') || '(none)'}`,
          `Page console errors:\n${pageErrors.join('\n') || '(none)'}`,
        ].join('\n'),
      );
    } finally {
      release();
      await debug.send('Debugger.setPauseOnExceptions', { state: 'none' });
      await debug.detach();
    }
    await page.close();
  });
});

// #6474 (spec 隨口交辦): a comment that asks an agent on a page of blocks becomes a to-do on that
// page once Remote accepts the send; the request names the block to check, the thread shows the
// to-do's progress, and checking the to-do through the CLI is what makes it done.
test('a comment that asks an agent becomes a to-do the agent checks', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('todo-agent');
    const browser = await pairBrowser(world, 'todo-asker', { talk: true });
    world.linkExtensions();
    const colab = world.binaries.colab;
    const created = JSON.parse(
      run(
        world,
        colab,
        [
          'page',
          'create',
          '--title',
          'Toolbar',
          '--html',
          '--reason',
          'Exercise the HTML source path',
          '--layout',
          'column',
          '--file',
          '-',
          '--json',
          '--no-open',
        ],
        '<p>Draft.</p>',
      ),
    ) as { pageId: string; path: string };
    run(world, colab, ['page', 'convert', created.pageId, '--yes', '--json']);
    const paragraph = (
      JSON.parse(
        run(world, colab, [
          'block',
          'insert',
          created.pageId,
          '--type',
          'paragraph',
          '--text',
          'The mockup sits against the switcher.',
          '--json',
        ]),
      ) as { blockIds: string[] }
    ).blockIds[0]!;
    // A later section with its own to-do: the Ask's to-do belongs beside the asked block (#6636).
    for (const [type, text] of [
      ['heading', 'Build'],
      ['todo', 'Write the data layer'],
    ])
      run(world, colab, ['block', 'insert', created.pageId, '--type', type!, '--text', text!]);
    const page = await browser.context.newPage();
    await page.goto(new URL(created.path, `${door.address}/`).href);
    const block = page.locator(`[data-block-id="${paragraph}"]`);
    await expect(block).toContainText('The mockup sits against the switcher.');
    await page.setViewportSize({ width: 1440, height: 900 });
    await block.hover();
    await block.getByRole('button', { name: 'Comment on block', exact: true }).click();
    const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = annotation.getByRole('combobox', { name: 'Message' });
    await input.fill('@');
    await page
      .getByRole('option', { name: /todo-agent/ })
      .first()
      .click();
    await input.pressSequentially(' add a gap above the switcher');
    await input.press('Enter');
    await until(() => agent.received().length === 1, 'one delivery to the agent');
    const message = String(agent.received()[0]!.message);
    expect(message).toContain(`Block ${paragraph}: The mockup sits against the switcher.`);
    const check = /tmt colab block props ([0-9a-f-]{36}) ([0-9a-f-]{36}) --set checked=true/.exec(
      message,
    );
    expect(check?.[1]).toBe(created.pageId);
    const todoId = check![2]!;
    expect(message).toContain('To-do: add a gap above the switcher\n');
    // The to-do appears on the page after the accepted send, with the agent and the thread.
    const listed = () =>
      (
        JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
          blocks: { id: string; type: string; props?: Record<string, unknown>; text?: string }[];
        }
      ).blocks.find((entry) => entry.id === todoId);
    await until(() => listed() !== undefined, 'the to-do block on the page', 60_000);
    expect(listed()).toMatchObject({
      type: 'todo',
      props: { assignee: 'todo-agent', checked: false },
    });
    const order = (
      JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
        blocks: { id: string }[];
      }
    ).blocks.map((entry) => entry.id);
    expect(order.indexOf(todoId)).toBe(order.indexOf(paragraph) + 1);
    const line = page.locator('.ask-todo-line');
    if (!(await line.isVisible()))
      await block.getByRole('button', { name: 'Open comment 1' }).click();
    await expect(line).toContainText('Added as a to-do · todo-agent');
    // The agent checks it the way the request says; the thread then says done.
    run(world, colab, [
      'block',
      'props',
      created.pageId,
      todoId,
      '--set',
      'checked=true',
      '--json',
    ]);
    await expect(line).toContainText('Done', { timeout: 60_000 });
    // One to-do, however often the page reads the accepted Ask.
    await page.reload();
    await expect(page.locator(`[data-block-id="${todoId}"]`)).toBeVisible();
    const todos = (
      JSON.parse(run(world, colab, ['block', 'ls', created.pageId, '--json'])) as {
        blocks: { type: string; deleted?: boolean }[];
      }
    ).blocks.filter((entry) => entry.type === 'todo' && !entry.deleted);
    expect(todos).toHaveLength(2);
    expect(agent.received()).toHaveLength(1);
  });
});

async function tabTo(
  page: import('@playwright/test').Page,
  target: import('@playwright/test').Locator,
) {
  await target.waitFor({ state: 'visible' });
  for (let i = 0; i < 100; i++) {
    if (await target.evaluate((node) => node === document.activeElement)) return;
    await page.keyboard.press('Tab');
  }
  await expect(target).toBeFocused();
}

for (const task of ['heading actions', 'annotation'] as const)
  test(`keyboard-only structured page: ${task}`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, 'block-keyboard');
      world.linkExtensions();
      const cli = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const created = cli(['page', 'create', '--title', 'Keyboard review', '--no-open']);
      for (const title of ['Overview', 'Details', 'Decisions'])
        cli(['block', 'insert', created.pageId, '--type', 'heading', '--text', title]);
      const paragraph = cli([
        'block',
        'insert',
        created.pageId,
        '--type',
        'paragraph',
        '--text',
        'Review the checklist.',
      ]).blockIds[0];
      cli(['block', 'insert', created.pageId, '--type', 'todo', '--text', 'Send the summary']);
      const page = await browser.context.newPage();
      await page.goto(new URL(created.path, door.address).href);
      const nav = page.getByRole('navigation', { name: 'Page outline' });
      if (task === 'heading actions') {
        // A wide page's outline control is the strip beside the always-collapsed side menu
        // (#6997); Enter floats its list, which keyboard focus keeps open.
        const toggle = nav.locator('.page-outline-toggle, .page-outline-strip');
        await tabTo(page, toggle);
        if ((await toggle.getAttribute('aria-expanded')) === 'false')
          await page.keyboard.press('Enter');
        await tabTo(page, nav.getByRole('button', { name: 'Details', exact: true }));
        await page.keyboard.press('Enter');
        const heading = page
          .locator('[data-block-id]')
          .filter({ has: page.getByRole('heading', { name: 'Details', exact: true }) });
        await expect(heading).toBeFocused();
        await page.keyboard.press('Shift+F10');
        // Progress is counted from to-dos (#6997): a heading is never marked done by hand.
        await expect(page.getByRole('menuitem', { name: 'Not progress' })).toBeVisible();
        await expect(page.getByRole('menuitem', { name: 'Mark as done' })).toHaveCount(0);
        await page.keyboard.press('End');
        const menu = page.getByRole('menu', { name: 'Block actions' });
        for (
          let i = 0;
          i < 20 && !(await menu.getAttribute('aria-activedescendant'))?.endsWith('progress-off');
          i++
        )
          await page.keyboard.press('ArrowUp');
        await expect(menu).toHaveAttribute('aria-activedescendant', /progress-off$/);
        await page.keyboard.press('Enter');
        const id = await heading.getAttribute('data-block-id');
        await expect
          .poll(() => cli(['block', 'get', created.pageId, id!]).block.props.progress)
          .toBe('off');
        // The same menu marks the H2 as a topic (#7243): it asks first, and the dialog is reached
        // and answered from the keys alone; removing the mark asks nothing.
        const pick = async (action: string) => {
          await expect(heading).toBeFocused();
          await page.keyboard.press('Shift+F10');
          for (
            let i = 0;
            i < 20 && !(await menu.getAttribute('aria-activedescendant'))?.endsWith(action);
            i++
          )
            await page.keyboard.press('ArrowDown');
          await expect(menu).toHaveAttribute('aria-activedescendant', new RegExp(`${action}$`));
          await page.keyboard.press('Enter');
        };
        await pick('topic-on');
        const ask = page.getByRole('dialog', { name: 'Mark “Details” as a topic?' });
        await expect(ask.getByRole('button', { name: 'Cancel' })).toBeFocused();
        await page.keyboard.press('Tab');
        await expect(ask.getByRole('button', { name: 'Mark as topic' })).toBeFocused();
        await page.keyboard.press('Enter');
        await expect(ask).toHaveCount(0);
        await expect
          .poll(() => cli(['block', 'get', created.pageId, id!]).block.props.topic)
          .toBe(true);
        await pick('topic-off');
        await expect(page.getByRole('dialog')).toHaveCount(0);
        await expect
          .poll(() => cli(['block', 'get', created.pageId, id!]).block.props.topic)
          .toBeUndefined();
        // Sections follow the page's own blocks at once (#6687), here and in another tab of the
        // owner: the heading that is not progress leaves the count.
        const other = await browser.context.newPage();
        await other.goto(new URL(created.path, door.address).href);
        const row = (view: typeof page, name: string) =>
          view
            .getByRole('navigation', { name: 'Page outline' })
            .getByRole('button', { name: new RegExp(`^${name}`) });
        // A wide page's outline is the strip (#7026): its float holds the rows and the summary. Only
        // reading it uses the pointer, whose press opens it (never toggles it shut); the actions
        // stay keyboard-only.
        const showOutline = async (view: typeof page) => {
          const strip = view.locator('.page-outline-strip');
          if ((await strip.getAttribute('aria-expanded')) !== 'true') await strip.hover();
          await expect(strip).toHaveAttribute('aria-expanded', 'true');
        };
        for (const view of [page, other]) {
          await showOutline(view);
          await expect(row(view, 'Details')).toBeVisible();
          await expect(row(view, 'Details').locator('.page-outline-section-count')).toHaveCount(0);
          // The strip drops the top total count (#7108); per-section progress stays on the row.
          await expect(view.locator('.page-outline-strip')).toHaveAccessibleName('Outline');
          await expect(view.locator('.page-outline-strip-total')).toHaveCount(0);
          await expect(row(view, 'Decisions').locator('.page-outline-section-count')).toContainText(
            '0/1',
          );
        }
        await page.getByRole('checkbox', { name: 'Send the summary' }).check();
        for (const view of [page, other]) {
          await showOutline(view);
          // Mechanical progress (#6997): its one to-do checked says 1/1, Done named in words.
          await expect(row(view, 'Decisions').locator('.page-outline-section-count')).toHaveText(
            '1/1, Done',
          );
          await expect(view.locator('.page-outline-strip')).toHaveAccessibleName('Outline');
          await expect(
            view
              .locator('.structured-section-heading')
              .filter({ hasText: 'Decisions' })
              .locator('.structured-section-count'),
          ).toHaveText('1/1');
        }
      } else {
        const outlineToggle = nav.locator('.page-outline-toggle, .page-outline-strip');
        await tabTo(page, outlineToggle);
        if ((await outlineToggle.getAttribute('aria-expanded')) === 'false')
          await page.keyboard.press('Enter');
        await tabTo(page, nav.getByRole('button', { name: 'Details', exact: true }));
        await page.keyboard.press('Enter');
        await expect(page.locator('[data-selected]')).toHaveCount(1);
        await expect(page.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(
          0,
        );
        const block = page.locator(`[data-block-id="${paragraph}"]`);
        await expect(block).not.toBeFocused();
        await block.focus();
        await page.keyboard.press('Shift+F10');
        const menu = page.getByRole('menu', { name: 'Block actions' });
        await expect(menu.getByRole('menuitem', { name: 'Comment', exact: true })).toBeVisible();
        await page.keyboard.press('Home');
        for (
          let i = 0;
          i < 20 && !(await menu.getAttribute('aria-activedescendant'))?.endsWith('comment');
          i++
        )
          await page.keyboard.press('ArrowDown');
        await expect(menu).toHaveAttribute('aria-activedescendant', /comment$/);
        await page.keyboard.press('Enter');
        const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
        await expectNewWindow(dialog, 'Annotate the block');
        await expect(dialog.locator('.annotation-quote')).toContainText('Review the checklist.');
        await page.keyboard.press('Escape');
        await expect(dialog).toHaveCount(0);
        await commentsClose(page, 'discussion').click();
        await block.focus();
        await page.keyboard.press('Enter');
        await expect(block.locator('[contenteditable="true"]')).toBeFocused();
        await page.keyboard.press('End');
        for (const _ of 'checklist.') await page.keyboard.press('Shift+ArrowLeft');
        // The page reads the selection on its selectionchange task: let the last one run before
        // Tab leaves the editor, as a person's next key would (it fails 3 in 5 on main without).
        await expect
          .poll(() =>
            page.evaluate(
              () => new Promise((done) => setTimeout(() => done(getSelection()?.toString()), 0)),
            ),
          )
          .toBe('checklist.');
        const annotate = page.getByRole('button', { name: 'Annotate', exact: true });
        await expect(annotate).toBeVisible();
        await page.keyboard.press('Tab');
        await expect(annotate).toBeFocused();
        await page.keyboard.press('Enter');
        await expect(dialog.locator('.annotation-quote')).toHaveText('checklist.');
      }
    });
  });

async function remoteEditPage(world: AcceptanceWorld, width: number) {
  const door = await startDoor(world);
  const { page } = await pairBrowser(world, 'typing-owner');
  await page.setViewportSize({ width, height: 844 });
  const { pageId, path } = JSON.parse(
    run(world, world.binaries.colab, [
      'page',
      'create',
      '--title',
      'Concurrent review',
      '--structured',
      '--no-open',
      '--json',
    ]),
  );
  const batch = (ops: object[]) =>
    run(
      world,
      world.binaries.colab,
      ['block', 'batch', pageId, '--file', '-', '--json'],
      JSON.stringify(ops),
    );
  return { page, batch, url: new URL(path, door.origin).href };
}

for (const width of [1440, 390]) {
  for (const surface of ['Chat', 'Comments', 'another block']) {
    test(`remote text and marks leave typing in ${surface} at ${width}`, async () => {
      await withWorld(async (world) => {
        const { page, batch, url } = await remoteEditPage(world, width);
        const id = crypto.randomUUID();
        const other = crypto.randomUUID();
        const base = 'Review this release.';
        batch([
          { op: 'insert', type: 'paragraph', id, text: base },
          { op: 'insert', type: 'paragraph', id: other, text: 'Notes: ' },
        ]);
        await page.goto(url);
        const paragraph = page.locator(`[data-block-id="${id}"]`);
        const editor = paragraph.locator('[contenteditable=true]');
        await paragraph.click();
        await expect(editor).toBeFocused();
        let field: Locator;
        if (surface === 'Chat') {
          await openChat(page);
          field = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
        } else if (surface === 'Comments') {
          await page.keyboard.press(textEnd);
          for (const _ of 'release.') await page.keyboard.press('Shift+ArrowLeft');
          await page.getByRole('button', { name: 'Annotate', exact: true }).click();
          field = page
            .getByRole('dialog', { name: 'Annotate selection' })
            .getByRole('combobox', { name: 'Message' });
        } else {
          const sibling = page.locator(`[data-block-id="${other}"]`);
          await sibling.click();
          field = sibling.locator('[contenteditable=true]');
        }
        await field.click();
        await page.keyboard.press(textEnd);
        await page.keyboard.type('ac');
        await page.keyboard.press('ArrowLeft');
        const readCaret = async () => {
          await expect(field).toBeFocused();
          return field.evaluate((node) => {
            const selection = node.ownerDocument.getSelection()!;
            return [
              node.contains(selection.anchorNode),
              selection.anchorOffset,
              selection.focusOffset,
            ];
          });
        };
        const before = await readCaret();
        expect(before[0]).toBe(true);
        const set = 'Check this release.';
        batch([{ op: 'text', id, base, set }]);
        await expect(paragraph).toContainText(set);
        expect(await readCaret()).toEqual(before);
        await page.keyboard.type('b');
        const middle = await readCaret();
        batch([{ op: 'text', id, format: { from: 0, to: 5, mark: 'bold', value: true } }]);
        await expect(paragraph.locator('strong')).toHaveText('Check');
        expect(await readCaret()).toEqual(middle);
        await page.keyboard.type('!');
        await expect(field).toHaveText(surface === 'another block' ? 'Notes: ab!c' : 'ab!c');
        await expect(paragraph).toContainText(set);
      });
    });
  }

  test(`remote insertion above the viewport preserves the reading position at ${width}`, async () => {
    await withWorld(async (world) => {
      const { page, batch, url } = await remoteEditPage(world, width);
      const items = Array.from({ length: 40 }, (_, i) => ({
        op: 'insert',
        id: crypto.randomUUID(),
        type: 'paragraph',
        text: `Line ${i}`,
      }));
      batch(items);
      await page.goto(url);
      const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
      const target = block(items[20]!.id);
      await target.evaluate((node) =>
        node.scrollIntoView({ block: 'center', behavior: 'instant' }),
      );
      await expect(target).toBeInViewport({ ratio: 1 });
      await expect(block(items[0]!.id)).not.toBeInViewport();
      const top = () => target.evaluate((node) => node.getBoundingClientRect().top);
      const before = await top();
      const id = crypto.randomUUID();
      batch([{ op: 'insert', id, type: 'paragraph', text: 'Earlier note', after: items[0]!.id }]);
      await expect(block(id)).toHaveText('Earlier note');
      expect(await top()).toBe(before);
    });
  });
}

test('remote deletion preserves typing until the person keeps or discards the draft', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { page } = await pairBrowser(world, 'concurrent-editor');
    const cli = (...args: string[]) => run(world, world.binaries.colab, [...args, '--json']);
    const created = JSON.parse(
      cli('page', 'create', '--title', 'Release checklist', '--structured', '--no-open'),
    );
    const insert = (text: string): string =>
      JSON.parse(cli('block', 'insert', created.pageId, '--type', 'paragraph', '--text', text))
        .blockIds[0];
    const first = insert('Review launch notes');
    const second = insert('Review rollback plan');
    await page.goto(new URL(created.path, door.address).href);
    const notice = page
      .getByRole('status')
      .filter({ hasText: 'This block was deleted while you were editing it.' });
    for (const [id, action] of [
      [first, 'Keep as a new block'],
      [second, 'Discard'],
    ] as const) {
      const block = page.locator(`[data-block-id="${id}"]`);
      await block.click();
      const editor = block.locator('[contenteditable=true]');
      await editor.press(textEnd);
      await page.keyboard.type(' today');
      cli('block', 'delete', created.pageId, id);
      await expect(notice).toBeVisible();
      await expect(editor).toBeFocused();
      await page.keyboard.type(' before noon');
      await expect(editor).toContainText(' today before noon');
      await page.getByRole('button', { name: action, exact: true }).click();
      await expect(notice).toHaveCount(0);
      await expect(block).toHaveCount(0);
      if (action === 'Keep as a new block') {
        const kept = page
          .locator('[contenteditable=true]')
          .filter({ hasText: 'Review launch notes today before noon' });
        await expect(kept).toBeFocused();
        await page.keyboard.type('.');
        const newId = await kept.evaluate((el) =>
          el.closest('[data-block-id]')!.getAttribute('data-block-id')!,
        );
        await expect
          .poll(() => JSON.parse(cli('block', 'get', created.pageId, newId)).block.base)
          .toBe('Review launch notes today before noon.');
      } else {
        await expect(page.locator('body')).not.toBeFocused();
        await page.reload();
        await expect(
          page.getByText('Review launch notes today before noon.', { exact: true }),
        ).toBeVisible();
        await expect(page.getByText('Review rollback plan today before noon')).toHaveCount(0);
      }
    }
    // An editor that holds nothing unsent is no draft (#6725): the block leaves with the toast.
    const opened = insert('Review the press note');
    const block = page.locator(`[data-block-id="${opened}"]`);
    await block.click();
    await expect(block.locator('[contenteditable=true]')).toBeFocused();
    cli('block', 'delete', created.pageId, opened);
    await expect(
      page.getByRole('status').filter({ hasText: 'The block was deleted.' }),
    ).toBeVisible();
    await expect(block).toHaveCount(0);
    await expect(notice).toHaveCount(0);
  });
});

// #6735: once the serve has combined a page's updates into a checkpoint, the page revision a tab
// computes never equals the serve's, and every batch waited 20 s for it in turn. Past that point a
// to-do check, among an agent's inserts and the person's typing, lands at once.
test('past a combine every batch lands at once', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { page } = await pairBrowser(world, 'combine-author');
    const colab = world.binaries.colab;
    const cli = (...args: string[]) => JSON.parse(run(world, colab, [...args, '--json']));
    const created = cli('page', 'create', '--title', 'Combined', '--structured', '--no-open') as {
      pageId: string;
      path: string;
    };
    const insert = (type: string, text: string) =>
      (
        cli('block', 'insert', created.pageId, '--type', type, '--text', text) as {
          blockIds: string[];
        }
      ).blockIds[0]!;
    const todo = insert('todo', 'Check me');
    const typed = insert('paragraph', 'Notes');
    // Close to the serve's combine point (50 updates on its writer stream) before the page opens.
    for (let n = 0; n < 44; n++) insert('paragraph', `Agent line ${n}`);
    await page.goto(new URL(created.path, door.address).href);
    const checked = () =>
      !!(cli('block', 'get', created.pageId, todo) as { block: { props?: { checked?: boolean } } })
        .block.props?.checked;
    for (let round = 0; round < 8; round++) {
      const block = page.locator(`[data-block-id="${typed}"]`);
      await block.click();
      await block.locator('[contenteditable=true]').press(textEnd);
      await page.keyboard.type(` w${round}`);
      await page.keyboard.press('Escape');
      insert('paragraph', `Agent round ${round}`);
      const was = checked();
      await page.locator(`[data-block-id="${todo}"]`).getByRole('checkbox').click();
      // Well under the 20 s the revision wait took, and with no saving line drawn.
      await expect.poll(checked, { timeout: 5_000 }).toBe(!was);
      await expect(page.getByRole('status').filter({ hasText: 'Saving your change' })).toHaveCount(
        0,
      );
    }
  });
});

test('typing at a block or cell byte limit keeps the last allowed key after reload', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'limited-author');
    world.linkExtensions();
    const cli = (args: string[], input?: string) => run(world, world.binaries.colab, args, input);
    const { pageId, path } = JSON.parse(
      cli(['page', 'create', '--title', 'Full fields', '--no-open', '--json']),
    );
    const paragraph = crypto.randomUUID(),
      table = crypto.randomUUID(),
      row = crypto.randomUUID();
    const almostFull = (bytes: number) =>
      '界'.repeat(Math.floor((bytes - 1) / 3)) + 'a'.repeat((bytes - 1) % 3);
    const longId = crypto.randomUUID();
    const longText = almostFull(40950) + ' last word';
    const blockText = almostFull(32626),
      cellText = almostFull(4096);
    cli(
      ['block', 'batch', pageId, '--file', '-', '--json'],
      JSON.stringify([
        { op: 'insert', type: 'paragraph', parent: 'root', id: paragraph, text: blockText },
        {
          op: 'insert',
          type: 'paragraph',
          parent: 'root',
          id: longId,
          after: paragraph,
          text: longText,
        },
        {
          op: 'insert',
          type: 'table',
          parent: 'root',
          id: table,
          after: paragraph,
          props: { columns: [{ id: 'task', name: 'Task' }] },
        },
        { op: 'table', action: 'add-row', id: table, row, cells: { task: cellText } },
      ]),
    );
    const page = await browser.context.newPage();
    await page.goto(new URL(path, door.address).href);
    for (const [target, initial, notice] of [
      [
        page.locator(`[data-block-id="${paragraph}"]`),
        blockText,
        'This edit is too large to save. Try removing a large selection, or use the block menu to delete the block or change its type. To edit its text from the CLI, use tmt colab block text.',
      ],
      [
        page.locator(`[data-cell-row="${row}"]`),
        cellText,
        'This cell is full. Move part of the text to another cell.',
      ],
    ] as const) {
      await target.click();
      const editor = page.locator('[contenteditable="true"]');
      await editor.press(textEnd);
      await editor.pressSequentially('XY');
      await expect(page.getByText(notice, { exact: true })).toBeVisible();
      await expect(editor).toHaveText(initial + 'X');
      await expect
        .poll(() => editor.evaluate((el) => el.ownerDocument.getSelection()?.anchorOffset))
        .toBe(initial.length + 1);
      await expect
        .poll(
          () => {
            const blocks = JSON.parse(cli(['block', 'ls', pageId, '--json'])).blocks as {
              id: string;
              text?: { s: string };
              cells?: Record<string, { s: string }>;
            }[];
            return initial === blockText
              ? blocks.find((b) => b.id === paragraph)?.text?.s
              : blocks.find((b) => b.id === row)?.cells?.task?.s;
          },
          { timeout: 30000 },
        )
        .toBe(initial + 'X');
      await page.reload();
      await expect(target).toHaveText(initial + 'X');
    }
    const long = page.locator(`[data-block-id="${longId}"]`);
    await long.click();
    const field = long.locator('[contenteditable="true"]');
    await field.press(textEnd);
    await field.pressSequentially('Z');
    await expect(
      page.getByText(
        'This edit is too large to save. Try removing a large selection, or use the block menu to delete the block or change its type. To edit its text from the CLI, use tmt colab block text.',
        {
          exact: true,
        },
      ),
    ).toBeVisible();
    await expect(field).toHaveText(longText);
    // The notice is keyed by its occurrence. The same node must remain through this burst.
    const notice = await page.getByText(/This edit is too large to save/).elementHandle();
    await field.press('Backspace');
    await expect(field).toHaveText(longText);
    await field.press(process.platform === 'darwin' ? 'Alt+Backspace' : 'Control+Backspace');
    await expect(field).toHaveText(longText);
    await field.press(textEnd);
    await field.press('Shift+ArrowLeft');
    await expect.poll(() => field.evaluate(() => getSelection()?.toString())).toBe('d');
    // Invoke the browser's Cut editing command (the same command as the menu).
    const cut = await field.evaluate((el) => {
      let selected: string | undefined;
      el.addEventListener(
        'cut',
        () => {
          selected = el.ownerDocument.getSelection()?.toString();
        },
        { capture: true, once: true },
      );
      el.ownerDocument.execCommand('cut');
      return selected;
    });
    expect(cut).toBe('d');
    await expect(field).toHaveText(longText);
    expect(await notice!.evaluate((el) => el.isConnected)).toBe(true);
    await page.reload();
    await expect(long).toHaveText(longText);
    expect(JSON.parse(cli(['block', 'get', pageId, longId, '--json'])).block.text.s).toBe(longText);
    await long.click();
    await field.press(textEnd);
    await field.press('ArrowLeft');
    await field.press('Enter');
    await expect(field).toBeFocused();
    await expect(field).toHaveText(longText);
    await field.press('Escape');
    await page.keyboard.press('Shift+F10');
    await page.getByRole('menuitem', { name: 'Turn into' }).click();
    await page.getByRole('menuitem', { name: 'Heading 2' }).click();
    await expect(long.getByRole('heading')).toHaveText(longText);
    await page.reload();
    await expect(long).toHaveText(longText);
    await long.click();
    await field.press(process.platform === 'darwin' ? 'Meta+a' : 'Control+a');
    await field.press('Backspace');
    await expect
      .poll(() => JSON.parse(cli(['block', 'get', pageId, longId, '--json'])).block.text.s)
      .toBe('');
    await page.keyboard.press('Escape');
    await page.keyboard.press('Shift+F10');
    await page.getByRole('menuitem', { name: 'Delete' }).click();
    await expect
      .poll(() =>
        JSON.parse(cli(['block', 'ls', pageId, '--json'])).blocks.some(
          (block: { id: string }) => block.id === longId,
        ),
      )
      .toBe(false);
  });
});

// A page icon (#6997) on the real binaries: set by the CLI, shown on the page, in the bar and the
// page list, changed by the owner's picker, and read back by the CLI with the page's to-dos.
test('a page icon reaches the page, the bar and the list, and the owner changes it', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'icon-owner');
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const created = cli(['page', 'create', '--title', 'Icon page', '--no-open']);
    for (const [label, props] of [
      ['First', { checked: true }],
      ['Second', {}],
    ] as const)
      cli([
        'block',
        'insert',
        created.pageId,
        '--type',
        'todo',
        '--text',
        label,
        '--props',
        JSON.stringify(props),
      ]);
    cli([
      'block',
      'insert',
      created.pageId,
      '--type',
      'paragraph',
      '--text',
      Array.from({ length: 40 }, (_, index) => `Release note ${index + 1}`).join('\n'),
    ]);
    cli(['page', 'icon', created.pageId, '🚀']);
    const summary = () =>
      cli(['ls', '--work']).pages.find((row: { pageId: string }) => row.pageId === created.pageId)
        ?.summary;
    expect(summary()).toMatchObject({ icon: '🚀', todoCount: { done: 1, total: 2 } });
    const page = await browser.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.goto(new URL(created.path, door.origin).href);
    const tile = page.locator('.page-mobile-title .page-icon-tile');
    await expect(tile).toHaveText('🚀');
    await expect(page.locator('.page-mobile-title:visible .page-meta-count')).toHaveText('1/2');
    const bar = page.locator('.tmt-ui-topbar');
    await expect(bar.getByRole('button', { name: 'Change page icon' })).toHaveCount(0);
    await tile.click();
    const picker = page.locator('.page-icon-picker');
    await picker.getByRole('searchbox', { name: 'Search emoji', exact: true }).fill('compass');
    await picker.getByRole('button', { name: '🧭 compass', exact: true }).click();
    await expect(tile).toHaveText('🧭');
    await expect(tile).toBeFocused();
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    await expect(bar.locator('.tmt-ui-shell-pill-icon')).toHaveText('🧭');
    await expect(bar.getByRole('button', { name: 'Change page icon' })).toHaveCount(0);
    await expect.poll(() => summary()?.icon, { timeout: 15_000 }).toBe('🧭');
    await backToPageList(page);
    await showAllPages(page);
    await expect(page.locator('.page-list-icon').first()).toHaveText('🧭');
    // The CLI clears it; the page follows.
    await page.goto(new URL(created.path, door.origin).href);
    cli(['page', 'icon', created.pageId, '--clear']);
    await expect(tile).toHaveAccessibleName('Add page icon');
    await expect(tile).toHaveCSS('border-top-style', 'dashed');
    expect(summary()?.icon).toBeUndefined();
  });
});
