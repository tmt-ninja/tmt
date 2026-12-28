import { describe, expect, it } from 'vite-plus/test';
import { topicCodes, topicDigits, topicMembers, topicOwner } from '../src/topics.js';
import type { BlockRecord } from '../src/block-model.js';
import { outlineHeadings } from '../src/section-view.js';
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

  it('lists a topic block with its own headings in the outline, and what follows it apart (#9479)', () => {
    const block = (id: string, type: string, parent = 'root', props = {}, words = id) =>
      ({ id, type, parent, pos: id, props, text: words, deleted: false }) as unknown as BlockRecord;
    const listed = outlineHeadings([
      block('marked', 'heading', 'root', { level: 2, topic: true }),
      block('under', 'heading', 'root', { level: 3 }),
      block('billing', 'topic', 'root', {}, ' Billing '),
      block('big', 'heading', 'billing', { level: 2 }),
      block('box', 'card', 'billing'),
      block('deep', 'heading', 'box', { level: 3 }),
      block('words', 'paragraph', 'billing'),
      block('small', 'heading', 'root', { level: 3 }),
      block('old', 'topic', 'root', { archived: { at: 1, by: 'Ada' } }),
      block('untitled', 'topic', 'root', {}, ' '),
      block('last', 'heading'),
    ]);
    expect(listed.map(({ id, title, level, topic }) => [id, title, level, topic === true])).toEqual(
      [
        ['marked', 'marked', 2, true],
        ['under', 'under', 3, false],
        ['billing', 'Billing', 2, true],
        ['big', 'big', 2, false],
        ['deep', 'deep', 3, false],
        ['small', 'small', 3, false],
        ['last', 'last', 2, false],
      ],
    );
    expect([...topicMembers(listed)]).toEqual([
      ['marked', 'marked'],
      ['under', 'marked'],
      ['billing', 'billing'],
      ['big', 'billing'],
      ['deep', 'billing'],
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
    // A topic opens on its own from the top of its menu; the line of an archived one does not.
    const menu = (props: Record<string, unknown>) =>
      blockMenuActions(
        { type: 'topic', props },
        undefined,
        false,
        true,
        false,
        undefined,
        true,
        true,
      );
    expect(menu({}).slice(0, 2)).toEqual(['open-topic', 'copy-link']);
    expect(menu({ archived: { at: 1, by: 'x' } })).not.toContain('open-topic');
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

it('the agent of a topic is that of all it holds, however deep (#9479)', () => {
  const owner = { id: 'agent', name: 'gui' };
  const block = (type: string, parent: string, props = {}) => ({ type, parent, props });
  const page: Record<string, ReturnType<typeof block>> = {
    own: block('topic', 'root', { owner }),
    card: block('card', 'own'),
    deep: block('question', 'card'),
    plain: block('topic', 'root'),
    inPlain: block('paragraph', 'plain'),
    outside: block('paragraph', 'root'),
    ringA: block('card', 'ringB'),
    ringB: block('card', 'ringA'),
  };
  const asked = (id?: string) => topicOwner((at) => page[at], id);
  expect(['own', 'card', 'deep'].map(asked)).toEqual([owner, owner, owner]);
  for (const id of ['plain', 'inPlain', 'outside', 'ringA', 'nobody', undefined])
    expect(asked(id)).toBeUndefined();
});
