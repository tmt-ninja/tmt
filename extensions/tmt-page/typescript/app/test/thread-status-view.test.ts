import { discussionResolvedLabel } from '../src/thread-panel.js';
import { cardOrder, listedThreads, threadCard, threadKey } from '../src/comments-listing.js';
import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import { readThreads, discussionKey, type DiscussionRecord } from '../src/thread-records.js';
import {
  openThreadCount,
  projectThreadStatus,
  ThreadStatusSeen,
} from '../src/thread-status-view.js';
import type { OwnState, JsonValue } from '../src/fold-protocol.js';
const fixture = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/discussion-v1.json', import.meta.url), 'utf8'),
);
function thread() {
  const row = fixture.statusCases.find((value: { name: string }) => value.name === 'agent resolve');
  const own: OwnState = {};
  for (const record of [row.thread, ...row.actions] as DiscussionRecord[]) {
    own[record.senderDevice] ??= { threads: {}, messages: {}, intents: {}, replies: {} };
    own[record.senderDevice][record.kind === 'thread' ? 'threads' : 'messages'][
      discussionKey(record)
    ] = record as unknown as JsonValue;
  }
  return readThreads(
    own,
    fixture.scope,
    () => new Uint8Array(32),
    () => true,
  )[0];
}
it('keeps an agent resolution unseen until an explicit open, including reload and new winning actions', () => {
  const value = thread();
  const values = new Map<string, string>();
  const storage = {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => {
      values.set(key, value);
    },
  };
  const seen = () => new ThreadStatusSeen(fixture.scope, fixture.thread.senderDevice, storage);
  expect(projectThreadStatus(value, seen())).toMatchObject({
    resolved: true,
    unseen: true,
    actor: 'agent',
    actorName: value.status?.agentName,
  });
  expect(values.size).toBe(0);
  expect(seen().unseen(value)).toBe(true);
  seen().opened(value);
  expect(seen().unseen(value)).toBe(false);
  expect(values.size).toBe(1);
  const changed = structuredClone(value);
  changed.status!.ref.id = fixture.comment.messageId;
  expect(seen().unseen(changed)).toBe(true);
  expect(
    new ThreadStatusSeen(
      { ...fixture.scope, epoch: '2' },
      fixture.thread.senderDevice,
      storage,
    ).unseen(value),
  ).toBe(true);
  expect(
    new ThreadStatusSeen(fixture.scope, fixture.comment.messageId, storage).unseen(value),
  ).toBe(true);
});
it('counts only open live non-Chat threads and keeps status independent of attention storage', () => {
  const resolved = thread();
  const open = { ...resolved, resolved: false, status: undefined };
  const chat = { ...open, anchor: null, ref: { ...open.ref, id: open.ref.writer } };
  const deleted = { ...open, deleted: true };
  expect(openThreadCount([resolved, open, chat, deleted])).toBe(1);
  expect(projectThreadStatus(chat, undefined, true).controllable).toBe(false);
  // Resolve/Reopen needs owner-member provenance on the local device, not just a live thread.
  expect(projectThreadStatus(open, undefined, true).controllable).toBe(true);
  expect(projectThreadStatus(open).controllable).toBe(false);
  expect(projectThreadStatus(open, undefined, false).controllable).toBe(false);
  const unavailable = {
    getItem: () => {
      throw new Error('unavailable');
    },
    setItem: () => {
      throw new Error('unavailable');
    },
  };
  const broken = new ThreadStatusSeen(fixture.scope, fixture.thread.senderDevice, unavailable);
  expect(projectThreadStatus(resolved, broken).resolved).toBe(true);
  expect(() => broken.opened(resolved)).not.toThrow();
  expect(broken.unseen(resolved)).toBe(false);
  expect(
    new ThreadStatusSeen(fixture.scope, fixture.thread.senderDevice, unavailable).unseen(resolved),
  ).toBe(true);
});

it('removes a resolved thread from Open even when selected', () => {
  const base = thread();
  const open = { ...base, threadId: 'open', ref: { ...base.ref, id: 'open' }, resolved: false };
  const resolved = { ...base, threadId: 'resolved', ref: { ...base.ref, id: 'resolved' } };
  const deleted = { ...open, threadId: 'deleted', deleted: true };
  const chat = {
    ...open,
    threadId: open.ref.writer,
    anchor: null,
    ref: { ...open.ref, id: open.ref.writer },
  };
  const numbers = new Map([
    [threadKey(open), 2],
    [threadKey(resolved), 1],
  ]);
  const all = [open, chat, deleted, resolved];
  expect(listedThreads(all, numbers, 'open', null)).toEqual([open]);
  expect(listedThreads(all, numbers, 'open', threadKey(resolved))).toEqual([open]);
  expect(listedThreads(all, numbers, 'all', null)).toEqual([resolved, open]);
  expect(listedThreads(all, numbers, 'all', threadKey(deleted))).not.toContain(deleted);
  // The cards put open threads before resolved ones (m3, #7089).
  expect(cardOrder(listedThreads(all, numbers, 'all', null))).toEqual([open, resolved]);
});
it('keeps the selected needs-you thread after acknowledgement', () => {
  const open = { ...thread(), resolved: false, status: undefined };
  const numbers = new Map([[threadKey(open), 1]]);
  expect(listedThreads([open], numbers, 'needs', threadKey(open))).toEqual([open]);
});
/** A comment as the list reads it: who, what and when. */
const comment = (at: string, body = 'A comment.', deviceName = 'Ben') =>
  ({
    kind: 'comment',
    messageId: `m${at}`,
    body,
    at,
    deviceName,
    deleted: false,
    ref: { writer: 'writer', id: `m${at}` },
  }) as unknown as ReturnType<typeof thread>['comments'][number];
it('orders open threads by their newest comment or agent reply (#7089)', () => {
  const base = { ...thread(), resolved: false, status: undefined };
  const make = (id: string, at: string) => ({
    ...base,
    threadId: id,
    ref: { ...base.ref, id },
    at: '1',
    comments: [comment(at)],
  });
  const older = make('older', '100');
  const newer = make('newer', '200');
  expect(cardOrder([older, newer])).toEqual([newer, older]);
  const reply = { thread: 'older', reply: 'Done.', issuedAt: 300, agentName: 'Atlas' };
  expect(cardOrder([older, newer], [reply as never])).toEqual([older, newer]);
});
it('draws a card from the quote, the latest message and a quiet count or state (#7089)', () => {
  const base = { ...thread(), resolved: false, status: undefined };
  const open = { ...base, comments: [comment('100', 'Too slow.')] };
  const card = threadCard(open, { asks: [] });
  expect(card).toMatchObject({ author: 'Ben', message: 'Too slow.', meta: '1 message' });
  const reply = { thread: open.threadId, reply: 'Fixed.', issuedAt: 200, agentName: 'Atlas' };
  expect(threadCard(open, { asks: [reply as never] })).toMatchObject({
    author: 'Atlas',
    message: 'Fixed.',
    meta: 'Atlas replied · 2 messages',
  });
  expect(threadCard({ ...open, resolved: true }, { asks: [] })).toMatchObject({
    meta: 'Resolved · 1 message',
    resolved: true,
  });
});

it('Discussion resolved line shows the actor and relative time when available', () => {
  const status = projectThreadStatus(thread());
  const now = 1791072300000;
  expect(discussionResolvedLabel({ ...status, actorName: 'Ben', at: String(now) }, now)).toBe(
    'Resolved by Ben · just now',
  );
  expect(
    discussionResolvedLabel({ ...status, actorName: 'Ben', at: String(now - 120000) }, now),
  ).toBe('Resolved by Ben · 2m ago');
  expect(discussionResolvedLabel({ ...status, actorName: undefined, at: undefined }, now)).toBe(
    'Resolved',
  );
});
