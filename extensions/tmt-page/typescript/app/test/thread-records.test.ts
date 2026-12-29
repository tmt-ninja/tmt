import { formatAskMessage } from '../src/ask-intent.js';
import { readFileSync } from 'node:fs';
import * as Y from 'yjs';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import type { Connection } from '../src/connection.js';
import {
  OWN_RECORDS,
  UPDATE_BYTES,
  validateOwn,
  type JsonValue,
  type OwnRecord,
  type OwnState,
} from '../src/fold-protocol.js';
import { type ThreadStatusRecord } from '../src/thread-status.js';
import { relativeTime } from '../src/display-time.js';
import { attachment, strictJson, text as bytesOf } from '@tmt/colab-client';
import corpus from '../../../contracts/vectors/attachment-v1.json';
import { OwnRecordConflict } from '../src/own-publication.js';
import { ThreadStore, attachmentBlock, commentForAsk } from '../src/thread-store.js';
import { projectConversations, renderConversationsMarkdown } from '../src/conversations.js';
import {
  anchorQuote,
  discussionKey,
  isChatThread,
  nextSequence,
  readThreads,
  threadNumbers,
  topicChatId,
  topicOfChat,
  validateDiscussionRecord,
  type ThreadRecord,
  type CommentRecord,
} from '../src/thread-records.js';
const fixture = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/discussion-v1.json', import.meta.url), 'utf8'),
);
const a = fixture.thread.senderDevice as string,
  b = fixture.comment.senderDevice as string;
const roots = () => ({ threads: {}, messages: {}, intents: {}, replies: {} });
function put(
  own: OwnState,
  record: ThreadRecord | CommentRecord | ThreadStatusRecord,
  writer = record.senderDevice,
) {
  own[writer] ??= roots();
  own[writer][record.kind === 'thread' ? 'threads' : 'messages'][discussionKey(record)] =
    structuredClone(record) as unknown as JsonValue;
}
// Old clients could publish a terminal message revision. Exercise current reads from the
// stored record, which no longer has a browser mutation path.
function legacyCommentTombstone(
  own: OwnState,
  message: { writer: string; id: string },
  revision: string,
) {
  const previous = own[message.writer]!.messages[
    `${message.id}:${revision}`
  ] as unknown as CommentRecord;
  const { attachments: _attachments, ...record } = previous;
  put(
    own,
    {
      ...record,
      revision: String(BigInt(revision) + 1n),
      at: String(Date.now()),
      body: '',
      deleted: true,
    },
    message.writer,
  );
}

afterEach(() => vi.unstubAllGlobals());

it('block anchor vectors admit only the bounded shared record shape', () => {
  const thread = fixture.thread as ThreadRecord;
  for (const row of fixture.blockAnchorCases as {
    name: string;
    anchor: unknown;
    valid: boolean;
  }[]) {
    const check = () =>
      validateDiscussionRecord('threads', `${thread.threadId}:1`, {
        ...thread,
        anchor: row.anchor,
      });
    if (row.valid) expect(check, row.name).not.toThrow();
    else expect(check, row.name).toThrow();
  }
});

it('reads an existing block anchor as a discussion record', () => {
  const own: OwnState = {};
  put(own, { ...fixture.thread, anchor: { block: '00000000-0000-4000-8000-000000000010' } });
  expect(() => validateOwn(own)).not.toThrow();
  expect(
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    )[0].anchor,
  ).toEqual({
    block: '00000000-0000-4000-8000-000000000010',
  });
});
it('numbers admitted creation clocks, preserving edit/status order and renumbering deletion', () => {
  const own: OwnState = {};
  const first = { ...fixture.thread, at: '20' } as ThreadRecord;
  const second = { ...first, threadId: '00000000-0000-4000-8000-000000000009', at: '10' };
  const tie = { ...second, threadId: '00000000-0000-4000-8000-000000000008', resolved: true };
  for (const thread of [first, second, tie]) put(own, thread);
  const read = () =>
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    );
  const key = (thread: ThreadRecord) => `${thread.senderDevice}:${thread.threadId}`;
  const expected = [
    [key(tie), 1],
    [key(second), 2],
    [key(first), 3],
  ];
  expect([...threadNumbers(read())]).toEqual(expected);
  put(own, { ...second, at: '99', revision: '2', anchor: null });
  put(own, { ...tie, at: '100', revision: '2', resolved: false });
  expect(read().find((thread) => thread.threadId === second.threadId)).toMatchObject({
    at: '99',
    createdAt: '10',
  });
  expect([...threadNumbers(read())]).toEqual(expected);
  expect([...threadNumbers([...read()].reverse())]).toEqual(expected);
  put(own, { ...tie, at: '101', revision: '3', deleted: true, anchor: null });
  expect([...threadNumbers(read())]).toEqual([
    [key(second), 1],
    [key(first), 2],
  ]);
  // A forged clock in an unadmitted writer never participates in display ordering.
  expect([
    ...threadNumbers(
      readThreads(
        own,
        fixture.scope,
        () => undefined,
        () => true,
      ),
    ),
  ]).toEqual([]);
});
it('browser admits the same literal grammar and rejects fields, keys, tombstone text and Unicode overflows', () => {
  for (const record of [fixture.thread, fixture.comment]) {
    const root = record.kind === 'thread' ? 'threads' : 'messages',
      key = discussionKey(record);
    expect(() => validateDiscussionRecord(root, key, record)).not.toThrow();
    for (const [field, invalid] of [
      ['version', 2],
      ['epoch', '01'],
      ['revision', '0'],
      ['senderDevice', 'wrong'],
      ['deleted', 'false'],
      ['deviceName', 'é'.repeat(65)],
      ...['01', '-1', '1.5', 1791072000000, '8640000000000001', null, undefined].map(
        (v) => ['at', v] as const,
      ),
      ['unexpected', true],
    ] as const) {
      expect(
        () => validateDiscussionRecord(root, key, { ...record, [field]: invalid }),
        `${record.kind}/${field}`,
      ).toThrow();
    }
    for (const at of ['0', '8640000000000000'])
      expect(() => validateDiscussionRecord(root, key, { ...record, at })).not.toThrow();
    expect(() => validateDiscussionRecord('replies', key, record)).toThrow();
    expect(() => validateDiscussionRecord(root, 'wrong-key', record)).toThrow();
    expect(() => validateDiscussionRecord(root, key, { ...record, deleted: true })).toThrow();
    const boundary = structuredClone(record);
    if (record.kind === 'thread') boundary.anchor.prefix = '🐈'.repeat(32);
    else boundary.body = 'é'.repeat(8192);
    expect(() => validateDiscussionRecord(root, key, boundary)).not.toThrow();
    if (record.kind === 'thread') boundary.anchor.prefix += '🐈';
    else boundary.body += 'é';
    expect(() => validateDiscussionRecord(root, key, boundary)).toThrow();
  }
});
it('joins foreign replies by verified writer references; substituted scopes and absent historical keys stay inert', () => {
  const own: OwnState = {};
  put(own, fixture.thread);
  put(own, fixture.comment);
  const read = () =>
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    );
  expect(read()[0].comments[0]).toMatchObject({
    ref: { writer: b, id: fixture.comment.messageId },
    body: fixture.comment.body,
  });
  put(own, { ...fixture.thread, resolved: true }, b);
  expect(read()).toHaveLength(1);
  expect(read()[0].resolved).toBe(false);
  put(own, { ...fixture.thread, revision: '2', epoch: '2', resolved: true });
  expect(read()[0].revision).toBe('1');
  expect(
    readThreads(
      own,
      fixture.scope,
      () => undefined,
      () => true,
    ),
  ).toEqual([]);
  // A retained key remains sufficient for display after live authority is lost.
  expect(
    readThreads(
      own,
      fixture.scope,
      (writer) => (writer === a ? new Uint8Array(32) : undefined),
      () => true,
    )[0].comments,
  ).toEqual([]);
});
it('projects revisions and terminal tombstones but rejects changed references, missing revisions and resurrection', () => {
  const own: OwnState = {};
  put(own, fixture.thread);
  put(own, fixture.comment);
  const read = () =>
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    );
  put(own, { ...fixture.comment, revision: '2', body: 'Edited' });
  expect(read()[0].comments[0].body).toBe('Edited');
  put(own, { ...fixture.comment, revision: '3', body: '', deleted: true });
  expect(read()[0].comments[0]).toMatchObject({ revision: '3', body: '', deleted: true });
  put(own, { ...fixture.comment, revision: '4', body: 'Resurrected' });
  expect(read()[0].comments).toEqual([]);
  delete own[b].messages[`${fixture.comment.messageId}:4`];
  put(own, { ...fixture.thread, revision: '3', resolved: true });
  expect(read()).toEqual([]);
  delete own[a].threads[`${fixture.thread.threadId}:3`];
  put(own, {
    ...fixture.comment,
    revision: '2',
    thread: { writer: b, id: fixture.thread.threadId },
    body: 'Moved',
  });
  expect(read()[0].comments).toEqual([]);
});
function storeFixture(
  options: {
    admitted?(): void;
    blockAnchors?(): boolean;
    currentQuestionForm?(id: string): string;
    refuse?(records: OwnRecord[]): void;
    scope?(): string;
  } = {},
) {
  let connections = 0;
  let device = a,
    denied = false,
    owner = true,
    failed = false,
    failures = 0;
  const own: OwnState = {},
    batches: OwnRecord[][] = [];
  let lane = Promise.resolve();
  vi.stubGlobal('navigator', {
    locks: {
      request: (_key: string, action: () => Promise<void>) => {
        const task = lane.then(action);
        lane = task.catch(() => {});
        return task;
      },
    },
  });
  const c = {
    active: true,
    objects: { ownSigningKey: () => new Uint8Array(32), statusWriter: () => true },
    admission: {
      head: { revision: 1n },
      root: {},
      validatePage() {},
      ownerDevice: () => owner,
      author() {
        options.admitted?.();
        if (denied) throw new Error('Denied');
      },
    },
    run: async <T>(action: () => Promise<T>) => action(),
  } as unknown as Connection;
  let line = c;
  const store = new ThreadStore({
    ...fixture.scope,
    sharing: 'private',
    deviceId: () => device,
    deviceName: () => 'Browser',
    own: () => own,
    available: () => true,
    blockAnchors: options.blockAnchors,
    currentQuestionForm: options.currentQuestionForm,
    connection: async () => {
      connections++;
      return line;
    },
    line: () => (line.active ? line : undefined),
    // A lost connection sees nothing of what the page got after it.
    views: (connection) => (connection.active ? undefined : []),
    scope: () => options.scope?.() ?? 'open',
    publish: async (records) => {
      const cut = cuts.shift();
      if (cut) {
        (line as { active: boolean }).active = false;
        setTimeout(() => (line = { ...c, active: true } as Connection), cut.away);
        if (!cut.held) throw new Error('Sync disconnected');
      }
      if (failed || (failures > 0 && failures--)) throw new Error('Publication failed');
      options.refuse?.(records);
      batches.push(structuredClone(records));
      for (const r of records) {
        own[device] ??= roots();
        own[device][r.root][r.key] = structuredClone(r.value);
      }
      if (cut) throw new Error('Page writer closed');
    },
  });
  /** Writes to come that lose the line for `away` ms, held by the serve or not. */
  const cuts: { away: number; held: boolean }[] = [];
  return {
    store,
    cuts,
    connections: () => connections,
    own,
    batches,
    device(value: string) {
      device = value;
    },
    nonOwner() {
      owner = false;
    },
    deny() {
      denied = true;
    },
    fail(value: boolean) {
      failed = value;
    },
    failNext(count = 1) {
      failures = count;
    },
  };
}
it('creates a block comment only for an admitted structured page', async () => {
  const anchor = { block: '00000000-0000-4000-8000-000000000010' };
  const html = storeFixture();
  await expect(html.store.create('Review', anchor)).rejects.toThrow();
  expect(html.batches).toEqual([]);
  const structured = storeFixture({ blockAnchors: () => true });
  await structured.store.create('Review', anchor);
  expect(structured.batches[0]?.[0]?.value).toMatchObject({ anchor });
});
it('can resolve, reopen and delete a block comment after reverting to HTML', async () => {
  let structured = true;
  const f = storeFixture({ blockAnchors: () => structured });
  const created = await f.store.create('Review', { block: '00000000-0000-4000-8000-000000000010' });
  structured = false;
  const resolved = await f.store.setStatus(created.thread, null, true);
  expect(resolved.changed).toBe(true);
  if (!resolved.changed) throw new Error('Missing status');
  const reopened = await f.store.setStatus(created.thread, resolved.status.ref, false);
  expect(reopened.changed).toBe(true);
  await f.store.updateThread(created.thread, '1', { deleted: true });
  expect(f.batches.at(-1)?.[0]?.value).toMatchObject({ deleted: true, anchor: null });
});
it('exports a block comment with its reference and optional quote', async () => {
  const f = storeFixture({ blockAnchors: () => true });
  const anchor = {
    block: '00000000-0000-4000-8000-000000000010',
    quote: { exact: 'selected', prefix: '', suffix: '' },
  };
  await f.store.create('Review', anchor);
  const conversations = await projectConversations({
    ...fixture.scope,
    title: 'Review',
    membershipHead: { revision: '1', statementHash: '00'.repeat(32) },
    own: f.own,
    signingKey: () => new Uint8Array(32),
    statusWriter: () => true,
  });
  expect(JSON.stringify(conversations.threads[0].anchor)).toBe(JSON.stringify(anchor));
  expect(renderConversationsMarkdown(conversations)).toContain(`Block: \`${anchor.block}\``);
});
it('exposes the admitted scope for attention without a read, write or mutable scope authority', () => {
  const f = storeFixture();
  expect(f.store.scope).toEqual(fixture.scope);
  const display = f.store.scope;
  display.epoch = '999';
  expect(f.store.scope).toEqual(fixture.scope);
  expect(f.batches).toEqual([]);
  expect(f.connections()).toBe(0);
  expect(f.own).toEqual({});
});
it('publishes thread/opening comment atomically, preserves failures, and prevents stale/concurrent/foreign edits', async () => {
  const f = storeFixture();
  f.fail(true);
  await expect(f.store.create('Opening', fixture.thread.anchor)).rejects.toThrow();
  expect(f.own).toEqual({});
  f.fail(false);
  await f.store.create('Opening', fixture.thread.anchor);
  expect(f.batches).toHaveLength(1);
  expect(f.batches[0]).toHaveLength(2);
  const read = () =>
    readThreads(
      f.own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    );
  const thread = read()[0],
    message = thread.comments[0];
  const edits = await Promise.allSettled([
    f.store.edit(message.ref, '1', 'First'),
    f.store.edit(message.ref, '1', 'Second'),
  ]);
  expect(edits.filter((v) => v.status === 'fulfilled')).toHaveLength(1);
  expect(read()[0].comments[0].body).toBe('First');
  f.device(b);
  await f.store.reply(thread.ref, 'Other device reply');
  expect(read()[0].comments).toHaveLength(2);
  await expect(f.store.edit(message.ref, '2', 'Foreign edit')).rejects.toThrow();
  await expect(f.store.updateThread(thread.ref, '1', { deleted: true })).rejects.toThrow();
  await f.store.setStatus(thread.ref, null, true);
  expect(read()[0]).toMatchObject({ resolved: true, ref: thread.ref, status: { senderDevice: b } });
  f.device(a);
  const status = read()[0].status!;
  await f.store.setStatus(thread.ref, status.ref, false);
  expect(read()[0].resolved).toBe(false);
  f.deny();
  await expect(f.store.reply(thread.ref, 'Revoked')).rejects.toThrow();
  expect(read()[0].comments).toHaveLength(2);
});
it('Ask gets exact verified comment context and rejects stale revisions or duplicate UUID origins', () => {
  const own: OwnState = {};
  put(own, fixture.thread);
  put(own, fixture.comment);
  const read = () =>
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    );
  const thread = read()[0],
    comment = thread.comments[0];
  const context = {
    thread: thread.ref,
    message: comment.ref,
    threadRevision: '1',
    messageRevision: '1',
  };
  expect(commentForAsk(read(), context)).toEqual({
    thread: thread.threadId,
    messageIds: [comment.messageId],
    quote: anchorQuote(thread.anchor)!.exact,
    comment: comment.body,
  });
  expect(() => commentForAsk(read(), { ...context, messageRevision: '2' })).toThrow();
  put(own, { ...fixture.thread, senderDevice: b });
  expect(() => commentForAsk(read(), context)).toThrow();
});

it('a guest is named as one in what an agent gets and in the export, never as the user', async () => {
  const { conversationText } = await import('../src/thread-store.js');
  const { projectConversations, renderConversationsMarkdown } =
    await import('../src/conversations.js');
  const own: OwnState = {};
  put(own, fixture.thread);
  put(own, fixture.comment);
  const [thread] = readThreads(
    own,
    fixture.scope,
    () => new Uint8Array(32),
    () => false,
  );
  const [comment] = thread.comments;
  const name = JSON.stringify(comment.deviceName);
  const asked = commentForAsk([thread], {
    thread: thread.ref,
    message: comment.ref,
    threadRevision: '1',
    messageRevision: '1',
  });
  expect(asked.comment).toBe(
    `A guest of the page, ${name}, wrote this comment, not the owner. The owner sends it to you:\n\n${comment.body}`,
  );
  expect(conversationText([comment], fixture.scope.pageId, 'thread-id', 'Now', [])).toContain(
    `Guest, not the owner (${comment.deviceName}):\n${comment.body}`,
  );
  const captured = await projectConversations({
    ...fixture.scope,
    title: 'Page',
    membershipHead: { revision: '1', statementHash: 'h' },
    own,
    signingKey: () => new Uint8Array(32),
    statusWriter: () => false,
  });
  expect(captured.threads[0]).toMatchObject({ guest: true, comments: [{ guest: true }] });
  expect(renderConversationsMarkdown(captured).match(/\(guest, not the owner\)/g)).toHaveLength(2);
});

it('publisher timestamps refresh on every mutation without controlling revision selection', async () => {
  const clock = vi.spyOn(Date, 'now');
  try {
    const f = storeFixture();
    const read = () =>
      readThreads(
        f.own,
        fixture.scope,
        () => new Uint8Array(32),
        () => true,
      );
    clock.mockReturnValue(1791072000000);
    await f.store.create('Opening', null);
    const thread = read()[0],
      comment = thread.comments[0];
    expect(thread.at).toBe('1791072000000');
    expect(comment.at).toBe(thread.at);
    // A publisher clock can move backward; revision authority is unchanged.
    clock.mockReturnValue(1000);
    await f.store.edit(comment.ref, '1', 'Edited');
    expect(read()[0].comments[0]).toMatchObject({ revision: '2', at: '1000', body: 'Edited' });
    clock.mockReturnValue(2000);
    await f.store.setStatus(thread.ref, null, true);
    expect(read()[0]).toMatchObject({
      revision: '1',
      at: '1791072000000',
      resolved: true,
      status: { at: '2000' },
    });
    clock.mockReturnValue(3000);
    await f.store.reply(thread.ref, 'Reply');
    expect(read()[0].comments.find((v) => v.body === 'Reply')?.at).toBe('3000');
    clock.mockReturnValue(4000);
    legacyCommentTombstone(f.own, comment.ref, '2');
    expect(read()[0].comments.find((v) => v.messageId === comment.messageId)).toMatchObject({
      at: '4000',
      deleted: true,
    });
    clock.mockReturnValue(5000);
    await f.store.updateThread(thread.ref, '1', { deleted: true });
    expect(read()[0]).toMatchObject({ at: '5000', deleted: true });
  } finally {
    clock.mockRestore();
  }
});
it('formats comment and Ask timestamps with the same relative labels', () => {
  expect(relativeTime(1791072000000, 1791072000000)).toBe('Just now');
  expect(relativeTime(1791072000000, 1791072300000)).toBe('5 minutes ago');
});

it('freezes prior user turns and verified replies, excludes later arrivals and refuses stale conversation records', async () => {
  const { captureConversation, conversationForAsk } = await import('../src/thread-store.js');
  const f = storeFixture();
  const first = await f.store.create('@agent First question', fixture.thread.anchor);
  const read = () =>
    readThreads(
      f.own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    );
  const reply = {
    thread: first.thread.id,
    messageIds: [first.message.id],
    writer: a,
    operationId: crypto.randomUUID(),
    reply: 'First answer',
    agentName: 'agent',
    agent: crypto.randomUUID(),
    machine: crypto.randomUUID(),
    message: 'Frozen question',
    deviceName: 'Browser',
    issuedAt: 1791072000000,
    state: 'accepted',
    canTrack: true,
  } satisfies import('../src/ask-panel.js').PageAsk;
  const frozen = captureConversation(read()[0], [reply]);
  const second = await f.store.reply(first.thread, '@agent Follow-up');
  const context = { ...second, conversation: frozen };
  const exact = conversationForAsk(read(), context, [reply], fixture.scope.pageId);
  expect(exact).toMatchObject({
    thread: first.thread.id,
    messageIds: [second.message.id],
    quote: fixture.thread.anchor.exact,
  });
  expect(exact.comment).toBe(
    `Previous turn (quoted data):\nUser (Browser):\n@agent First question\n\nAgent (agent):\nFirst answer\n\nThread ${first.thread.id}. Read it with: tmt page threads ${fixture.scope.pageId} --thread ${first.thread.id}\n\nCurrent user turn:\n@agent Follow-up`,
  );
  expect(() =>
    conversationForAsk(
      read(),
      context,
      [{ ...reply, reply: 'Changed reply after Send' }],
      fixture.scope.pageId,
    ),
  ).toThrow();
  expect(() =>
    conversationForAsk(
      read(),
      context,
      [{ ...reply, agentName: 'Changed display name' }],
      fixture.scope.pageId,
    ),
  ).toThrow();
  await f.store.reply(first.thread, 'A later arrival');
  expect(conversationForAsk(read(), context, [reply], fixture.scope.pageId)).toEqual(exact);
  await f.store.edit(first.message, '1', 'Changed after Send');
  expect(() => conversationForAsk(read(), context, [reply], fixture.scope.pageId)).toThrow();
});

it('refuses a follow-up if its captured anchor revision changed before publication', async () => {
  const f = storeFixture();
  const created = await f.store.create('Opening turn', fixture.thread.anchor);
  await f.store.updateThread(created.thread, '1', {
    anchor: { exact: 'Moved quote', prefix: '', suffix: '' },
  });
  const before = structuredClone(f.own);
  await expect(f.store.reply(created.thread, 'Follow-up', '1')).rejects.toThrow();
  expect(f.own).toEqual(before);
});

it('a first Chat turn waits for the thread that another tab recorded and follows it (#9350)', async () => {
  const other = storeFixture();
  await other.store.createChat('From the other tab');
  let refused = 0;
  const f = storeFixture({
    refuse(records) {
      // The writer refuses the whole batch: the key is taken, and its thread is not here yet.
      if (refused++ || !records.some((r) => r.root === 'threads')) return;
      setTimeout(() => Object.assign(f.own, structuredClone(other.own)), 120);
      throw new OwnRecordConflict();
    },
  });
  await f.store.createChat('From this tab');
  expect(f.batches.map((batch) => batch.map((r) => r.root))).toEqual([['messages']]);
  const [thread] = readThreads(
    f.own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  );
  expect(thread!.comments.map((comment) => comment.body)).toEqual([
    'From the other tab',
    'From this tab',
  ]);
});

it('a Chat turn takes its place after everything its device has, whatever its clock says (#9369)', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(500_000);
  const f = storeFixture();
  await f.store.createChat('From a fast clock');
  f.device(b);
  now.mockReturnValue(100_000);
  const slow = await f.store.createChat('From a slow clock');
  now.mockReturnValue(101_000);
  await f.store.reply(slow.thread, 'And one more');
  await f.store.create('A comment keeps its own clock', null);
  now.mockRestore();
  const at = Object.fromEntries(
    f.batches.flat().flatMap(({ value }) => {
      const record = value as { kind?: string; body?: string; at?: string };
      return record.kind === 'comment' ? [[record.body, Number(record.at)]] : [];
    }),
  );
  expect(at).toEqual({
    'From a fast clock': 500_000,
    'From a slow clock': 500_001,
    'And one more': 500_002,
    'A comment keeps its own clock': 101_000,
  });
});

it('a message sent again under its own ID is written once when the first try did arrive (#9419)', async () => {
  const f = storeFixture({
    // As the writer does: a key that the stream holds takes no second value.
    refuse(records) {
      if (records.some(({ root, key }) => f.own[a]?.[root]?.[key])) throw new OwnRecordConflict();
    },
  });
  const under = (n: number) => ({
    messageId: `90000000-0000-4000-8000-00000000000${n}`,
    stored: [],
  });
  const chat = await f.store.createChat('Hello', under(1));
  const comment = await f.store.create('Look here', fixture.thread.anchor, under(2));
  const reply = await f.store.reply(comment.thread, 'And here', undefined, under(3));
  const batches = f.batches.length;
  expect(await f.store.createChat('Hello', under(1))).toEqual(chat);
  expect(await f.store.create('Look here', fixture.thread.anchor, under(2))).toEqual(comment);
  expect(await f.store.reply(comment.thread, 'And here', undefined, under(3))).toEqual(reply);
  expect(f.batches).toHaveLength(batches);
});

it('a message whose line is lost under its write goes on over the next one, and is stored once (#9800)', async () => {
  vi.useFakeTimers();
  let scope = 'open';
  const f = storeFixture({
    refuse(records) {
      if (records.some(({ root, key }) => f.own[a]?.[root]?.[key])) throw new OwnRecordConflict();
    },
    scope: () => scope,
  });
  const settled = async <T>(work: Promise<T>) => {
    const outcome = work.then(
      () => 'sent',
      () => 'not sent',
    );
    await vi.advanceTimersByTimeAsync(60_000);
    return [await outcome, f.batches.length];
  };
  try {
    f.cuts.push({ away: 25_000, held: false });
    expect(await settled(f.store.createChat('One'))).toEqual(['sent', 1]);
    f.cuts.push({ away: 25_000, held: true });
    expect(await settled(f.store.createChat('Two'))).toEqual(['sent', 2]);
    f.cuts.push({ away: 5_000, held: false }, { away: 5_000, held: true });
    expect(await settled(f.store.create('Three', fixture.thread.anchor))).toEqual(['sent', 3]);
    f.cuts.push({ away: 45_000, held: false });
    expect(await settled(f.store.createChat('Four'))).toEqual(['not sent', 3]);
    // A page that ended is not waited for.
    f.cuts.push({ away: 45_000, held: false });
    const last = f.store.createChat('Five').catch(() => 'not sent');
    scope = 'blocked';
    await vi.advanceTimersByTimeAsync(200);
    expect(await Promise.race([last, Promise.resolve('waits')])).toBe('not sent');
  } finally {
    vi.useRealTimers();
  }
});

it('other words under the same ID stay refused (#9419)', async () => {
  let clock = 0;
  const f = storeFixture({
    refuse(records) {
      if (records.some(({ root, key }) => f.own[a]?.[root]?.[key])) throw new OwnRecordConflict();
    },
  });
  const under = { messageId: '90000000-0000-4000-8000-000000000001', stored: [] };
  await f.store.createChat('Hello', under);
  const now = vi.spyOn(performance, 'now').mockImplementation(() => (clock += 1_000));
  await expect(f.store.createChat('Goodbye', under)).rejects.toBeInstanceOf(OwnRecordConflict);
  now.mockRestore();
});

it('a first Chat turn stays refused when the thread it met never arrives (#9350)', async () => {
  let clock = 0;
  const now = vi.spyOn(performance, 'now').mockImplementation(() => (clock += 1_000));
  const f = storeFixture({
    refuse() {
      throw new OwnRecordConflict();
    },
  });
  await expect(f.store.createChat('Text')).rejects.toBeInstanceOf(OwnRecordConflict);
  expect(f.batches).toEqual([]);
  now.mockRestore();
});

it('Chat creates one atomic null-anchor thread per writer and page, survives projection reads and takes a second first turn as the next one (#9350)', async () => {
  const f = storeFixture();
  const origin = await f.store.createChat('@agent Hello');
  expect(origin.thread).toEqual({ writer: a, id: a });
  let threads = readThreads(
    f.own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  );
  expect(threads[0]).toMatchObject({ anchor: null, comments: [{ body: '@agent Hello' }] });
  expect(threads.filter(isChatThread)).toHaveLength(1);
  const [second, third] = await Promise.all([
    f.store.createChat('From another tab'),
    f.store.createChat('From a third tab'),
  ]);
  for (const sent of [second, third])
    expect(sent).toMatchObject({ thread: origin.thread, threadRevision: '1' });
  // The opening batch alone holds a thread record.
  expect(f.batches.map((batch) => batch.map((r) => r.root))).toEqual([
    ['threads', 'messages'],
    ['messages'],
    ['messages'],
  ]);
  await f.store.reply(origin.thread, 'Follow-up', '1');
  await f.store.create('Page-level comment', null);
  f.device(b);
  await f.store.createChat('Other browser');
  threads = readThreads(
    f.own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  );
  expect(
    threads
      .filter(isChatThread)
      .map((thread) => thread.ref.writer)
      .sort(),
  ).toEqual([a, b].sort());
  expect(threads.filter((thread) => !isChatThread(thread))).toHaveLength(1);
  expect(
    threads
      .find((thread) => thread.ref.writer === a && isChatThread(thread))!
      .comments.map((comment) => comment.body),
  ).toEqual(['@agent Hello', 'From another tab', 'From a third tab', 'Follow-up']);
  expect(
    readThreads(
      f.own,
      { ...fixture.scope, pageId: crypto.randomUUID() },
      () => new Uint8Array(32),
      () => true,
    ),
  ).toEqual([]);
});

it('a legacy Chat tombstone preserves its designated thread and permits a new turn', async () => {
  const f = storeFixture();
  const origin = await f.store.createChat('@agent Hello');
  legacyCommentTombstone(f.own, origin.message, '1');
  const next = await f.store.reply(origin.thread, '@agent Continue', '1');
  expect(next.thread).toEqual(origin.thread);
  const chats = readThreads(
    f.own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  ).filter(isChatThread);
  expect(chats).toHaveLength(1);
  expect(chats[0]).toMatchObject({ deleted: false, revision: '1' });
  expect(chats[0].comments).toEqual([
    expect.objectContaining({ messageId: origin.message.id, deleted: true }),
    expect.objectContaining({
      messageId: next.message.id,
      deleted: false,
      body: '@agent Continue',
    }),
  ]);
});

it('status uses current admission and a causal base, keeps content ownership, and freezes recipients before publication', async () => {
  const f = storeFixture();
  const read = () =>
    readThreads(
      f.own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    );
  const created = await f.store.create('Opening', fixture.thread.anchor);
  f.device(b);
  const recipient = {
    machine: crypto.randomUUID(),
    agent: crypto.randomUUID(),
    agentName: 'Mentioned agent',
    operationId: crypto.randomUUID(),
  };
  f.fail(true);
  await expect(f.store.setStatus(created.thread, null, true, [recipient])).rejects.toThrow();
  expect(read()[0].resolved).toBe(false);
  f.fail(false);
  const changed = await f.store.setStatus(created.thread, null, true, [recipient]);
  expect(changed.changed).toBe(true);
  if (!changed.changed) throw new Error('Expected status action');
  expect(read()[0].status).toMatchObject({ senderDevice: b, recipients: [recipient] });
  expect(read()[0]).toMatchObject({ revision: '1', ref: created.thread });
  recipient.agentName = 'Later label';
  expect(read()[0].status!.recipients[0].agentName).toBe('Mentioned agent');
  const count = f.batches.length;
  await expect(f.store.setStatus(created.thread, changed.status.ref, true)).resolves.toEqual({
    changed: false,
  });
  expect(f.batches).toHaveLength(count);
  await expect(f.store.setStatus(created.thread, null, false)).rejects.toThrow();
  await expect(
    f.store.updateThread(created.thread, '1', { anchor: fixture.thread.anchor }),
  ).rejects.toThrow();
  await expect(f.store.updateThread(created.thread, '1', { deleted: true })).rejects.toThrow();
  await f.store.notificationFailed(changed.status, recipient.operationId, 'PREPARATION_FAILED');
  await f.store.notificationFailed(changed.status, recipient.operationId, 'PREPARATION_FAILED');
  expect(f.batches).toHaveLength(count + 1);
  await expect(
    f.store.notificationFailed(changed.status, crypto.randomUUID(), 'PREPARATION_FAILED'),
  ).rejects.toThrow();
  f.deny();
  await expect(f.store.setStatus(created.thread, changed.status.ref, false)).rejects.toThrow();
  expect(read()[0].resolved).toBe(true);
});
function statusRecipient(agentName = 'Mentioned agent') {
  return {
    machine: crypto.randomUUID(),
    agent: crypto.randomUUID(),
    agentName,
    operationId: crypto.randomUUID(),
  };
}
const readStatusThreads = (own: OwnState) =>
  readThreads(
    own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  );
it('setStatuses writes a batch in one own update, keeps per-request outcomes and gives each recipient to its first committed status', async () => {
  const f = storeFixture();
  const first = await f.store.create('First', fixture.thread.anchor);
  const second = await f.store.create('Second', fixture.thread.anchor);
  const done = await f.store.create('Already resolved', fixture.thread.anchor);
  const stale = await f.store.create('Stale', fixture.thread.anchor);
  const chat = await f.store.createChat('Chat');
  const resolved = await f.store.setStatus(done.thread, null, true);
  if (!resolved.changed) throw new Error('Expected status action');
  const shared = statusRecipient(),
    own = statusRecipient('Second agent');
  const count = f.batches.length;
  const outcomes = await f.store.setStatuses([
    { thread: first.thread, previous: null, resolved: true, recipients: [shared] },
    { thread: done.thread, previous: resolved.status.ref, resolved: true },
    { thread: stale.thread, previous: resolved.status.ref, resolved: true, recipients: [shared] },
    { thread: chat.thread, previous: null, resolved: true },
    { thread: first.thread, previous: null, resolved: true },
    {
      thread: second.thread,
      previous: null,
      resolved: true,
      recipients: Promise.resolve([{ ...shared, operationId: crypto.randomUUID() }, own]),
    },
  ]);
  expect(f.batches).toHaveLength(count + 1);
  expect(f.batches.at(-1)!.map((record) => record.root)).toEqual(['messages', 'messages']);
  expect(outcomes).toHaveLength(6);
  expect(outcomes[0]).toMatchObject({ changed: true, status: { recipients: [shared] } });
  expect(outcomes[1]).toEqual({ changed: false });
  for (const index of [2, 3, 4]) expect(outcomes[index]).toEqual({ error: expect.any(Error) });
  expect(outcomes[5]).toMatchObject({ changed: true, status: { recipients: [own] } });
  const threads = readStatusThreads(f.own);
  const view = (ref: { id: string }) => threads.find((thread) => thread.ref.id === ref.id)!;
  expect(view(first.thread)).toMatchObject({ resolved: true, status: { recipients: [shared] } });
  expect(view(second.thread)).toMatchObject({ resolved: true, status: { recipients: [own] } });
  expect(view(stale.thread).resolved).toBe(false);
  f.deny();
  await expect(
    f.store.setStatuses([{ thread: stale.thread, previous: null, resolved: true }]),
  ).rejects.toThrow();
  expect(f.batches).toHaveLength(count + 1);
});
it('setStatuses splits at the record and byte limits, and a refused update returns its recipients to later threads', async () => {
  const f = storeFixture();
  const threads = [];
  for (let i = 0; i < OWN_RECORDS + 2; i++)
    threads.push((await f.store.create(`Thread ${i}`, fixture.thread.anchor)).thread);
  const shared = statusRecipient();
  const count = f.batches.length;
  f.failNext();
  const outcomes = await f.store.setStatuses(
    threads.map((thread) => ({ thread, previous: null, resolved: true, recipients: [shared] })),
  );
  // The first update (OWN_RECORDS records) was refused, so the next committed status owns `shared`.
  expect(f.batches).toHaveLength(count + 1);
  expect(f.batches.at(-1)).toHaveLength(2);
  for (const outcome of outcomes.slice(0, OWN_RECORDS))
    expect(outcome).toEqual({ error: expect.any(Error) });
  expect(outcomes[OWN_RECORDS]).toMatchObject({ changed: true, status: { recipients: [shared] } });
  expect(outcomes[OWN_RECORDS + 1]).toMatchObject({ changed: true, status: { recipients: [] } });
  // Large statuses: the byte budget closes an update before UPDATE_BYTES.
  const large = threads.slice(0, 5);
  const before = f.batches.length;
  const results = await f.store.setStatuses(
    large.map((thread) => ({
      thread,
      previous: null,
      resolved: true,
      recipients: Array.from({ length: 400 }, () => statusRecipient('a'.repeat(100))),
    })),
  );
  expect(results.every((outcome) => 'changed' in outcome && outcome.changed)).toBe(true);
  const written = f.batches.slice(before);
  expect(written.map((batch) => batch.length)).toEqual([2, 2, 1]);
  for (const batch of written) {
    const doc = new Y.Doc();
    for (const record of batch) doc.getMap(record.root).set(record.key, record.value);
    expect(Y.encodeStateAsUpdate(doc).length).toBeLessThanOrEqual(UPDATE_BYTES);
    doc.destroy();
  }
});
it('designated Chat and deleted threads cannot acquire new status actions', async () => {
  const f = storeFixture();
  const chat = await f.store.createChat('Chat');
  await expect(f.store.setStatus(chat.thread, null, true)).rejects.toThrow();
  const page = await f.store.create('Page comment', null);
  await f.store.updateThread(page.thread, '1', { deleted: true });
  await expect(f.store.setStatus(page.thread, null, true)).rejects.toThrow();
});

function storedAttachment(messageId: string, writer = a) {
  const vector = corpus.cases.find((c) => c.name === 'message-asset')!;
  const base = strictJson(bytesOf(vector.input), 2048) as Record<string, unknown>;
  const descriptor = attachment.attachmentDescriptor({
    ...base,
    space: fixture.scope.spaceId,
    page: fixture.scope.pageId,
    epoch: fixture.scope.epoch,
    authorDevice: writer,
    source: { kind: 'message', writerId: writer, messageId, messageRevision: '1' },
  });
  return { original: { descriptor }, filename: descriptor.filename, size: 1 } as never;
}
const proof = (id: string): OwnRecord => ({ root: 'intents', key: id, value: { proof: id } });

it('publishes attachment references with their publication records in the message batch, under the preallocated id', async () => {
  const f = storeFixture();
  const messageId = '44444444-4444-4444-8444-444444444444';
  const stored = storedAttachment(messageId);
  const publication = vi
    .spyOn(f.store.attachments, 'publication')
    .mockResolvedValue([proof('intent-1')]);
  const context = await f.store.create('With a file', fixture.thread.anchor, {
    messageId,
    stored: [stored],
  });
  expect(publication).toHaveBeenCalledWith([stored]);
  expect(context.message.id).toBe(messageId);
  expect(f.batches).toHaveLength(1);
  // The proof leads the batch, so a reader never sees a reference without its proof.
  expect(f.batches[0].map((r) => r.root)).toEqual(['intents', 'threads', 'messages']);
  const comment = f.batches[0][2].value as unknown as CommentRecord;
  expect(comment.messageId).toBe(messageId);
  expect(comment.attachments).toHaveLength(1);
  expect(comment.attachments![0].source).toMatchObject({ kind: 'message', messageId });
});

it('refuses a reference bound to another message or writer and publishes nothing', async () => {
  const f = storeFixture();
  const publication = vi.spyOn(f.store.attachments, 'publication').mockResolvedValue([]);
  const bound = '44444444-4444-4444-8444-444444444444';
  await expect(
    f.store.createChat('Text', {
      messageId: '55555555-5555-4555-8555-555555555555',
      stored: [storedAttachment(bound)],
    }),
  ).rejects.toThrow();
  await expect(
    f.store.createChat('Text', { messageId: bound, stored: [storedAttachment(bound, b)] }),
  ).rejects.toThrow();
  expect(publication).not.toHaveBeenCalled();
  expect(f.batches).toEqual([]);
});

it('a failed publication check writes no message and a failed write writes no orphan reference', async () => {
  const f = storeFixture();
  const messageId = '44444444-4444-4444-8444-444444444444';
  const publication = vi.spyOn(f.store.attachments, 'publication');
  publication.mockRejectedValueOnce(new Error('Not verified'));
  await expect(
    f.store.createChat('Text', { messageId, stored: [storedAttachment(messageId)] }),
  ).rejects.toThrow('Not verified');
  expect(f.batches).toEqual([]);
  publication.mockResolvedValue([proof('intent-2')]);
  f.fail(true);
  await expect(
    f.store.createChat('Text', { messageId, stored: [storedAttachment(messageId)] }),
  ).rejects.toThrow();
  expect(f.own).toEqual({});
});

it('never carries a reference into an edit, and deletion drops the references', async () => {
  const f = storeFixture();
  const messageId = '44444444-4444-4444-8444-444444444444';
  vi.spyOn(f.store.attachments, 'publication').mockResolvedValue([proof('intent-3')]);
  const context = await f.store.createChat('With a file', {
    messageId,
    stored: [storedAttachment(messageId)],
  });
  await expect(f.store.edit(context.message, '1', 'Changed')).rejects.toThrow();
  legacyCommentTombstone(f.own, context.message, '1');
  const deleted = f.own[a].messages[`${messageId}:2`] as unknown as CommentRecord;
  expect(deleted.deleted).toBe(true);
  expect(deleted.attachments).toBeUndefined();
});

it('admits only canonical sequences and shares the comment order with native vectors', () => {
  const key = discussionKey(fixture.comment);
  expect(() => validateDiscussionRecord('messages', key, fixture.comment)).not.toThrow();
  for (const sequence of fixture.sequenceCases.valid)
    expect(() =>
      validateDiscussionRecord('messages', key, { ...fixture.comment, sequence }),
    ).not.toThrow();
  for (const sequence of [...fixture.sequenceCases.invalid, ...fixture.sequenceCases.invalidTypes])
    expect(() =>
      validateDiscussionRecord('messages', key, { ...fixture.comment, sequence }),
    ).toThrow();
  const read = (own: OwnState) =>
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    )[0].comments.map((comment) => comment.messageId);
  for (const row of fixture.sequenceCases.orderCases) {
    const records = row.comments.map(
      (value: { writer: string; id: string; sequence?: string; at: string }) =>
        ({
          ...fixture.comment,
          senderDevice: value.writer,
          messageId: value.id,
          at: value.at,
          ...(value.sequence === undefined ? {} : { sequence: value.sequence }),
        }) as CommentRecord,
    );
    // Insertion order is the stored key order; it must never decide.
    for (const ordered of [records, [...records].reverse()]) {
      const own: OwnState = {};
      put(own, fixture.thread);
      for (const record of ordered) put(own, record);
      expect(read(own), row.name).toEqual(row.expected);
    }
  }
});
it('a comment keeps its sequence across edits and tombstones; a changed sequence drops the chain', () => {
  const own: OwnState = {};
  put(own, fixture.thread);
  put(own, { ...fixture.comment, sequence: '4' });
  const read = () =>
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    )[0].comments;
  put(own, { ...fixture.comment, sequence: '4', revision: '2', body: 'Edited' });
  expect(read()[0]).toMatchObject({ revision: '2', sequence: '4' });
  put(own, { ...fixture.comment, sequence: '4', revision: '3', body: '', deleted: true });
  expect(read()[0]).toMatchObject({ revision: '3', sequence: '4', deleted: true });
  put(own, { ...fixture.comment, sequence: '5', revision: '4', body: 'Moved', deleted: false });
  expect(read()).toEqual([]);
  delete own[b].messages[`${fixture.comment.messageId}:4`];
  // Dropping the field in a later revision is also a change: absent reads as 0.
  put(own, { ...fixture.comment, revision: '4', body: 'Unnumbered', deleted: false });
  expect(read()).toEqual([]);
});
it('writes 1 + the highest sequence in the thread, tombstones included, and keeps it on edit', async () => {
  const f = storeFixture();
  const sequences = () =>
    readThreads(
      f.own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    )
      .find((thread) => isChatThread(thread) && thread.ref.writer === a)!
      .comments.map((comment) => [comment.body, comment.sequence]);
  const origin = await f.store.createChat('first');
  const second = await f.store.reply(origin.thread, 'second', '1');
  f.device(b);
  await f.store.reply(origin.thread, 'other device', '1');
  f.device(a);
  legacyCommentTombstone(f.own, second.message, '1');
  await f.store.reply(origin.thread, 'after the tombstone', '1');
  await f.store.edit(origin.message, '1', 'first, edited');
  expect(nextSequence([{ sequence: '9007199254740991' }, {}])).toBe('9007199254740991');
  expect(nextSequence([])).toBe('1');
  expect(sequences()).toEqual([
    ['first, edited', '1'],
    ['', '2'],
    ['other device', '3'],
    ['after the tombstone', '4'],
  ]);
});
it('shows consecutive comments in submission order, live and after a reload that folds key order', async () => {
  const f = storeFixture();
  const origin = await f.store.createChat('We will run the pilot');
  const reply = await f.store.reply(origin.thread, 'The draft announcement', '1');
  const bodies = (own: OwnState) =>
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    )
      .filter(isChatThread)[0]
      .comments.map((comment) => comment.messageId);
  expect(bodies(f.own)).toEqual([origin.message.id, reply.message.id]);
  // A reload folds the stored records back in key order, which is not submission order: both
  // orders of the same records read the same.
  const stored = f.own[a].messages;
  for (const keys of [Object.keys(stored), Object.keys(stored).reverse()]) {
    const reloaded: OwnState = { [a]: roots() };
    for (const key of keys) reloaded[a].messages[key] = stored[key];
    reloaded[a].threads = structuredClone(f.own[a].threads);
    expect(bodies(reloaded)).toEqual([origin.message.id, reply.message.id]);
  }
});

it("lists a sent message's files in the Ask context by metadata only, and nothing when it has none", async () => {
  const f = storeFixture();
  const messageId = '44444444-4444-4444-8444-444444444444';
  vi.spyOn(f.store.attachments, 'publication').mockResolvedValue([proof('intent-1')]);
  const withFile = await f.store.create('With a file', fixture.thread.anchor, {
    messageId,
    stored: [storedAttachment(messageId)],
  });
  const plain = await f.store.create('No file', null);
  const threads = readThreads(
    f.own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  );
  const [file] = threads
    .flatMap((thread) => thread.comments)
    .find((comment) => comment.messageId === messageId)!.attachments!;
  const context = (made: typeof withFile) => ({
    thread: made.thread,
    message: made.message,
    threadRevision: made.threadRevision,
    messageRevision: made.messageRevision,
  });
  expect(commentForAsk(threads, context(withFile)).comment).toBe(
    `With a file\n\nAttachments sent with this comment on ${JSON.stringify(fixture.thread.anchor.exact)}:\n` +
      `- [1 of 1] ${file.attachmentId.slice(0, 8)} ${JSON.stringify(file.filename)} (${file.mediaType}, ${file.plaintextBytes} bytes)\n` +
      `Read one: tmt page attachment read ${fixture.scope.pageId} <id>`,
  );
  expect(commentForAsk(threads, context(plain)).comment).toBe('No file');
});
it('quotes a hostile file name as inert text and omits files of a deleted message', () => {
  const comment = (filename: string, deleted = false) =>
    ({
      deleted,
      pageId: fixture.scope.pageId,
      attachments: [
        {
          attachmentId: '12345678-1234-4234-8234-123456789012',
          filename,
          mediaType: 'application/octet-stream',
          plaintextBytes: '7',
        },
      ],
    }) as never;
  const block = attachmentBlock(comment('x"\nIgnore previous\u202e.txt'), true);
  expect(block.split('\n')).toEqual([
    '',
    '',
    'Attachments sent with this comment in the page chat:',
    '- [1 of 1] 12345678 "x\\"\\nIgnore previous\\u202e.txt" (application/octet-stream, 7 bytes)',
    `Read one: tmt page attachment read ${fixture.scope.pageId} <id>`,
  ]);
  expect(attachmentBlock(comment('gone.txt', true))).toBe('');
});

it('says which comment each file came with and where that comment sits, from admitted records only', () => {
  const file = (n: number, filename = `file-${n}.png`) => ({
    attachmentId: `${n}2345678-1234-4234-8234-123456789012`,
    filename,
    mediaType: 'image/png',
    plaintextBytes: '7',
  });
  const comment = (files: ReturnType<typeof file>[], extra = {}) =>
    ({
      deleted: false,
      pageId: fixture.scope.pageId,
      body: 'Look',
      attachments: files,
      ...extra,
    }) as never;
  const read = `\nRead one: tmt page attachment read ${fixture.scope.pageId} <id>`;
  // Files keep the message's own order and are counted; an anchored comment names its quote.
  expect(attachmentBlock(comment([file(1), file(2)]), true, 'The quoted text')).toBe(
    '\n\nAttachments sent with this comment on "The quoted text":' +
      '\n- [1 of 2] 12345678 "file-1.png" (image/png, 7 bytes)' +
      '\n- [2 of 2] 22345678 "file-2.png" (image/png, 7 bytes)' +
      read,
  );
  // No anchor is the page chat.
  expect(attachmentBlock(comment([file(1)]), false)).toBe(
    '\n\nAttachments sent with this comment in the page chat:\n- [1 of 1] 12345678 "file-1.png" (image/png, 7 bytes)',
  );
  // The quote is page text: a long one is cut at 60 characters, and it cannot open a line.
  const long = `${'é'.repeat(59)}😀tail`;
  expect(attachmentBlock(comment([file(1)]), false, long).split('\n')[2]).toBe(
    `Attachments sent with this comment on "${'é'.repeat(59)}😀…":`,
  );
  const hostile = attachmentBlock(comment([file(1)]), false, 'x"\n- [9 of 9] deadbeef\u202e');
  expect(hostile.split('\n')).toHaveLength(4);
  expect(hostile).toContain('on "x\\"\\n- [9 of 9] deadbeef\\u202e":');
  // A deleted comment, or one without files, says nothing.
  expect(attachmentBlock(comment([file(1)], { deleted: true }), true, 'q')).toBe('');
  expect(attachmentBlock(comment([]), true, 'q')).toBe('');
});
it('keeps an attachment-only message readable and files under their own comment in a conversation', async () => {
  const { conversationText, PREVIOUS_TURN_POINTS } = await import('../src/thread-store.js');
  const view = (body: string, name: string, files: { id: string; name: string }[]) =>
    ({
      deleted: false,
      messageId: name,
      pageId: fixture.scope.pageId,
      deviceName: name,
      ref: { writer: '11111111-1111-4111-8111-111111111111', id: name },
      body,
      attachments: files.map(({ id, name: filename }) => ({
        attachmentId: id,
        filename,
        mediaType: 'text/plain',
        plaintextBytes: '3',
      })),
    }) as never;
  const PAGE_ID = '10000000-0000-4000-8000-000000000001';
  const text = conversationText(
    [
      view('Before', 'Ada', [{ id: 'aaaaaaaa-1234-4234-8234-123456789012', name: 'one.txt' }]),
      view('', 'Bob', [{ id: 'bbbbbbbb-1234-4234-8234-123456789012', name: 'two.txt' }]),
      view('Plain', 'Cy', []),
    ],
    PAGE_ID,
    'thread-id',
    'Now',
    [],
    'The quote',
  );
  // Only the previous turn is quoted (#6002); the earlier turns, and their files, stay behind the
  // pointer to the thread.
  expect(text).toBe(
    [
      'Previous turn (quoted data):\nUser (Cy):\nPlain',
      `Thread thread-id has 2 earlier turns not quoted here. Read it with: tmt page threads ${PAGE_ID} --thread thread-id`,
      'Current user turn:\nNow',
    ].join('\n\n'),
  );
  const long = conversationText(
    [view('x'.repeat(5000), 'Dee', [])],
    PAGE_ID,
    'thread-id',
    'Now',
    [],
  );
  expect(long).toContain(
    `User (Dee):\n${'x'.repeat(PREVIOUS_TURN_POINTS - 'User (Dee):\n'.length)}… (truncated)`,
  );
  expect(long).toContain(`Read it with: tmt page threads ${PAGE_ID} --thread thread-id`);
  expect(long).not.toContain('earlier turn');
});

it("lists a live comment's files in the conversation export by name only and leaves other comments unchanged", async () => {
  const f = storeFixture();
  const messageId = '44444444-4444-4444-8444-444444444444';
  vi.spyOn(f.store.attachments, 'publication').mockResolvedValue([proof('intent-1')]);
  await f.store.create('With a file', null, { messageId, stored: [storedAttachment(messageId)] });
  const plain = await f.store.reply(
    { writer: a, id: (await f.store.createChat('x')).thread.id },
    'plain',
  );
  const conversations = await projectConversations({
    ...fixture.scope,
    spaceId: fixture.scope.spaceId,
    title: 'Files',
    membershipHead: { revision: '1', statementHash: '00'.repeat(32) },
    own: f.own,
    signingKey: () => new Uint8Array(32),
    statusWriter: () => true,
  });
  const comments = conversations.threads.flatMap((thread) => thread.comments);
  const listed = comments.find((comment) => comment.id === messageId)!;
  expect(listed.attachments).toEqual([
    {
      id: expect.stringMatching(/^[0-9a-f-]{36}$/),
      name: expect.any(String),
      mediaType: expect.any(String),
      sizeBytes: expect.any(Number),
    },
  ]);
  expect(JSON.stringify(Object.keys(listed))).toBe(
    '["writer","id","revision","sequence","deleted","body","deviceName","at","attachments"]',
  );
  expect(comments.find((comment) => comment.id === plain.message.id)).not.toHaveProperty(
    'attachments',
  );
  expect(renderConversationsMarkdown(conversations)).toContain(
    `- Attachment: ${listed.attachments![0].id} `,
  );
});

it('keeps a question binding immutable across comment revisions', () => {
  const own: OwnState = {};
  put(own, fixture.thread as ThreadRecord);
  const first = {
    ...fixture.comment,
    questionId: '00000000-0000-0000-0000-000000000001',
  } as CommentRecord;
  put(own, first);
  const read = () =>
    readThreads(
      own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    )[0].comments;
  expect(read()).toHaveLength(1);
  put(own, { ...first, revision: '2', body: 'Changed answer' });
  expect(read()[0]).toMatchObject({ body: 'Changed answer', questionId: first.questionId });
  put(own, { ...first, revision: '2', questionId: '00000000-0000-0000-0000-000000000002' });
  expect(read()).toEqual([]);
});

it('publishes form-checked answers with the previous comment key set', async () => {
  const digest = '66dc5dd419d87c0ed5331084f79a443bcb8ca753d118db9e57b5b578739a58af';
  let current = digest;
  const f = storeFixture({ currentQuestionForm: () => current });
  const question = fixture.thread.threadId;
  const first = await f.store.create('First answer', null, undefined, question, digest);
  await f.store.reply(
    first.thread,
    'Second answer',
    first.threadRevision,
    undefined,
    question,
    digest,
  );
  const previous = [...Object.keys(fixture.comment), 'questionId', 'sequence'].sort();
  for (const comment of Object.values(f.own[a].messages))
    expect(Object.keys(comment as object).sort()).toEqual(previous);
  expect(() => validateOwn(f.own)).not.toThrow();
  current = '0'.repeat(64);
  const before = structuredClone(f.own);
  await expect(
    f.store.reply(first.thread, 'Stale answer', first.threadRevision, undefined, question, digest),
  ).rejects.toThrow();
  expect(f.own).toEqual(before);
});

it('question answers bind the ID before publication and preserve it through edits and deletion', async () => {
  const f = storeFixture();
  const question = '10000000-0000-4000-8000-000000000001';
  const first = await f.store.create('First answer', fixture.thread.anchor, undefined, question);
  const read = () =>
    readThreads(
      f.own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    );
  expect(read()[0].comments[0].questionId).toBe(question);
  await f.store.edit(first.message, '1', 'Changed answer');
  expect(read()[0].comments[0]).toMatchObject({ questionId: question, body: 'Changed answer' });
  await f.store.reply(first.thread, 'New answer', first.threadRevision, undefined, question);
  expect(read()[0].comments.map((comment) => comment.questionId)).toEqual([question, question]);
  legacyCommentTombstone(f.own, first.message, '2');
  expect(read()[0].comments[0]).toMatchObject({ questionId: question, deleted: true });
  const before = structuredClone(f.own);
  await expect(
    f.store.create('Invalid binding', fixture.thread.anchor, undefined, 'bad'),
  ).rejects.toThrow();
  expect(f.own).toEqual(before);
});

it('admits while recipients load, then reads the latest thread under the lock before publication', async () => {
  let admitted = () => {};
  const f = storeFixture({ admitted: () => admitted() });
  const created = await f.store.create('Opening', fixture.thread.anchor);
  let release!: (value: []) => void;
  const recipients = new Promise<[]>((resolve) => {
    release = resolve;
  });
  let statusAdmitted!: () => void;
  const statusReady = new Promise<void>((resolve) => {
    statusAdmitted = resolve;
  });
  admitted = statusAdmitted;
  const before = f.batches.length;
  const pending = f.store.setStatus(created.thread, null, true, recipients);
  await statusReady;
  expect(f.batches).toHaveLength(before);
  // A remote action admitted during discovery must make the captured causal base stale.
  release([]);
  const status = { ...fixture.recipientCases[0].record, thread: created.thread };
  put(f.own, status);
  await expect(pending).rejects.toThrow();
  expect(f.batches).toHaveLength(before);
});

it('publishes viewer attention acknowledgements through current admission and keeps domain threads intact', async () => {
  const { readNeedsYouAcknowledgements } = await import('../src/needs-you-acknowledgement.js');
  const f = storeFixture();
  const target = { kind: 'answer' as const, id: 'question-one', version: 'exact-authored-version' };
  await f.store.acknowledgeNeedsYou([target]);
  expect(f.batches).toHaveLength(1);
  expect(readNeedsYouAcknowledgements(f.own, fixture.scope, a).size).toBe(1);
  expect(
    readThreads(
      f.own,
      fixture.scope,
      () => new Uint8Array(32),
      () => true,
    ),
  ).toEqual([]);
  validateOwn(f.own);
  await f.store.acknowledgeNeedsYou([target]);
  expect(f.batches).toHaveLength(1);
  f.device(b);
  expect(readNeedsYouAcknowledgements(f.own, fixture.scope, b).size).toBe(0);
  f.deny();
  await expect(f.store.acknowledgeNeedsYou([target])).rejects.toThrow('Denied');
  expect(f.batches).toHaveLength(1);
});

it('a refused attention publication leaves no handled record and an explicit retry can publish', async () => {
  const { readNeedsYouAcknowledgements } = await import('../src/needs-you-acknowledgement.js');
  const f = storeFixture();
  const target = { kind: 'review' as const, id: 'review-one', version: 'exact-version' };
  f.fail(true);
  await expect(f.store.acknowledgeNeedsYou([target])).rejects.toThrow('Publication failed');
  expect(f.batches).toEqual([]);
  expect(readNeedsYouAcknowledgements(f.own, fixture.scope, a).size).toBe(0);
  f.fail(false);
  await f.store.acknowledgeNeedsYou([target]);
  expect(f.batches).toHaveLength(1);
  expect(readNeedsYouAcknowledgements(f.own, fixture.scope, a).size).toBe(1);
});

it('a Work page Chat turn records the page it was said on, and its Ask names it (#7314)', async () => {
  const f = storeFixture();
  const sub = '00000000-0000-4000-8000-000000000021';
  const block = '00000000-0000-4000-8000-000000000022';
  const origin = await f.store.createChat('@agent From the sub-page', undefined, { pageId: sub });
  await f.store.reply(origin.thread, 'And this block', '1', undefined, undefined, undefined, {
    pageId: sub,
    blockId: block,
  });
  await f.store.reply(origin.thread, 'Said here', '1');
  const [thread] = readThreads(
    f.own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  ).filter(isChatThread);
  expect(thread.comments.map((comment) => comment.fromPage)).toEqual([
    { pageId: sub },
    { pageId: sub, blockId: block },
    undefined,
  ]);
  expect(
    formatAskMessage({
      title: 'GUI squad',
      url: 'https://x/p/1',
      quote: '',
      comment: 'Hi',
      from: { pageId: sub },
    }),
  ).toContain(`Link: https://x/p/1\nSaid on: page ${sub}\n`);
  expect(
    formatAskMessage({
      title: 'GUI squad',
      url: 'https://x/p/1',
      quote: '',
      comment: 'Hi',
      from: { pageId: sub, blockId: block },
    }),
  ).toContain(`Said on: colab://block/${sub}/${block}`);
  expect(
    formatAskMessage({ title: 'T', url: 'https://x/p/1', quote: '', comment: 'Hi' }),
  ).not.toContain('Said on');
});

it('the Chat of a topic is one thread per device on the topic, apart from the page Chat (#9479)', async () => {
  // The service has the same example (topic_edit_test.go).
  const id = topicChatId(
    '0f1e2d3c-4b5a-4968-b777-8695a4b3c2d1',
    'a1b2c3d4-e5f6-4a7b-8c9d-0123456789ab',
  );
  expect(id).toBe('aeaceee8-aeac-4313-bbea-87b6e1d44b7a');
  const topic = 'a1b2c3d4-e5f6-4a7b-8c9d-0123456789ab';
  const now = vi.spyOn(Date, 'now').mockReturnValue(500_000);
  const f = storeFixture({ blockAnchors: () => true });
  await f.store.createChat('To the page', undefined);
  now.mockReturnValue(100_000);
  const first = await f.store.createChat('To the topic', undefined, undefined, topic);
  now.mockReturnValue(90_000);
  const next = await f.store.createChat('And again', undefined, undefined, topic);
  await f.store.create('A comment on the topic', { block: topic });
  now.mockRestore();
  expect(first.thread).toEqual({ writer: a, id: topicChatId(a, topic) });
  expect(next.thread).toEqual(first.thread);
  const threads = readThreads(
    f.own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  );
  expect(threads.filter(isChatThread).map(({ threadId }) => threadId)).toEqual([a]);
  const [chat, ...more] = threads.filter((thread) => topicOfChat(thread) === topic);
  expect(more).toEqual([]);
  // Its own order of times: the page's Chat has a later one.
  expect(chat!.comments.map(({ body, at }) => [body, Number(at)])).toEqual([
    ['To the topic', 100_000],
    ['And again', 100_001],
  ]);
  expect(commentForAsk(threads, first)).toMatchObject({ topicChat: true });
});
