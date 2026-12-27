import { afterEach, beforeEach, expect, test, vi } from 'vite-plus/test';
import { topicArchive } from '../src/topic-archive.js';

const [pageId, topicId] = ['1', '71'].map((n) => `00000000-0000-4000-8000-${n.padStart(12, '0')}`);
const moved = {
  pageId,
  topicId,
  title: 'Launch',
  archived: true,
  changed: true,
  blocks: 3,
  files: 1,
  threads: 2,
  questions: 1,
  record: false,
  apart: false,
};
const refusal = (code: string, status = 409) => Response.json({ code }, { status });
const fetched = vi.fn<typeof fetch>();
const topics = topicArchive(new URL('http://127.0.0.1/colab/'));

beforeEach(() => {
  fetched.mockReset();
  vi.stubGlobal('fetch', fetched);
});
afterEach(() => vi.unstubAllGlobals());

const sent = () => fetched.mock.calls.map(([, init]) => JSON.parse(init!.body as string));

test('a check says so, and what is done does not', async () => {
  fetched.mockImplementation(async () => Response.json(moved));
  expect(await topics.check(pageId!, topicId!)).toEqual({ moved });
  await topics.check(pageId!, topicId!, 'unarchive');
  await topics.archive(pageId!, topicId!);
  await topics.unarchive(pageId!, topicId!);
  const both = { version: 1, pageId, topicId };
  expect(sent()).toEqual([
    { ...both, operation: 'archive', check: true },
    { ...both, operation: 'unarchive', check: true },
    { ...both, operation: 'archive' },
    { ...both, operation: 'unarchive' },
  ]);
  expect(String(fetched.mock.calls[0]![0])).toBe('http://127.0.0.1/colab/api/topics');
});

test('what is unfinished goes on, ten times at most', async () => {
  fetched.mockImplementation(async () => refusal('COLAB_TOPIC_UNFINISHED', 503));
  expect(await topics.unarchive(pageId!, topicId!)).toEqual({ refused: 'COLAB_TOPIC_UNFINISHED' });
  expect(fetched).toHaveBeenCalledTimes(10);

  fetched.mockClear();
  fetched.mockResolvedValueOnce(refusal('COLAB_TOPIC_UNFINISHED', 503));
  fetched.mockResolvedValueOnce(Response.json(moved));
  expect(await topics.archive(pageId!, topicId!)).toEqual({ moved });
  expect(fetched).toHaveBeenCalledTimes(2);
});

test('a refusal is asked once, and what nobody knows has no code', async () => {
  fetched.mockResolvedValueOnce(refusal('COLAB_CAPACITY'));
  expect(await topics.archive(pageId!, topicId!)).toEqual({ refused: 'COLAB_CAPACITY' });
  const unknown = [
    refusal('SOMETHING_NEW'),
    new Response('gone', { status: 502 }),
    Response.json({ ...moved, blocks: -1 }),
    Response.json({ ...moved, extra: 1 }),
  ];
  for (const answer of unknown) {
    fetched.mockResolvedValueOnce(answer);
    expect(await topics.archive(pageId!, topicId!)).toEqual({ refused: '' });
  }
  fetched.mockRejectedValueOnce(new TypeError('Failed to fetch'));
  expect(await topics.archive(pageId!, topicId!)).toEqual({ refused: '' });
  expect(fetched).toHaveBeenCalledTimes(6);
});
