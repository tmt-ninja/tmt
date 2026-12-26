import { afterEach, expect, test, vi } from 'vite-plus/test';
import { bringTopicBack, topicsOnPages, validateArchivedTopics } from '../src/archived-topics.js';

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

afterEach(() => vi.unstubAllGlobals());

test('bringing back goes on while the serve says that it is unfinished, ten times at most', async () => {
  const unfinished = () => Response.json({ code: 'COLAB_TOPIC_UNFINISHED' }, { status: 503 });
  const mount = new URL('http://127.0.0.1/colab/');
  const ask = vi.fn<typeof fetch>(async () => unfinished());
  vi.stubGlobal('fetch', ask);
  expect(await bringTopicBack(mount, topic)).toEqual({ refused: 'COLAB_TOPIC_UNFINISHED' });
  expect(ask).toHaveBeenCalledTimes(10);

  ask.mockClear();
  ask.mockResolvedValueOnce(unfinished());
  ask.mockResolvedValueOnce(Response.json({ pageId: topic.pageId }));
  expect(await bringTopicBack(mount, topic)).toEqual({ pageId: topic.pageId });
  expect(ask).toHaveBeenCalledTimes(2);

  ask.mockClear();
  ask.mockResolvedValueOnce(Response.json({ code: 'COLAB_CAPACITY' }, { status: 409 }));
  expect(await bringTopicBack(mount, topic)).toEqual({ refused: 'COLAB_CAPACITY' });
  expect(ask).toHaveBeenCalledTimes(1);
});

test('any other answer is refused', () => {
  expect(() => validateArchivedTopics({ topics: [{ ...topic, extra: 1 }], unread: 0 })).toThrow();
  expect(() => validateArchivedTopics({ topics: [{ ...topic, title: 1 }], unread: 0 })).toThrow();
  expect(() => validateArchivedTopics({ topics: [] })).toThrow();
});
