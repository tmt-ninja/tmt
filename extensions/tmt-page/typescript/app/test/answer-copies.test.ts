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
    async retain(_kind, edit, _destination, _files, message = `copy-${++count}`) {
      if (refuse) return undefined;
      const key = `unconfirmed:comment:${message}`;
      held.set(key, edit.value);
      return key;
    },
    async stored() {},
    async clear(key) {
      held.delete(key);
    },
    uploaded: async (key) => key,
    async replaces() {},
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
  copies.confirmed(store, 'a');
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
  copies.arrived(store, 'a', 'Yes');
  expect([...held.values()]).toEqual(['No']);
  copies.arrived(store, 'a', 'No');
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
  expect(settled).toEqual(['unconfirmed:comment:copy-2']);
});

it('an answer is written under the ID that its copy names, and a retry keeps it (#9419)', async () => {
  const { store, held } = memory();
  const copies = new AnswerCopies();
  expect(copies.message('a')).toBeUndefined();
  await copies.keep(store, [answer('a', 'Yes')]);
  expect(copies.message('a')).toBe('copy-1');
  copies.ended(store);
  await copies.keep(store, [answer('a', 'Yes')]);
  expect(copies.message('a')).toBe('copy-1');
  // Files are stored under an ID of their own, and other words under the same ID are the same copy.
  await copies.keep(store, [{ ...answer('a', 'Yes'), message: 'files' }]);
  await copies.keep(store, [{ ...answer('a', 'No'), message: 'files' }]);
  expect(copies.message('a')).toBe('files');
  expect([...held]).toEqual([['unconfirmed:comment:files', 'No']]);
});

it('an answer that arrived although its Send failed keeps its ID for the retry (#9798)', async () => {
  const { store, held } = memory();
  const copies = new AnswerCopies();
  await copies.keep(store, [answer('a', 'Yes')]);
  copies.arrived(store, 'a', 'Yes');
  copies.ended(store);
  expect(held.size).toBe(0);
  await copies.keep(store, [answer('a', 'Yes')]);
  // The page shows the answer all the time, also between the copy and the write.
  copies.arrived(store, 'a', 'Yes');
  expect(copies.message('a')).toBe('copy-1');
  expect([copies.unconfirmed('a', 'Yes'), copies.unconfirmed('a', 'No')]).toEqual([
    'copy-1',
    undefined,
  ]);
  // Other words are another answer, also where no copy of them can be stored.
  await copies.keep(memory(true).store, [answer('a', 'Perhaps')]);
  expect(copies.message('a')).toBeUndefined();
  await copies.keep(store, [answer('a', 'No')]);
  expect(copies.message('a')).toBe('copy-2');
  copies.confirmed(store, 'a');
  expect(copies.message('a')).toBeUndefined();
  await copies.keep(store, [answer('a', 'No')]);
  expect(copies.message('a')).toBe('copy-3');
});
