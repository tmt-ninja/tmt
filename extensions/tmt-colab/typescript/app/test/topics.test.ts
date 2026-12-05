import { describe, expect, it } from 'vite-plus/test';
import { topicMembers } from '../src/topics.js';
import { blockMenuActions } from '../src/use-block-editing.js';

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
    expect(blockMenuActions(heading({ level: 2, topic: true }))).not.toContain('topic-on');
    const h3 = blockMenuActions(heading({ level: 3 }));
    expect(h3.filter((action) => action.startsWith('topic-'))).toEqual([]);
    expect(blockMenuActions({ type: 'paragraph', props: {} })).not.toContain('topic-on');
  });
});
