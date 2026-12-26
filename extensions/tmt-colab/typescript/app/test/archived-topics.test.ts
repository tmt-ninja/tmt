import { expect, test } from 'vite-plus/test';
import { topicsOnPages, validateArchivedTopics } from '../src/archived-topics.js';

const topic = {
  topicId: '00000000-0000-4000-8000-000000000071',
  pageId: '00000000-0000-4000-8000-000000000001',
  code: 'T-000071',
  title: 'Launch',
  pageTitle: '',
  pageGone: true,
};

test('a list that is not whole says no count, so that nobody is told too few', () => {
  const list: unknown = { topics: [topic], unread: 0 };
  validateArchivedTopics(list);
  expect(topicsOnPages(list, [topic.pageId])).toBe(1);
  expect(topicsOnPages(list, [topic.topicId])).toBe(0);
  expect(topicsOnPages({ ...list, unread: 1 }, [topic.pageId])).toBeUndefined();
  expect(topicsOnPages(undefined, [topic.pageId])).toBeUndefined();
});

test('any other answer is refused', () => {
  expect(() => validateArchivedTopics({ topics: [{ ...topic, extra: 1 }], unread: 0 })).toThrow();
  expect(() => validateArchivedTopics({ topics: [{ ...topic, title: 1 }], unread: 0 })).toThrow();
  expect(() => validateArchivedTopics({ topics: [] })).toThrow();
});
