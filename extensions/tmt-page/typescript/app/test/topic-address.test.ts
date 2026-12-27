import { describe, expect, it, vi } from 'vite-plus/test';
import type { NamedTopic } from '../src/bootstrap.js';
import { addressedTopics, archivedTopicName } from '../src/topic-address.js';

const topic = (code: string): NamedTopic => ({
  pageId: 'page',
  topicId: code,
  code,
  title: code,
  archived: false,
});
const answers = (codes: string[], more = false) => ({
  namedTopics: vi.fn(async (_selector: string, _signal?: AbortSignal) => ({
    topics: codes.map(topic),
    more,
  })),
});

describe('the address of a topic', () => {
  it('opens the one topic it names, however it is written', async () => {
    const transport = answers(['T-8F4A21']);
    const found = await addressedTopics(transport, 't-8f4a21', 0);
    expect(transport.namedTopics).toHaveBeenCalledWith('T-8F4A21', undefined);
    expect(found).toEqual({ open: topic('T-8F4A21'), topics: [], more: false });
  });
  it.each([
    ['several topics', ['T-8F4A21', 'T-8F4A99'], false, 0],
    ['more than were sent', ['T-8F4A21'], true, 0],
    ['a page of the same name', ['T-1234'], false, 1],
  ] as const)('asks when it can mean %s', async (_, codes, more, pages) => {
    const found = await addressedTopics(answers([...codes], more), 'T-1234', pages);
    expect(found).toEqual({ topics: codes.map(topic), more });
  });
  it('names nothing when no topic has it, and asks nobody about another address', async () => {
    expect(await addressedTopics(answers([]), 'T-8F4A', 0)).toEqual({ topics: [], more: false });
    const transport = answers(['T-8F4A21']);
    expect((await addressedTopics(transport, 'W-116', 0)).topics).toEqual([]);
    expect(transport.namedTopics).not.toHaveBeenCalled();
  });
  it('fails, and does not say there is no such topic, when the space was not read whole', async () => {
    const namedTopics = async () => {
      throw new Error('not read');
    };
    await expect(addressedTopics({ namedTopics }, 'T-8F4A', 0)).rejects.toThrow('not read');
  });
});

describe('the name of an archived topic', () => {
  const id = 'abcdef00-0000-4000-8000-000000000001';
  const long = 'T-ABCDEF00000040008000000000000001';
  const named = (topics: NamedTopic[], pages = 0) => ({
    namedTopics: vi.fn(async () => ({ topics, more: false })),
    namedPages: vi.fn(async () => ({
      pages: Array.from({ length: pages }, () => ({ pageId: 'p', deleted: false })),
      more: false,
    })),
  });
  const own = { ...topic('T-ABCD'), pageId: id, topicId: id, archived: true };
  it('is its code, or enough of its ID for an old one, while that names no other topic', async () => {
    expect(await archivedTopicName(named([own]), id, 'T-ABCD')).toBe('T-ABCDEF');
    expect(await archivedTopicName(named([own]), id, 'T-ABCDEF0')).toBe('T-ABCDEF0');
  });
  it('is all of its ID when a reload would open another one, or ask', async () => {
    // Another topic has exactly the digits that this one's ID starts with.
    const other = topic('T-ABCDEF');
    expect(await archivedTopicName(named([other]), id, 'T-ABCD')).toBe(long);
    expect(await archivedTopicName(named([own, other]), id, 'T-ABCDEF')).toBe(long);
    expect(await archivedTopicName(named([own], 1), id, 'T-123456')).toBe(long);
    const failed = { namedTopics: vi.fn(async () => Promise.reject(new Error('busy'))) };
    expect(await archivedTopicName(failed, id, 'T-ABCDEF')).toBe(long);
    expect(await archivedTopicName({}, id, 'T-ABCDEF')).toBe(long);
  });
});
