import { expect, it } from 'vite-plus/test';
import { topicRefusals } from '../src/topic-archive.js';
import { archiveRefusals, mayPass, topicArchiveText as t } from '../src/topic-archive-strings.js';
import { blockMenuActions } from '../src/use-block-editing.js';

const topic = { type: 'topic', props: {} };
const menu = (block: typeof topic, guest?: 'edit') =>
  blockMenuActions(block, undefined, false, false, false, guest, true, false, true);

it('a topic can be archived from its menu, before Delete, where that can be done (#9479)', () => {
  expect(menu(topic).slice(-3)).toEqual(['topic-off', 'topic-archive', 'delete']);
  expect(blockMenuActions(topic)).not.toContain('topic-archive');
  expect(menu(topic, 'edit')).not.toContain('topic-archive');
  expect(menu({ type: 'topic', props: { archived: { at: 1, by: 'x' } } })).not.toContain(
    'topic-archive',
  );
  expect(menu({ type: 'paragraph', props: {} })).not.toContain('topic-archive');
});

it('a topic can be given another agent from its menu, but not by a visitor (#9479)', () => {
  const agents = (block: typeof topic, guest?: 'edit') =>
    blockMenuActions(block, undefined, false, false, false, guest, true, false, true, true);
  expect(agents(topic).slice(-4)).toEqual(['topic-agent', 'topic-off', 'topic-archive', 'delete']);
  expect(menu(topic)).not.toContain('topic-agent');
  expect(agents(topic, 'edit')).not.toContain('topic-agent');
  expect(agents({ type: 'topic', props: { archived: { at: 1, by: 'x' } } })).not.toContain(
    'topic-agent',
  );
  expect(agents({ type: 'heading', props: {} })).not.toContain('topic-agent');
});

it('every refusal has words that say the way on, and no way that cannot help is offered', () => {
  for (const code of topicRefusals) expect(archiveRefusals[code], code).toMatch(/\. .+\.$/u);
  expect(topicRefusals.filter((code) => !mayPass(code))).toEqual([
    'COLAB_SHARED',
    'COLAB_PAGE_ARCHIVED',
    'COLAB_TOPIC_DELETED',
    'COLAB_TOPIC_UNKNOWN',
  ]);
  // Without an answer nobody knows whether it was done.
  expect(mayPass('')).toBe(true);
  expect(t.unknown).not.toContain('othing');
});

it('says what leaves the page in plain numbers', () => {
  expect(t.leaves({ blocks: 1, files: 0 })).toMatch(/^1 block leaves this page\./u);
  expect(t.leaves({ blocks: 12, files: 1 })).toMatch(/^12 blocks and 1 file leave this page\./u);
  expect(t.comments(1)).toBe('Its comment thread stays with it, to read.');
  expect(t.questions(2)).toBe('2 questions in it have no answer yet.');
});
