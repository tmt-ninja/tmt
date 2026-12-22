import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Locator } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { until } from './harness/process.js';
import { text } from '../src/strings.js';
import { expectNewWindow, selectBlockByFocus, textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);

for (const pageStore of [false, true]) {
  test(`a creator-less question records a page-only answer (#8425), page store ${pageStore}`, async () => {
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const agent = await world.startAgent('uninvolved-agent');
        const browser = await pairBrowser(world, 'page-answer', { talk: true });
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const { pageId, path } = cli(
          'page',
          'create',
          '--title',
          'Review',
          '--structured',
          '--no-open',
        );
        const [id] = cli(
          'block',
          'insert',
          pageId,
          '--type',
          'question',
          '--text',
          'Proceed with review?',
          '--props',
          JSON.stringify({
            kind: 'single',
            choices: ['Yes', 'No'],
            description: 'Check the latest changes.',
          }),
        ).blockIds;
        const page = await browser.context.newPage();
        // An Ask would add its own intent and outcome appends after the answer.
        let appends = 0;
        page.on('websocket', (socket) => {
          if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
          socket.on('framesent', ({ payload }) => {
            if (typeof payload === 'string' && JSON.parse(payload).type === 'append') appends++;
          });
        });
        await page.goto(new URL(path, door.address + '/').href);
        const card = page.locator(`[data-block-id="${id}"]`);
        await expect(card).toContainText(text.questionPageOnly);
        await card.getByLabel('Yes', { exact: true }).check();
        await card.getByRole('button', { name: 'Send', exact: true }).click();
        await expect.poll(() => cli('question', 'ls', pageId).questions[0]?.answer).toBe('Yes');
        await page.reload();
        await expect(card.locator('.tmt-block-question-answered')).toHaveText(
          '✓Proceed with review?Yes',
        );
        const comments = cli('threads', pageId).threads.flatMap(
          (thread: { comments: { questionId?: string; body: string }[] }) => thread.comments,
        );
        expect(comments).toHaveLength(1);
        expect(comments[0]).toMatchObject({ questionId: id, body: expect.stringContaining('Yes') });
        expect(appends).toBe(1);
        expect(agent.received()).toHaveLength(0);
      },
      undefined,
      { pageStore },
    );
  });
}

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
          // A page of the page store (#8101) sends its batches as changes.
          const kinds = batch ? ['blocks', 'page-change'] : ['append'];
          if (kinds.includes(frame?.type) && ++writes === at) {
            withheld = batch ? (frame.operationId ?? 'change') : frame.seq;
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
          if (frame?.type === 'page-changed' && withheld === 'change') return;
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
    // Each change releases its lock (#8722).
    const edit = (id: string, value: string) => {
      colab(['block', 'lock', created.pageId, id]);
      colab(['block', 'props', created.pageId, id, '--set', value]);
    };
    for (const id of todos()) {
      const box = page.locator(`[data-block-id="${id}"]`).getByRole('checkbox');
      edit(id, 'checked=true');
      await expect(box).toBeChecked();
      edit(id, 'assignee=other-agent');
      edit(id, 'checked=false');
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
