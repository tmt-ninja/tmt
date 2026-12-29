import { expect, it } from 'vite-plus/test';
import type { PageAsk } from '../src/ask-panel.js';
import type { StoredDraft } from '../src/draft-store.js';
import { keptMentions } from '../src/message-recipient.js';
import { arrivedCopies, unconfirmedDrafts } from '../src/saved-drafts.js';
import type { ThreadView } from '../src/thread-records.js';
import { unaskedAgents } from '../src/unasked-agents.js';

const message = '10000000-0000-4000-8000-000000000001';
const key = `unconfirmed:chat:${message}`;
const mention = (agent: string, start: number, end: number) => ({
  key: { machine: 'mac', agent },
  range: { start, end },
});
const copy: StoredDraft = {
  value: '@one @two Yes',
  mentions: [mention('a1', 0, 4), mention('a2', 5, 9)],
};
const thread = (more: { deleted?: boolean } = {}) =>
  ({
    threadId: 'thread',
    comments: [{ messageId: message, ref: { writer: 'me', id: message }, ...more }],
  }) as unknown as ThreadView;
const ask = (agent: string, messageIds = [message]) =>
  ({ thread: 'thread', writer: 'me', machine: 'mac', agent, messageIds }) as unknown as PageAsk;
const names = (asks: PageAsk[], threads = [thread()], device: string | undefined = 'me') =>
  unaskedAgents(key, copy, threads, asks, device).map(({ agentName }) => agentName);

it('a stored message still has to reach each agent that no Ask of it names', () => {
  expect(names([])).toEqual(['one', 'two']);
  expect(names([ask('a1')])).toEqual(['two']);
  expect(names([ask('a1'), ask('a2')])).toEqual([]);
  expect(names([ask('a1', ['another message']), ask('a2')])).toEqual(['one']);
});

it('a message that is gone, not here, or of another device has nobody to reach', () => {
  expect(names([], [thread({ deleted: true })])).toEqual([]);
  expect(names([], [])).toEqual([]);
  expect(names([], [thread()], 'another')).toEqual([]);
});

it('a message that names nobody has nobody to reach', () => {
  expect(unaskedAgents(key, { value: 'Yes' }, [thread()], [], 'me')).toEqual([]);
});

it('a copy of a message on the page is not listed as unconfirmed while it is kept', () => {
  const drafts = new Map([[key, copy]]);
  expect(arrivedCopies(drafts, [thread()])).toEqual([key]);
  expect(unconfirmedDrafts(drafts, 'chat', [thread()])).toEqual([]);
  expect(unconfirmedDrafts(drafts, 'chat', [])).toHaveLength(1);
});

it('a copy keeps each agent once when one is named more often than a draft may mention', () => {
  const many = Array.from({ length: 9 }, (_, n) => mention(n < 8 ? 'a1' : 'a2', n * 5, n * 5 + 4));
  expect(keptMentions(many).map(({ key: { agent } }) => agent)).toEqual(['a1', 'a2']);
  expect(keptMentions(many.slice(0, 8))).toHaveLength(8);
});
