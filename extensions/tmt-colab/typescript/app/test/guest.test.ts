import { describe, expect, test } from 'vite-plus/test';
import type { BlockRecord } from '../src/block-model.js';
import { BlockTree } from '../src/block-tree.js';
import { memoryBlockDraftStore } from '../src/block-drafts.js';
import { blockMenuActions, guestMay } from '../src/use-block-editing.js';

const block = (id: string, type: BlockRecord['type'], parent = 'root'): BlockRecord => ({
  id,
  type,
  parent,
  pos: id,
  props: {},
  deleted: false,
});

describe('a guest’s page (#8764)', () => {
  const tree = new BlockTree([
    block('a', 'paragraph'),
    block('b', 'mockup'),
    block('c', 'card'),
    block('d', 'mockup', 'c'),
    block('e', 'card'),
    block('f', 'paragraph', 'e'),
    block('g', 'question'),
    block('h', 'work-bundle'),
  ]);
  test('knows the blocks that only move, and one that holds such a block', () => {
    const ids = ['a', 'b', 'c', 'd', 'e', 'g', 'h'];
    expect(ids.filter((id) => guestMay(tree, id) === 'move')).toEqual(['b', 'c', 'd', 'g', 'h']);
  });
  test('such a block only moves, and an owner’s menu is as before', () => {
    const mockup = tree.get('b');
    expect(blockMenuActions(mockup, undefined, true, false, false, 'move')).toEqual([
      'comment',
      'move-up',
      'move-down',
    ]);
    expect(blockMenuActions(tree.get('g'), undefined, false, false, false, 'move')).toEqual([
      'move-up',
      'move-down',
    ]);
    expect(blockMenuActions(mockup)).toEqual(['move-up', 'move-down', 'duplicate', 'delete']);
  });
  test('text does not turn into a question for a guest', () => {
    const words = tree.get('a');
    expect(blockMenuActions(words, 'turn-into')).toContain('turn-question');
    expect(blockMenuActions(words, 'turn-into', false, false, false, 'edit')).toEqual(
      blockMenuActions(words, 'turn-into').filter((action) => action !== 'turn-question'),
    );
  });
  test('keeps unsent text in memory until it lands', async () => {
    const drafts = memoryBlockDraftStore();
    let told = 0;
    drafts.subscribe(() => told++);
    const draft = { target: 't', generation: 'g', id: 'a', base: '', value: 'words' };
    expect(await drafts.store.save('page', draft)).toBe(true);
    expect(drafts.unsent()).toEqual(['words']);
    await drafts.store.settle('page', 't');
    expect(drafts.unsent()).toEqual([]);
    expect(told).toBe(2);
  });
});
