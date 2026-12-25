import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test';
import { AnswerCopies, type SentAnswer } from '../src/answer-copies.js';
import type { PendingMessageStore } from '../src/draft-store.js';

const answer = (question: string, body: string): SentAnswer => ({
  question,
  body,
  destination: { exact: question, prefix: '', suffix: '' },
});
function memory(refuse = false) {
  const held = new Map<string, string>();
  const settled: string[] = [];
  let count = 0;
  const store: PendingMessageStore = {
    async retain(_kind, edit) {
      if (refuse) return undefined;
      const key = `copy-${++count}`;
      held.set(key, edit.value);
      return key;
    },
    async clear(key) {
      held.delete(key);
    },
    uploaded: async (key) => key,
    settle: (key) => void settled.push(key),
    resume() {},
  };
  return { store, held, settled };
}
const page = new EventTarget();
const warns = () => !page.dispatchEvent(new Event('beforeunload', { cancelable: true }));
beforeEach(() => vi.stubGlobal('window', page));
afterEach(() => vi.unstubAllGlobals());

it('stored answers need no warning; an answer that cannot be stored keeps it until the Send ends', async () => {
  const kept = memory();
  const copies = new AnswerCopies();
  const keeping = copies.keep(kept.store, [answer('a', 'Yes'), answer('b', 'No')]);
  expect(warns()).toBe(true);
  await keeping;
  expect(warns()).toBe(false);
  expect([...kept.held.values()]).toEqual(['Yes', 'No']);

  const refused = new AnswerCopies();
  await refused.keep(memory(true).store, [answer('a', 'Yes')]);
  expect(warns()).toBe(true);
  refused.ended(undefined);
  expect(warns()).toBe(false);
});

it('stored answers that go to an agent keep the warning until the Send ends (#9353)', async () => {
  const { store } = memory();
  const copies = new AnswerCopies();
  await copies.keep(store, [answer('a', 'Yes')], true);
  copies.confirmed(store, 'a', 'Yes');
  expect(warns()).toBe(true);
  copies.ended(store);
  expect(warns()).toBe(false);
});

it('one group that ends leaves the warning of another group', async () => {
  const first = new AnswerCopies();
  const second = new AnswerCopies();
  await first.keep(undefined, [answer('a', 'Yes')]);
  await second.keep(undefined, [answer('b', 'No')]);
  first.ended(undefined);
  expect(warns()).toBe(true);
  second.ended(undefined);
  expect(warns()).toBe(false);
});

it('a retry keeps one copy of the newest text, and only its confirmation removes it', async () => {
  const { store, held } = memory();
  const copies = new AnswerCopies();
  await copies.keep(store, [answer('a', 'Yes')]);
  copies.ended(store);
  await copies.keep(store, [answer('a', 'Yes')]);
  expect(held.size).toBe(1);
  await copies.keep(store, [answer('a', 'No')]);
  expect([...held.values()]).toEqual(['No']);
  copies.confirmed(store, 'a', 'Yes');
  expect([...held.values()]).toEqual(['No']);
  copies.confirmed(store, 'a', 'No');
  expect(held.size).toBe(0);
});

it('a card that leaves the page hands its copies over, after a Send that still works has ended', async () => {
  const { store, settled } = memory();
  const copies = new AnswerCopies();
  await copies.keep(store, [answer('a', 'Yes'), answer('b', 'No')]);
  copies.closed(store, true);
  expect(settled).toEqual([]);
  copies.confirmed(store, 'a');
  copies.ended(store);
  expect(settled).toEqual(['copy-2']);
});
