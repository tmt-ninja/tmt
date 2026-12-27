import { describe, expect, it, vi } from 'vite-plus/test';
import type { NamedTopic } from '../src/bootstrap.js';
import { addressedTopics } from '../src/topic-address.js';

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
