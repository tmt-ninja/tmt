import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import {
  composeChat,
  createPage,
  openChat,
  openPage,
  pageAddress,
  run,
  sendChat,
} from './harness/ask.js';
import { openNeedsYou, pageAction, pendingDot } from '../test/page-actions.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

test.afterEach(disposeActiveWorlds);

/** The real CLI's JSON answer. */
const colabJson = (world: AcceptanceWorld, args: string[]) =>
  JSON.parse(run(world, world.binaries.colab, [...args, '--json']));

/** A lead's Work page, a sub-lead's Work page under it and a plain page under that (#7314). */
function teamPages(world: AcceptanceWorld) {
  world.linkExtensions();
  const colab = (args: string[]) => colabJson(world, args);
  const lead = colab(['page', 'create', '--title', 'GUI squad', '--no-open']);
  colab(['page', 'set', lead.pageId, '--team', 'tmt-gui']);
  const sub = colab(['subpage', 'create', lead.pageId, '--title', 'Side panel and Chat']);
  const subId = (sub.childPage?.pageId ?? sub.childPage ?? sub.pageId) as string;
  colab(['page', 'set', subId, '--team', 'gui-4']);
  const note = colab(['subpage', 'create', subId, '--title', 'Composer notes']);
  const noteId = (note.childPage?.pageId ?? note.childPage ?? note.pageId) as string;
  colab(['block', 'insert', lead.pageId, '--type', 'todo', '--text', 'Review the team tree']);
  // A second Work page for the same team is refused by name.
  expect(() => colab(['page', 'set', noteId, '--team', 'gui-4'])).toThrow(/COLAB_TEAM_TAKEN/);
  return { lead, subId, noteId };
}

/** The address the app shows for a page, on the door `page` has open. */
const pageAt = (world: AcceptanceWorld, page: Page, id: string) =>
  new URL(pageAddress(colabJson(world, ['open', id])), page.url()).href;

test('Related links a team Work page and its sub-lead in both directions (#7314 Ⓐ Ⓒ)', async () => {
  await withWorld(async (world) => {
    const captures = process.env.COLAB_7314_CAPTURE_DIR ?? path.join(world.root, 'captures');
    fs.mkdirSync(captures, { recursive: true });
    const { lead, subId } = teamPages(world);
    const prompt = 'Should the team capture both themes?';
    colabJson(world, [
      'block',
      'insert',
      lead.pageId,
      '--type',
      'question',
      '--text',
      prompt,
      '--props',
      '{"kind":"short","state":"waiting","description":"The lead decides this."}',
    ]);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'team-owner');
    const page = await openPage(door, browser, lead);
    const related = page.locator('.related-pages');
    await expect(page.locator('[data-my-team]')).toHaveCount(0);
    await expect(related.getByRole('heading')).toContainText('Related');
    await expect(related.getByRole('link')).toHaveAccessibleName('Side panel and Chat Sub-page');
    const pending = pendingDot(page, 1);
    await expect(pending).toBeVisible();
    await openNeedsYou(page, pending);
    const waiting = page.getByRole('menuitem').filter({ hasText: prompt });
    await expect(waiting).toHaveAttribute('href', /anchor=block-[0-9a-f-]+$/);
    await waiting.click();
    const form = page.getByRole('group', { name: prompt, exact: true });
    await expect(form).toBeInViewport();
    await expect(form.getByRole('textbox', { name: 'Your answer' })).toBeFocused();
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await page.evaluate((value) => localStorage.setItem('tmt-ui-theme', value), theme);
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        await related.scrollIntoViewIfNeeded();
        const chip = (await related.getByRole('link').boundingBox())!;
        expect(chip.x).toBe((await related.boundingBox())!.x);
        const team = (await related.boundingBox())!;
        // A block's content box: its edges less its padding, as the page layout spec reads it.
        const block = await page
          .locator('[data-block-id]')
          .first()
          .evaluate((node) => {
            const rect = node.getBoundingClientRect();
            const style = getComputedStyle(node);
            const x = rect.left + parseFloat(style.paddingLeft);
            return { x, width: rect.right - parseFloat(style.paddingRight) - x };
          });
        expect(Math.abs(team.x - block.x), `${width}px Related start`).toBeLessThanOrEqual(1);
        expect(
          Math.abs(team.x + team.width - (block.x + block.width)),
          `${width}px Related end`,
        ).toBeLessThanOrEqual(1);
        await page.screenshot({
          path: path.join(captures, `7570-related-${width}-${theme}.png`),
        });
      }
    await page.setViewportSize({ width: 1440, height: 900 });
    await related.getByRole('link').click();
    await expect(page).toHaveURL(pageAt(world, page, subId));
    const up = related.getByRole('link', { name: 'GUI squad Parent' });
    await expect(up).toBeVisible();
    await expect(related.getByRole('link', { name: 'Composer notes Sub-page' })).toBeVisible();
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        await page.screenshot({ path: path.join(captures, `7314-c-up-${width}-${theme}.png`) });
      }
    await up.click();
    await expect(page).toHaveURL(pageAt(world, page, lead.pageId));
    await expect(page.locator('.page-mobile-title:visible h1')).toContainText('GUI squad');
    await expect(related.getByRole('link')).toHaveCount(1);
    await expect(related.getByRole('link')).toHaveAccessibleName('Side panel and Chat Sub-page');
    // The team tree follows the shared Work header: 24 px below the pill on desktop
    // and flush with the bottom of the bar on a phone.
    await page.goto(new URL('/page/?view=team', page.url()).href);
    const tree = page.locator('[data-team-tree]');
    await expect(tree.locator('.team-work-name > a')).toHaveText(['tmt-gui']);
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        await tree
          .getByRole('button', { name: /Show tmt-gui's team|Hide tmt-gui's team/ })
          .waitFor();
        const pill = (await page
          .locator('.tmt-ui-shell-bar:visible .tmt-ui-shell-open')
          .boundingBox())!;
        const bar = (await page.locator('.tmt-ui-shell-bar:visible').boundingBox())!;
        const head = (await page.locator('.work-frame > header:visible').boundingBox())!;
        if (width === 1440) {
          expect(head.y - (pill.y + pill.height), 'desktop gap below the pill').toBe(24);
        } else {
          expect(head.y, 'phone Work head').toBe(bar.y + bar.height);
        }
        await page.screenshot({ path: path.join(captures, `7314-b-tree-${width}-${theme}.png`) });
      }
    await tree.getByRole('button', { name: "Show tmt-gui's team" }).click();
    await expect(tree.locator('.team-work-name > a')).toHaveText(['tmt-gui', 'gui-4']);
    await expect(tree.locator('.team-work-row').last().getByRole('button')).toHaveCount(0);
    await tree.getByRole('link', { name: "Open gui-4's Work page" }).click();
    await expect(page).toHaveURL(pageAt(world, page, subId));
  });
});

test("a page under a team's Work page talks in that page's Chat, says where, and counts unread once (#7314)", async () => {
  await withWorld(async (world) => {
    const captures = process.env.COLAB_7314_CAPTURE_DIR ?? path.join(world.root, 'captures');
    fs.mkdirSync(captures, { recursive: true });
    const { lead, subId, noteId } = teamPages(world);
    const door = await startDoor(world);
    const agent = await world.startAgent('team-agent', { gated: true });
    const browser = await pairBrowser(world, 'team-owner', { talk: true });
    const first = await openPage(door, browser, lead);
    await expect(first.locator('.related-pages')).toBeVisible();
    const noteUrl = pageAt(world, first, noteId);
    const workUrl = pageAt(world, first, subId);
    await first.close();
    // The note opens directly in a fresh tab: its Chat finds the nearest Work page above it.
    const note = await browser.context.newPage();
    await note.goto(noteUrl);
    await openChat(note);
    await expect(note.locator('[data-team-chat]')).toHaveText(
      "This is gui-4's Chat, on Side panel and Chat. Everyone who can see that page sees it, and each turn says it was said here.",
    );
    const composed = await composeChat(note, agent, 'Is the composer note right?');
    await sendChat(note, composed);
    await expect.poll(() => agent.received().length).toBe(1);
    // The agent is told the Work page and where the turn was said.
    expect(composed.delivered()).toContain('Page: Side panel and Chat');
    expect(composed.delivered()).toContain(`Said on: page ${noteId}`);
    for (const theme of ['light', 'dark'] as const) {
      await note.emulateMedia({ colorScheme: theme });
      await note.screenshot({ path: path.join(captures, `7314-chat-note-1440-${theme}.png`) });
    }
    // The note leaves its Chat for Comments; the Work page opens in another tab before the answer.
    await (await pageAction(note, 'Comments')).click();
    await expect(note.getByTestId('chat-panel')).toBeHidden();
    const work = await browser.context.newPage();
    await work.goto(workUrl);
    const chat = (tab: typeof work) =>
      tab.locator('.tmt-side-rail').getByRole('button', { name: /^Chat(?: · Unread)?$/ });
    await expect(chat(work)).toHaveAccessibleName('Chat');
    fs.writeFileSync(`${agent.gate}/${agent.received()[0].requestId}.release`, '');
    // The answer is unread on the Work page, whose Chat it is, and not on the note as well.
    await expect(chat(work)).toHaveAccessibleName('Chat · Unread');
    await expect(chat(note)).toHaveAccessibleName('Chat');
    // The Work page's own Chat names no team notice and shows where the turn was said.
    await openChat(work);
    const panel = work.getByTestId('chat-panel');
    await expect(panel.locator(`[data-said-on="${noteId}"]`)).toHaveText('Said on Composer notes');
    await expect(work.locator('[data-team-chat]')).toHaveCount(0);
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark'] as const) {
        await work.setViewportSize({ width, height: 900 });
        await work.emulateMedia({ colorScheme: theme });
        await work.screenshot({
          path: path.join(captures, `7314-chat-work-${width}-${theme}.png`),
        });
      }
  });
});

// #7543 (Ben): on a team Work page, Related sat flush on a first topic. The space below Related is
// the page's own rhythm: one block gap above ${kind}, and above a first topic the
// space two topics keep between their surfaces.
test('Related keeps the page rhythm above a plain first block and a first topic (#7543)', async () => {
  await withWorld(async (world) => {
    const captures = process.env.COLAB_7543_CAPTURE_DIR ?? path.join(world.root, 'captures');
    fs.mkdirSync(captures, { recursive: true });
    const { lead } = teamPages(world);
    const colab = (args: string[]) => colabJson(world, args);
    const heading = colab(['page', 'create', '--title', 'Heading first', '--no-open']);
    colab(['subpage', 'create', heading.pageId, '--title', 'Details']);
    colab(['block', 'insert', heading.pageId, '--type', 'heading', '--text', 'First heading']);
    const core = colab(['page', 'create', '--title', 'Core squad', '--no-open']);
    colab(['page', 'set', core.pageId, '--team', 'tmt-core']);
    const review = colab(['subpage', 'create', core.pageId, '--title', 'Core review']);
    colab([
      'page',
      'set',
      review.childPage?.pageId ?? review.childPage ?? review.pageId,
      '--team',
      'core-1',
    ]);
    for (const [type, value, props] of [
      ['heading', 'Overview', '{"topic":true}'],
      ['paragraph', 'What the squad owns this week.', undefined],
      ['heading', 'Decisions', '{"topic":true}'],
      ['paragraph', 'What we settled.', undefined],
    ] as const)
      colab([
        'block',
        'insert',
        core.pageId,
        '--type',
        type,
        '--text',
        value,
        ...(props ? ['--props', props] : []),
      ]);
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'team-rhythm');
    for (const [kind, target] of [
      ['plain', lead],
      ['heading', heading],
      ['topic', core],
    ] as const) {
      const page = await openPage(door, browser, target);
      const related = page.locator('.related-pages');
      await expect(related.getByRole('link')).toHaveCount(1);
      for (const width of [1440, 901, 390])
        for (const theme of ['light', 'dark'] as const) {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme: theme });
          await page.evaluate((value) => localStorage.setItem('tmt-ui-theme', value), theme);
          await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
          if (kind === 'topic')
            await expect(page.locator('.structured-topic-surface')).toHaveCount(2);
          await expect(page.locator('[data-block-id]').first()).toBeVisible();
          const gaps = await page.evaluate(() => {
            const team = document.querySelector('.related-pages')!.getBoundingClientRect();
            const body = document.querySelector<HTMLElement>('.tmt-block-doc-body')!;
            const first = body.querySelector('[data-block-id]')!.getBoundingClientRect();
            const surfaces = [...body.querySelectorAll('.structured-topic-surface')].map((node) =>
              node.getBoundingClientRect(),
            );
            return {
              block: first.top - team.bottom,
              surface: surfaces.length ? surfaces[0]!.top - team.bottom : undefined,
              topics: surfaces.length > 1 ? surfaces[1]!.top - surfaces[0]!.bottom : undefined,
              blockGap: parseFloat(getComputedStyle(body).getPropertyValue('--tmt-block-gap')),
            };
          });
          if (kind !== 'topic')
            expect(gaps.block, `${width} ${theme}: one block gap above ${kind}`).toBe(
              gaps.blockGap,
            );
          else {
            expect(gaps.topics, `${width} ${theme}: topics stand apart`).toBeGreaterThan(0);
            expect(gaps.surface, `${width} ${theme}: Related stands apart as topics do`).toBe(
              gaps.topics,
            );
          }
          await page.screenshot({
            path: path.join(captures, `7543-${kind}-${width}-${theme}.png`),
          });
        }
      await page.close();
    }
  });
});

test('#7570 Back from a Related page restores the exact scroll position through the real door', async () => {
  await withWorld(async (world) => {
    const target = createPage(world, 'Reference notes', '<p id="target">Reference content</p>');
    const origin = createPage(
      world,
      'Reading list',
      `<a href="/page/${target.pageId}">Notes</a>${'<p>Reading list entry</p>'.repeat(100)}`,
    );
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'related-owner');
    const page = await openPage(door, browser, origin);
    const entries = page.frameLocator('iframe').locator('p');
    await expect(entries).toHaveCount(100);
    const chip = page
      .locator('.related-pages')
      .getByRole('link', { name: 'Reference notes Page link' });
    await expect(chip).toBeVisible();
    const original = page.url();
    await page.evaluate(() => window.scrollTo(0, 48));
    await expect.poll(() => page.evaluate(() => scrollY)).toBe(48);
    await expect(chip).toBeInViewport({ ratio: 1 });
    await chip.click();
    await expect(page.frameLocator('iframe').locator('#target')).toHaveText('Reference content');
    await page.goBack();
    await expect(page).toHaveURL(original);
    await expect(entries).toHaveCount(100);
    await expect(chip).toBeVisible();
    await expect.poll(() => page.evaluate(() => scrollY)).toBe(48);
  });
});
