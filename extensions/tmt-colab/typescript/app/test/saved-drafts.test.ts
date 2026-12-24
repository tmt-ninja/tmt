import { expect, it } from 'vite-plus/test';
import type { StoredDraft } from '../src/draft-store.js';
import { arrivedAnswerCopies } from '../src/saved-drafts.js';
import type { QuoteSelector, ThreadView } from '../src/thread-records.js';

const quote: QuoteSelector = { exact: 'Keep the heading?', prefix: '', suffix: '' };
const question = '10000000-0000-4000-8000-000000000101';
const comment = (body: string, at: number, more: object = {}) => ({
  body,
  at: String(at),
  deviceAuthor: true,
  deleted: false,
  questionId: question,
  ...more,
});
const thread = (comments: object[], more: object = {}) =>
  ({
    ref: { writer: 'device', id: 'thread' },
    deleted: false,
    anchor: quote,
    comments,
    ...more,
  }) as unknown as ThreadView;
const copy = (value: string, destination: StoredDraft['destination'] = quote) =>
  new Map<string, StoredDraft>([['unconfirmed:comment:1', { value, destination }]]);

it('a copy whose answer arrived is found by its quote or by its thread', () => {
  const threads = [thread([comment('Yes', 1)])];
  expect(arrivedAnswerCopies(copy('Yes'), threads)).toEqual(['unconfirmed:comment:1']);
  expect(
    arrivedAnswerCopies(copy('Yes', { writer: 'device', id: 'thread' }), threads),
  ).toHaveLength(1);
});

it('a copy stays while the newest own answer says something else', () => {
  // Yes, then No, then Yes again: the last one never arrived.
  expect(arrivedAnswerCopies(copy('Yes'), [thread([comment('Yes', 1), comment('No', 2)])])).toEqual(
    [],
  );
});

it('a copy stays when the same words are elsewhere, not an answer, gone or not from this device', () => {
  for (const threads of [
    [],
    [thread([comment('Yes', 1)], { anchor: { ...quote, prefix: 'Other ' } })],
    [thread([comment('Yes', 1)], { deleted: true })],
    [thread([comment('Yes', 1, { questionId: undefined })])],
    [thread([comment('Yes', 1, { deleted: true })])],
    [thread([comment('Yes', 1, { deviceAuthor: undefined })])],
  ])
    expect(arrivedAnswerCopies(copy('Yes'), threads)).toEqual([]);
});

it('drafts and Chat copies are left alone', () => {
  const threads = [thread([comment('Yes', 1)])];
  const drafts = new Map<string, StoredDraft>([
    ['chat', { value: 'Yes', destination: quote }],
    ['unconfirmed:chat:1', { value: 'Yes' }],
  ]);
  expect(arrivedAnswerCopies(drafts, threads)).toEqual([]);
});
