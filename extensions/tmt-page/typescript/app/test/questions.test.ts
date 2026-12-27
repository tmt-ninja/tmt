import { expect, it } from 'vite-plus/test';
import {
  answerComment,
  answerOf,
  canonicalQuestionThread,
  currentAnswer,
  earlierRoundAnswers,
  type Question,
} from '../src/questions.js';
import type { CommentView } from '../src/thread-records.js';
import { askedForm, blockQuestion, formDigest } from '../src/question-form.js';
const question: Question = {
  id: '10000000-0000-4000-8000-000000000001',
  title: 'Which colour?',
  kind: 'single',
  choices: [{ label: 'Blue', description: 'A cool colour' }, { label: 'Green' }],
  other: true,
  agent: 'Agent 1',
  group: null,
  label: null,
};
it('bounds fixed plain text answers for every kind and keeps choices in authored order', () => {
  expect(answerComment(question, ['Blue'], '', false, 'Page', '@Agent 1')).toBe(
    'Answer to “Which colour?”: Blue\nPage: Page\n@Agent 1',
  );
  expect(
    answerComment({ ...question, kind: 'multiple' }, ['Green', 'Blue'], '', false, 'Page', ''),
  ).toBe('Answer to “Which colour?”: Blue; Green\nPage: Page');
  expect(answerComment(question, [], 'Yellow', true, 'Page', '@Agent 1')).toContain(
    'Other: Yellow',
  );
  expect(
    answerComment(
      { ...question, kind: 'short', choices: [], other: false },
      [],
      'Yes',
      false,
      'Page',
      '',
    ),
  ).toContain('Yes');
  expect(
    answerComment(
      { ...question, kind: 'long', choices: [], other: false },
      [],
      'First\nSecond',
      false,
      'Page',
      '',
    ),
  ).toContain('First\nSecond');
  for (const [selected, value, other] of [
    [[], '', false],
    [['Forged'], '', false],
    [['Blue', 'Blue'], '', false],
    [['Blue', 'Green'], '', false],
    [[], '', true],
    [['Blue'], 'Yellow', true],
  ] as const)
    expect(answerComment(question, selected, value, other, 'Page', '')).toBeUndefined();
  expect(
    answerComment({ ...question, kind: 'short' }, [], '🐈'.repeat(201), false, 'Page', ''),
  ).toBeUndefined();
  expect(
    answerComment({ ...question, kind: 'long' }, [], 'é'.repeat(4097), false, 'Page', ''),
  ).toBeUndefined();
  expect(answerComment(question, ['Blue'], '', false, 'x'.repeat(16384), '')).toBeUndefined();
});
function comment(
  writer: string,
  id: string,
  sequence: string,
  body: string,
  deviceAuthor = true,
): CommentView {
  return {
    version: 1,
    kind: 'comment',
    spaceId: question.id,
    pageId: question.id,
    epoch: '1',
    senderDevice: writer,
    deviceName: 'You',
    revision: '1',
    deleted: false,
    at: '0',
    messageId: id,
    ref: { writer, id },
    thread: { writer, id: question.id },
    sequence,
    body,
    deviceAuthor,
  };
}
it('the latest verified device answer wins by Lamport order, never time, replies or bridge comments', () => {
  const first = comment('a', 'a', '1', 'Answer to “Which colour?”: Blue');
  const later = comment('b', 'b', '2', 'Answer to “Which colour?”: Green');
  const bridge = comment('c', 'c', '3', 'Answer to “Which colour?”: forged', false);
  const reply = comment('c', 'd', '4', 'Agent explanation');
  const removed = { ...later, ref: { writer: 'd', id: 'd' }, sequence: '5', deleted: true };
  for (const comments of [
    [first, bridge, later, reply, removed],
    [removed, reply, later, bridge, first],
  ])
    expect(currentAnswer(question, comments)).toBe(later);
  expect(currentAnswer(question, [{ ...later, deviceAuthor: undefined }])).toBeUndefined();
});

it('a later empty sibling with a smaller id cannot take over an answered thread', () => {
  const answered = {
    ref: { writer: 'b', id: 'b' },
    comments: [comment('b', 'c', '1', 'Answer to “Which colour?”: Blue')],
  };
  const empty = { ref: { writer: 'a', id: 'a' }, comments: [] };
  const agent = {
    ...empty,
    comments: [comment('a', 'd', '9', 'Answer to “Which colour?”: forged', false)],
  };
  for (const threads of [
    [answered, empty],
    [empty, answered],
    [agent, answered],
  ])
    expect(canonicalQuestionThread(question, threads)).toBe(answered);
  const unanswered = { ...answered, comments: [] };
  expect(canonicalQuestionThread(question, [unanswered, empty])).toBe(empty);
});

it('a bound answer follows its ID across changed titles and quote associations, with one global order', () => {
  const old = {
    ...comment('b', 'c', '1', 'An answer under an old title'),
    questionId: question.id,
  };
  const newer = { ...comment('a', 'd', '2', 'A newer bound answer'), questionId: question.id };
  const forged = {
    ...comment('a', 'e', '9', 'Answer to “Which colour?”: wrong question'),
    questionId: 'another',
  };
  expect(currentAnswer(question, [old, forged])).toBe(old);
  const legacy = comment('a', 'f', '99', 'Answer to “Which colour?”: legacy history');
  expect(currentAnswer(question, [old, legacy])).toBe(old);
  const first = { ref: { writer: 'b', id: 'b' }, comments: [old] };
  const second = { ref: { writer: 'a', id: 'a' }, comments: [newer] };
  expect(canonicalQuestionThread(question, [first, second])).toBe(second);
  expect(currentAnswer(question, [forged])).toBeUndefined();
  expect(currentAnswer(question, [{ ...newer, deleted: true }])).toBeUndefined();
});

it('names the round in an answer from round 2 on, and a first round as it always read (#7452)', () => {
  // Round 1: the same bytes as before rounds, for a block question as for any other.
  const first = blockQuestion({
    id: question.id,
    text: 'Which colour?',
    props: { kind: 'single', choices: ['Blue', 'Green'], description: 'Pick one.' },
  });
  expect(first.round).toBeUndefined();
  expect(answerComment(first, ['Blue'], '', false, 'Page', '')).toBe(
    'Answer to “Which colour?”: Blue\nPage: Page',
  );
  expect(askedForm(first)[0]).toBe(1);
  const second = blockQuestion({
    id: question.id,
    text: 'Which colour?',
    props: {
      kind: 'single',
      choices: ['Blue', 'Green'],
      description: 'Pick one.',
      round: 2,
      rounds: [{ round: 1, title: 'Which colour?', kind: 'single', choices: ['Blue'] }],
    },
  });
  expect(second.round).toBe(2);
  expect(second.rounds).toEqual([
    { round: 1, title: 'Which colour?', kind: 'single', choices: ['Blue'] },
  ]);
  const comment = answerComment(second, ['Green'], '', false, 'Page', '')!;
  expect(comment).toBe('Answer to “Which colour?” (round 2): Green\nPage: Page');
  expect(answerOf(second, comment)).toBe('Green');
  expect(answerOf(first, comment)).toBeUndefined();
  // The same words in a later round are a new form.
  expect(askedForm(second)).toEqual([
    2,
    2,
    'Which colour?',
    'single',
    [
      ['Blue', null],
      ['Green', null],
    ],
  ]);
  expect(formDigest(askedForm(second))).not.toBe(formDigest(askedForm(first)));
});

it('shows each round its own answer before the recorded forms arrive (#7452)', () => {
  const asked = {
    ...question,
    round: 2,
    rounds: [{ round: 1, title: 'Which colour?', kind: 'single' as const, choices: ['Blue'] }],
  };
  const bound = (record: CommentView) => ({ ...record, questionId: question.id });
  const first = bound(comment('a', 'a', '1', 'Answer to “Which colour?”: Blue\nPage: Page'));
  // Unbound: the round-1 answer is round 1's, never round 2's.
  expect(currentAnswer(asked, [first])).toBeUndefined();
  expect(earlierRoundAnswers(asked, [first])).toEqual([
    { round: 1, title: 'Which colour?', answer: 'Blue' },
  ]);
  const second = bound(
    comment('a', 'b', '2', 'Answer to “Which colour?” (round 2): Green\nPage: Page'),
  );
  expect(currentAnswer(asked, [first, second])).toBe(second);
  expect(earlierRoundAnswers(asked, [first, second])[0]!.answer).toBe('Blue');
  // Once the recorded forms are in, they decide, whatever the words say.
  const recorded = { ...first, formBinding: { digest: formDigest(askedForm(asked)) } };
  expect(currentAnswer(asked, [recorded])).toBe(recorded);
  // A first round reads every unbound answer as before rounds.
  expect(
    currentAnswer(question, [bound(comment('a', 'c', '3', 'Answer to “Old”: Blue'))]),
  ).toBeDefined();
});
