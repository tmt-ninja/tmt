import { openCard } from '../test/comments-region.js';
import { openComments, openDrawer } from '../test/page-actions.js';
import { text } from '../src/strings.js';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {
  expect,
  test,
  type BrowserContext,
  type Locator,
  type Page,
  type WebSocketRoute,
} from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import {
  annotationInput,
  composeChat,
  createPage,
  recordedAttachments,
  expectAsks,
  expectLive,
  freePort,
  openChat,
  openPage,
  run,
  selectInRenderer,
} from './harness/ask.js';
import { deliveryDiagnostic, deliveryStatus } from './harness/delivery-diagnostic.js';
import type { AcceptanceWorld, Agent } from './harness/world.js';
import { until } from './harness/process.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  'base64',
);
const sha = (value: Buffer) => createHash('sha256').update(value).digest('hex');
const notes = Buffer.from(Uint8Array.from({ length: 40 * 1024 }, (_, i) => (i * 131 + 5) & 0xff));

test('finished native uploads leave room for forty attach and detach cycles', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    await startDoor(world, await freePort());
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const { pageId } = colab([
      'create',
      '--structured',
      '--title',
      'Private attachment staging pool',
      '--no-open',
    ]);
    const file = path.join(world.root, 'staging.png');
    fs.writeFileSync(file, PNG);
    for (let index = 0; index < 40; index++) {
      const { attachment, slot } = colab(['attachment', 'attach', pageId, file]);
      expect(attachment.plaintextBytes).toBe(PNG.length);
      if (index === 0) {
        expect(colab(['attachment', 'cancel', slot])).toEqual({
          slot,
          status: 'alreadyPublished',
        });
      }
      colab(['block', 'detach', pageId, attachment.attachmentId]);
    }
    expect(colab(['attachment', 'pending'])).toEqual({
      counts: { limit: 16, unsealed: 0, sealed: 0, pendingRepairs: 0 },
      slots: [],
    });
    const { attachment } = colab(['attachment', 'attach', pageId, file]);
    expect(attachment.plaintextBytes).toBe(PNG.length);
  });
});

test('PDF and UTF-8 attachments earn byte-derived CLI extensions despite misleading labels', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('typed-files-agent');
    const author = await pairBrowser(world, 'typed-files-author', { talk: true });
    const created = createPage(world, 'Typed files', '<h1>Typed files</h1>');
    const page = await openPage(door, author, created);
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'colab-typed-files-'));
    const files = [
      {
        name: 'paper.png',
        declared: 'image/png',
        bytes: Buffer.from('%PDF-1.7\nPDF fixture\n'),
        type: 'application/pdf',
        ext: 'pdf',
      },
      {
        name: 'notes.pdf',
        declared: 'application/pdf',
        bytes: Buffer.from('UTF-8 fixture: \u03bb \u{1f642}\ttext\r\n'),
        type: 'text/plain',
        ext: 'txt',
      },
    ];
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const read = (id: string, file: (typeof files)[number]) => {
      const result = colab(['attachment', 'read', created.pageId, id, '--output', out]);
      expect(path.basename(result.path)).toBe(`attachment.${file.ext}`);
      expect(fs.readFileSync(result.path).equals(file.bytes)).toBe(true);
      const manifest = JSON.parse(
        fs.readFileSync(path.join(result.directory, 'manifest.json'), 'utf8'),
      );
      expect(manifest.file.mediaType).toBe(file.type);
    };
    try {
      await composeChat(page, agent, 'Read these typed files');
      const panel = page.getByTestId('chat-panel');
      const compose = panel.getByTestId('annotation-compose');
      for (const file of files)
        await give(compose, 'drop', file.name, file.declared, file.bytes.toString('base64'));
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(2);
      await expect(panel.getByTestId('attachment-chip').locator('img')).toHaveCount(0);
      await sendFilePair(panel, agent, world);
      await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state', 'accepted');
      await expect(panel.getByTestId('ask-state')).toHaveCount(0);
      const view = colab(['threads', created.pageId]);
      const listed = view.threads.flatMap(
        (thread: {
          comments: { attachments?: { id: string; name: string; mediaType: string }[] }[];
        }) => thread.comments.flatMap((comment) => comment.attachments ?? []),
      );
      for (const file of files) {
        const stored = listed.find((item: { name: string }) => item.name === file.name);
        expect(stored.mediaType).toBe(file.type);
        read(stored.id, file);
        // Native sealing makes the same decision even when the filename suggests another type.
        const input = path.join(out, file.name);
        fs.writeFileSync(input, file.bytes);
        const attached = colab(['attachment', 'attach', created.pageId, input]);
        expect(attached.attachment.mediaType).toBe(file.type);
        read(attached.attachment.attachmentId, file);
      }
    } finally {
      await page.close();
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

/** Whether this frame is the one at which the line is lost; it never arrives. */
type Cuts = (frame: { type: string; request?: { method?: string } }) => boolean;
const CUTS = {
  'at the press': () => true,
  'as the first file begins': ({ type, request }) =>
    type === 'object' && request?.method === 'begin',
  'as a file is finished': ({ type, request }) => type === 'object' && request?.method === 'commit',
  'as the message is recorded': ({ type }) => type === 'append',
} satisfies Record<string, Cuts>;

/** Loses the page's line once, at the first frame after `arm` that `cuts` names. */
async function losing(context: BrowserContext, cuts: Cuts) {
  const lines = new Set<WebSocketRoute>();
  let armed = false;
  let lost = 0;
  await context.routeWebSocket(/\/sync/, (tab) => {
    const server = tab.connectToServer();
    lines.add(tab);
    tab.onMessage((message) => {
      if (!armed || !cuts(JSON.parse(String(message)))) return server.send(message);
      armed = false;
      lost++;
      for (const line of lines) void line.close({ code: 1011 });
    });
    tab.onClose((code, reason) => {
      lines.delete(tab);
      void server.close({ code, reason });
    });
    server.onClose((code, reason) => {
      lines.delete(tab);
      void tab.close({ code, reason });
    });
  });
  return { arm: () => void (armed = true), lost: () => lost };
}

for (const [when, cuts] of Object.entries(CUTS))
  test(`one Send brings a Chat message and its files to the agent once, the line lost ${when} (#7613)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('cut-files-agent');
      const author = await pairBrowser(world, 'cut-files-author', { talk: true });
      const line = await losing(author.context, cuts);
      const created = createPage(world, 'Cut files', '<h1>Cut files</h1>');
      const page = await openPage(door, author, created);
      await composeChat(page, agent, 'Read both files');
      const panel = page.getByTestId('chat-panel');
      const compose = panel.getByTestId('annotation-compose');
      for (const name of ['one.txt', 'two.txt'])
        await give(compose, 'drop', name, 'text/plain', Buffer.from(name).toString('base64'));
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(2);
      line.arm();
      await sendFilePair(panel, agent, world);
      expect(line.lost()).toBe(1);
      await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
      await expect(panel.getByTestId('comment-echo')).toHaveCount(0);
      await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state', 'accepted');
      expect(agent.received()).toHaveLength(1);
    });
  });

test('one Send brings a Chat message without files to the agent once, the line lost as it is recorded (#7613)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('cut-text-agent');
    const author = await pairBrowser(world, 'cut-text-author', { talk: true });
    const line = await losing(author.context, CUTS['as the message is recorded']);
    const page = await openPage(door, author, createPage(world, 'Cut text', '<h1>Cut text</h1>'));
    await composeChat(page, agent, 'Only words');
    const panel = page.getByTestId('chat-panel');
    await expectAsks(panel, agent.name);
    line.arm();
    await panel.getByRole('button', { name: 'Send', exact: true }).click();
    await until(() => agent.received().length === 1, 'the message reached the agent');
    expect(line.lost()).toBe(1);
    await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
    await expect(panel.getByTestId('comment-echo')).toHaveCount(0);
    await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state', 'accepted');
    expect(agent.received()).toHaveLength(1);
  });
});

test('one Send records an answer with its file once, the line lost as the file begins (#7613)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('cut-answer-agent');
    const author = await pairBrowser(world, 'cut-answer-author', { talk: true });
    const line = await losing(author.context, CUTS['as the first file begins']);
    const question = '10000000-0000-4000-8000-000000007613';
    const created = createPage(
      world,
      'Cut answer',
      `<h1>Cut answer</h1><tmt-question data-id="${question}" data-kind="short"><p data-question>Which file?</p></tmt-question>`,
      agent.pane,
      [{ id: question }],
    );
    const page = await openPage(door, author, created);
    const group = page.locator('[data-question-group]');
    await group.getByLabel('Your answer', { exact: true }).fill('This one');
    await group
      .getByTestId('attachment-input')
      .setInputFiles([{ name: 'one.txt', mimeType: 'text/plain', buffer: Buffer.from('one') }]);
    await expect(group.getByTestId('attachment-chip')).toHaveCount(1);
    line.arm();
    await group.getByRole('button', { name: /^Send answer/ }).click();
    await until(() => agent.received().length === 1, 'the answer reached the agent');
    expect(line.lost()).toBe(1);
    const { threads } = JSON.parse(
      run(world, world.binaries.colab, ['threads', created.pageId, '--json']),
    ) as { threads: { comments: { attachments?: { name: string }[] }[] }[] };
    const comments = threads.flatMap((thread) => thread.comments);
    expect(comments.map(({ attachments }) => attachments?.map(({ name }) => name))).toEqual([
      ['one.txt'],
    ]);
    expect(agent.received()).toHaveLength(1);
  });
});

/** Goes silent at the first write after `arm`, which the serve has when `stored`: no reply comes, and
 * no new line stands for `seconds`. */
async function silent(context: BrowserContext | Page, seconds: number, stored = true) {
  let armed = false;
  let back = 0;
  await context.routeWebSocket(/\/sync/, (tab) => {
    if (Date.now() < back) return void tab.close({ code: 1011 });
    const server = tab.connectToServer();
    let quiet = false;
    tab.onMessage((message) => {
      if (quiet) return;
      if (armed && CUTS['as the message is recorded'](JSON.parse(String(message)))) {
        armed = false;
        quiet = true;
        back = Date.now() + seconds * 1000;
        if (!stored) return;
      }
      server.send(message);
    });
    server.onMessage((message) => {
      if (!quiet) tab.send(message);
    });
    tab.onClose((code, reason) => void server.close({ code, reason }));
    server.onClose((code, reason) => void tab.close({ code, reason }));
  });
  return { arm: () => void (armed = true), cut: () => back > 0 };
}

for (const [kind, seconds, stored] of [
  ['Chat message', 18, true],
  ['Chat message', 60, true],
  ['Chat message', 60, false],
  ['answer', 18, true],
  ['answer with a file', 60, true],
  ['answer with a file', 60, false],
] as const)
  test(`one Send brings one ${kind} to the agent by itself, the line silent for ${seconds} s ${stored ? 'once' : 'before'} it is stored (#9800)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('silent-agent');
      const author = await pairBrowser(world, 'silent-author', { talk: true });
      const line = await silent(author.context, seconds, stored);
      const question = '10000000-0000-4000-8000-000000007613';
      const ask = kind !== 'Chat message';
      const files = kind === 'answer with a file' ? ['one.txt'] : [];
      const created = ask
        ? createPage(
            world,
            'Silent answer',
            `<h1>Silent answer</h1><tmt-question data-id="${question}" data-kind="short"><p data-question>Which file?</p></tmt-question>`,
            agent.pane,
            [{ id: question, agent: agent.id }],
          )
        : createPage(world, 'Silent text', '<h1>Silent text</h1>');
      const page = await openPage(door, author, created);
      const panel = ask ? page.locator('[data-question-group]') : page.getByTestId('chat-panel');
      if (ask) {
        await panel.getByLabel('Your answer', { exact: true }).fill('Only words');
        for (const name of files)
          await panel
            .getByTestId('attachment-input')
            .setInputFiles([{ name, mimeType: 'text/plain', buffer: Buffer.from('one') }]);
        await expect(panel.getByTestId('attachment-chip')).toHaveCount(files.length);
      } else {
        await composeChat(page, agent, 'Only words');
        await expectAsks(panel, agent.name);
      }
      line.arm();
      await panel.getByRole('button', { name: ask ? /^Send answer/ : /^Send$/ }).click();
      await until(() => agent.received().length === 1, 'the words reached the agent', 100_000);
      expect(line.cut()).toBe(true);
      if (ask)
        await expect(panel.locator('.question-line')).toHaveAttribute('data-state', 'answered');
      else {
        await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
        await expect(panel.getByTestId('comment-echo')).toHaveCount(0);
      }
      const { threads } = JSON.parse(
        run(world, world.binaries.colab, ['threads', created.pageId, '--json']),
      ) as { threads: { comments: { attachments?: { name: string }[] }[] }[] };
      expect(
        threads
          .flatMap((thread) => thread.comments)
          .map(({ attachments }) => attachments?.map(({ name }) => name) ?? []),
      ).toEqual([files]);
      expect(agent.received()).toHaveLength(1);
    });
  });

for (const kind of ['Chat message', 'comment', 'answer'] as const)
  test(`a stored ${kind} says after a reload that its agent was not asked, and one press asks it once (#9803)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('reload-agent');
      const author = await pairBrowser(world, 'reload-author', { talk: true });
      const line = await silent(author.context, 10);
      const question = '10000000-0000-4000-8000-000000009803';
      const asks = kind === 'answer';
      const created = createPage(
        world,
        'Silent reload',
        `<h1>Silent reload</h1><p id="quote">Quoted passage.</p>${asks ? `<tmt-question data-id="${question}" data-kind="short"><p data-question>Which words?</p></tmt-question>` : ''}`,
        asks ? agent.pane : undefined,
        asks ? [{ id: question, agent: agent.id }] : undefined,
      );
      const page = await openPage(door, author, created);
      // An answer's page asks before it goes; the person leaves all the same.
      page.on('dialog', (dialog) => void dialog.accept());
      const composer = {
        'Chat message': page.getByTestId('chat-panel'),
        comment: page.getByRole('dialog', { name: 'Annotate selection' }),
        answer: page.locator('[data-question-group]'),
      }[kind];
      if (kind === 'Chat message') await composeChat(page, agent, 'Only words');
      else if (asks) await composer.getByLabel('Your answer', { exact: true }).fill('Only words');
      else {
        await selectInRenderer(page, '#quote');
        await page.getByTestId('selection-ask').click();
        await (await annotationInput(composer, agent.name)).fill(`@${agent.name} Only words`);
        await expectAsks(composer, agent.name);
      }
      const reopen = async () => {
        await page.reload();
        // Until the line is back the page has nothing to open.
        await expectLive(page, 60_000);
        if (kind === 'Chat message') await openChat(page);
        if (kind !== 'comment') return;
        await openComments(page);
        await openCard(page);
      };
      const entry = page.getByTestId('comment-entry').filter({ hasText: 'Only words' });
      const row = (asks ? composer : entry).getByTestId('recipient-failure');
      line.arm();
      await composer
        .getByRole('button', { name: /^(?:Send(?: answer)?(?: · to .+)?|Comment)$/ })
        .click();
      await until(() => line.cut(), 'the line went silent');
      // The line stays there until someone acts: another reload does not lose it either.
      for (let load = 0; load < 2; load++) {
        await reopen();
        await expect(row).toHaveCount(1, { timeout: 60_000 });
        await expect(row).toContainText(agent.name);
        await expect(row).toContainText(text.askNotDelivered);
        await expect(page.getByText(text.messageInterrupted)).toHaveCount(0);
      }
      expect(agent.received()).toHaveLength(0);
      await row.getByRole('button', { name: asks ? text.askAgain : text.chatRetry }).click();
      await until(() => agent.received().length === 1, 'the words reached the agent', 60_000);
      await expect(row).toHaveCount(0);
      await reopen();
      if (asks)
        await expect(composer.locator('.question-line')).toHaveAttribute('data-state', 'answered', {
          timeout: 30_000,
        });
      else await expect(entry).toHaveCount(1, { timeout: 30_000 });
      await expect(row).toHaveCount(0);
      const { threads } = JSON.parse(
        run(world, world.binaries.colab, ['threads', created.pageId, '--json']),
      ) as { threads: { comments: unknown[] }[] };
      expect(threads.flatMap((thread) => thread.comments)).toHaveLength(1);
      expect(agent.received()).toHaveLength(1);
    });
  });

for (const kind of ['Chat message', 'Chat message of a closed Chat', 'answer'] as const)
  test(`a second tab shows one ${kind} and nothing to press once the first tab went on after a silent line (#9803)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('tabs-agent');
      const author = await pairBrowser(world, 'tabs-author', { talk: true });
      // Chat closes on a row that says "Not sent": its tab goes on all the same.
      const closed = kind === 'Chat message of a closed Chat';
      let line!: Awaited<ReturnType<typeof silent>>;
      const question = '10000000-0000-4000-8000-000000019803';
      const asks = kind === 'answer';
      const created = createPage(
        world,
        'Two tabs',
        `<h1>Two tabs</h1>${asks ? `<tmt-question data-id="${question}" data-kind="short"><p data-question>Which words?</p></tmt-question>` : ''}`,
        asks ? agent.pane : undefined,
        asks ? [{ id: question, agent: agent.id }] : undefined,
      );
      // The tab that was live first writes for both. Only its line goes silent.
      const first = await openPage(door, author, created, async (page) => {
        line = await silent(page, closed ? 60 : 18);
      });
      await expectLive(first, 30_000);
      const place = (page: Page) =>
        asks ? page.locator('[data-question-group]') : page.getByTestId('chat-panel');
      const openSecond = async () => {
        const page = await openPage(door, author, created);
        await expectLive(page, 30_000);
        if (!asks) await openChat(page);
        return page;
      };
      let second = closed ? undefined : await openSecond();
      if (asks) await place(first).getByLabel('Your answer', { exact: true }).fill('Only words');
      else await composeChat(first, agent, 'Only words');
      line.arm();
      await place(first)
        .getByRole('button', { name: /^Send(?: answer)?(?: · to .+)?$/ })
        .click();
      if (closed) {
        await expect(place(first).getByRole('button', { name: 'Edit', exact: true })).toBeVisible({
          timeout: 60_000,
        });
        second = await openSecond();
        await first.keyboard.press('Escape');
        await expect(place(first)).toBeHidden();
      }
      await until(() => agent.received().length === 1, 'the words reached the agent', 100_000);
      // It was the first tab's line that was lost, with the message stored.
      expect(line.cut()).toBe(true);
      if (closed) await openChat(first);
      for (const page of [first, second!]) {
        if (asks)
          await expect(place(page).locator('.question-line')).toHaveAttribute(
            'data-state',
            'answered',
            { timeout: 30_000 },
          );
        else
          await expect(
            place(page).getByTestId('comment-entry').filter({ hasText: 'Only words' }),
          ).toHaveCount(1, { timeout: 30_000 });
        await expect(page.getByTestId('recipient-failure')).toHaveCount(0);
        await expect(page.getByText(text.messageInterrupted)).toHaveCount(0);
        await expect(page.getByRole('button', { name: text.chatRetry, exact: true })).toHaveCount(
          0,
        );
      }
      expect(agent.received()).toHaveLength(1);
    });
  });

test('Edit of a Chat message whose line went silent sends the other words with its file once (#9800)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('silent-agent');
    const author = await pairBrowser(world, 'silent-author', { talk: true });
    const line = await silent(author.context, 60);
    const created = createPage(world, 'Silent edit', '<h1>Silent edit</h1>');
    const page = await openPage(door, author, created);
    const panel = page.getByTestId('chat-panel');
    await composeChat(page, agent, 'Only words');
    await give(
      panel.getByTestId('annotation-compose'),
      'drop',
      'one.txt',
      'text/plain',
      Buffer.from('one').toString('base64'),
    );
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
    await expectAsks(panel, agent.name);
    line.arm();
    await panel.getByRole('button', { name: 'Send', exact: true }).click();
    // The line is still away: nobody can tell yet that the page has the message.
    await panel.getByRole('button', { name: 'Edit', exact: true }).click({ timeout: 60_000 });
    expect(line.cut()).toBe(true);
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
    await expect(panel.getByTestId('comment-entry')).toHaveCount(1, { timeout: 60_000 });
    await composeChat(page, agent, 'Other text');
    await expectAsks(panel, agent.name);
    await panel.getByRole('button', { name: 'Send', exact: true }).click();
    await until(() => agent.received().length === 1, 'the other words reached the agent', 60_000);
    const { threads } = JSON.parse(
      run(world, world.binaries.colab, ['threads', created.pageId, '--json']),
    ) as { threads: { comments: { body: string; attachments?: { name: string }[] }[] }[] };
    expect(
      threads
        .flatMap((thread) => thread.comments)
        .map(({ body, attachments }) => [
          /Only words|Other text/.exec(body)?.[0],
          attachments?.map(({ name }) => name),
        ]),
    ).toEqual([
      ['Only words', ['one.txt']],
      ['Other text', ['one.txt']],
    ]);
    expect(agent.received()).toHaveLength(1);
    expect(JSON.stringify(agent.received())).toContain('Other text');
  });
});

/** A real DragEvent / ClipboardEvent carrying one File, as the browser delivers a drop or a paste. */
async function give(
  target: Locator,
  kind: 'drop' | 'paste',
  name: string,
  type: string,
  b64: string,
) {
  await target.evaluate(
    (node, [eventKind, fileName, mediaType, data]) => {
      const bytes = Uint8Array.from(atob(data), (c) => c.charCodeAt(0));
      const transfer = new DataTransfer();
      transfer.items.add(new File([bytes], fileName, { type: mediaType }));
      const init = { bubbles: true, cancelable: true };
      node.dispatchEvent(
        eventKind === 'drop'
          ? new DragEvent('drop', { ...init, dataTransfer: transfer })
          : new ClipboardEvent('paste', { ...init, clipboardData: transfer }),
      );
    },
    [kind, name, type, b64] as const,
  );
}

async function sendFilePair(panel: Locator, agent: Agent, world: AcceptanceWorld) {
  const started = Date.now();
  const marks: {
    event: 'send_clicked' | 'attachments_recorded' | 'agent_received';
    atMs: number;
  }[] = [];
  try {
    await expectAsks(panel, agent.name);
    await panel.getByRole('button', { name: 'Send', exact: true }).click();
    marks.push({ event: 'send_clicked', atMs: Date.now() });
    await expect(recordedAttachments(panel)).toHaveCount(2, { timeout: 30_000 });
    marks.push({ event: 'attachments_recorded', atMs: Date.now() });
    await until(() => agent.received().length === 1, 'the turn reached the agent');
    marks.push({ event: 'agent_received', atMs: Date.now() });
  } catch (error) {
    try {
      const status = await panel.evaluateAll(deliveryStatus);
      const diagnostic = deliveryDiagnostic(
        started,
        Date.now(),
        world.coreCalls(),
        status,
        marks,
        agent.received().length,
      );
      const body = JSON.stringify(diagnostic);
      console.log(`colab-agent-delivery ${body}`);
      await test.info().attach('colab-agent-delivery', { body, contentType: 'application/json' });
    } catch {
      // Missing evidence must not replace the test failure.
    }
    throw error;
  }
}

// #2464: a person drops one file and pastes one image into a Chat message for an agent; the
// agent's received request lists both, and one documented command writes byte-identical files.
test('an agent sees the files of a Chat message in its request and reads them by the listed IDs', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('files-agent', { gated: true });
    // This plain recipient has no managed provider activity hooks. Pin the actual
    // Core telemetry rather than assuming Remote omits the optional field.
    const inventory = await world.tmt(['ls', '--json']);
    expect(inventory.code).toBe(0);
    expect(inventory.json?.identities).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          id: agent.id,
          session: expect.objectContaining({
            activity: expect.objectContaining({ state: 'unknown', sinceMs: null }),
          }),
        }),
      ]),
    );
    const author = await pairBrowser(world, 'files-author', { talk: true });
    const created = createPage(world, 'Agent files', '<h1>Agent files</h1>');
    const page = await openPage(door, author, created);
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'colab-agent-files-'));
    try {
      const composed = await composeChat(page, agent, 'Summarize these files');
      const panel = page.getByTestId('chat-panel');
      const compose = panel.getByTestId('annotation-compose');
      await give(compose, 'drop', 'notes "v2".txt', 'text/plain', notes.toString('base64'));
      await give(compose, 'paste', 'dot.png', 'image/png', PNG.toString('base64'));
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(2);
      await sendFilePair(panel, agent, world);
      const request = composed.delivered();

      // The request lists both files by metadata only, in order, saying they came with this Chat
      // comment, with the quoted name and the one command.
      const lines = request.split('\n');
      const start = lines.indexOf('Attachments sent with this comment in the page chat:');
      expect(start).toBeGreaterThan(0);
      const listed = lines.slice(start + 1, start + 3);
      expect(listed[0]).toMatch(
        /^- &#91;1 of 2\] [0-9a-f]{8} "notes \\"v2\\"\.txt" \(application\/octet-stream, 40960 bytes\)$/,
      );
      expect(listed[1]).toMatch(
        /^- &#91;2 of 2\] [0-9a-f]{8} "dot\.png" \(image\/png, \d+ bytes\)$/,
      );
      expect(lines[start + 3]).toBe(`Read one: tmt page attachment read ${created.pageId} &lt;id>`);
      expect(request).not.toContain(notes.toString('latin1').slice(0, 64));

      const colab = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<
          string,
          unknown
        >;
      const shortIds = listed.map((line) => line.split(' ')[4]);
      const read = (id: string) => {
        const result = colab(['attachment', 'read', created.pageId, id, '--output', out]);
        return fs.readFileSync(result.path as string);
      };
      expect(sha(read(shortIds[0]))).toBe(sha(notes));
      expect(sha(read(shortIds[1]))).toBe(sha(PNG));

      // `threads` finds the same files, with their full IDs, for an older message.
      const view = colab(['threads', created.pageId]) as unknown as {
        threads: { comments: { attachments?: { id: string; name: string }[] }[] }[];
      };
      const files = view.threads.flatMap((t) => t.comments.flatMap((c) => c.attachments ?? []));
      expect(files.map((file) => file.name).sort()).toEqual(['dot.png', 'notes "v2".txt']);
      expect(
        files.every((file) => file.id.startsWith(shortIds[0]) || file.id.startsWith(shortIds[1])),
      ).toBe(true);
      const dot = files.find((file) => file.name === 'dot.png')!;
      expect(sha(read(dot.id))).toBe(sha(PNG));

      // Receiving the request precedes the reply. Settle the verified Ask before either
      // snapshot so a late reply cannot make the two conversation exports disagree.
      const requestId = agent.received()[0].requestId as string;
      const exchange = panel.getByTestId('ask-entry');
      await expect(exchange).toHaveAttribute('data-ledger-state', 'accepted');
      await expect(exchange.getByTestId('ask-state')).toHaveCount(0);
      await expect(panel.getByTestId('chat-agent-placeholder').getByRole('status')).toHaveText(
        'Delivered',
      );
      fs.writeFileSync(`${agent.gate}/${requestId}.release`, '');
      const reply = `ask-reply:${sha(Buffer.from(request)).slice(0, 16)}`;
      await expect(exchange.getByTestId('ask-reply')).toHaveText(reply);
      await expect(exchange).toHaveAttribute('data-ledger-state', 'accepted');
      await expect(exchange.getByTestId('ask-state')).toHaveCount(0);

      // Both snapshots must observe the same settled revision, not just matching file names.
      const revision = () => colab(['read', created.pageId]).revision;
      const settledRevision = revision();
      expect(settledRevision).toMatch(/^v1:/);
      const exported = colab(['export', created.pageId, '--dir', out]);
      await openDrawer(page, 'Export page');
      const exportPanel = page.getByRole('region', { name: 'Export page' });
      await expect(exportPanel.getByRole('button', { name: 'Download page.html' })).toBeEnabled();
      for (const name of ['conversations.json', 'conversations.md']) {
        const pending = page.waitForEvent('download');
        await exportPanel.getByRole('button', { name: new RegExp(`Download ${name}`) }).click();
        const saved = await pending;
        const native = fs.readFileSync(path.join(exported.directory as string, name));
        const browser = fs.readFileSync((await saved.path())!);
        if (name === 'conversations.json')
          for (const bytes of [native, browser]) {
            const conversation = JSON.parse(bytes.toString('utf8')) as {
              asks: { state: string; requestId: string; reply: { body: string } | null }[];
            };
            expect(conversation.asks).toHaveLength(1);
            expect(conversation.asks[0]).toMatchObject({
              state: 'accepted',
              requestId,
              reply: { body: reply },
            });
          }
        expect(browser.equals(native), name).toBe(true);
      }
      expect(revision()).toBe(settledRevision);
      expect(
        fs.readFileSync(path.join(exported.directory as string, 'conversations.md'), 'utf8'),
      ).toContain('- Attachment: ');
      await page
        .locator('.tmt-ui-drawer[data-panel="export"] .tmt-ui-drawer-header button')
        .click();

      // Unknown, too short and malformed IDs are refused without writing anything.
      expect(() => read('ffffffff')).toThrow(/COLAB_STATE_MISSING/);
      expect(() => read(shortIds[0].slice(0, 7))).toThrow(/COLAB_INPUT_INVALID/);
      expect(() => read('zzzzzzzz')).toThrow(/COLAB_INPUT_INVALID/);

      // A delivered message with attachments has no admitted message action.
      await openChat(page);
      const entry = panel.getByTestId('comment-entry').first();
      await entry.hover();
      await expect(entry.getByRole('button', { name: 'Message actions', exact: true })).toHaveCount(
        0,
      );
      await expect(entry.getByTestId('message-attachment').first()).toBeVisible();
      expect(revision()).toBe(settledRevision);
    } finally {
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

for(const scene of ['immediate','group','chat','chat file','file same']){
 test('QA434 '+scene,async()=>{
  test.setTimeout(165000);
  await withWorld(async world=>{
   const door=await startDoor(world,await freePort());
   const agent=await world.startAgent('retry-agent');
   const author=await pairBrowser(world,'retry-author',{talk:true});
   const line=await silent(author.context,scene==='group'?18:60);
   const chat=scene.startsWith('chat'),multi=scene==='group',changed=scene.includes('changed'),file=scene.includes('file');
   const ids=['10000000-0000-4000-8000-000000000111','10000000-0000-4000-8000-000000000112'];
   const qs=ids.slice(0,multi?2:1).map((id,i)=>'<tmt-question data-id="'+id+'" data-kind="short" data-agent="retry-agent"><p data-question>Which text '+(i+1)+'?</p></tmt-question>');
   const created=chat?createPage(world,'Retry chat','<h1>Retry chat</h1>'):createPage(world,'Retry answers','<h1>Retry answers</h1>'+(multi?'<tmt-questions data-id="10000000-0000-4000-8000-000000000110"><p data-title>Choices</p>'+qs.join('')+'</tmt-questions>':qs[0]),agent.pane,ids.slice(0,qs.length).map(id=>({id,agent:agent.id})));
   const page=await openPage(door,author,created);
   const panel=chat?page.getByTestId('chat-panel'):page.locator('[data-question-group]');
   const words='Original cedar',next='Revised birch',second='Second oak';
   const comments=()=>JSON.parse(run(world,world.binaries.colab,['threads',created.pageId,'--json'])).threads.flatMap((t:any)=>t.comments).filter((c:any)=>[words,next,second].some(w=>c.body?.includes(w)));
   const proof=async(label:string)=>{
    console.log('QA434',scene,label,JSON.stringify(comments().map((c:any)=>[c.body,c.attachments?.map((a:any)=>a.name)])),agent.received().map(a=>[words,next,second].filter(w=>String(a.message).includes(w))),(await page.locator('body').innerText()).slice(-430));
    await page.screenshot({path:process.env.CAP_DIR+'/'+scene+'-'+test.info().repeatEachIndex+'-'+label+'.png'});
   };
   world.onFailure(async()=>proof('failure'));
   const field=panel.getByLabel('Your answer',{exact:true}).filter({visible:true}).first();
   if(chat)await composeChat(page,agent,words);
   else{
    if(multi)await panel.locator('.question-line').first().click();
    await field.fill(words);
    if(multi){
     await panel.locator('.question-line').nth(1).click();
     await panel.getByLabel('Your answer',{exact:true}).nth(1).fill(second);
     await expect(field).toHaveValue(words);
    }
    if(file){
     await panel.getByTestId('attachment-input').setInputFiles([{name:'note.txt',mimeType:'text/plain',buffer:Buffer.from('saved note')}]);
     await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
    }
   }
   if(chat&&file){
    await give(panel.getByTestId('annotation-compose'),'drop','note.txt','text/plain',Buffer.from('saved note').toString('base64'));
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
   }
   const send=panel.getByRole('button',{name:chat?/^Send$/:multi?/^Send 2 answers/:/^Send answer/});
   await expect(send).toBeEnabled();
   line.arm();
   await send.click();
   const retry=panel.getByRole('button',{name:'Retry',exact:true}).first();
   await until(()=>line.cut(),'first write went silent');
   let pressed=false;
   await expect.poll(async()=>{
    if(agent.received().length)return true;
    if(await retry.isVisible() && await retry.isEnabled({timeout:250}).catch(()=>false)){
      pressed=await retry.click({timeout:1200}).then(()=>true,()=>false);
    }
    return pressed || agent.received().length>0;
   },{timeout:110000,intervals:[150,250,450]}).toBe(true);
   console.log('QA434 delivery',scene,pressed?'Retry pressed':'automatic');
   await expect.poll(()=>agent.received().some(a=>String(a.message).includes(changed?next:words)),{timeout:35000}).toBe(true);
   if(!chat)await expect(panel.locator('.question-line[data-state="answered"]')).toHaveCount(qs.length,{timeout:20000});
   else await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state','accepted',{timeout:20000});
   await proof('after');
   await page.reload();
   if(chat){
    await openChat(page);
    await expect(panel.getByTestId('comment-entry').filter({hasText:words})).toHaveCount(1);
   }else await expect(panel.locator('.question-line[data-state="answered"]')).toHaveCount(qs.length,{timeout:20000});
   await proof('reload');
   const saved=comments();
   expect(saved).toHaveLength(changed||multi?2:1);
   for(const term of [words,...(multi?[second]:[]),...(changed?[next]:[])])
    expect(saved.filter((c:any)=>c.body.includes(term))).toHaveLength(1);
   if(file)expect(saved.find((c:any)=>c.body.includes(words)).attachments.map((a:any)=>a.name)).toEqual(['note.txt']);
   for(const term of [changed?next:words,...(multi?[second]:[])])
    expect(agent.received().filter(a=>String(a.message).includes(term))).toHaveLength(1);
   if(!multi)expect(agent.received()).toHaveLength(1);
  });
 });
}

for(const scenario of ['long chat part','short chat part'])
test('QA433 '+scenario,async()=>{
 test.setTimeout(150000);
 await withWorld(async world=>{
 const door=await startDoor(world,await freePort());
 const agent=await world.startAgent('qa433-agent');
 const author=await pairBrowser(world,'qa433-person',{talk:true});
 const answer=scenario.includes('answer'),plain=scenario.endsWith('append'),long=scenario.startsWith('long');
 let armed=false,cut=0,replies=0,opens=0,recovered=0;
 await author.context.routeWebSocket(/\/sync/,tab=>{
  if(cut&&Date.now()-cut<(long?40000:0)){void tab.close({code:1011});return}
  if(cut)recovered++;
  opens++;
  const server=tab.connectToServer();
  let quiet=false;
  server.onMessage(m=>{if(quiet){replies++;return}tab.send(m)});
  tab.onMessage(m=>{
   if(quiet)return;
   const frame=JSON.parse(String(m));
   if(armed&&!cut&&(plain?frame.type==='append':frame.type==='object'&&((long||scenario.startsWith('short'))?frame.request?.method==='part'&&frame.request.index>=3:frame.request?.method==='commit'))){
    cut=Date.now();quiet=true;
    console.log('QA433 cut',scenario,frame.type,frame.request?.method);
    if(long||scenario.startsWith('short')){void tab.close({code:1011});void server.close({code:1011});return}
   }
   server.send(m);
  });
  tab.onClose((code,reason)=>void server.close({code,reason}));
  server.onClose((code,reason)=>void tab.close({code,reason}));
 });
 const id='10000000-0000-4000-8000-000000007613';
 const created=answer?createPage(world,'Question','<h1>Question</h1><tmt-question data-id="'+id+'" data-kind="short"><p data-question>Which file?</p></tmt-question>',agent.pane,[{id,agent:agent.id}]):createPage(world,'Two files','<h1>Two files</h1>');
 const page=await openPage(door,author,created);
 const shot=async(tag:string)=>{console.log('QA433 observed',tag,scenario,cut?Date.now()-cut:0,opens,recovered,replies,agent.received().length,(await page.locator('body').innerText()).slice(-430));await page.screenshot({path:process.env.CAP_DIR+'/'+scenario+'-'+tag+'.png'})};
 world.onFailure(async()=>shot('failure'));
 const words='Check this draft';
 const panel=answer?page.locator('[data-question-group]'):page.getByTestId('chat-panel');
 const files=plain?[]:[{name:'large.txt',mimeType:'text/plain',buffer:Buffer.alloc(550000,65)},{name:'proof.txt',mimeType:'text/plain',buffer:Buffer.from('second')}];
 if(answer){
  await panel.getByLabel('Your answer',{exact:true}).fill(words);
  if(!plain)await panel.getByTestId('attachment-input').setInputFiles(files);
 }else{
  await composeChat(page,agent,words);
  for(const file of files)await give(panel.getByTestId('annotation-compose'),'drop',file.name,file.mimeType,file.buffer.toString('base64'));
  await expectAsks(panel,agent.name);
 }
 await expect(panel.getByTestId('attachment-chip')).toHaveCount(files.length);
 armed=true;
 await panel.getByRole('button',{name:answer?/^Send answer/:/^Send$/}).click();
 await expect.poll(()=>cut,{timeout:20000}).toBeGreaterThan(0);
 const cli=(args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
 const stored=()=>cli(['threads',created.pageId]).threads.flatMap((t:any)=>t.comments).filter((c:any)=>c.body?.includes(words));
 if(long){
   await expect(panel.locator('.comment-echo-failure')).toContainText('Not sent.',{timeout:39000});
   await shot('unsent');
   await expect(panel.getByTestId('comment-echo')).toContainText(words);
   await expect(panel.getByRole('button',{name:'Edit',exact:true})).toBeVisible();
   await expect.poll(()=>recovered,{timeout:45000}).toBeGreaterThan(0);
   expect(stored()).toHaveLength(0);expect(agent.received()).toHaveLength(0);
   await panel.getByRole('button',{name:'Retry',exact:true}).click();
 }else if(!scenario.startsWith('short')){
   await page.waitForTimeout(Math.max(0,16000-(Date.now()-cut)));
   await shot('silent');
   expect(replies).toBeGreaterThan(0);
   await expect(page.getByText(/This page stopped syncing/)).toHaveCount(0);
 }
 let manual=false;
 if(plain){
  await expect.poll(()=>recovered,{timeout:35000}).toBeGreaterThan(0);
  await page.waitForTimeout(Math.max(0,40000-(Date.now()-cut)));
  await shot('before-retry');
  const count=()=>console.log('QA433 durable',process.env.SCENE,scenario,Date.now()-cut,stored().length,agent.received().length,panel?true:false);
  count();
  const retry=panel.getByRole('button',{name:'Retry',exact:true}).first();
  if(await retry.isVisible()&&!agent.received().length){
   manual=true;
   await retry.click();
   await page.waitForTimeout(10000);
   await shot('after-retry');count();
  }
 }
 await expect.poll(()=>agent.received().length,{timeout:30000}).toBe(1);
 await expect.poll(()=>stored().length).toBe(1);
 if(answer)await expect(panel.locator('.question-line')).toHaveAttribute('data-state','answered',{timeout:30000});
 else await expect(panel.getByTestId('ask-entry')).toHaveAttribute('data-ledger-state','accepted',{timeout:30000});
 await page.reload();
 if(!answer)await openChat(page);
 if(answer)await expect(panel.locator('.question-line')).toHaveAttribute('data-state','answered',{timeout:30000});
 else await expect(panel).toBeVisible();
 console.log('QA433 reloaded',scenario,stored().length,agent.received().length);
 const rows=stored();
 expect(rows).toHaveLength(1);
 const saved=rows[0].attachments??[];
 expect(saved.map((f:any)=>f.name).sort()).toEqual(files.map(f=>f.name).sort());
 const out=fs.mkdtempSync(path.join(os.tmpdir(),'qa433-'));
 for(const f of saved){
  const data=cli(['attachment','read',created.pageId,f.id,'--output',out]);
  expect(sha(fs.readFileSync(data.path))).toBe(sha(files.find(item=>item.name===f.name)!.buffer));
 }
 fs.rmSync(out,{recursive:true,force:true});
 expect(agent.received()).toHaveLength(1);
 await shot('confirmed');
 expect(manual,'Auto-delivery required').toBe(false);
 });
});
import { discussionThread } from '../test/comments-region.js';
for (const scene of ['reply','partial','partial-first','partial-held','late-tab','both','archive']) test('QA9803 '+scene,async()=>{
 test.setTimeout(145000);
 await withWorld(async world=>{
  const door=await startDoor(world,await freePort());
  const a=await world.startAgent('cedar-agent');
  const b=scene.startsWith('partial')?await world.startAgent('oak-agent'):undefined;
  const author=await pairBrowser(world,'proof-author',{talk:true});
  const reply=scene==='reply',late=scene==='late-tab',initial=scene==='partial-first',held=scene==='partial-held';
  const created=createPage(world,'Proof reload','<h1>Proof reload</h1><p id="quote">Quoted passage.</p>');
  let line!:Awaited<ReturnType<typeof silent>>;
  const first=await openPage(door,author,created,async page=>{line=await silent(page,late?18:10)});
  first.on('dialog',d=>void d.accept());
  const words='Maple in winter';
  const message='@'+a.name+' '+(b?'@'+b.name+' ':'')+words;
  const entry=(p:Page)=>p.getByTestId('comment-entry').filter({hasText:words});
  const rows=(p:Page)=>entry(p).getByTestId('recipient-failure');
  const retry=(p:Page)=>rows(p).getByRole('button',{name:text.chatRetry,exact:true});
  const counts=()=>[a.received().length,b?.received().length??0];
  const stored=()=>JSON.parse(run(world,world.binaries.colab,['threads',created.pageId,'--json'])).threads.flatMap((t:any)=>t.comments).filter((c:any)=>c.body.includes(words));
  const proof=async(p:Page,tag:string)=>{
    console.log('QA9803',scene,tag,'stored',stored().length,'receipts',counts(),'rows',await rows(p).allTextContents(),(await p.locator('body').innerText()).slice(-390));
    await p.screenshot({path:process.env.CAP_DIR+'/'+scene+'-'+tag+'.png'});
  };
  world.onFailure(async()=>proof(first,'failure'));
  const show=async(p:Page)=>{
    await expectLive(p,60000);
    if(reply){await openComments(p);await openCard(p)}else await openChat(p);
    await expect(entry(p)).toHaveCount(1,{timeout:30000});
    await expect(p.getByText(text.messageInterrupted)).toHaveCount(0);
  };
  const reload=async()=>{await first.reload();await show(first)};
  const check=async(p:Page,names:string[])=>{
    await expect(rows(p)).toHaveCount(names.length,{timeout:18000});
    for(const name of names)await expect(rows(p).filter({hasText:name})).toContainText(text.askNotDelivered);
  };
  if(reply){
    await selectInRenderer(first,'#quote');
    await first.getByTestId('selection-ask').click();
    const seed=await annotationInput(first.getByRole('dialog',{name:'Annotate selection'}));
    await seed.fill('First comment');await seed.press('Enter');
    await expect(discussionThread(first).getByTestId('comment-entry')).toContainText('First comment');
  }else await openChat(first);
  const composer=reply?discussionThread(first):first.getByTestId('chat-panel');
  const input=await annotationInput(composer);
  await input.fill(message);
  await expect(composer.locator('.annotation-hint[role="status"]')).toContainText('Send to '+a.name+(b?', '+b.name:''));
  let skipped=false;
  let reads=0;
  if(held)await first.route('**/api/session',async route=>{
    if(route.request().method()==='GET'&&++reads===2){skipped=true;return}
    await route.continue();
  });
  else if(initial)await first.route('**/api/session',async route=>{
    if(route.request().method()==='GET'&&!skipped){skipped=true;await route.abort('failed')}else await route.continue();
  });
  else line.arm();
  await input.press('Enter');
  if(!initial&&!held)await until(()=>line.cut(),'cut after Send');
  await expect.poll(()=>stored().length,{timeout:15000}).toBe(1);
  if(held){
    await expect.poll(()=>counts(),{timeout:30000}).toEqual([1,0]);
    await expect.poll(()=>skipped).toBe(true);await proof(first,'second-pending');
  }
  if(initial){
    await expect.poll(()=>counts(),{timeout:30000}).toEqual([0,1]);
    expect(skipped).toBe(true);await check(first,[a.name]);await proof(first,'one-reached');
  }
  if(scene==='archive'){
    run(world,world.binaries.colab,['archive',created.pageId]);
    await first.reload();await expect(first.locator('.status')).toContainText('Archived',{timeout:60000});
    await proof(first,'archived');
    await expect(retry(first).and(first.locator(':enabled'))).toHaveCount(0);
    expect(counts()).toEqual([0,0]);return;
  }
  if(late){
    const second=await openPage(door,author,created);
    await show(second);await proof(second,'during');expect(counts()).toEqual([0,0]);
    await expect.poll(()=>counts(),{timeout:65000}).toEqual([1,0]);
    for(const tab of [first,second]){await check(tab,[]);await proof(tab,tab===first?'source':'settled')}
  }else{
    await reload();
    if(reply){await check(first,[a.name]);expect(counts()).toEqual([0,0]);await reload()}
    await proof(first,'reloaded');
    await check(first,held?[b!.name]:b&&!initial?[a.name,b.name]:[a.name]);
    expect(counts()).toEqual([held?1:0,initial?1:0]);
    if(scene==='both'){
      const second=await openPage(door,author,created);await show(second);await check(second,[a.name]);
      await Promise.all([first,second].map(p=>retry(p).click({timeout:6000}).then(()=>console.log('QA9803 pressed',p===first?'first':'second'))));
      const trial=test.info().repeatEachIndex;
    const tabs=[first,second];
    const inspect=async(tag:string)=>{
      const results=await Promise.all(tabs.map(async p=>({
        rows:await rows(p).allTextContents(),
        buttons:await rows(p).locator('button,[role=button],a').evaluateAll(nodes=>nodes.map(node=>[node.textContent,node.getAttribute('aria-label'),node.matches(':enabled')])),
        ledger:await entry(p).locator('[data-ledger-state]').evaluateAll(nodes=>nodes.map(node=>node.getAttribute('data-ledger-state')))
      })));
      console.log('QA846',trial,tag,JSON.stringify(results),'copies',stored().length,'receipts',counts(),'dispatches',world.coreCalls().filter(c=>c.operation==='dispatch.create').length);
      return results;
    };
    await expect.poll(()=>counts(),{timeout:30000}).toEqual([1,0]);
    await inspect('receipt');
    const start=Date.now();
    let warned=false;
    await expect.poll(async()=>{
      const seen=(await rows(first).count())+(await rows(second).count());
      if(seen&&!warned){
        warned=true;await inspect('notice');
        await Promise.all(tabs.map((p,i)=>proof(p,'warning-'+trial+'-'+i)));
      }
      return seen===0&&Date.now()-start>=3500;
    },{timeout:32000,intervals:[200,400,500,1000]}).toBe(true).catch(e=>{
      if(!String(e).includes('Timeout 32000ms'))throw e;
    });
    await inspect('settled-'+(Date.now()-start));
    for(const p of tabs){
      const action=rows(p).getByRole('button',{name:/^(Retry|Ask again)$/}).first();
      if(await action.isVisible()&&await action.isEnabled({timeout:300}).catch(()=>false)){
        console.log('QA846',trial,'extra press',await action.innerText());await action.click({timeout:3000});await expect.poll(()=>counts()[0],{timeout:10000}).toBeGreaterThan(1).catch(e=>{if(!String(e).includes('Timeout 10000ms'))throw e});await inspect('after-extra-press');
      }
    }
    await Promise.all(tabs.map(async p=>{await p.reload();await show(p)}));
    await expect.poll(async()=> (await rows(first).count())+(await rows(second).count()),{timeout:8000}).toBe(0);
    await expect.poll(()=>counts()[0],{timeout:6000}).toBeGreaterThan(1).catch(e=>{if(!String(e).includes('Timeout 6000ms'))throw e});
    await inspect('final');
    for(const p of tabs){await check(p,[]);await expect(entry(p)).toHaveCount(1)}
    expect(stored()).toHaveLength(1);expect(counts()).toEqual([1,0]);
    expect(String(a.received()[0].message)).toContain(words);
    expect(world.coreCalls().filter(c=>c.operation==='dispatch.create')).toHaveLength(1);
    return;
    }else if(b&&!initial&&!held){
      await rows(first).filter({hasText:a.name}).getByRole('button',{name:text.chatRetry}).click();
      await expect.poll(()=>counts(),{timeout:30000}).toEqual([1,0]);
      await reload();await proof(first,'partial');await check(first,[b.name]);
      await retry(first).click();
    }else await retry(first).click();
    await expect.poll(()=>counts(),{timeout:30000}).toEqual([1,b?1:0]);
    await check(first,[]);
  }
  await reload();await check(first,[]);await proof(first,'final');
  expect(stored()).toHaveLength(1);expect(counts()).toEqual([1,b?1:0]);
  for(const agent of b?[a,b]:[a])expect(String(agent.received()[0].message)).toContain(words);
 });
});
