// @vitest-environment jsdom
import { describe, expect, it } from 'vite-plus/test';
import { applyOps } from '../src/block-apply.js';
import { copiedBlocks, cutBlocks, lostBlocks, pasteOver } from '../src/block-copy.js';
import { BlockHistory } from '../src/block-history.js';
import { type BlockOp, type BlockRecord, PAGE_PARENT } from '../src/block-model.js';
import { deleteBlocks, insertBlock } from '../src/block-ops.js';
import { insertPasted, pasted, type PastedBlock } from '../src/block-paste.js';
import { BlockTree } from '../src/block-tree.js';

const block = (id: string, pos: string, extra: Partial<BlockRecord> = {}): BlockRecord => ({
  id,
  type: 'paragraph',
  parent: PAGE_PARENT,
  pos,
  props: {},
  text: id,
  deleted: false,
  ...extra,
});

describe('copied blocks (#9057)', () => {
  const page = [
    block('head', 'B', { type: 'heading', props: { level: 3 }, text: 'A & <b>' }),
    block('rich', 'C', {
      text: '粗體 and link',
      marks: [
        { from: 0, to: 6, mark: 'bold' },
        { from: 3, to: 11, mark: 'link', value: 'https://example.com/?a=1&b=2' },
      ],
    }),
    block('item', 'D', { type: 'list', props: { style: 'number', indent: 2 } }),
    block('done', 'E', { type: 'todo', props: { checked: true } }),
    block('box', 'F', { type: 'card', text: undefined }),
    block('in', 'B', { parent: 'box' }),
    block('code', 'G', { type: 'code', text: 'one\n\n  two' }),
    block('line', 'H', { type: 'divider', text: undefined }),
    block('after', 'I'),
  ];
  const tree = new BlockTree(page);

  it('paste back as the same kinds, texts and marks, in page order', () => {
    const { text, html } = copiedBlocks(tree, [
      'line',
      'code',
      'box',
      'done',
      'item',
      'rich',
      'head',
    ]);
    expect(text).toBe('A & <b>\n\n粗體 and link\n\nitem\n\ndone\n\nin\n\none\n\n  two');
    const result = pasted('paragraph', html, text);
    if (!result || !('blocks' in result)) throw new Error('nothing pasted');
    expect(result.blocks.map(({ type, text, props }) => ({ type, text, props }))).toEqual([
      { type: 'heading', text: 'A & <b>', props: { level: 3 } },
      { type: 'paragraph', text: '粗體 and link', props: undefined },
      { type: 'list', text: 'item', props: { style: 'number', indent: 2 } },
      { type: 'todo', text: 'done', props: { checked: true } },
      { type: 'paragraph', text: 'in', props: undefined },
      { type: 'code', text: 'one\n\n  two', props: undefined },
    ]);
    expect(result.blocks[1]!.marks).toEqual(expect.arrayContaining(page[1]!.marks as never[]));
    expect(result.blocks[1]!.marks).toHaveLength(2);

    let next = 0;
    const made = insertPasted(tree, 'head', result.blocks, () => `new${next++}`);
    const after = new BlockTree(applyOps(page, made.ops));
    expect(after.children().map(({ id }) => id)).toEqual([
      'head',
      ...made.ids,
      'rich',
      'item',
      'done',
      'box',
      'code',
      'line',
      'after',
    ]);
  });

  const pastes = (html: string, text = 'Words') => {
    const result = pasted('paragraph', html, text);
    return result && 'blocks' in result ? result.blocks : result;
  };

  it('every text block comes back with its settings, spaces and colors', () => {
    const own = (id: string, pos: string, type: BlockRecord['type'], props = {}, more = {}) =>
      block(id, pos, { type, props, ...more });
    const blocks = [
      own('todo', 'B', 'todo', { checked: true, assignee: 'ann', due: '2026-12-30', indent: 1 }),
      own('topic', 'C', 'heading', { level: 2, topic: true }),
      own('quote', 'D', 'quote'),
      own('code', 'E', 'code', { language: 'sh', filename: 'try.sh' }, { text: '\n  a\n\n' }),
      own('call', 'F', 'callout', { tone: 'blocked', label: 'Stop "here"', heading: 'A & b' }),
      own('empty', 'G', 'paragraph', {}, { text: '' }),
      own('soft', 'H', 'paragraph', { tone: 'muted' }),
      own(
        'colors',
        'I',
        'paragraph',
        {},
        {
          text: ' two  spaces ',
          marks: [
            { from: 1, to: 4, mark: 'color', value: 'red' },
            { from: 2, to: 6, mark: 'highlight', value: 'green' },
          ],
        },
      ),
    ];
    const page = new BlockTree(blocks);
    const ids = blocks.map(({ id }) => id);
    const { html, text } = copiedBlocks(page, ids);
    const back = pastes(html, text) as PastedBlock[];
    expect(back.map(({ type, text, props = {} }) => ({ type, text, props }))).toEqual(
      blocks.map(({ type, text, props }) => ({ type, text, props })),
    );
    expect(back.at(-1)!.marks).toEqual(blocks.at(-1)!.marks);
    expect(lostBlocks(page, ids)).toEqual([]);
  });

  it("a topic's code stays with its block: the page refuses it on another", () => {
    const page = new BlockTree([
      block('topic', 'B', { type: 'heading', props: { level: 2, topic: true, code: 'T-12AB' } }),
    ]);
    const { html, text } = copiedBlocks(page, ['topic']);
    expect(html).not.toContain('T-12AB');
    expect((pastes(html, text) as PastedBlock[])[0]!.props).toEqual({ level: 2, topic: true });
    expect(lostBlocks(page, ['topic'])).toEqual(['code']);
  });

  it('takes only settings and colors that such a block may have', () => {
    const written = (type: string, props: unknown, inside = 'Words') => {
      const node = document.createElement('div');
      node.dataset.tmtBlock = type;
      node.dataset.tmtProps = typeof props === 'string' ? props : JSON.stringify(props);
      node.innerHTML = inside;
      return pastes(node.outerHTML);
    };
    const words = { text: 'Words', marks: [] };
    const long = 'x'.repeat(257);
    expect(written('callout', { tone: 'loud', heading: long, label: 'ok', other: 1 })).toEqual([
      { type: 'callout', ...words, props: { label: 'ok' } },
    ]);
    expect(written('todo', { due: 'soon', checked: 'yes', thread: 'a', assignee: 'ann' })).toEqual([
      { type: 'todo', ...words, props: { assignee: 'ann' } },
    ]);
    // The page itself takes any day up to 31 (#9191).
    for (const [due, kept] of [
      ['2026-02-28', true],
      ['2028-02-29', true],
      ['2026-02-29', false],
      ['2026-02-31', false],
      ['2026-04-31', false],
    ] as const)
      expect(written('todo', { due, checked: true })).toEqual([
        { type: 'todo', ...words, props: { checked: true, ...(kept && { due }) } },
      ]);
    expect(written('heading', { level: 3, topic: true })).toEqual([
      { type: 'heading', ...words, props: { level: 3 } },
    ]);
    for (const bad of ['{', 'null', '[1]', '"x"'])
      expect(written('quote', bad)).toEqual([{ type: 'quote', ...words }]);
    for (const type of ['mockup', 'question', 'constructor'])
      expect(written(type, {})).toBeUndefined();
    expect(written('quote', {}, '<span data-tmt-color="url(x)">Words</span>')).toEqual([
      { type: 'quote', ...words },
    ]);
  });

  it('names what a paste does not bring back', () => {
    const page = new BlockTree([
      block('card', 'B', { type: 'card', text: undefined }),
      block('todo', 'C', { type: 'todo', props: { thread: 'a' } }),
      block('at', 'D', { marks: [{ from: 0, to: 2, mark: 'agent', value: 'ann' }] }),
    ]);
    expect(lostBlocks(page, ['card', 'todo', 'at'])).toEqual(['card', 'setting', 'mention']);
  });

  it('a card copies its title, and a cut leaves what no clipboard holds', () => {
    const cards = new BlockTree([
      block('plain', 'B', {
        type: 'card',
        text: undefined,
        props: { title: 'Title', meta: 'Side' },
      }),
      block('words', 'B', { parent: 'plain' }),
      block('mixed', 'C', { type: 'card', text: undefined, props: { title: 'Stays' } }),
      block('goes', 'B', { parent: 'mixed' }),
      block('picture', 'C', { type: 'image', text: undefined, parent: 'mixed' }),
      block('ask', 'D', { type: 'question', text: 'Which day?' }),
      block('last', 'E'),
    ]);
    expect(copiedBlocks(cards, ['plain']).text).toBe('Title\n\nSide\n\nwords');
    const { take, stay } = cutBlocks(cards, ['plain', 'mixed', 'ask', 'last']);
    expect(take).toEqual(['plain', 'words', 'goes', 'last']);
    expect(stay.map(({ id }) => id)).toEqual(['picture', 'ask']);
  });

  it('a paste takes the place of what a cut would take, and leaves the rest (#9191)', () => {
    const over = new BlockTree([
      block('first', 'B'),
      block('picture', 'C', { type: 'image', text: undefined }),
      block('table', 'D', { type: 'table', text: undefined }),
      block('ask', 'E', { type: 'question', text: 'Which day?' }),
      block('line', 'F', { type: 'divider', text: undefined }),
      block('last', 'G'),
    ]);
    const words: PastedBlock[] = [{ type: 'paragraph', text: 'new', marks: [] }];
    const paste = (ids: string[]) => {
      const made = pasteOver(over, ids, words, () => 'new');
      const after = new BlockTree(applyOps(over.flat(), made.ops));
      return { order: after.children().map(({ id }) => id), stay: made.stay.map(({ id }) => id) };
    };
    expect(paste(['first', 'picture', 'table', 'ask', 'line'])).toEqual({
      order: ['new', 'picture', 'ask', 'line', 'last'],
      stay: ['picture', 'ask', 'line'],
    });
    // Nothing to take the place of, and one selected block: it goes in after them.
    expect(paste(['ask', 'line']).order).toEqual([
      'first',
      'picture',
      'table',
      'ask',
      'line',
      'new',
      'last',
    ]);
    expect(paste(['first'])).toEqual({
      order: ['first', 'new', 'picture', 'table', 'ask', 'line', 'last'],
      stay: [],
    });
  });

  it('typing that follows a replacement is undone and made again with it', () => {
    const fresh = block('new', '', { text: 'a' });
    const ops: BlockOp[] = [
      insertBlock(tree, { id: 'new', type: 'paragraph', after: 'item', text: 'a' }),
      ...deleteBlocks(tree, ['item', 'done']),
    ];
    const history = new BlockHistory();
    history.replaced(tree, ops, fresh);
    history.typing(fresh, { op: 'text', id: 'new', set: 'abc', base: 'a' }, false);
    const back = history.undo(tree)!;
    expect(
      back
        .filter(({ op }) => op === 'restore')
        .map(({ id }) => id)
        .sort(),
    ).toEqual(['done', 'item']);
    expect(back.filter(({ op }) => op === 'delete').map(({ id }) => id)).toEqual(['new']);
    expect(history.canUndo()).toBe(false);
    expect(history.redo(tree)).toEqual([{ ...ops[0], text: 'abc' }, ...ops.slice(1)]);
    // After a pause the typing is a step of its own.
    history.typing(fresh, { op: 'text', id: 'new', set: 'abcd', base: 'abc' }, true);
    expect(history.undo(tree)).toHaveLength(1);
    expect(history.canUndo()).toBe(true);
  });

  it('undo and redo of a replacement leave marks and the words of another writer whole', () => {
    // As the page sends a step: an insert whose block is a tombstone comes back instead.
    const sent = (blocks: readonly BlockRecord[], ops: readonly BlockOp[]) =>
      applyOps(
        blocks,
        ops.map((op): BlockOp =>
          op.op === 'insert' && blocks.some(({ id, deleted }) => id === op.id && deleted)
            ? { op: 'restore', id: op.id }
            : op,
        ),
      );
    const bold = [{ from: 1, to: 3, mark: 'bold' as const }];
    const marked = [
      block('one', 'B', { text: 'first', marks: bold }),
      block('two', 'C', { text: 'second', marks: bold }),
    ];
    const before = new BlockTree(marked);
    const ops: BlockOp[] = [
      insertBlock(before, { id: 'new', type: 'paragraph', after: 'one', text: 'm' }),
      ...deleteBlocks(before, ['one', 'two']),
    ];
    const history = new BlockHistory();
    const fresh = block('new', '', { text: 'm' });
    history.replaced(before, ops, fresh);
    history.typing(fresh, { op: 'text', id: 'new', set: 'mine', base: 'm' }, false);
    const theirs = sent(sent(marked, ops), [
      { op: 'text', id: 'new', set: 'Theirs and mine', base: 'm', overlap: 'both' },
    ]);
    expect(new BlockTree(theirs).children().map(({ text }) => text)).toEqual(['Theirs and mine']);

    const undone = sent(theirs, history.undo(new BlockTree(theirs))!);
    const back = new BlockTree(undone).children();
    expect(back.map(({ text, marks }) => ({ text, marks }))).toEqual([
      { text: 'first', marks: bold },
      { text: 'second', marks: bold },
    ]);
    const again = sent(undone, history.redo(new BlockTree(undone))!);
    expect(new BlockTree(again).children().map(({ text }) => text)).toEqual(['Theirs and mine']);
  });
});
