import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import {
  backToComments,
  commentsClose,
  commentsRegion,
  discussionThread,
  openCard,
} from '../test/comments-region.js';
import { backToPageList, homeList } from '../test/home-list.js';
import { moreAction } from '../test/page-actions.js';
import { annotationInput, freePort, selectInRenderer } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

test.afterEach(disposeActiveWorlds);

const WORDS = 'A sentence that fills the page a little more. '.repeat(6);

/** Three open tabs: Plan and Notes, of blocks, and Article, a long HTML page. Plan shows. */
async function threeTabs(world: AcceptanceWorld) {
  const door = await startDoor(world, await freePort());
  const owner = await pairBrowser(world, 'owner', { talk: true });
  const agent = await world.startAgent('gui-claude');
  world.linkExtensions();
  const { TMT_AGENT: _, ...person } = world.env();
  const colab = async (...args: string[]) =>
    JSON.parse(
      (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }))
        .stdout,
    );
  const blocks = async (title: string) => {
    const ids = Array.from({ length: 40 }, () => randomUUID());
    const file = join(world.root, `${title}.json`);
    writeFileSync(
      file,
      JSON.stringify(
        ids.map((id, n) => ({
          op: 'insert',
          id,
          type: 'paragraph',
          text: `${title} ${n}. ${WORDS}`,
        })),
      ),
    );
    const page = await colab('create', '--title', title, '--no-open', '--structured');
    await colab('block', 'batch', page.pageId, '--file', file);
    return { id: page.pageId as string, path: page.path as string, title, ids };
  };
  const plan = await blocks('Plan');
  const notes = await blocks('Notes');
  const file = join(world.root, 'article.html');
  writeFileSync(
    file,
    `<h1>Article</h1>${Array.from({ length: 50 }, (_, n) => `<p id="p${n}">Passage ${n}. ${WORDS}</p>`).join('')}`,
  );
  const made = await colab(
    'create',
    '--title',
    'Article',
    '--no-open',
    '--html',
    '--reason',
    'A long HTML page',
    '--file',
    file,
  );
  const article = { id: made.pageId as string, title: 'Article' };

  const page = await owner.context.newPage();
  page.setDefaultTimeout(20_000);
  const url = new URL(plan.path, door.origin);
  url.searchParams.set('tabs', `-,${notes.id},${article.id}`);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(url.href);
  const live = () =>
    expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
      timeout: 20_000,
    });
  const block = (n: number) => page.locator(`[data-block-id="${plan.ids[n]}"]`);
  const passage = page.frameLocator('.frame-host iframe').locator('#p20');
  const press = async ({ id, title }: { id: string; title: string }) => {
    const tab = page.locator(`[data-document-tab="${id}"]`);
    if (await tab.isVisible()) return tab.click();
    await page.getByRole('button', { name: '3 tabs', exact: true }).click();
    await page
      .getByRole('dialog', { name: '3 tabs' })
      .getByRole('button', { name: title, exact: true })
      .click();
  };
  const show = async (to: { id: string; title: string }) => {
    await press(to);
    await expect(page).toHaveTitle(new RegExp(to.title));
    await live();
  };
  const thread = discussionThread(page);
  const comment = async (text: string) => {
    const compose = page.getByRole('dialog', { name: 'Annotate selection' });
    await (await annotationInput(compose)).fill(text);
    await compose.getByRole('button', { name: /^(Send|Comment)$/ }).click();
    await expect(thread).toContainText(text, { timeout: 20_000 });
    // A thread just sent goes back to the list with the next press on the page. One opened
    // from its card stays.
    await backToComments(page).click();
    await openCard(page, text);
    await expect(thread).toContainText(text);
  };
  const place = () => page.evaluate(() => Math.round(scrollY));

  return {
    page,
    colab,
    agent,
    plan,
    notes,
    article,
    block,
    passage,
    thread,
    live,
    press,
    show,
    comment,
    place,
  };
}

/** #9145: a tab gives its page back as it was left. A phone gets everything but the caret, which
 * would raise its keyboard. */
for (const { width, height, phone } of [
  { width: 1440, height: 900, phone: false },
  { width: 390, height: 844, phone: true },
]) {
  test(`a tab gives back the open discussion, ${width}px wide`, async () => {
    test.setTimeout(150_000);
    await withWorld(async (world) => {
      const {
        page,
        colab,
        plan,
        notes,
        article,
        block,
        passage,
        thread,
        live,
        press,
        show,
        comment,
      } = await threeTabs(world);
      // Two threads, made at the wide size.
      await live();
      await block(3).hover();
      await block(3).getByRole('button', { name: 'Comment on block', exact: true }).click();
      await comment('About the plan');
      await show(article);
      await expect(passage).toBeAttached();
      await selectInRenderer(page, '#p20');
      await page.getByTestId('selection-ask').click();
      await comment('About the article');
      await page.setViewportSize({ width, height });
      if (phone) {
        await touch(page);
        // The row of tabs has given way to its button.
        await expect(page.getByRole('button', { name: '3 tabs', exact: true })).toBeVisible();
      }

      // The open discussion, on a page of blocks and on an HTML page, also after a quick switch.
      await show(plan);
      await expect(thread).toContainText('About the plan');
      await show(notes);
      await expect(thread).toHaveCount(0);
      await show(article);
      await expect(thread).toContainText('About the article');
      await press(plan);
      await press(article);
      await expect(page).toHaveTitle(/Article/);
      await live();
      await expect(thread).toContainText('About the article');

      // Its thread was resolved meanwhile and left the list: the list, and no other thread.
      await show(notes);
      const [resolved] = (await colab('threads', plan.id)).threads;
      await colab('threads', 'resolve', plan.id, resolved.id);
      await show(plan);
      await expect(commentsRegion(page)).toBeVisible();
      await expect(thread).toHaveCount(0);

      // A panel that was closed stays closed.
      await commentsClose(page, 'discussion').click();
      await expect(commentsRegion(page)).toBeHidden();
      await show(notes);
      await show(plan);
      await expect(commentsRegion(page)).toBeHidden();
    });
  });

  if (!phone)
    test('a page that comes takes no key from what is being written', async () => {
      test.setTimeout(150_000);
      await withWorld(async (world) => {
        const { page, plan, notes, block, live, press, show } = await threeTabs(world);
        await live();
        const selected = page.locator('[data-block-id][data-selected]');
        const words = await block(20).textContent();
        const leave = {
          'selected blocks': async () => {
            await block(20).click();
            await page.keyboard.press('Escape');
            await expect(selected).toHaveCount(1);
          },
          'the caret': async () => {
            await block(20).click();
            await page.keyboard.press('End');
          },
        };
        const message = page.getByRole('combobox', { name: 'Message', exact: true });
        const search = page.getByRole('dialog', { name: 'Search TMT', exact: true });
        const field = search.getByRole('combobox', { name: 'Search TMT', exact: true });
        const write = {
          // A loading screen may take the box away, so the press and the way into it are one step of the
          // page.
          Chat: async () => {
            const tab = page.locator(`[data-document-tab="${plan.id}"]`);
            await tab.focus();
            const [at, box] = [await tab.elementHandle(), await message.elementHandle()];
            await page.evaluate(
              ([at, box]) => {
                (at as HTMLElement).click();
                (box as HTMLElement).focus();
              },
              [at, box],
            );
          },
          Search: async () => {
            await press(plan);
            await page.keyboard.press('ControlOrMeta+k');
            await expect(field).toBeFocused();
            await page.keyboard.type('Hello');
            await expect(field).toContainText('Hello');
          },
        };
        // Chat is open beside Notes, and stays so.
        await show(notes);
        await page
          .getByRole('group', { name: 'Page tools' })
          .getByRole('button', { name: 'Chat', exact: true })
          .click();
        await expect(message).toBeVisible();
        await show(plan);
        for (const [left, leaving] of Object.entries(leave))
          for (const [where, writing] of Object.entries(write)) {
            const what = `${left}, ${where}`;
            await leaving();
            await show(notes);
            await expect(message).toBeVisible();
            // Plan cannot come yet: what an opening asks first is not answered.
            let answer = () => {};
            const answered = new Promise<void>((resolve) => (answer = resolve));
            await page.route(/\/api\/(pages|session)$/, async (route) => {
              await answered;
              await route.fallback();
            });
            await writing();
            answer();
            await expect(page).toHaveTitle(/Plan/);
            await live();
            // The person has not noticed yet.
            await page.keyboard.press('Backspace');
            await page.keyboard.type('stray');
            if (where === 'Search') await expect(field, what).toContainText('Hellstray');
            await expect(selected, what).toHaveCount(0);
            await expect(page.locator('[data-block-id]'), what).toHaveCount(plan.ids.length);
            await expect(block(20), what).toHaveText(words!);
            await page.unrouteAll({ behavior: 'wait' });
            if (where === 'Search')
              await search.getByRole('button', { name: 'Close Search TMT', exact: true }).click();
            await expect(search).toBeHidden();
          }
      });
    });

  test(`a tab gives back the selected blocks and the caret, ${width}px wide`, async () => {
    test.setTimeout(150_000);
    await withWorld(async (world) => {
      const { page, colab, agent, plan, notes, block, live, show, place } = await threeTabs(world);
      await live();
      await page.setViewportSize({ width, height });
      if (phone) {
        await touch(page);
        // The row of tabs has given way to its button.
        await expect(page.getByRole('button', { name: '3 tabs', exact: true })).toBeVisible();
      }

      // Selected blocks, and the page does not move.
      await block(20).scrollIntoViewIfNeeded();
      await block(20).click();
      await page.keyboard.press('Escape');
      await page.keyboard.press('Shift+ArrowDown');
      const selected = page.locator('[data-block-id][data-selected]');
      await expect(selected).toHaveCount(2);
      let left = await place();
      await show(notes);
      await expect(selected).toHaveCount(0);
      await show(plan);
      await expect(selected).toHaveCount(2);
      expect(await selected.first().getAttribute('data-block-id')).toBe(plan.ids[20]);
      expect(await place()).toBe(left);
      // The keyboard goes to them, not to the tab.
      if (!phone) {
        await page.keyboard.press('Shift+ArrowDown');
        await expect(selected).toHaveCount(3);
      }

      // The caret inside a word: what is typed next lands there.
      const caretIn = async () => {
        // On its first line: Home goes to the start of the line that is drawn.
        await block(22).click({ position: { x: 60, y: 14 } });
        await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowLeft' : 'Home');
        for (let n = 0; n < 3; n++) await page.keyboard.press('ArrowRight');
      };
      const typing = () =>
        page.evaluate(
          () =>
            (document.activeElement as HTMLElement | null)?.isContentEditable === true &&
            document.activeElement!.closest<HTMLElement>('[data-block-id]')?.dataset.blockId,
        );
      await caretIn();
      expect(await typing()).toBe(plan.ids[22]);
      left = await place();
      await show(notes);
      await show(plan);
      expect(await place()).toBe(left);
      if (phone) expect(await typing()).toBe(false);
      else {
        await expect.poll(typing).toBe(plan.ids[22]);
        await page.keyboard.type('X');
        await expect(block(22)).toContainText('PlaXn 22.');
        expect(await place()).toBe(left);
      }

      // The block was deleted meanwhile: nothing is selected and nothing takes the caret.
      await block(24).click();
      await page.keyboard.press('Escape');
      await expect(selected).toHaveCount(1);
      await show(notes);
      await colab('block', 'delete', plan.id, plan.ids[24]!);
      await show(plan);
      await expect(block(24)).toHaveCount(0);
      await expect(selected).toHaveCount(0);
      if (phone) return;

      // An agent has locked the block meanwhile: it is not edited again.
      await caretIn();
      await show(notes);
      await promisify(execFile)(
        world.binaries.colab,
        ['block', 'lock', plan.id, plan.ids[22]!, '--json'],
        { env: world.env(agent.pane) },
      );
      await show(plan);
      await expect(page.locator('.block-lock-chip:visible')).toHaveCount(1);
      expect(await typing()).toBe(false);
      await promisify(execFile)(world.binaries.colab, ['block', 'unlock', plan.id, '--json'], {
        env: world.env(agent.pane),
      });
      await expect(page.locator('.block-lock-chip:visible')).toHaveCount(0);

      // The person had put the focus elsewhere on the page: the caret does not come back.
      await caretIn();
      await moreAction(page).focus();
      await show(notes);
      await show(plan);
      expect(await typing()).toBe(false);

      // A closed tab keeps nothing: the page opened behind the list starts as a new one.
      await caretIn();
      expect(await place()).toBeGreaterThan(0);
      await show(notes);
      const tab = page.locator(`[data-document-tab="${plan.id}"]`);
      await tab.hover();
      await tab.getByRole('button', { name: 'Close Plan', exact: true }).click();
      await expect(tab).toHaveCount(0);
      await page.evaluate(() => Object.assign(window, { sameWindow: true }));
      await backToPageList(page);
      await homeList(page)
        .getByRole('link', { name: 'Plan', exact: true })
        .first()
        .click({ modifiers: ['ControlOrMeta'] });
      await show(plan);
      expect(await page.evaluate(() => 'sameWindow' in window)).toBe(true);
      expect(await place()).toBe(0);
      expect(await typing()).toBe(false);
    });
  });
}

async function touch(page: Page) {
  const session = await page.context().newCDPSession(page);
  await session.send('Emulation.setTouchEmulationEnabled', { enabled: true });
  await expect.poll(() => page.evaluate(() => matchMedia('(pointer: coarse)').matches)).toBe(true);
}
