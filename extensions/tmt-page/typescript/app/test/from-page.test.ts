import { expect, it } from 'vite-plus/test';
import vectors from '../../../contracts/vectors/discussion-v1.json';
import { validateDiscussionRecord } from '../src/thread-records.js';

it('reads a Work page Chat turn that names another page and maybe its block, as the owner does', () => {
  const key = `${vectors.comment.messageId}:1`;
  for (const { name, fromPage, valid } of vectors.fromPageCases) {
    const record = { ...vectors.comment, fromPage };
    const check = () => validateDiscussionRecord('messages', key, record);
    if (valid) expect(check, name).not.toThrow();
    else expect(check, name).toThrow();
  }
  // Every existing comment, without it, stays valid.
  expect(() => validateDiscussionRecord('messages', key, vectors.comment)).not.toThrow();
});
