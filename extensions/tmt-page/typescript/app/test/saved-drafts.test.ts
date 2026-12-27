import { expect, it } from 'vite-plus/test';
import { pendingMessageStore, type DraftStore, type StoredDraft } from '../src/draft-store.js';
import { arrivedCopies } from '../src/saved-drafts.js';
import type { ThreadView } from '../src/thread-records.js';

const id = (n: number) => `10000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const thread = (...messages: { id: string; body: string; deleted?: boolean }[]) =>
  ({
    comments: messages.map(({ id: messageId, ...rest }) => ({ messageId, ...rest })),
  }) as unknown as ThreadView;
const copies = (...keys: string[]) =>
  new Map<string, StoredDraft>(keys.map((key) => [key, { value: 'Yes' }]));

it('a copy goes when the page has its very message: in Chat, a comment, an answer, with files', () => {
  const keys = [
    `unconfirmed:chat:${id(1)}`,
    `unconfirmed:comment:${id(2)}`,
    `unconfirmed:chat:photo:${id(3)}`,
  ];
  const threads = [
    thread({ id: id(1), body: 'Yes' }),
    // Taken back since, and in other words than its copy: it did arrive.
    thread({ id: id(2), body: '', deleted: true }, { id: id(3), body: 'Edited' }),
  ];
  expect(arrivedCopies(copies(...keys), threads)).toEqual(keys);
});

it('a copy stays while only an equal message is there: two equal messages are two', () => {
  const kept = copies(`unconfirmed:chat:${id(1)}`, `unconfirmed:chat:${id(2)}`);
  expect(arrivedCopies(kept, [])).toEqual([]);
  expect(arrivedCopies(kept, [thread({ id: id(2), body: 'Yes' })])).toEqual([
    `unconfirmed:chat:${id(2)}`,
  ]);
});

it('a draft, and a copy that this tab still records, are left alone', async () => {
  const store = { load: async () => new Map(), apply: async () => true } satisfies DraftStore;
  const pending = pendingMessageStore(store, 'page');
  const key = (await pending.retain('chat', { value: 'Yes' }, undefined, undefined, id(4)))!;
  expect(key).toBe(`unconfirmed:chat:${id(4)}`);
  const threads = [thread({ id: id(4), body: 'Yes' })];
  expect(arrivedCopies(copies('chat', key), threads)).toEqual([]);
  pending.settle(key);
  expect(arrivedCopies(copies('chat', key), threads)).toEqual([key]);
});
