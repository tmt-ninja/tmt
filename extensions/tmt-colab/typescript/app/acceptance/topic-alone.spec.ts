import { mkdirSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import {
  annotationInput,
  composeChat,
  composerText,
  createPage,
  freePort,
  openChat,
  run,
  sendChat,
} from './harness/ask.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { until } from './harness/process.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9479: a topic opens at its own address, with only what is in it, and its Chat goes to its own agent.
test.afterEach(disposeActiveWorlds);

const captures = process.env.COLAB_9479_CAPTURE_DIR;
/** Optional look capture: both widths and themes. */
async function capture(page: Page, name: string) {
  if (!captures) return;
  mkdirSync(captures, { recursive: true });
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
      await page.waitForTimeout(600);
      await page.screenshot({ path: path.join(captures, `${name}-${width}-${theme}.png`) });
    }
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.evaluate(() => delete document.documentElement.dataset.theme);
}

for (const pageStore of [false, true])
  test(`a topic at its own address has its own Chat${pageStore ? ' on the page store' : ''}`, async () => {
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const pageAgent = await world.startAgent('page-agent');
        const topicAgent = await world.startAgent('topic-agent');
        const { context } = await pairBrowser(world, 'topic', { talk: true });
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const made = cli('create', '--title', 'The page', '--structured', '--no-open') as {
          pageId: string;
          path: string;
        };
        run(world, world.binaries.colab, ['set', made.pageId, '--owner', pageAgent.name]);
        const add = (type: string, words: string): string =>
          cli('block', 'insert', made.pageId, '--type', type, '--text', words).blockIds[0];
        add('paragraph', 'Before the topic');
        const topic = add('heading', 'Billing');
        const last = add('paragraph', 'Last words');
        add('heading', 'Another section');
        cli('block', 'topic', made.pageId, topic);
        const agent = JSON.stringify({ id: topicAgent.id, name: topicAgent.name });
        cli('block', 'props', made.pageId, topic, '--set', `owner=${agent}`);

        const code = `T-${topic.replaceAll('-', '').slice(0, 6).toUpperCase()}`;
        const at = (address: string) => new URL(address, `${door.address}/`).href;
        const page = await context.newPage();
        const errors: string[] = [];
        page.on('pageerror', (error) => errors.push(error.message));
        const block = page.locator(`[data-block-id="${last}"]`);
        const alone = async () => {
          await expect(block).toBeVisible();
          await expect(page.locator('h1')).toContainText('Billing');
          await expect(page.getByText('Before the topic')).toHaveCount(0);
          await expect(page.getByText('Another section')).toHaveCount(0);
          expect(new URL(page.url()).pathname).toBe(`/page/${code}`);
        };
        // Any letter case; the address keeps the code, also when it is read again.
        await page.goto(at(`/page/${code.toLowerCase()}`));
        await alone();
        await page.reload();
        await alone();
        // Links from before lead there.
        for (const old of ['/colab/p/', '/p/']) {
          await page.goto(at(old + code));
          await alone();
        }

        // A link on another page opens it in place, in any letter case and in its older forms.
        const links = [`/page/${code}`, `/page/${code.toLowerCase()}`, `/colab/p/${code}`];
        const other = createPage(
          world,
          'Links to a topic',
          links.map((href, at) => `<p><a href="${href}">Link ${at}</a></p>`).join(''),
        );
        for (const [index] of links.entries()) {
          await page.goto(at(other.path));
          await page
            .frameLocator('.frame-host iframe')
            .getByRole('link', { name: `Link ${index}` })
            .click();
          await alone();
        }

        // Its Chat asks its own agent without a word about it, and the page's knows nothing of it.
        await openChat(page);
        const panel = page.getByTestId('chat-panel');
        const input = await annotationInput(panel);
        await expect.poll(() => composerText(input)).toContain(`@${topicAgent.name}`);
        const first = await sendChat(page, await composeChat(page, topicAgent, 'About billing'));
        await until(() => topicAgent.received().length === 1, 'the first turn delivered');
        expect(first.delivered()).toContain('About billing');
        expect(first.delivered()).toContain(topic);
        await page.reload();
        await openChat(page);
        await expect(panel.getByText('About billing').first()).toBeVisible();
        await sendChat(page, await composeChat(page, topicAgent, 'And one more'));
        await until(() => topicAgent.received().length === 2, 'the second turn delivered');
        expect(pageAgent.received()).toHaveLength(0);
        await expect(panel.getByTestId('comment-entry')).toHaveCount(2);
        await capture(page, 'chat');
        // A message that is not sent stays with the topic.
        await (await annotationInput(panel)).fill('Not sent yet');

        // The page has its own Chat and its own agent.
        const whole = await context.newPage();
        await whole.goto(at(made.path));
        await expect(whole.getByText('Before the topic')).toBeVisible();
        await openChat(whole);
        const pageChat = whole.getByTestId('chat-panel');
        const pageInput = await annotationInput(pageChat);
        await expect.poll(() => composerText(pageInput)).toContain(`@${pageAgent.name}`);
        expect(await composerText(pageInput)).not.toContain('Not sent yet');
        await expect(pageChat.getByTestId('comment-entry')).toHaveCount(0);
        await sendChat(whole, await composeChat(whole, pageAgent, 'About the page'));
        await until(() => pageAgent.received().length === 1, "the page's turn delivered");
        expect(topicAgent.received()).toHaveLength(2);
        await expect(whole.getByText('About the page').first()).toBeVisible();
        await expect(panel.getByTestId('comment-entry')).toHaveCount(2);

        // Its board is its own: the page's Chat has another one.
        const board = async (tab: Page) => {
          await tab.getByRole('button', { name: 'Whiteboard', exact: true }).click();
          const hands = tab.getByRole('button', { name: 'Give to agent', exact: true });
          await expect(hands).toBeEnabled({ timeout: 30_000 });
        };
        await whole.bringToFront();
        await board(whole);
        await whole.locator('.excalidraw-container').focus();
        await whole.keyboard.press('2');
        const surface = (await whole.locator('.board-surface').boundingBox())!;
        await whole.mouse.move(surface.x + 150, surface.y + 150);
        await whole.mouse.down();
        await whole.mouse.move(surface.x + 260, surface.y + 220, { steps: 4 });
        await whole.mouse.up();
        const items = (tab: Page) =>
          tab.evaluate(
            () =>
              (
                window as unknown as { tmtBoard?: { items(): { items: unknown[] } } }
              ).tmtBoard?.items().items.length,
          );
        await expect.poll(() => items(whole)).toBe(1);
        await board(page);
        await expect.poll(() => items(page)).toBe(0);
        await expect(page.getByText('This Chat’s board')).toBeVisible();
        for (const tab of [whole, page]) {
          await tab
            .locator('.board-dock')
            .getByRole('button', { name: 'Close the whiteboard' })
            .click();
          await expect(tab.locator('.board-dock')).toHaveCount(0);
        }
        await whole.bringToFront();

        // The menu of the topic opens it, and its link is the address.
        await context.grantPermissions(['clipboard-read', 'clipboard-write']);
        const onPage = whole.locator(`[data-block-id="${topic}"]`);
        const menu = async (item: string) => {
          await onPage.hover({ position: { x: 20, y: 10 } });
          await onPage.getByRole('button', { name: 'Topic actions' }).click();
          await whole.getByRole('menuitem', { name: item, exact: true }).click();
        };
        await menu('Copy link');
        await expect
          .poll(() => whole.evaluate(() => navigator.clipboard.readText()))
          .toBe(at(`/page/${code}`));
        await expect(whole.getByText('Topic link copied.')).toBeVisible();
        await whole
          .locator('.tmt-side-panel')
          .getByRole('button', { name: /^Close/ })
          .click();
        await expect(pageChat).toBeHidden();
        await onPage.hover({ position: { x: 20, y: 10 } });
        await onPage.getByRole('button', { name: 'Topic actions' }).click();
        await capture(whole, 'menu');
        await whole.keyboard.press('Escape');
        await menu('Open on its own');
        await expect(whole.getByText('Before the topic')).toHaveCount(0);
        await expect(whole.locator(`[data-block-id="${last}"]`)).toBeVisible();
        expect(new URL(whole.url()).pathname).toBe(`/page/${code}`);
        await whole.goBack();
        await expect(whole.getByText('Before the topic')).toBeVisible();

        // Back in the topic: what was not sent is there, and what is typed is the page's.
        await page.bringToFront();
        await page.reload();
        await openChat(page);
        const kept = await annotationInput(panel);
        await expect.poll(() => composerText(kept)).toContain('Not sent yet');
        await block.getByText('Last words').click();
        await block.locator('[contenteditable="true"]').first().press(textEnd);
        await page.keyboard.type(' and more');
        await expect(whole.locator(`[data-block-id="${last}"]`)).toHaveText('Last words and more');

        // The page by its name, and back.
        await page.getByRole('link', { name: 'The page', exact: true }).last().click();
        await expect(page.getByText('Before the topic')).toBeVisible();
        await page.goBack();
        await alone();
        expect(errors).toEqual([]);
      },
      undefined,
      { pageStore },
    );
  });

// What is done in a topic is about the topic, and stays in it.
for (const pageStore of [false, true])
  test(`a topic on its own changes nothing outside it${pageStore ? ' on the page store' : ''}`, async () => {
    test.setTimeout(240_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const agent = await world.startAgent('topic-agent');
        const { context } = await pairBrowser(world, 'here', { talk: true });
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const { pageId, path: address } = cli(
          'create',
          '--title',
          'The page',
          '--structured',
          '--no-open',
        ) as { pageId: string; path: string };
        const add = (type: string, words: string): string =>
          cli('block', 'insert', pageId, '--type', type, '--text', words).blockIds[0];
        const outside = add('paragraph', 'Outside');
        const topic = add('heading', 'Billing');
        const last = add('paragraph', 'Last words');
        cli('block', 'topic', pageId, topic);
        cli(
          'block',
          'props',
          pageId,
          topic,
          '--set',
          `owner=${JSON.stringify({ id: agent.id, name: agent.name })}`,
        );
        type Kept = {
          id: string;
          type: string;
          parent?: string;
          text?: unknown;
          deleted?: unknown;
        };
        const kept = (): Kept[] => cli('block', 'ls', pageId, '--all').blocks;
        const at = (to: string) => new URL(to, `${door.address}/`).href;
        const alone = at(`/page/T-${topic.replaceAll('-', '').slice(0, 6).toUpperCase()}`);
        const undo = 'ControlOrMeta+z';
        const page = await context.newPage();
        await page.goto(alone);
        const block = page.locator(`[data-block-id="${last}"]`);
        await expect(block).toBeVisible();

        await test.step('its code stands above its title, as a page number does', async () => {
          const row = page.locator('.page-title-row h1');
          for (const width of [390, 1440]) {
            await page.setViewportSize({ width, height: 900 });
            // Both in one reading, once the page has this width. The title is measured by its
            // letters: the button around them reaches out for its hover.
            await expect
              .poll(() =>
                row.evaluate((heading) => {
                  const code = heading.querySelector('.page-title-number')!;
                  const letters = document.createRange();
                  letters.selectNodeContents(code.nextElementSibling!);
                  const [above, title] = [code, letters].map((part) =>
                    part.getBoundingClientRect(),
                  );
                  return {
                    width: innerWidth,
                    title: letters.toString(),
                    above: above!.bottom <= title!.top,
                    aligned: Math.abs(above!.left - title!.left) <= 1,
                  };
                }),
              )
              .toEqual({ width, title: 'Billing', above: true, aligned: true });
          }
        });

        await test.step('its menu is about the topic', async () => {
          await page.getByRole('button', { name: 'More', exact: true }).click();
          const items = page.getByRole('menuitem');
          // The topic's own deleted blocks are listed too, once the page store has said so.
          await expect
            .poll(async () =>
              (await items.allTextContents())
                .map((name) => name.trim())
                .filter((name) => !name.startsWith('Remote') && name !== 'Removed blocks…'),
            )
            // With how many the topic has of each: its page's are not counted.
            .toEqual(['Comments0', 'To-dos0', 'Resources0', 'Open the page', 'Rename…']);
          await expect(page.getByRole('button', { name: 'Share', exact: true })).toHaveCount(0);
          await capture(page, 'more');
          await items.filter({ hasText: 'Open the page' }).click();
          await expect(page.getByText('Outside')).toBeVisible();
          await page.goBack();
          await expect(page.getByText('Outside')).toHaveCount(0);
          await expect(block).toBeVisible();
        });

        const images = page.locator('[data-block-id] img');
        await test.step('a file is in the topic, after Undo and Redo and a reload too', async () => {
          await block.getByText('Last words').click();
          await block.evaluate((element) => {
            const png =
              'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEklEQVR4nGP4z8DwnwEJMOAQBACsjQf5o4qoqgAAAABJRU5ErkJggg==';
            const bytes = Uint8Array.from(atob(png), (char) => char.charCodeAt(0));
            const clipboardData = new DataTransfer();
            clipboardData.items.add(new File([bytes], 'dots.png', { type: 'image/png' }));
            element
              .querySelector('[contenteditable="true"]')!
              .dispatchEvent(
                new ClipboardEvent('paste', { clipboardData, bubbles: true, cancelable: true }),
              );
          });
          const inTopic = () =>
            kept()
              .filter(({ type, deleted }) => type === 'image' && !deleted)
              .map(({ parent }) => parent);
          await expect.poll(inTopic, { timeout: 30_000 }).toEqual([topic]);
          await expect(images).toHaveCount(1);
          await page.keyboard.press(undo);
          await expect.poll(inTopic).toEqual([]);
          await page.keyboard.press('ControlOrMeta+Shift+z');
          await expect.poll(inTopic).toEqual([topic]);
          await page.reload();
          await expect(images).toHaveCount(1);
        });

        await test.step('Undo leaves alone what has left the topic', async () => {
          await block.getByText('Last words').click();
          await block.locator('[contenteditable="true"]').press(textEnd);
          await page.keyboard.press('Enter');
          await page.keyboard.type('Made here');
          const made = page.locator('[data-block-id]').filter({ hasText: /^Made here$/ });
          await expect.poll(() => JSON.stringify(kept())).toContain('Made here');
          const id = (await made.getAttribute('data-block-id'))!;
          await page.keyboard.press('Escape');
          cli('block', 'move', pageId, id, '--parent', 'root', '--after', outside);
          await expect(made).toHaveCount(0);
          const before = JSON.stringify(kept());
          await page.keyboard.press(undo);
          await expect(page.getByText('That block is no longer in this topic.')).toBeVisible();
          expect(JSON.stringify(kept())).toBe(before);
        });

        await test.step('an unsent text of the page is offered on the page only', async () => {
          const whole = await context.newPage();
          for (const tab of [page, whole])
            await tab.addInitScript(() => {
              addEventListener('colab:block-drafts-offered', (event) =>
                Object.assign(window, {
                  offered: (event as CustomEvent<{ count: number }>).detail.count,
                }),
              );
              addEventListener('colab:block-draft-durable', () =>
                Object.assign(window, { durable: true }),
              );
            });
          const offered = (tab: Page) =>
            tab.evaluate(() => (window as Window & { offered?: number }).offered);
          await whole.goto(at(address));
          const text = whole.locator(`[data-block-id="${outside}"]`);
          await expect(text).toBeVisible();
          await restartColab(world, door, async () => {
            await expect(whole.locator('[data-attention="reconnecting"]').first()).toBeAttached({
              timeout: 30_000,
            });
            await text.click();
            await text.locator('[contenteditable="true"]').press(textEnd);
            await whole.keyboard.type(' unsent');
            await whole.waitForFunction(() => (window as Window & { durable?: boolean }).durable);
            await whole.goto('about:blank');
          });
          const notice = (tab: Page) =>
            tab.getByRole('status').filter({ hasText: 'Your unsaved text was restored' });
          await page.goto('about:blank');
          await page.goto(alone);
          await expect.poll(() => offered(page), { timeout: 30_000 }).toBe(0);
          await expect(notice(page)).toHaveCount(0);
          await whole.goto(at(address));
          await expect.poll(() => offered(whole), { timeout: 30_000 }).toBe(1);
          await expect(notice(whole)).toBeVisible();
          await whole.close();
        });

        await test.step('a drawing goes to the Chat of this browser only', async () => {
          await page.bringToFront();
          const drawOn = (tab: Page) => tab.getByRole('button', { name: 'Draw on this' });
          await images.hover();
          await expect(drawOn(page)).toHaveCount(0);
          await openChat(page);
          await sendChat(page, await composeChat(page, agent, 'About billing'));
          await until(() => agent.received().length === 1, 'the turn delivered');
          await page.mouse.move(2, 2);
          await images.hover();
          await expect(drawOn(page)).toBeVisible();
          // Another browser sees that Chat, and has none of its own yet.
          const other = await pairBrowser(world, 'there', { talk: true });
          const there = await other.context.newPage();
          await there.goto(alone);
          await openChat(there);
          await expect(there.getByTestId('chat-panel').getByText('About billing')).toBeVisible();
          await there.locator('[data-block-id] img').hover();
          await expect(drawOn(there)).toHaveCount(0);
        });
      },
      undefined,
      { pageStore },
    );
  });

test('a topic code that names more than one thing asks which, and one that names nothing says so', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { context } = await pairBrowser(world, 'topics');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const topics = ['First', 'Second'].map((title) => {
      const { pageId } = cli('create', '--title', `${title} page`, '--structured', '--no-open');
      const topic: string = cli(
        'block',
        'insert',
        pageId,
        '--type',
        'heading',
        '--text',
        `${title} topic`,
      ).blockIds[0];
      cli('block', 'insert', pageId, '--type', 'paragraph', '--text', `In the ${title} topic`);
      cli('block', 'topic', pageId, topic);
      return {
        pageId,
        topicId: topic,
        code: 'T-ABCDEF',
        title: `${title} topic`,
        archived: false,
      };
    });
    const page = await context.newPage();
    // Two pages can have the same old code. IDs that begin alike cannot be made here.
    await page.route('**/api/topics/named/T-ABCDEF', (route) =>
      route.fulfill({ json: { topics, more: false } }),
    );
    await page.goto(new URL('/page/T-ABCDEF', `${door.address}/`).href);
    const choice = page.getByTestId('short-page-choice');
    await expect(choice.getByRole('link')).toHaveCount(2);
    await expect(choice.getByText('Choose a topic', { exact: true })).toBeVisible();
    await expect(choice).toContainText('Topic in Second page');
    await capture(page, 'choice');
    await choice.getByRole('link', { name: 'Second topic' }).click();
    await expect(page.getByText('In the Second topic')).toBeVisible();
    await expect(page.locator('h1')).toContainText('Second topic');
    await page.goBack();
    await expect(choice).toBeVisible();

    await page.goto(new URL('/page/T-00000000000000000000000000000000', `${door.address}/`).href);
    await expect(page.getByText('Page unavailable').first()).toBeVisible();
  });
});

test('a topic whose code is gone reloads the tab once, and then only when a person asks', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { context } = await pairBrowser(world, 'here', { talk: true });
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const { pageId } = cli('create', '--title', 'A page', '--structured', '--no-open');
    const add = (type: string, words: string): string =>
      cli('block', 'insert', pageId, '--type', type, '--text', words).blockIds[0];
    const topic = add('heading', 'Billing');
    add('paragraph', 'Last words');
    cli('block', 'topic', pageId, topic);

    const page = await context.newPage();
    let opened = 0;
    let missed = 0;
    page.on('request', (request) => {
      if (request.isNavigationRequest() && request.frame() === page.mainFrame()) opened++;
    });
    // Everything else comes, the blocks too: only this file is gone, as after an upgrade.
    const file = /topic-alone-[^/]*\.js/;
    await page.route(file, (route) => {
      missed++;
      return route.fulfill({ status: 404, body: '' });
    });
    const code = `T-${topic.replaceAll('-', '').slice(0, 6).toUpperCase()}`;
    const address = new URL(`/page/${code}`, `${door.address}/`).href;
    await page.goto(address);
    await expect.poll(() => missed, { timeout: 30_000 }).toBe(2);
    const again = page.getByRole('button', { name: 'Retry', exact: true });
    await expect(again).toBeVisible();
    // Colab answers each probe, which begin after a second: the tab stays all the same.
    await page.waitForTimeout(5_000);
    expect([opened, missed]).toEqual([2, 2]);
    await expect(again).toBeVisible();
    expect(page.url()).toBe(address);
    await page.unroute(file);
    await again.click();
    await expect(page.getByText('Last words')).toBeVisible();
    expect(opened).toBe(3);
  });
});
