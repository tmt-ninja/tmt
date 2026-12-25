import { expect, test, type Locator } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, openChat, run } from './harness/ask.js';
import type { AcceptanceWorld } from './harness/world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { until } from './harness/process.js';
import { commentsClose } from '../test/comments-region.js';
import { backToPageList, showAllPages } from '../test/home-list.js';
import { expectNewWindow, textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);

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

  // With the page store (#8101) the signed block can come first, and must not count as drawn.
  for (const pageStore of width === 1440 ? [false, true] : [false])
    test(`remote insertion above the viewport preserves the reading position at ${width}${pageStore ? ' on the page store' : ''}`, async () => {
      await withWorld(
        async (world) => {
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
          batch([
            { op: 'insert', id, type: 'paragraph', text: 'Earlier note', after: items[0]!.id },
          ]);
          await expect(block(id)).toHaveText('Earlier note');
          expect(await top()).toBe(before);
        },
        undefined,
        { pageStore },
      );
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
    // The keys go on in a line in its place, stored with its first letter (#9191).
    await page.keyboard.type('Ask the press');
    const line = page.locator('[data-block-id]').filter({ hasText: 'Ask the press' });
    await expect(line).toHaveCount(1);
    await expect(line.locator('[contenteditable=true]')).toBeFocused();
    await until(
      () => cli('block', 'ls', created.pageId).includes('Ask the press'),
      'the line is stored',
    );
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
    await expect(bar.locator('[data-document-tab] .tmt-ui-document-tab-icon')).toHaveText('🧭');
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
