// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vite-plus/test';
import { applyOps, topicTakes } from '../src/block-apply.js';
import { copiedBlocks, cutBlocks, lostBlocks, pasteOver } from '../src/block-copy.js';
import { dropTarget } from '../src/block-drop.js';
import { BlockHistory } from '../src/block-history.js';
import {
  canHold,
  type BlockOp,
  type BlockRecord,
  PAGE_PARENT,
  type Parent,
} from '../src/block-model.js';
import {
  allOf,
  deleteBlocks,
  duplicateBlock,
  insertOver,
  joinBlock,
  joinTarget,
  leaveTopic,
  madeAgain,
  markTopic,
  dropBlock,
  moveBlock,
  newTopics,
  nudgeBlocks,
  pasteBlocks,
  splitBlock,
  topicBefore,
} from '../src/block-ops.js';
import { extendSelection, selectBlock, selectedIds } from '../src/block-selection.js';
import { flat, pasted } from '../src/block-paste.js';
import { BlockTree } from '../src/block-tree.js';

// #9479: a topic is a block that holds blocks, and the page still reads and edits as one text.
afterEach(() => void (newTopics.allowed = true));

const block = (
  id: string,
  pos: string,
  parent: Parent = PAGE_PARENT,
  extra: Partial<BlockRecord> = {},
): BlockRecord => ({
  id,
  type: 'paragraph',
  parent,
  pos,
  props: {},
  text: id,
  deleted: false,
  ...extra,
});
/** above, Topic [one, card [in1, in2], two], below, Second [s1], Old (archived), end */
const page = () => [
  block('above', 'b'),
  block('T', 'c', PAGE_PARENT, { type: 'topic', props: { code: 'T-1234', owner: 'o' } }),
  block('one', 'b', 'T'),
  block('card', 'c', 'T', { type: 'card', text: undefined }),
  block('in1', 'b', 'card'),
  block('in2', 'c', 'card'),
  block('two', 'd', 'T'),
  block('below', 'd'),
  block('S', 'e', PAGE_PARENT, { type: 'topic' }),
  block('s1', 'b', 'S'),
  block('Old', 'f', PAGE_PARENT, { type: 'topic', props: { archived: { at: 'x' } } }),
  block('end', 'g'),
];
/** The page as a person sees it: each block with its parent and its text, in order. */
const drawn = (blocks: readonly BlockRecord[]) => {
  const tree = new BlockTree(blocks);
  return tree.flat().map(({ id, text }) => `${tree.parentOf(id)}/${id}:${text ?? ''}`);
};
const ids = (blocks: readonly BlockRecord[]) => new BlockTree(blocks).flat().map(({ id }) => id);
const run = (from: string, to: string) =>
  selectedIds(new BlockTree(page()), { anchor: from, focus: to });
const after = (ops: readonly BlockOp[]) => applyOps(page(), ops);

describe('a selection over the border of a topic', () => {
  it('takes only what is selected, and the topic stays with the rest', () => {
    const left = after(deleteBlocks(new BlockTree(page()), run('above', 'one')));
    expect(drawn(left).slice(0, 3)).toEqual(['root/T:', 'T/card:', 'card/in1:in1']);
    const below = after(deleteBlocks(new BlockTree(page()), run('two', 'below')));
    expect(ids(below)).toEqual(ids(page()).filter((id) => id !== 'two' && id !== 'below'));
    expect(new BlockTree(below).get('T')!.text).toBe('T');
  });
  it('takes the topic when all of it is selected, and a topic selected by itself is all of it', () => {
    const rest = ['above', 'below', 'S', 's1', 'Old', 'end'];
    const tree = new BlockTree(page());
    expect(ids(after(deleteBlocks(tree, run('T', 'two'))))).toEqual(rest);
    expect(ids(after(deleteBlocks(tree, allOf(tree, 'T'))))).toEqual(rest);
    expect(run('T', 'T')).toEqual(['T', 'one', 'card', 'in1', 'in2', 'two']);
  });
  it('goes on beside a topic that is selected by itself', () => {
    const tree = new BlockTree(page());
    const at = (direction: 'up' | 'down') =>
      selectedIds(tree, extendSelection(tree, selectBlock('T'), direction));
    expect(at('down')).toEqual(['T', 'one', 'card', 'in1', 'in2', 'two', 'below']);
    expect(at('up')).toEqual(['above', 'T', 'one', 'card', 'in1', 'in2', 'two']);
  });
  it('typing over it stands where it began', () => {
    const tree = new BlockTree(page());
    const over = (chosen: string[]) =>
      drawn(after([insertOver(tree, chosen, 'new', 'x'), ...deleteBlocks(tree, chosen)]));
    expect(over(run('above', 'one')).slice(0, 2)).toEqual(['root/new:x', 'root/T:']);
    expect(over(run('T', 'one')).slice(1, 3)).toEqual(['root/T:', 'T/new:x']);
    expect(over(run('T', 'two')).slice(0, 3)).toEqual([
      'root/above:above',
      'root/new:x',
      'root/below:below',
    ]);
  });
});

describe('moving over the border of a topic', () => {
  const nudge = (chosen: string[], direction: 'up' | 'down') =>
    drawn(after(nudgeBlocks(new BlockTree(page()), chosen, direction)));
  it('leaves at its ends, from a card in it into the topic, and goes around it from outside', () => {
    expect(nudge(['one'], 'up').slice(0, 3)).toEqual([
      'root/above:above',
      'root/one:one',
      'root/T:T',
    ]);
    expect(nudge(['two'], 'down')).toContain('root/two:two');
    expect(nudge(['in2'], 'down').slice(2, 7)).toEqual([
      'T/one:one',
      'T/card:',
      'card/in1:in1',
      'T/in2:in2',
      'T/two:two',
    ]);
    expect(nudge(['above'], 'down').slice(5, 8)).toEqual([
      'T/two:two',
      'root/above:above',
      'root/below:below',
    ]);
  });
  it('moves the card, not the topic, for a selection that ends in a card of it', () => {
    expect(nudge(['in2', 'two'], 'up').slice(1, 7)).toEqual([
      'root/T:T',
      'T/card:',
      'card/in1:in1',
      'card/in2:in2',
      'T/two:two',
      'T/one:one',
    ]);
  });
  it('drops into a topic of any height, and beside it only at its very edge', () => {
    const tree = new BlockTree(page());
    const boxes = [
      { id: 'above', top: 0, bottom: 20 },
      { id: 'T', top: 20, bottom: 4000 },
      { id: 'one', top: 60, bottom: 100 },
      { id: 'card', top: 100, bottom: 200 },
      { id: 'two', top: 200, bottom: 3980 },
      { id: 'below', top: 4000, bottom: 4020 },
      { id: 'S', top: 4020, bottom: 4080 },
      { id: 'Old', top: 4080, bottom: 4140 },
    ];
    const at = (y: number, id: string) => {
      const { parent, index } = dropTarget(tree, boxes, y, id);
      return [parent, index];
    };
    expect(at(24, 'below')).toEqual([PAGE_PARENT, 1]);
    expect(at(40, 'below')).toEqual(['T', 0]);
    expect(at(3985, 'above')).toEqual(['T', 3]);
    expect(at(3996, 'above')).toEqual([PAGE_PARENT, 2]);
    // A topic goes into no topic, and nothing into an archived one.
    expect(at(500, 'S')[0]).toBe(PAGE_PARENT);
    expect(at(3500, 'S')[0]).toBe(PAGE_PARENT);
    expect(at(1100, 'below')).toEqual(['T', 2]);
    expect(at(4110, 'above')[0]).toBe(PAGE_PARENT);
    expect(() => moveBlock(tree, 'S', 'T', 0)).toThrow('A topic cannot hold a topic.');
    expect(() => moveBlock(tree, 'above', 'Old', 0)).toThrow('That topic is archived.');
  });
});

describe('typing at the border of a topic', () => {
  const tree = new BlockTree(page());
  it('Enter in the title goes on in the topic', () => {
    const made = after(splitBlock(tree, 'T', 1, 'new'));
    expect(drawn(made).slice(1, 4)).toEqual(['root/T:T', 'T/new:', 'T/one:one']);
    expect(new BlockTree(made).get('new')!.type).toBe('paragraph');
  });
  it('a paste of several paragraphs in the title goes on in the topic', () => {
    const parts = ['a', 'b'].map((text) => ({ type: 'paragraph' as const, text, marks: [] }));
    const { ops, focus } = pasteBlocks(tree, 'T', { from: 1, to: 1 }, undefined, parts, ['new']);
    expect(drawn(after(ops)).slice(1, 4)).toEqual(['root/T:Ta', 'T/new:b', 'T/one:one']);
    expect(focus).toBe('new');
  });
  it('Enter on its empty last line goes on below it', () => {
    const with_ = (id: string) =>
      new BlockTree(page().map((one) => (one.id === id ? { ...one, text: '' } : one)));
    const out = leaveTopic(with_('two'), 'two', '', 'new');
    expect(drawn(after(out)).slice(5, 8)).toEqual([
      'card/in2:in2',
      'root/new:',
      'root/below:below',
    ]);
    for (const id of ['one', 'below', 'in2', 'T'])
      expect(leaveTopic(with_(id), id, '', 'new')).toEqual([]);
    expect(leaveTopic(tree, 'two', 'two', 'new')).toEqual([]);
  });
  it('Backspace after a topic goes to its last text, and to an archived topic itself', () => {
    expect(topicBefore(tree, 'below')!.id).toBe('two');
    expect(topicBefore(tree, 'end')!.id).toBe('Old');
    for (const id of ['above', 'one', 'two', 'T']) expect(topicBefore(tree, id)).toBeUndefined();
  });
  it('Backspace joins the title only from the first paragraph, and nothing over the end', () => {
    expect(joinTarget(tree, 'one')!.id).toBe('T');
    expect(drawn(after(joinBlock(tree, 'one'))).slice(1, 3)).toEqual(['root/T:Tone', 'T/card:']);
    expect(joinTarget(tree, 'below')).toBeUndefined();
    expect(joinTarget(tree, 'T')).toBeUndefined();
    const list = new BlockTree(
      page().map((one) => (one.id === 'one' ? { ...one, type: 'list' as const } : one)),
    );
    expect(joinTarget(list, 'one')).toBeUndefined();
  });
});

it('a copy of a topic holds all of it and has no code or agent yet; an archived one has no copy', () => {
  let n = 0;
  const tree = new BlockTree(page());
  const made = after(duplicateBlock(tree, 'T', () => `n${n++}`));
  expect(drawn(made).slice(7, 13)).toEqual([
    'root/n0:T',
    'n0/n1:one',
    'n0/n2:',
    'n2/n3:in1',
    'n2/n4:in2',
    'n0/n5:two',
  ]);
  expect(new BlockTree(made).get('n0')!.props).toEqual({});
  expect(duplicateBlock(tree, 'Old', () => 'x')).toEqual([]);
});

it('a copy keeps the links and formats of all its texts, and takes no code along', () => {
  const link = { mark: 'link', value: 'https://example.com/', from: 0, to: 3 } as const;
  const start = page().map((one) =>
    one.id === 'one' || one.id === 'in1'
      ? { ...one, marks: [link] }
      : one.id === 'two'
        ? { ...one, type: 'heading' as const, props: { level: 2, code: 'T-9999', topic: true } }
        : one,
  );
  const tree = new BlockTree(start);
  let n = 0;
  const now = new BlockTree(
    applyOps(
      start,
      duplicateBlock(tree, 'T', () => `n${n++}`),
    ),
  );
  for (const id of ['n1', 'n3']) expect(now.get(id)!.marks).toEqual([link]);
  expect(now.get('n5')).toMatchObject({ type: 'heading', text: 'two', props: { level: 2 } });
  expect(now.get('n5')!.props).not.toHaveProperty('code');
  expect(now.get('n5')!.props).not.toHaveProperty('topic');
  expect(tree.get('two')!.props.code).toBe('T-9999');
});

describe('a topic on the clipboard', () => {
  const pictured = () => [
    ...page(),
    block('pic', 'cc', 'T', { type: 'image', text: undefined, props: {} }),
  ];
  const clip = (tree: BlockTree, chosen: readonly string[], cut = false) => {
    const { html, text } = copiedBlocks(tree, chosen, cut ? 'plan' : undefined);
    return pasted('paragraph', html, text)!.blocks;
  };
  const newIds = () => {
    let n = 0;
    return () => `n${n++}`;
  };
  it('cut and pasted on its page is the same topic with all that is in it, and undo takes both back', () => {
    const start = pictured();
    const history = new BlockHistory();
    const tree = new BlockTree(start);
    const whole = allOf(tree, 'T');
    const { take, stay } = cutBlocks(tree, whole);
    expect([take, stay, lostBlocks(tree, take)]).toEqual([whole, [], []]);
    const blocks = clip(tree, take, true);
    const cut = deleteBlocks(tree, take);
    history.record(tree, cut);
    const without = applyOps(start, cut);
    const gone = new BlockTree(without);
    const { ops, last, left } = pasteOver(gone, ['below'], blocks, newIds());
    expect([last, left]).toEqual(['T', 0]);
    history.record(gone, ops);
    let now = applyOps(without, ops);
    expect(drawn(now).slice(0, 8)).toEqual([
      'root/above:above',
      'root/below:below',
      'root/T:T',
      'T/one:one',
      'T/card:',
      'card/in1:in1',
      'card/in2:in2',
      'T/pic:',
    ]);
    expect(new BlockTree(now).get('T')!.props).toEqual({ code: 'T-1234', owner: 'o' });
    for (const expected of [drawn(without), drawn(start)]) {
      now = applyOps(now, history.undo(new BlockTree(now))!);
      expect(drawn(now)).toEqual(expected);
    }
  });
  it('cut says from which page', () => {
    const tree = new BlockTree(page());
    const [cut, copied] = [true, false].map((cut) => clip(tree, allOf(tree, 'T'), cut)[0]!.topic);
    expect(cut).toEqual({ id: 'T', cut: true, from: 'plan' });
    expect(copied).toEqual({ id: 'T', cut: false });
  });
  it('copied is a new topic, and says what the clipboard did not hold', () => {
    const start = pictured();
    const tree = new BlockTree(start);
    const { ops, left } = pasteOver(tree, ['end'], clip(tree, allOf(tree, 'T')), newIds());
    expect(left).toBe(1);
    const now = applyOps(start, ops);
    expect(drawn(now).slice(-6)).toEqual([
      'root/end:end',
      'root/n0:T',
      'n0/n1:one',
      'n0/n2:in1',
      'n0/n3:in2',
      'n0/n4:two',
    ]);
    expect(new BlockTree(now).get('n0')).toMatchObject({ type: 'topic', props: {} });
  });
  it('copied is a heading and its blocks while the serve makes no topic; a cut one is itself', () => {
    newTopics.allowed = false;
    const tree = new BlockTree(page());
    const blocks = clip(tree, allOf(tree, 'T'));
    const { ops } = pasteOver(tree, ['end'], blocks, newIds());
    expect(drawn(after(ops)).slice(-3)).toEqual(['root/n2:in1', 'root/n3:in2', 'root/n4:two']);
    expect(ops.some((op) => 'type' in op && op.type === 'topic')).toBe(false);
    expect(duplicateBlock(tree, 'T', newIds())).toEqual([]);
    const without = new BlockTree(after(deleteBlocks(tree, allOf(tree, 'T'))));
    const cut = clip(tree, allOf(tree, 'T'), true);
    expect(pasteOver(without, ['end'], cut, newIds()).ops.map(({ op }) => op)).toEqual([
      'restore',
      'move',
    ]);
  });
  it('copied is a new topic also when somebody deleted the first one meanwhile', () => {
    const tree = new BlockTree(page());
    const [copy, cut] = [false, true].map((cut) => clip(tree, allOf(tree, 'T'), cut));
    // Another person changed it, and deleted it then.
    const changed = after([
      { op: 'text', id: 'one', set: 'one more', base: 'one', overlap: 'both' },
      ...deleteBlocks(tree, allOf(tree, 'T')),
    ]);
    const gone = new BlockTree(changed);
    const copied = new BlockTree(applyOps(changed, pasteOver(gone, ['end'], copy!, newIds()).ops));
    expect(copied.get('T')!.deleted).toBe(true);
    expect(copied.get('n0')).toMatchObject({ type: 'topic', text: 'T', props: {} });
    expect(copied.children('n0').map(({ text }) => text)).toEqual(['one', 'in1', 'in2', 'two']);
    const back = new BlockTree(applyOps(changed, pasteOver(gone, ['end'], cut!, newIds()).ops));
    expect(back.get('T')).toMatchObject({ deleted: false, props: { code: 'T-1234', owner: 'o' } });
    expect(back.get('one')!.text).toBe('one more');
  });
  it('copied and pasted in another topic, it says which blocks the clipboard did not hold', () => {
    const start = pictured();
    const tree = new BlockTree(start);
    const [blocks, cut] = [false, true].map((cut) => clip(tree, allOf(tree, 'T'), cut));
    const without = new BlockTree(applyOps(start, deleteBlocks(tree, allOf(tree, 'T'))));
    expect(pasteOver(tree, ['s1'], blocks!, newIds()).left).toBe(1);
    // A cut one is whole on the page again, so nothing is left behind.
    expect(pasteOver(without, ['s1'], cut!, newIds()).left).toBe(0);
    expect(pasteOver(without, ['end'], cut!, newIds()).left).toBe(0);
    // Into a text, where all of it is flat, the count goes along.
    expect(blocks!.map(flat).map(({ topic, left }) => [topic, left])[0]).toEqual([undefined, 1]);
  });
  it('put into another topic stays where it was, and a link there leads to it', () => {
    const id = (last: number) => `00000000-0000-4000-8000-00000000000${last}`;
    const real = page().map((one) => ({
      ...one,
      id: one.id === 'T' ? id(1) : one.id,
      parent: one.parent === 'T' ? id(1) : one.parent,
    }));
    const tree = new BlockTree(real);
    const linked = {
      type: 'paragraph',
      text: 'T',
      marks: [{ from: 0, to: 1, mark: 'block', value: id(1) }],
    };
    const target = dropTarget(
      tree,
      [
        { id: id(1), top: 0, bottom: 100 },
        { id: 'S', top: 100, bottom: 200 },
        { id: 's1', top: 140, bottom: 180 },
      ],
      170,
      id(1),
    );
    expect(target).toMatchObject({ parent: 'S', into: 'S', index: 1, link: true });
    const dropped = dropBlock(tree, id(1), target, () => id(2));
    const now = new BlockTree(applyOps(real, dropped));
    expect(now.children('S').map((one) => one.id)).toEqual(['s1', id(2)]);
    expect(now.get(id(2))).toMatchObject(linked);
    expect(drawn([...now.records()]).filter((line) => !line.includes(id(2)))).toEqual(drawn(real));

    const history = new BlockHistory();
    history.record(tree, dropped);
    expect(drawn(applyOps([...now.records()], history.undo(now)!))).toEqual(drawn(real));

    const cut = applyOps(real, deleteBlocks(tree, allOf(tree, id(1))));
    const pastedIn = pasteOver(
      new BlockTree(cut),
      ['s1'],
      clip(tree, allOf(tree, id(1)), true),
      () => id(3),
    );
    const back = new BlockTree(applyOps(cut, pastedIn.ops));
    expect(back.children('S').map((one) => one.id)).toEqual(['s1', id(3)]);
    expect(back.get(id(3))).toMatchObject(linked);
    expect(drawn([...back.records()]).filter((line) => !line.includes(id(3)))).toEqual(drawn(real));
    history.record(new BlockTree(cut), pastedIn.ops);
    expect(drawn(applyOps([...back.records()], history.undo(back)!))).toEqual(drawn(cut));
  });
  it('is a heading and its blocks in another topic, and for a part of it', () => {
    const tree = new BlockTree(page());
    const { ops } = pasteOver(tree, ['s1'], clip(tree, allOf(tree, 'T')), newIds());
    const now = new BlockTree(after(ops));
    expect(now.children('S').map(({ text }) => text)).toEqual([
      's1',
      'T',
      'one',
      'in1',
      'in2',
      'two',
    ]);
    expect(now.get('n0')).toMatchObject({ type: 'heading', props: { level: 2 } });
    expect(clip(tree, run('T', 'one')).map(({ type }) => type)).toEqual(['heading', 'paragraph']);
  });
  it('pastes in the place of a selection that begins with the title of a topic that stays', () => {
    const tree = new BlockTree(page());
    const blocks = [{ type: 'paragraph' as const, text: 'x', marks: [] }];
    const { ops } = pasteOver(tree, run('T', 'one'), blocks, newIds());
    expect(drawn(after(ops)).slice(1, 4)).toEqual(['root/T:', 'T/n0:x', 'T/card:']);
  });
  it('a cut of a part leaves what the clipboard cannot hold, and the topic', () => {
    const start = pictured();
    const tree = new BlockTree(start);
    const { take, stay } = cutBlocks(tree, ['T', 'one', 'card', 'in1', 'in2', 'pic']);
    expect(stay.map(({ id }) => id)).toEqual(['pic']);
    const now = applyOps(start, deleteBlocks(tree, take));
    expect(drawn(now).slice(1, 4)).toEqual(['root/T:', 'T/pic:', 'T/two:two']);
  });
});

/** Numbers that are the same on every run. */
function dice(seed: number) {
  let at = seed;
  return (sides: number) => {
    at = (Math.imul(at, 1664525) + 1013904223) >>> 0;
    return Math.floor((at / 2 ** 32) * sides);
  };
}

it('random gestures lose no block and double none, and undoing all of them gives the first page', () => {
  const met = new Map<string, number>();
  for (let seed = 1; seed <= 400; seed++) {
    const roll = dice(seed);
    const history = new BlockHistory();
    let blocks: readonly BlockRecord[] = page();
    const first = drawn(blocks);
    const states = [first];
    for (let step = 0; step < 25; step++) {
      const tree = new BlockTree(blocks);
      const all = tree.flat().map(({ id }) => id);
      if (!all.length) break;
      const pick = () => all[roll(all.length)]!;
      const [a, b] = [pick(), pick()];
      const chosen = selectedIds(tree, { anchor: a, focus: b });
      const id = `${seed}-${step}`;
      const up = roll(2) ? 'up' : 'down';
      const kinds = [
        'delete',
        'over',
        'nudge',
        'drop',
        'copy',
        'split',
        'join',
        'leave',
        'mark',
        'unmark',
      ] as const;
      const kind = kinds[roll(kinds.length)]!;
      let ops: BlockOp[] = [];
      const block = tree.get(a)!;
      if (kind === 'delete') ops = deleteBlocks(tree, chosen);
      if (kind === 'over')
        ops = [insertOver(tree, chosen, id, 'over'), ...deleteBlocks(tree, chosen)];
      if (kind === 'nudge') ops = nudgeBlocks(tree, chosen, up);
      if (kind === 'drop') {
        // Boxes as a page draws them: each block a line, a container around its own.
        const flat = tree.flat();
        const boxes = flat.map((one, at) => {
          const last = flat.findLastIndex(({ id }) => tree.within(id, one.id));
          return { id: one.id, top: at * 40, bottom: last * 40 + 30 };
        });
        const target = dropTarget(tree, boxes, roll(flat.length * 40), a);
        ops = dropBlock(tree, a, target, () => id).map((op) =>
          // A link leads to a real ID, which this page's blocks do not have.
          op.op === 'text' && 'format' in op
            ? { ...op, format: { ...op.format, value: crypto.randomUUID() } }
            : op,
        ) as BlockOp[];
      }
      if (kind === 'copy' && all.length < 60) {
        let n = 0;
        ops = duplicateBlock(tree, a, () => `${id}-${n++}`);
      }
      if (kind === 'split' && block.text !== undefined && !block.props.archived)
        ops = splitBlock(tree, a, roll([...block.text].length + 1), id);
      if (kind === 'join') ops = joinBlock(tree, a);
      if (kind === 'leave') ops = leaveTopic(tree, a, '', id);
      if (kind === 'mark') {
        const page = tree.children(PAGE_PARENT);
        const heading = page.filter(({ id }) => topicTakes(page, id));
        if (heading.length) ops = [{ op: 'topic', id: heading[roll(heading.length)]!.id }];
      }
      if (kind === 'unmark' && block.type === 'topic' && !block.props.archived)
        ops = [{ op: 'untopic', id: a }];
      if (!ops.length) continue;
      met.set(kind, (met.get(kind) ?? 0) + 1);
      const why = `seed ${seed}, step ${step}: ${kind} ${a} ${b}`;
      const next = applyOps(blocks, ops);
      const now = new BlockTree(next);
      const seen = now.flat().map(({ id }) => id);
      expect(new Set(seen).size, why).toBe(seen.length);
      for (const one of now.flat())
        if (one.type === 'topic') expect(now.parentOf(one.id), why).toBe(PAGE_PARENT);
      expect(now.children('Old'), why).toEqual([]);
      const gone = all.filter((one) => !seen.includes(one));
      // Only what was selected goes, and what is in a selected card.
      const may = (one: string) =>
        chosen.includes(one) ||
        chosen.some((other) => tree.get(other)!.type === 'card' && tree.within(one, other));
      if (kind === 'delete' || kind === 'over')
        expect(
          gone.filter((one) => !may(one)),
          why,
        ).toEqual([]);
      else if (kind === 'join' || kind === 'leave') expect(gone, why).toEqual([a]);
      else expect(gone, why).toEqual([]);
      history.record(tree, ops);
      blocks = next;
      states.push(drawn(blocks));
    }
    for (let at = states.length - 2; at >= 0; at--) {
      blocks = applyOps(blocks, history.undo(new BlockTree(blocks))!);
      expect(drawn(blocks), `seed ${seed}, undo to ${at}`).toEqual(states[at]);
    }
    for (let at = 1; at < states.length; at++) {
      const tree = new BlockTree(blocks);
      const ops = madeAgain(tree, history.redo(tree)!);
      blocks = applyOps(blocks, ops);
      expect(drawn(blocks), `seed ${seed}, redo to ${at}`).toEqual(states[at]);
    }
  }
  for (const kind of [
    'delete',
    'over',
    'nudge',
    'drop',
    'copy',
    'split',
    'join',
    'leave',
    'mark',
    'unmark',
  ])
    expect(met.get(kind), kind).toBeGreaterThan(50);
});

/** A topic's heading, or a heading's topic; nothing where neither can be. */
const toggled = (tree: BlockTree, id: string): BlockOp[] => {
  const { type, props } = tree.get(id)!;
  if (type === 'topic') return props.archived ? [] : [{ op: 'untopic', id }];
  return topicTakes(tree.children(PAGE_PARENT), id) ? [{ op: 'topic', id }] : [];
};

it('with a second writer on the page, undoing all of one’s own keeps every block of both', () => {
  const originals = new Set(page().map(({ id }) => id));
  let theirs = 0;
  for (let seed = 1; seed <= 400; seed++) {
    const roll = dice(seed);
    const history = new BlockHistory();
    let blocks: readonly BlockRecord[] = page();
    const whole = new BlockTree(blocks).flat().map(({ id }) => id);
    const added: string[] = [];
    /** The other person adds a block or moves one, among what was on the page from the start. */
    const other = (step: string) => {
      const tree = new BlockTree(blocks);
      const all = tree.flat().filter(({ id }) => originals.has(id));
      if (!all.length || roll(2)) return;
      const beside = all[roll(all.length)]!;
      const parent = tree.parentOf(beside.id)!;
      if (parent !== PAGE_PARENT && !originals.has(parent)) return;
      if (roll(2)) {
        const id = `theirs-${step}`;
        added.push(id);
        blocks = applyOps(blocks, [
          { op: 'insert', id, type: 'paragraph', parent, after: beside.id, text: id },
        ]);
      } else {
        const moved = all[roll(all.length)]!;
        if (moved.id === beside.id || tree.within(beside.id, moved.id)) return;
        if (parent !== PAGE_PARENT && !canHold(tree.get(parent)!.type, moved.type)) return;
        blocks = applyOps(blocks, [{ op: 'move', id: moved.id, parent, after: beside.id }]);
      }
      theirs++;
    };
    let steps = 0;
    for (let step = 0; step < 15; step++) {
      const tree = new BlockTree(blocks);
      const all = tree.flat().map(({ id }) => id);
      if (!all.length) break;
      const a = all[roll(all.length)]!;
      const chosen = selectedIds(tree, { anchor: a, focus: all[roll(all.length)]! });
      const kind = roll(6);
      const id = `${seed}-${step}`;
      const ops =
        kind === 0
          ? deleteBlocks(tree, chosen)
          : kind === 1
            ? nudgeBlocks(tree, chosen, roll(2) ? 'up' : 'down')
            : kind === 2
              ? [insertOver(tree, chosen, id, 'over'), ...deleteBlocks(tree, chosen)]
              : kind === 3
                ? joinBlock(tree, a)
                : toggled(tree, a);
      if (ops.length) {
        history.record(tree, ops);
        blocks = applyOps(blocks, ops);
        steps++;
      }
      other(id);
    }
    for (let at = 0; at < steps; at++) {
      const tree = new BlockTree(blocks);
      blocks = applyOps(blocks, history.undo(tree)!);
      other(`${seed}-undo-${at}`);
    }
    const now = new BlockTree(blocks);
    const seen = now.flat().map(({ id }) => id);
    expect(seen.toSorted(), `seed ${seed}`).toEqual([...whole, ...added].toSorted());
    for (const one of now.flat())
      if (one.type === 'topic') expect(now.parentOf(one.id), `seed ${seed}`).toBe(PAGE_PARENT);
    for (const id of whole)
      if (now.get(id)!.text !== undefined)
        expect(now.get(id)!.text, `seed ${seed}, ${id}`).toBe(
          page().find((one) => one.id === id)!.text,
        );
  }
  expect(theirs).toBeGreaterThan(1000);
});

describe('undo after another person changed what is around', () => {
  const step = (ops: BlockOp[], theirs: BlockOp[], start = page()) => {
    const history = new BlockHistory();
    history.record(new BlockTree(start), ops);
    const now = applyOps(applyOps(start, ops), theirs);
    return drawn(applyOps(now, history.undo(new BlockTree(now))!));
  };
  const tree = new BlockTree(page());
  it('puts a moved block after the nearest one that is still there', () => {
    const out = moveBlock(tree, 'two', PAGE_PARENT, 0);
    const theirs: BlockOp[] = [{ op: 'move', id: 'card', parent: PAGE_PARENT, after: 'end' }];
    expect(step(out, theirs).slice(0, 4)).toEqual([
      'root/above:above',
      'root/T:T',
      'T/one:one',
      'T/two:two',
    ]);
  });
  it.each<[string, BlockOp]>([
    ['deleted', { op: 'delete', id: 'T' }],
    ['archived', { op: 'props', id: 'T', set: { archived: { at: 1, by: 'x' } }, unset: [] }],
  ])('puts a block of a topic that was %s on the page, where the topic was', (_, theirs) => {
    for (const ops of [deleteBlocks(tree, ['two']), moveBlock(tree, 'two', PAGE_PARENT, 0)]) {
      const now = step(ops, [theirs]).filter((one) => one.startsWith('root/'));
      const at = now.indexOf('root/two:two');
      expect(now[at + 1]).toBe('root/below:below');
      expect(now[at - 1]).toBe(theirs.op === 'delete' ? 'root/above:above' : 'root/T:T');
    }
  });
});

it('undo of a move out of a topic that is a heading by now puts the block back where it was', () => {
  const tree = new BlockTree(page());
  const undone = (id: string, theirs: BlockOp[]) => {
    const history = new BlockHistory();
    const out = moveBlock(tree, id, PAGE_PARENT, 0);
    history.record(tree, out);
    const now = applyOps(after(out), theirs);
    return drawn(applyOps(now, history.undo(new BlockTree(now))!)).filter((one) =>
      one.startsWith('root/'),
    );
  };
  const before = ['root/above:above', 'root/T:T', 'root/one:one', 'root/card:', 'root/two:two'];
  for (const id of ['one', 'card', 'two'])
    expect(undone(id, [{ op: 'untopic', id: 'T' }]).slice(0, 5)).toEqual(before);
  // The one before it left as well: after the nearest one that is there.
  expect(
    undone('two', [
      { op: 'untopic', id: 'T' },
      { op: 'delete', id: 'card' },
    ]).slice(0, 4),
  ).toEqual(['root/above:above', 'root/T:T', 'root/one:one', 'root/two:two']);
});

it('marks an H2 as a topic at once: a block on the page, only its mark elsewhere, and nothing twice', () => {
  const heading = (id: string, pos: string, parent: Parent = PAGE_PARENT, props = {}) =>
    block(id, pos, parent, { type: 'heading', props: { level: 2, ...props } });
  const tree = new BlockTree([
    heading('H', 'b'),
    block('box', 'c', PAGE_PARENT, { type: 'card', text: undefined }),
    heading('inBox', 'b', 'box'),
    heading('old', 'd', PAGE_PARENT, { topic: true }),
    block('T', 'e', PAGE_PARENT, { type: 'topic' }),
    block('text', 'f'),
  ]);
  const mark = (id: string): BlockOp => ({ op: 'props', id, set: { topic: true }, unset: [] });
  expect(markTopic(tree, 'H')).toEqual([{ op: 'topic', id: 'H' }]);
  expect(markTopic(tree, 'inBox')).toEqual([mark('inBox')]);
  for (const id of ['old', 'T', 'text', 'gone']) expect(markTopic(tree, id)).toEqual([]);
  newTopics.allowed = false;
  expect(markTopic(tree, 'H')).toEqual([mark('H')]);
});

describe('a heading that becomes a topic, and back', () => {
  const heading = (id: string, pos: string) =>
    block(id, pos, PAGE_PARENT, { type: 'heading', props: { level: 2 } });
  const start = [
    heading('H', 'b'),
    block('one', 'c'),
    { ...block('gone', 'd'), deleted: true },
    block('two', 'e'),
    heading('Next', 'f'),
    block('last', 'g'),
  ];
  const back = (from: BlockRecord[], ops: BlockOp[], theirs: BlockOp[] = []) => {
    const history = new BlockHistory();
    history.record(new BlockTree(from), ops);
    const now = applyOps(applyOps(from, ops), theirs);
    return applyOps(now, history.undo(new BlockTree(now))!);
  };
  it('takes what follows it up to the next heading, and one undo gives all of it back', () => {
    const now = applyOps(start, [{ op: 'topic', id: 'H' }]);
    expect(drawn(now)).toEqual([
      'root/H:H',
      'H/one:one',
      'H/two:two',
      'root/Next:Next',
      'root/last:last',
    ]);
    expect(drawn(back(start, [{ op: 'topic', id: 'H' }]))).toEqual(drawn(start));
    expect(() => applyOps(start, [{ op: 'topic', id: 'one' }])).toThrow('cannot become a topic');
  });
  it('undo of the heading holds a heading that was in the topic, and nothing for an empty one', () => {
    const wide = applyOps(start, [{ op: 'topic', id: 'H', through: 'last' }]);
    const owned = applyOps(wide, [
      { op: 'props', id: 'H', set: { owner: 'o', code: 'T-1' }, unset: [] },
    ]);
    const again = back(owned, [{ op: 'untopic', id: 'H' }]);
    expect(drawn(again)).toEqual(drawn(owned));
    expect(new BlockTree(again).get('H')!.props).toEqual({ owner: 'o', code: 'T-1' });
    const empty = applyOps(start, [{ op: 'topic', id: 'H', through: 'H' }]);
    expect(drawn(back(empty, [{ op: 'untopic', id: 'H' }]))).toEqual(drawn(empty));
  });
  it('undo of the heading goes as far as a block it held when another person took the last away', () => {
    const topic = applyOps(start, [{ op: 'topic', id: 'H' }]);
    for (const theirs of [
      { op: 'delete', id: 'two' },
      { op: 'move', id: 'two', parent: PAGE_PARENT, after: null },
    ] satisfies BlockOp[])
      expect(
        new BlockTree(back(topic, [{ op: 'untopic', id: 'H' }], [theirs]))
          .children('H')
          .map(({ id }) => id),
      ).toEqual(['one']);
  });
});
