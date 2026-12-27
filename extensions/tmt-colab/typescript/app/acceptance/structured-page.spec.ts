import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { expect, test } from '@playwright/test';
import { backToComments, discussionThread, openCard } from '../test/comments-region.js';
import { pageAction, sidePanelAtRest, commentsAction } from '../test/page-actions.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { createPage, freePort, openChat, run } from './harness/ask.js';
import { pageTest } from './harness/page-journey.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { until } from './harness/process.js';
import { text } from '../src/strings.js';
import { topmostAtViewerCorner } from '../test/layer-order.js';
import { capturePath } from '../e2e/captures.js';
import { selectBlockByFocus, textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);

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

    const sectionState = (await status.getAttribute('title'))!;
    for (const [width, height] of [
      [1000, 900],
      [390, 844],
    ] as const) {
      await page.setViewportSize({ width, height });
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      // The page's tab, or a phone's title, names it; its state stands at the other end (#8814).
      const named =
        width === 390 ? bar.locator('.tmt-ui-topbar-title-current') : bar.getByRole('tab');
      await expect(named).toContainText('Shell polish');
      await expect(named).toBeVisible();
      const chip = bar.locator('.page-state-chip');
      await expect(chip).toHaveAttribute('title', sectionState);
      await expect(chip.locator('.page-bar-status-count')).toHaveText('4/8');
      await expect(chip.locator('.page-bar-status-count')).toBeVisible();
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
    await expect(meta.locator('.page-meta-owner')).toHaveText('Owner ' + author.name);
    await (await pageAction(page, 'About this page')).click();
    await expect(page.locator('.page-attribution dt').first()).toHaveText('Owner');
    await expect(page.locator('.page-attribution dd').first()).toHaveText(author.name);
    await page.getByRole('button', { name: 'Close About this page', exact: true }).click();
    await expect(meta.locator('.page-meta-count')).toHaveText('2/18');
    await expect(meta.locator('.page-meta-state')).toBeVisible();
    await expect(meta.locator('.page-meta-label.tmt-ui-chip')).toHaveText('#spec');
    await expect(shellBar).toHaveAttribute('data-flat-topbar', 'flat');
    // The meta row's chip names the project; the bar has no project crumb (Ben, 12-02).
    const crumb = shellBar.locator('.colab-crumb-group, .colab-path-project');
    await expect(crumb).toHaveCount(0);
    const state = (await meta.locator('.page-meta-state').getAttribute('title'))!;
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
          // Cover the text under the sticky row even before the first scroll event.
          const paper = await shell.evaluate((node) => getComputedStyle(node).backgroundColor);
          await expect(outline).toHaveCSS('background-color', paper);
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
        // The page's author is a plain fixture agent: Remote reports its activity as unknown, and the
        // pill names that state (#7157).
        await expect(
          shellBar.getByRole('button', { name: /release-board-author is in an unknown state$/ }),
        ).toBeVisible();
        const chip = shellBar.locator('.page-state-chip');
        await expect(chip).toHaveAttribute('title', state);
        await expect(chip.locator('.page-bar-status-count')).toHaveText('2/18');
        await expect(chip.locator('.page-bar-status-count')).toBeVisible();
        // The page's tab names it, or a phone's title beside the tabs button (#8814).
        const phoneTitle = shellBar.locator('.tmt-ui-topbar-title-current');
        if (width === 390) {
          await expect(phoneTitle).toContainText(title);
          await expect(phoneTitle).toBeVisible();
          await expect(phoneTitle).toHaveCSS('background-color', /^rgb\(/u);
        } else {
          await expect(phoneTitle).toBeHidden();
          await expect(shellBar.getByRole('tab')).toHaveAttribute('title', title);
        }
        // Scrolled, the bar stays bare (Ben, 12-02): content passes under it, and only what names the
        // page or its state has a fill of its own.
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
        // Once the title leaves, the same action moves into the bare bar.
        await expect(shellBar.getByRole('button', { name: text.more, exact: true })).toBeVisible();
        await expect(page.getByRole('button', { name: text.more, exact: true })).toHaveCount(1);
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
    // A block has its comment button while the pointer is on it (#9243).
    const commentOn = async (id: string) => {
      await stage.locator(`[data-block-id="${id}"]`).hover({ position: { x: 24, y: 8 } });
      const button = stage.locator(`[data-block-id="${id}"] > .structured-comment-action button`);
      await expect(button).toBeAttached();
      return (await button.boundingBox())!.x;
    };
    for (const id of Object.values(ids)) await commentOn(id);

    for (const width of [1440, 1280, 1512, 1920, 2560]) {
      await page.setViewportSize({ width, height: 1000 });
      await expect(shell.locator('.tmt-side-rail .page-outline[data-strip]')).toBeVisible();
      const commentLeft: Record<string, number> = {};
      for (const [kind, id] of Object.entries(ids)) commentLeft[kind] = await commentOn(id);
      await page.mouse.move(0, 0);
      await page.evaluate(() => scrollTo(0, 0));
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
                inherited: style.getPropertyValue('--colab-comment-inline'),
              },
            ];
          }),
        );
        return {
          workspace: edge('.workspace:has(.structured-layout)'),
          rail: edge('.tmt-side-rail'),
          strip: edge('.tmt-side-rail .page-outline[data-strip]'),
          actions: edge('.page-title-row > .page-header-actions'),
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
      near(rail.left, workspace.right + 8, 'space before the tools');
      near(strip.left + strip.right, rail.left + rail.right, 'strip centred on the rail');
      near(strip.right - strip.left, 46, 'strip width');
      near(track.right - track.left, 884, '800px column with handles and marker lane');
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
        near(commentLeft[type]!, content.right + 4, `${type} comment lane start`);
        // On the block it would style everything inside again with each change of width (#9128).
        expect(box.inherited, `${type} passes no lane offset to what it holds`).toBe('');
      }
      // The title, icon and blocks start at the same reading gutter.
      expect(titleRow.left).toBe(content.left);
      near(titleRow.right, track.right, 'title row end');
      expect(tile.left).toBe(content.left);
      near(tile.right - tile.left, 64, 'icon tile width');
      near(title.left, tile.right + 16, 'H1 start after the icon tile');
      near(title.right, rects.actions.left - 16, 'H1 ends before the page actions');
      near(rects.actions.right, track.right, 'page actions end');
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
      await expect(stage).toHaveCSS('width', '884px');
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
      ['/page/', '.work-frame[data-work-home]'],
      ['/page/work/list', 'section[data-page-list]'],
      ['/page/templates', '.templates-page'],
      ['/page/settings', '.colab-settings'],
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
      await (await commentsAction(page)).click();
      await expect(page.locator('.tmt-side-panel[aria-label="Page panel"]')).toBeVisible();
      await sidePanelAtRest(page);
      await page.getByRole('button', { name: 'Image 1: open viewer' }).press('Enter');
      const viewer = page.getByRole('dialog', { name: 'Release sketch' });
      await expect(viewer).toBeVisible();
      expect(await viewer.evaluate(topmostAtViewerCorner)).toBe('viewer');
    });
  });

// Ben (12-02): a Colab page reserves no bar background and names no project in the bar, on HTML
// pages as on block pages. Scrolled, the title and More join the pill.
test('an HTML page in a project has a bare bar, no project crumb and one reachable More', async () => {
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
    const expectBare = async (scrolled = false) => {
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
      const location = scrolled ? shellBar : page.locator('.page-title-row');
      await expect(location.getByRole('button', { name: text.more, exact: true })).toBeVisible();
      await expect(page.getByRole('button', { name: text.more, exact: true })).toHaveCount(1);
    };
    for (const width of [1440, 390])
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
        await page.goto(new URL(created.path, door.origin).href);
        await expect(page.frameLocator('iframe').first().locator('h1')).toHaveText('Bare bar page');
        await expectBare();
        const phoneTitle = shellBar.locator('.tmt-ui-topbar-title-current');
        await expect(phoneTitle).toBeHidden();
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
        await expectBare(true);
        // Scrolled, the page's tab names it, or a phone's title on a fill of its own (#8814), as on a
        // block page: nothing unbacked sits over the page (lead, 12-02).
        if (width === 390) {
          await expect(phoneTitle).toHaveText('LAUNCH-1 Bare bar page');
          await expect(phoneTitle).toBeVisible();
          await expect(phoneTitle).toHaveCSS('background-color', /^rgb\(/u);
        } else {
          await expect(phoneTitle).toBeHidden();
          await expect(shellBar.getByRole('tab')).toHaveAttribute('title', 'Bare bar page');
        }
        // Scrolled, that row and the edge meter step away too (lead, 12-02): the bar's state chip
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
    const target = crypto.randomUUID();
    const context = Array.from({ length: 32 }, (_, i) => ({
      op: 'insert',
      id: crypto.randomUUID(),
      type: 'paragraph',
      text: `Context ${i + 1}`,
    }));
    cli(
      ['block', 'batch', destination.pageId, '--file', '-'],
      JSON.stringify([
        ...context,
        { op: 'insert', id: target, type: 'paragraph', text: 'Release notes' },
      ]),
    );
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
    // Follow the rendered cross-page URL without the original tab's click handler.
    const href = await link.getAttribute('href');
    expect(href).toMatch(new RegExp(`#block-${target}$`));
    const fresh = await browser.context.newPage();
    await fresh.setViewportSize({ width: 1280, height: 600 });
    await fresh.goto(new URL(href!, page.url()).href);
    const arrived = fresh.locator(`[data-block-id="${target}"]`);
    await expect(arrived).toHaveText('Release notes');
    await expect(arrived).toBeInViewport();
    await expect(fresh.locator(`[data-block-id="${context[0]!.id}"]`)).not.toBeInViewport();
    await fresh.close();
    await page.bringToFront();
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
      // A drawing is measured in a document of its own (#9083): every frame tells the page.
      const page = window.top as typeof window & {
        diagramMeasurementFonts?: Record<string, string>;
      };
      const fonts = (page.diagramMeasurementFonts ??= {});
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
      const thread = discussionThread(page);
      await expect(thread).toContainText('ask-reply:');
      const reply = thread.getByRole('combobox', { name: 'Message', exact: true });
      await expect(reply).not.toContainText('This diagram could not be drawn');
      if (!authored) {
        await expect(reply).toHaveText('');
        await expect(page.getByRole('option')).toHaveCount(0);
        await backToComments(page).click();
        await openCard(page);
        await expect(reply).toHaveText('');
      }
      await page.close();
    }
    expect(creator.received()).toHaveLength(1);
    expect(other.received()).toHaveLength(1);
  });
});
