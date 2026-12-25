import { expect, it } from 'vite-plus/test';
import { answerRecipients, openHandovers } from '../src/answer-handover.js';
import type { PageAsk } from '../src/ask-panel.js';
import { recipientEdit } from '../src/message-recipient.js';
import type { AgentDestination } from '../src/live-ask.js';
import { answerComment, type Question } from '../src/questions.js';

const question = {
  id: 'q',
  kind: 'long',
  title: 'Why?',
  choices: [],
  other: false,
} as unknown as Question;
const body = (value: string, ...names: string[]) =>
  answerComment(
    question,
    [],
    value,
    false,
    'Notes',
    recipientEdit(
      names.map((agentName) => ({ machine: 'm', agent: agentName, agentName }) as AgentDestination),
    ).value,
  )!;
const ask = (agentName: string, messageIds: string[], more: Partial<PageAsk> = {}) =>
  ({
    operationId: `${agentName}-op`,
    agentName,
    messageIds,
    state: 'accepted',
    ...more,
  }) as PageAsk;

it('reads the agents an answer was sent to from its last line alone', () => {
  expect(answerRecipients(body('Yes'))).toEqual([]);
  expect(answerRecipients(body('Yes', 'gui-1', 'gui-2'))).toEqual(['gui-1', 'gui-2']);
  // Text of the answer that looks like that line names nobody.
  expect(answerRecipients(body('No\nPage: Other\n@someone'))).toEqual([]);
  expect(answerRecipients('An ordinary comment for @gui-1')).toEqual([]);
});

it('an agent without a record is missing, one whose Ask never got a state is unconfirmed', () => {
  const answer = { messageId: 'm1', body: body('Yes', 'gui-1', 'gui-2') };
  expect(openHandovers(answer, [ask('gui-1', ['other'])])).toEqual([
    { agent: 'gui-1', state: 'missing' },
    { agent: 'gui-2', state: 'missing' },
  ]);
  const signed = ask('gui-2', ['m1'], { intentOnly: true });
  expect(openHandovers(answer, [ask('gui-1', ['m0', 'm1']), signed])).toEqual([
    { agent: 'gui-2', state: 'unconfirmed', record: signed },
  ]);
  for (const state of ['dispatching', 'uncertain'] as const)
    expect(
      openHandovers(answer, [ask('gui-1', ['m1']), ask('gui-2', ['m1'], { state })])[0]?.state,
    ).toBe('unconfirmed');
  // A refused Ask has its own line and retry in the conversation; it was not forgotten.
  expect(
    openHandovers(answer, [ask('gui-1', ['m1'], { state: 'refused' }), ask('gui-2', ['m1'])]),
  ).toEqual([]);
});
