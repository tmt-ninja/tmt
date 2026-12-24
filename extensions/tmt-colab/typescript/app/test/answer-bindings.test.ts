import { expect, it } from 'vite-plus/test';
import { classify, REPLY_TIMED_OUT } from '../src/connection-state.js';
import { bindAnswers, commentApplies } from '../src/question-form.js';
import type { ThreadView } from '../src/thread-records.js';

const answer = (id: string, options: object = {}) => ({
  ref: { writer: 'me', id },
  deviceAuthor: true,
  questionId: 'q',
  ...options,
});
const threads = (...comments: object[]) => [{ comments }] as unknown as ThreadView[];

it('supersedes only an answer the serve was asked about and left out', () => {
  const input = threads(answer('old'), answer('bound'), answer('new'));
  const list = bindAnswers(
    input,
    [['me', 'bound', 'form', 'Title']],
    new Set(['me:old', 'me:bound']),
  );
  expect(input[0]!.comments.every((comment) => comment.formBinding === undefined)).toBe(true);
  expect(list[0]!.comments.map((comment) => comment.formBinding)).toEqual([
    'superseded',
    { digest: 'form', prompt: 'Title' },
    undefined,
  ]);
  expect(list[0]!.comments.map((comment) => commentApplies(comment, 'form'))).toEqual([
    false,
    true,
    true,
  ]);
});

it('leaves comments that answer no question alone', () => {
  const list = threads(
    answer('a', { questionId: undefined }),
    answer('b', { deviceAuthor: false }),
  );
  const bound = bindAnswers(list, [], new Set(['me:a', 'me:b']));
  expect(bound[0]).toBe(list[0]);
  expect(bound[0]!.comments.every((comment) => comment.formBinding === undefined)).toBe(true);
});

it('replaces the connection of a late save reply, where its outcome is looked up', () => {
  expect(classify(new Error(REPLY_TIMED_OUT)).recovery).toBe('resync');
});
