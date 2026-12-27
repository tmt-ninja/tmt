import { expect, it } from 'vite-plus/test';
import type { PageAsk } from '../src/ask-panel.js';
import type { CommentView, ThreadView } from '../src/thread-records.js';
import { asksAbout, conversationAsks } from '../src/thread-store.js';

/** The pairwise rule `conversationAsks` replaced (#7489): every Ask about any comment it keeps. */
function pairwise(thread: ThreadView, asks: readonly PageAsk[], includeDeleted: boolean) {
  const comments = thread.comments.filter((comment) => includeDeleted || !comment.deleted);
  return asks.filter((ask) => comments.some((comment) => asksAbout(ask, thread, comment)));
}
const comment = (messageId: string, writer: string, deleted = false) =>
  ({ messageId, ref: { writer, id: messageId }, deleted }) as unknown as CommentView;
const thread = (threadId: string, comments: CommentView[]) =>
  ({ threadId, comments }) as unknown as ThreadView;
const ask = (operationId: string, threadId: string, writer: string, messageIds?: string[]) =>
  ({ operationId, thread: threadId, writer, messageIds }) as unknown as PageAsk;
const ids = (asks: readonly PageAsk[]) => asks.map((value) => value.operationId);

it('matches a thread to the same Asks as the pairwise rule, in Ask order', () => {
  const discussion = thread('t1', [
    comment('m1', 'A'),
    comment('m2', 'B'),
    comment('m3', 'A', true),
    comment('shared', 'A'),
    comment('shared', 'B'),
  ]);
  const asks = [
    ask('single-here', 't1', 'A', ['m1']),
    // A single Ask belongs to the thread it names, never to another that holds the same ID.
    ask('single-elsewhere', 't9', 'A', ['m1']),
    // A batch Ask from another thread reaches this one only through a comment its writer wrote.
    ask('batch-own-writer', 't9', 'A', ['m1', 'x9']),
    ask('batch-foreign-writer', 't9', 'C', ['m2', 'x9']),
    ask('batch-other-writer', 't9', 'B', ['m2', 'x8']),
    ask('deleted-here', 't1', 'A', ['m3']),
    ask('batch-deleted', 't9', 'A', ['m3', 'x7']),
    // One message ID written by two writers: either writer's batch is about it.
    ask('shared-by-b', 't9', 'B', ['shared', 'x6']),
    ask('shared-by-c', 't9', 'C', ['shared', 'x6']),
    ask('no-ids', 't1', 'A'),
    ask('empty-ids', 't1', 'A', []),
    ask('unknown-id', 't1', 'A', ['nope']),
  ];
  expect(ids(conversationAsks(discussion, asks))).toEqual([
    'single-here',
    'batch-own-writer',
    'batch-other-writer',
    'shared-by-b',
  ]);
  expect(ids(conversationAsks(discussion, asks, true))).toEqual([
    'single-here',
    'batch-own-writer',
    'batch-other-writer',
    'deleted-here',
    'batch-deleted',
    'shared-by-b',
  ]);
  for (const includeDeleted of [false, true])
    expect(ids(conversationAsks(discussion, asks, includeDeleted))).toEqual(
      ids(pairwise(discussion, asks, includeDeleted)),
    );
  expect(conversationAsks(undefined, asks)).toEqual([]);
});

it('agrees with the pairwise rule on generated threads', () => {
  // A fixed seed keeps every run on the same cases.
  let seed = 7489;
  const next = (bound: number) => {
    seed = (seed * 1103515245 + 12345) % 2147483648;
    return seed % bound;
  };
  const writers = ['A', 'B', 'C'];
  const threads = ['t1', 't2'];
  for (let round = 0; round < 300; round++) {
    const messages = Array.from({ length: 1 + next(8) }, (_, index) => `m${index}`);
    const discussion = thread(
      threads[next(2)],
      Array.from({ length: next(10) }, () =>
        comment(messages[next(messages.length)], writers[next(3)], next(4) === 0),
      ),
    );
    const asks = Array.from({ length: next(12) }, (_, index) =>
      ask(
        `op${index}`,
        threads[next(2)],
        writers[next(3)],
        next(10) === 0
          ? undefined
          : Array.from({ length: next(4) }, () => messages[next(messages.length)]),
      ),
    );
    for (const includeDeleted of [false, true])
      expect(ids(conversationAsks(discussion, asks, includeDeleted))).toEqual(
        ids(pairwise(discussion, asks, includeDeleted)),
      );
  }
});
