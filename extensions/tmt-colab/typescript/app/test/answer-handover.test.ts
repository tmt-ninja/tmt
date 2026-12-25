import { expect, it } from 'vite-plus/test';
import { openHandovers } from '../src/answer-handover.js';
import type { PageAsk } from '../src/ask-panel.js';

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
