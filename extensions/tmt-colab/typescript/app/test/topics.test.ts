import { describe, expect, it } from 'vite-plus/test';
import { topicCodes, topicDigits, topicMembers } from '../src/topics.js';
import type { BlockRecord } from '../src/block-model.js';
import { BlockTree } from '../src/block-tree.js';
import { blockMenuActions, mayBeTopic } from '../src/use-block-editing.js';

describe('topics (#7243)', () => {
  it('holds everything after a topic H2 up to the next H2, sub-headings included', () => {
    const members = topicMembers([
      { id: 'intro' },
      { id: 'search', level: 2, topic: true },
      { id: 'todo' },
      { id: 'inside', level: 3 },
      { id: 'more' },
      { id: 'plain', level: 2 },
      { id: 'after' },
      { id: 'last', level: 2, topic: true },
    ]);
    expect([...members]).toEqual([
      ['search', 'search'],
      ['todo', 'search'],
      ['inside', 'search'],
      ['more', 'search'],
      ['last', 'last'],
    ]);
  });

  it('offers Mark as topic on an H2, Remove topic on a topic, and neither on an H3', () => {
    const heading = (props: Record<string, unknown>) => ({ type: 'heading', props });
    expect(blockMenuActions(heading({}))).toContain('topic-on');
    expect(blockMenuActions(heading({ level: 2, topic: true }))).toContain('topic-off');
    // In a topic: it holds no other one.
    const inTopic = blockMenuActions(heading({}), undefined, false, false, false, undefined, false);
    expect(inTopic).not.toContain('topic-on');
    expect(inTopic).toContain('progress-off');
    const block = (id: string, type: string, parent: string) =>
      ({ id, type, parent, pos: id, props: {}, deleted: false }) as unknown as BlockRecord;
    const tree = new BlockTree([
      block('a', 'heading', 'root'),
      block('t', 'topic', 'root'),
      block('b', 'heading', 't'),
      block('c', 'card', 't'),
      block('d', 'heading', 'c'),
    ]);
    expect(['a', 'b', 'd'].map((id) => mayBeTopic(tree, id))).toEqual([true, false, false]);
    expect(blockMenuActions(heading({ level: 2, topic: true }))).not.toContain('topic-on');
    const h3 = blockMenuActions(heading({ level: 3 }));
    expect(h3.filter((action) => action.startsWith('topic-'))).toEqual([]);
    expect(blockMenuActions({ type: 'paragraph', props: {} })).not.toContain('topic-on');
  });
});

it('keeps an assigned short topic code when a new heading shares its prefix', () => {
  const first = 'abcd1000-0000-4000-8000-000000000001';
  const second = 'abcd2000-0000-4000-8000-000000000002';
  const legacy = { id: first, type: 'heading', props: { topic: true } };
  // A topic block's code is its address in the space, so a new one is longer; one it has stays.
  const block = { id: first, type: 'topic', props: {} };
  expect(topicCodes([block]).get(first)).toBe(`T-${topicDigits(first).slice(0, 6)}`);
  expect(topicCodes([{ ...block, props: { code: 'T-ABCD' } }]).get(first)).toBe('T-ABCD');
  const beside = {
    id: second,
    type: 'topic',
    props: { code: `T-${topicDigits(first).slice(0, 6)}` },
  };
  expect(topicCodes([block, beside]).get(first)).toBe(`T-${topicDigits(first).slice(0, 7)}`);
  expect(topicCodes([legacy]).get(first)).toBe('T-ABCD');
  expect(
    topicCodes([
      { id: second, type: 'heading', props: { topic: true } },
      { ...legacy, props: { topic: true, code: 'T-ABCD' } },
    ]),
  ).toEqual(
    new Map([
      [first, 'T-ABCD'],
      [second, 'T-ABCD2'],
    ]),
  );
});
