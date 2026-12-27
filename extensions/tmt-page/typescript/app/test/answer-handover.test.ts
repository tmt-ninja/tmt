import { beforeEach, expect, it, vi } from 'vite-plus/test';
import {
  noteKey,
  openHandovers,
  readNote,
  writeNote,
  type HandoverNote,
} from '../src/answer-handover.js';
import type { PageAsk } from '../src/ask-panel.js';

const stored = new Map<string, unknown>();
vi.mock('../src/storage.js', () => ({
  deleteRecord: async (key: string) => void stored.delete(key),
  record: async (key: string, ...values: unknown[]) => {
    if (values.length) stored.set(key, structuredClone(values[0]));
    else return structuredClone(stored.get(key));
  },
  readAdmittedRecord: async (key: string) => structuredClone(stored.get(key)),
  recordKeys: async (prefix: string) => [...stored.keys()].filter((key) => key.startsWith(prefix)),
  writeAdmittedRecord: async (key: string, value: unknown) => void stored.set(key, value),
}));
beforeEach(() => {
  stored.clear();
  vi.stubGlobal('navigator', {
    locks: { request: async (_name: string, action: () => unknown) => action() },
  });
});

const agent = (name: string) => ({ machine: 'm', agent: `${name}-id`, agentName: name });
const ask = (name: string, messageIds: string[], more: Partial<PageAsk> = {}) =>
  ({
    operationId: `${name}-op`,
    machine: 'm',
    agent: `${name}-id`,
    agentName: name,
    messageIds,
    state: 'accepted',
    ...more,
  }) as PageAsk;
const answer = { messageId: 'm1', body: 'Answer to “Why?”: Yes\nPage: Notes\n@gui-1 @gui 2' };
const note = { body: answer.body, agents: [agent('gui-1'), agent('gui 2')] };

it('an answer without its own note is never open, whatever its text and the records say', () => {
  expect(openHandovers(answer, undefined, [])).toEqual([]);
  expect(openHandovers(answer, { ...note, body: 'Another answer' }, [])).toEqual([]);
});

it('an agent without a record is missing, one whose Ask got no outcome is unconfirmed', () => {
  expect(openHandovers(answer, note, [ask('gui-1', ['other'])]).map(({ state }) => state)).toEqual([
    'missing',
    'missing',
  ]);
  const signed = ask('gui 2', ['m1'], { intentOnly: true });
  expect(openHandovers(answer, note, [ask('gui-1', ['m0', 'm1']), signed])).toEqual([
    { agent: agent('gui 2'), state: 'unconfirmed', record: signed },
  ]);
  for (const state of ['dispatching', 'uncertain'] as const)
    expect(
      openHandovers(answer, note, [ask('gui-1', ['m1']), ask('gui 2', ['m1'], { state })]),
    ).toMatchObject([{ state: 'unconfirmed' }]);
});

it('an agent is known by its identity: a new name or a refused Ask does not open it again', () => {
  expect(
    openHandovers(answer, note, [
      ask('gui-1', ['m1'], { state: 'refused' }),
      ask('gui 2', ['m1'], { agentName: 'renamed' }),
    ]),
  ).toEqual([]);
});

const kept: HandoverNote = { body: 'My private words', agents: [agent('gui-1')] };
const words = (key: string) => JSON.stringify(stored.get(key));

it('a note that an earlier version kept in plain text is sealed when any note is read', async () => {
  const key = noteKey('device', 'page', 'q1');
  const other = noteKey('device', 'page-2', 'q2');
  stored.set(key, structuredClone(kept));
  stored.set(other, structuredClone(kept));
  expect(await readNote(key)).toEqual(kept);
  for (const name of [key, other]) expect(words(name)).not.toContain('private');
  expect(await readNote(other)).toEqual(kept);
});

it('a note is sealed on this device, opens only in its own place, and goes with its last agent', async () => {
  const key = noteKey('device', 'page', 'q1');
  const other = noteKey('device', 'page', 'q2');
  await writeNote(key, kept);
  expect(words(key)).not.toMatch(/private|gui-1/u);
  expect(await readNote(key)).toEqual(kept);
  stored.set(other, stored.get(key));
  expect(await readNote(other)).toBeUndefined();
  // The removal waits for the write before it.
  void writeNote(key, kept);
  await writeNote(key, { ...kept, agents: [] });
  expect(stored.has(key)).toBe(false);
});
