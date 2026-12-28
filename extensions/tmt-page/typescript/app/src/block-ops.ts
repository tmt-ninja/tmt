import { formatMarks, markChanges, markOps, marksThrough, typedMarks } from './block-marks.js';
import { isFlag, QUESTION_RETYPE_TYPES, RETYPE_TYPES } from './blocks.js';
import {
  type BlockOp,
  type BlockRecord,
  type BlockType,
  canTake,
  isArchived,
  CONTAINER_TYPES,
  isBlockType,
  PAGE_PARENT,
  ROW_TYPE,
  type Parent,
  tableColumns,
  TEXT_TYPES,
} from './block-model.js';
import type { DropTarget } from './block-drop.js';
import type { BlockTree } from './block-tree.js';
import { isTopic } from './topics.js';
import type { PastedBlock } from './block-paste.js';

/**
 * What each editor gesture sends (#6005, spec 編輯 / 瀏覽器裡的動作): the same block ops an agent's
 * `tmt page block batch` takes, made from the tree the page shows now, with the ops that undo
 * them. A gesture that would change nothing makes no ops.
 */

/** The sibling a block placed at `index` among `parent`'s drawn children comes after (`null` is
 * first), leaving out `moving`. */
function afterAt(tree: BlockTree, parent: Parent, index: number, moving?: string): string | null {
  const siblings = tree.children(parent).filter((block) => block.id !== moving);
  const at = Math.max(0, Math.min(index, siblings.length));
  return siblings[at - 1]?.id ?? null;
}

/** Whether this release makes topics. The first one only reads them, and its serve refuses a new one,
 * so a copied topic is a heading and its blocks (#9479). */
export const newTopics = { allowed: true };

/** Why `holder` does not take a block. */
function refusedIn(holder: BlockRecord | undefined): Error {
  if (!holder || !CONTAINER_TYPES.has(holder.type))
    return new Error('That block cannot hold blocks.');
  if (isArchived(holder)) return new Error('That topic is archived.');
  return new Error(
    holder.type === 'topic' ? 'A topic cannot hold a topic.' : 'A card cannot hold a card.',
  );
}

/** A new block right after `after` (or first in `parent` when `after` is absent): the insert menu,
 * Enter at the end of a block, the handle's +. A card never goes inside a card. */
export function insertBlock(
  tree: BlockTree,
  input: {
    id: string;
    type: BlockType;
    parent?: Parent;
    after?: string;
    props?: Record<string, unknown>;
    text?: string;
  },
): BlockOp {
  const parent = input.after ? tree.parentOf(input.after) : (input.parent ?? PAGE_PARENT);
  if (parent === undefined) throw new Error('That block is not on the page.');
  if (parent !== PAGE_PARENT) {
    const holder = tree.get(parent);
    if (!holder || !canTake(holder, input.type)) throw refusedIn(holder);
  }
  return {
    op: 'insert',
    id: input.id,
    type: input.type,
    parent,
    after: input.after ?? null,
    ...(input.props && { props: input.props }),
    ...(input.text !== undefined && { text: input.text }),
  };
}

/** A drop: the block goes to `index` among `parent`'s children (as the drop line shows, counted
 * with the block still in its place). No ops for a drop where it already is, and a block never
 * goes inside itself. */
export function moveBlock(tree: BlockTree, id: string, parent: Parent, index: number): BlockOp[] {
  if (!tree.visible(id)) throw new Error('That block is not on the page.');
  if (parent !== PAGE_PARENT) {
    const holder = tree.get(parent);
    if (!holder || !tree.visible(parent) || !CONTAINER_TYPES.has(holder.type))
      throw refusedIn(undefined);
    if (tree.within(parent, id)) throw new Error('A block cannot go inside itself.');
    if (!canTake(holder, tree.get(id)!.type)) throw refusedIn(holder);
  }
  const from = tree.parentOf(id);
  const current = tree.indexOf(id);
  // Counted with the block in place: a drop just after itself is where it is.
  const target = from === parent && index > current ? index - 1 : index;
  if (from === parent && target === current) return [];
  return [{ op: 'move', id, parent, after: afterAt(tree, parent, target, id) }];
}

/** A line that leads to `topic`, put where the topic itself cannot go: into another one (#9479). */
export function topicLink(
  topic: BlockRecord,
  parent: Parent,
  after: string | null,
  newId: string,
): BlockOp[] {
  const text = (topic.text ?? '').replace(/\s+/g, ' ').trim() || 'Topic';
  return [
    { op: 'insert', id: newId, type: 'paragraph', parent, after, text },
    {
      op: 'text',
      id: newId,
      format: { from: 0, to: [...text].length, mark: 'block', value: topic.id },
    },
  ];
}

/** A drop from the handle, where `dropTarget` put it: the block goes there, or a link to it. */
export function dropBlock(
  tree: BlockTree,
  id: string,
  target: DropTarget,
  newId: () => string,
): BlockOp[] {
  return target.link
    ? topicLink(tree.get(id)!, target.parent, afterAt(tree, target.parent, target.index), newId())
    : moveBlock(tree, id, target.parent, target.index);
}

/** ⌥⇧↑ / ⌥⇧↓ move the selection, and the menu moves its one block. The IDs are in reading
 * order. The run moves among the children of the nearest parent that holds both of its ends, so a
 * selected part of a card or a topic travels with all of it. */
export function nudgeBlocks(
  tree: BlockTree,
  ids: readonly string[],
  direction: 'up' | 'down',
): BlockOp[] {
  const first = ids[0];
  const last = ids.at(-1);
  if (first === undefined || last === undefined) return [];
  const [from, to] = [placesOf(tree, first), placesOf(tree, last)];
  const parent = from.find(({ parent }) => to.some((place) => place.parent === parent))!.parent;
  const at = (places: typeof from) => places.find((place) => place.parent === parent)!.index;
  const [start, end] = [at(from), at(to)];
  const siblings = tree.children(parent);
  const up = direction === 'up';
  const neighbor = siblings[up ? start - 1 : end + 1];
  let destination = parent;
  let after: string | null;
  if (neighbor) {
    after = up ? (siblings[start - 2]?.id ?? null) : neighbor.id;
  } else {
    // At a container's edge the run leaves together. At the page's edge there is no gesture.
    if (parent === PAGE_PARENT) return [];
    destination = tree.parentOf(parent)!;
    after = up ? (tree.children(destination)[tree.indexOf(parent) - 1]?.id ?? null) : parent;
  }
  // Insert last to first at the same gap. Undo runs in the opposite order, so each
  // original predecessor is back in place before its successor follows it.
  return siblings
    .slice(start, end + 1)
    .reverse()
    .map(({ id }) => ({ op: 'move', id, parent: destination, after }));
}

/** Where a drawn block is, and where each container around it is, from the inside out. */
function placesOf(tree: BlockTree, id: string): { parent: Parent; index: number }[] {
  const places: { parent: Parent; index: number }[] = [];
  for (let at: string = id; at !== PAGE_PARENT;) {
    const parent = tree.parentOf(at);
    if (parent === undefined) throw new Error('That block is not on the page.');
    places.push({ parent, index: tree.indexOf(at) });
    at = parent;
  }
  return places;
}

/** A block's props for its copy: a question's copy is a new question, asked from its first round
 * (#7452), and a topic's copy gets an address and an agent of its own. A heading that was a topic
 * still has its code, which only the serve gives. */
function copiedProps({ type, props }: BlockRecord): Record<string, unknown> {
  const { round: _round, rounds: _rounds, ...kept } = props;
  if (type !== 'topic' && type !== 'heading') return kept;
  const { code: _code, owner: _owner, topic: _topic, ...own } = kept;
  return own;
}

/** ⌘D: a copy of the block right after it; the copy of a card or a topic holds copies of its
 * blocks, and a table's copy holds copies of its rows (new row IDs, the same columns). A topic's copy
 * is a topic of its own. */
export function duplicateBlock(tree: BlockTree, id: string, newId: () => string): BlockOp[] {
  const block = tree.get(id);
  if (!block || !tree.visible(id) || !isBlockType(block.type) || isArchived(block)) return [];
  if (block.type === 'topic' && !newTopics.allowed) return [];
  return copyOf(tree, block, tree.parentOf(id)!, id, newId);
}
function copyOf(
  tree: BlockTree,
  block: BlockRecord,
  parent: Parent,
  after: string | null,
  newId: () => string,
): BlockOp[] {
  if (!isBlockType(block.type)) return [];
  const copy = newId();
  const { inserted, titled } = copiedText(copy, block);
  const ops: BlockOp[] = [
    {
      op: 'insert',
      id: copy,
      type: block.type,
      parent,
      after,
      props: copiedProps(block),
      ...inserted,
    },
    ...titled,
    ...markOps(copy, block.marks, 0, [...(block.text ?? '')].length, 0),
    ...rowCopies(tree, block.id, copy, newId),
  ];
  let last: string | null = null;
  for (const child of tree.children(block.id)) {
    const made = copyOf(tree, child, copy, last, newId);
    ops.push(...made);
    last = made[0]?.id ?? last;
  }
  return ops;
}

/** The text of a copy. The serve takes no new titled question without a description, and one from
 * before descriptions has none: its copy gets the title as an edit, as a person would type it. */
function copiedText(
  id: string,
  { type, text, props }: Pick<BlockRecord, 'type' | 'text' | 'props'>,
): { inserted: { text?: string }; titled: BlockOp[] } {
  if (text === undefined) return { inserted: {}, titled: [] };
  if (type !== 'question' || !text.trim() || described(props.description))
    return { inserted: { text }, titled: [] };
  return { inserted: {}, titled: [{ op: 'text', id, set: text, base: '', overlap: 'both' }] };
}

/** Whether a question has a description. */
const described = (value: unknown) => typeof value === 'string' && value.trim() !== '';

/** A table's rows added to its copy `copy`, in order (each lands last). */
const rowCopies = (tree: BlockTree, table: string, copy: string, newId: () => string): BlockOp[] =>
  tree.rows(table).map(({ cells }) => ({
    op: 'table',
    id: copy,
    action: 'add-row',
    row: newId(),
    ...(cells && { cells: { ...cells } }),
  }));

/** A new empty row after `after`: last when absent, first when `null`. */
export const addRow = (table: string, row: string, after?: string | null): BlockOp => ({
  op: 'table',
  id: table,
  action: 'add-row',
  row,
  ...(after !== undefined && { after }),
});

/** Marks an H2 as a topic: a block that holds what follows it, or its mark alone where a topic holds
 * nothing (a serve from before that, or a heading in a card). */
export function markTopic(tree: BlockTree, id: string): BlockOp[] {
  const block = tree.get(id);
  if (!block || !tree.visible(id) || block.type !== 'heading' || isTopic(block)) return [];
  return newTopics.allowed && tree.parentOf(id) === PAGE_PARENT
    ? [{ op: 'topic', id }]
    : [{ op: 'props', id, set: { topic: true }, unset: [] }];
}

/** What a selection takes. A card goes with all that is in it. A topic goes only when all its blocks
 * are selected; else the selected blocks go, with its title's words (`titles`), and the topic stays
 * with the rest (#9479). */
export function takenBy(
  tree: BlockTree,
  ids: readonly string[],
): { readonly blocks: string[]; readonly titles: string[] } {
  const chosen = new Set(ids.filter((id) => tree.visible(id)));
  const titles = [...chosen].filter(
    (id) =>
      tree.get(id)!.type === 'topic' && tree.children(id).some((child) => !chosen.has(child.id)),
  );
  const whole = [...chosen].filter((id) => !titles.includes(id));
  const blocks = whole
    .filter((id) => !whole.some((other) => other !== id && tree.within(id, other)))
    .sort((a, b) => order(tree, a) - order(tree, b));
  return { blocks, titles };
}
/** A block with all that is in it, as `takenBy` needs a whole topic. */
export const allOf = (tree: BlockTree, id: string): string[] => [
  id,
  ...tree.flat(id).map((block) => block.id),
];

/** Delete: each selected block once; a block under another selected block goes with it. */
export function deleteBlocks(tree: BlockTree, ids: readonly string[]): BlockOp[] {
  const { blocks, titles } = takenBy(tree, ids);
  return [
    ...titles.flatMap((id): BlockOp[] => {
      const base = tree.get(id)!.text ?? '';
      return base ? [{ op: 'text', id, set: '', base, overlap: 'both' }] : [];
    }),
    ...blocks.map((id): BlockOp => ({ op: 'delete', id })),
  ];
}

/** Text typed over selected blocks: a paragraph in their place. When they begin with the title of a
 * topic that stays, it is the topic's first block. */
export function insertOver(
  tree: BlockTree,
  ids: readonly string[],
  id: string,
  text: string,
): BlockOp {
  const first = ids[0]!;
  const place = takenBy(tree, ids).titles.includes(first) ? { parent: first } : { after: first };
  return insertBlock(tree, { id, type: 'paragraph', text, ...place });
}
const order = (tree: BlockTree, id: string) => tree.flat().findIndex((block) => block.id === id);

/** What the focused block holds: the person's text and the page text it started from. Without it
 * the block's page text is used. */
export interface Typed {
  text: string;
  base: string;
}

/** Enter inside a text block at scalar offset `at`: the text before the caret stays, the rest starts
 * a new block of the same type right after it (a list item makes a list item). The rest of a topic's
 * title is the first paragraph in the topic. The kept text goes
 * as a whole-text op from `typed`'s base, so typing not sent yet lands in the same batch. */
export function splitBlock(
  tree: BlockTree,
  id: string,
  at: number,
  newId: string,
  typed?: Typed,
): BlockOp[] {
  const block = tree.get(id);
  if (
    !block ||
    !tree.visible(id) ||
    !isBlockType(block.type) ||
    !TEXT_TYPES.has(block.type) ||
    block.text === undefined
  )
    throw new Error('Only a text block splits.');
  const { text, base } = typed ?? { text: block.text, base: block.text };
  const scalars = [...text];
  const head = scalars.slice(0, at).join('');
  // The marks as the person sees them: the page's, carried through the typing not sent yet.
  const marks = marksThrough(block.text, text, block.marks);
  const baseMarks = marksThrough(block.text, base, block.marks);
  return [
    ...(head === base
      ? []
      : [
          { op: 'text' as const, id, set: head, base, overlap: 'both' as const },
          ...typedMarks(id, base, head, baseMarks),
        ]),
    insertBlock(tree, {
      id: newId,
      ...(block.type === 'topic'
        ? { type: 'paragraph', parent: id }
        : { type: block.type, after: id }),
      text: scalars.slice(at).join(''),
    }),
    ...markOps(newId, marks, at, scalars.length, -at),
  ];
}

/** The ops of a paste that makes blocks (#6742), as one gesture, and the block and caret the editor
 * goes to after it. The first pasted block's text joins the text before `range` in `id`; the rest
 * follow as new blocks (`ids`, one each) in the same parent, the last one taking the text after
 * `range`. An empty paragraph turns into the first pasted block in place, so the paste leaves no
 * deleted block behind. Marks are set explicitly over each block's final text, so pasted text never takes a neighbour's marks. */
export function pasteBlocks(
  tree: BlockTree,
  id: string,
  range: { from: number; to: number },
  typed: Typed | undefined,
  blocks: readonly PastedBlock[],
  ids: readonly string[],
): { ops: BlockOp[]; focus: string; text: string; caret: number } {
  const block = tree.get(id);
  const place = tree.parentOf(id);
  if (!block || place === undefined || !TEXT_TYPES.has(block.type) || block.text === undefined)
    throw new Error('Only a text block takes a paste.');
  // Below a topic's title is in the topic.
  const parent = block.type === 'topic' ? id : place;
  const { text, base } = typed ?? { text: block.text, base: block.text };
  const scalars = [...text];
  const marks = marksThrough(block.text, text, block.marks);
  const head = scalars.slice(0, range.from).join('');
  const tail = scalars.slice(range.to).join('');
  const length = (value: string) => [...value].length;
  const made = blocks.slice(1);
  if (ids.length !== made.length) throw new Error('One new ID per pasted block.');
  const formats = (target: string, pasted: PastedBlock, by: number): BlockOp[] =>
    pasted.marks.map((mark) => ({
      op: 'text',
      id: target,
      format: {
        from: mark.from + by,
        to: mark.to + by,
        mark: mark.mark,
        value: mark.value ?? true,
      },
    }));
  const ops: BlockOp[] = [];
  let after: string | null = block.type === 'topic' ? null : id;
  const first = blocks[0]!;
  const set = head + first.text;
  if (set !== base) ops.push({ op: 'text', id, set, base, overlap: 'both' });
  if (block.type === 'paragraph' && !head && !tail && first.type !== 'paragraph')
    ops.push({ op: 'retype', id, type: first.type, ...(first.props && { props: first.props }) });
  ops.push(...markOps(id, marks, 0, range.from, 0), ...formats(id, first, length(head)));
  made.forEach((pasted, at) => {
    const last = at === made.length - 1;
    const own = ids[at]!;
    ops.push({
      op: 'insert',
      id: own,
      type: pasted.type,
      parent,
      after,
      ...(pasted.props && { props: pasted.props }),
      text: last ? pasted.text + tail : pasted.text,
    });
    ops.push(...formats(own, pasted, 0));
    if (last)
      ops.push(...markOps(own, marks, range.to, scalars.length, length(pasted.text) - range.to));
    after = own;
  });
  const focus = after ?? id;
  const lastText = made.length ? made[made.length - 1]!.text : blocks[0]!.text;
  return {
    ops,
    focus,
    text: made.length ? lastText + tail : head + lastText + tail,
    caret: made.length ? length(lastText) : length(head) + length(lastText),
  };
}

/** What a block may turn into (#6742), as the block actions menu offers it. */
export type TurnInto =
  | 'paragraph'
  | 'heading-2'
  | 'heading-3'
  | 'list'
  | 'todo'
  | 'quote'
  | 'callout'
  | 'code'
  | 'question';

/** Turn `id` into another text type in place: one `retype` op, or none when it already is that.
 * Props both types have (a list's and a to-do's indent) stay; a heading takes its level. */
export function retypeBlock(tree: BlockTree, id: string, into: TurnInto): BlockOp[] {
  const block = tree.get(id);
  const from: readonly string[] = RETYPE_TYPES;
  if (!block || !tree.visible(id) || !from.includes(block.type) || into === 'question')
    throw new Error('Only a text block turns into another.');
  const type = (into.startsWith('heading') ? 'heading' : into) as BlockType;
  const level = into === 'heading-3' ? 3 : into === 'heading-2' ? 2 : undefined;
  if (block.type === type && (level === undefined || block.props.level === level)) return [];
  // A topic is an H2 (#7243): turning one into an H3 clears its mark in the same step.
  if (block.type === type)
    return [
      {
        op: 'props',
        id,
        set: { level },
        unset: level === 3 && block.props.topic !== undefined ? ['topic'] : [],
      },
    ];
  // No props: the serve keeps those both types have as it holds them, so a change another writer
  // made to one meanwhile stays (#6742).
  return [{ op: 'retype', id, type, ...(level !== undefined && { level }) }];
}

/** The text block Backspace at the start of `id` joins into: the one right before it among its
 * siblings, when that one holds text. A diagram's source is never joined with prose, either way. The
 * first paragraph in a topic joins the topic's title; what comes after a topic joins nothing. */
export function joinTarget(tree: BlockTree, id: string): BlockRecord | undefined {
  const parent = tree.parentOf(id);
  const type = tree.get(id)?.type;
  // A topic's title holds the topic: joined away, all of it would go.
  if (parent === undefined || type === 'diagram' || type === 'topic') return undefined;
  const index = tree.indexOf(id);
  const holder = parent === PAGE_PARENT ? undefined : tree.get(parent);
  if (index === 0 && holder?.type === 'topic')
    return type === 'paragraph' && !isArchived(holder) ? holder : undefined;
  const previous = tree.children(parent)[index - 1];
  return previous &&
    previous.type !== 'diagram' &&
    previous.type !== 'topic' &&
    TEXT_TYPES.has(previous.type) &&
    previous.text !== undefined
    ? previous
    : undefined;
}

/** Backspace at the start of a text block: its text (`text`, else its page text) joins the end of
 * the text block before it, and it is deleted. No ops when nothing text-like comes before it. */
export function joinBlock(tree: BlockTree, id: string, text?: string): BlockOp[] {
  const block = tree.get(id);
  const previous = joinTarget(tree, id);
  const moved = text ?? block?.text;
  if (!block || !previous || moved === undefined) return [];
  const marks = marksThrough(block.text ?? '', moved, block.marks);
  return [
    ...(moved
      ? [
          {
            op: 'text' as const,
            id: previous.id,
            set: previous.text + moved,
            base: previous.text!,
            overlap: 'both' as const,
          },
          ...markOps(previous.id, marks, 0, [...moved].length, [...previous.text!].length),
        ]
      : []),
    { op: 'delete', id },
  ];
}

/** Enter on the empty last line of a topic: the line goes on below the topic as `newId`, which
 * nothing else reaches when the topic is the last one on the page. No ops anywhere else. */
export function leaveTopic(tree: BlockTree, id: string, text: string, newId: string): BlockOp[] {
  const topic = tree.get(tree.parentOf(id) ?? '');
  if (
    topic?.type !== 'topic' ||
    text ||
    tree.get(id)!.type !== 'paragraph' ||
    tree.children(topic.id).at(-1)!.id !== id
  )
    return [];
  return [
    insertBlock(tree, { id: newId, type: 'paragraph', after: topic.id, text: '' }),
    { op: 'delete', id },
  ];
}

/** Where Backspace at the start of the first block after a topic puts the caret: the topic's last
 * text, which nothing joins. The topic itself when it is archived. */
export function topicBefore(tree: BlockTree, id: string): BlockRecord | undefined {
  const parent = tree.parentOf(id);
  const topic = parent === undefined ? undefined : tree.children(parent)[tree.indexOf(id) - 1];
  if (topic?.type !== 'topic') return undefined;
  return tree.flat(topic.id).findLast(({ type }) => TEXT_TYPES.has(type)) ?? topic;
}

/** The `format` ops that give `was` its marks back once its text is back. A character that kept its
 * marks through `ops` gets none, so a mark someone else changes on it meanwhile stays (#9050). */
function marksBack(was: BlockRecord, ops: readonly BlockOp[]): BlockOp[] {
  const text = was.text ?? '';
  // A retype can take marks off by itself.
  if (ops.some((op) => op.op === 'retype' && op.id === was.id))
    return markOps(was.id, was.marks, 0, [...text].length, 0);
  const texts = [text];
  let marks = was.marks ?? [];
  for (const op of ops) {
    if (op.op !== 'text' || op.id !== was.id) continue;
    if ('set' in op) {
      marks = marksThrough(texts.at(-1)!, op.set, marks);
      texts.push(op.set);
    } else if ('format' in op) marks = formatMarks(texts.at(-1)!, marks, op.format);
  }
  for (let at = texts.length - 1; at > 0; at--)
    marks = marksThrough(texts[at]!, texts[at - 1]!, marks);
  return markChanges(was.id, text, marks, was.marks);
}

/** All that has a place under `parent`, deleted ones too, in order. */
const placesIn = (tree: BlockTree, parent: string): string[] =>
  [...tree.records()]
    .filter((block) => block.parent === parent)
    .sort((a, b) => (a.pos < b.pos ? -1 : a.pos > b.pos ? 1 : a.id < b.id ? -1 : 1))
    .map(({ id }) => id);

/** What stands right before `id`, deleted blocks too: they keep their places, and one that comes back
 * later is again on the side of `id` where it was. */
function placeBefore(tree: BlockTree, parent: Parent, id: string): string | null {
  if (tree.get(id)!.parent !== parent) return afterAt(tree, parent, tree.indexOf(id), id);
  const places = placesIn(tree, parent);
  return places[places.indexOf(id) - 1] ?? null;
}

/** `ops` of a step made again. An undo leaves what the step inserted as deleted blocks, so they are
 * restored, and stand where they were made also when other blocks moved past them meanwhile. */
export function madeAgain(tree: BlockTree, ops: readonly BlockOp[]): BlockOp[] {
  return ops.flatMap((op): BlockOp[] => {
    const was = op.op === 'insert' ? tree.get(op.id) : undefined;
    if (op.op !== 'insert' || !was?.deleted) return [op];
    const restore: BlockOp = { op: 'restore', id: op.id };
    const { id, parent, after } = op;
    const known = after === null || tree.get(after)?.parent === parent;
    // A topic that was made meanwhile may have taken it along.
    const there = was.parent === parent;
    if (there && (!known || placeBefore(tree, parent, id) === after)) return [restore];
    const place = known ? after : (placesIn(tree, parent).at(-1) ?? null);
    return [restore, { op: 'move', id, parent, after: place }];
  });
}

/** All that has a place under each parent that `ops` move blocks to, in order. */
export function placesFor(tree: BlockTree, ops: readonly BlockOp[]): ReadonlyMap<string, string[]> {
  const parents = new Set(
    ops.flatMap((op) => {
      if (op.op === 'move') return [op.parent];
      if (op.op === 'untopic') return [op.id];
      return op.op === 'delete' && tree.get(op.id)?.type === 'topic' ? [PAGE_PARENT] : [];
    }),
  );
  return new Map([...parents].map((parent) => [parent, placesIn(tree, parent)]));
}

/** `ops` of an earlier step with a place for each block on the page as it is now. Where others took
 * the block before it away, it goes after the nearest one that is still there (`places`, from when
 * the step was made). Where what held it is gone or archived, it stands on the page there. */
export function placedNow(
  tree: BlockTree,
  ops: readonly BlockOp[],
  places: ReadonlyMap<string, readonly string[]>,
): BlockOp[] {
  if (!ops.some(({ op }) => ['move', 'restore', 'topic', 'untopic'].includes(op))) return [...ops];
  const parents = new Map<string, string>();
  const parentOf = (id: string) => parents.get(id) ?? tree.get(id)?.parent;
  const back = new Set(ops.flatMap((op) => (op.op === 'restore' ? [op.id] : [])));
  const open = (id: string): boolean => {
    if (id === PAGE_PARENT) return true;
    const block = tree.get(id);
    return !!block && (!block.deleted || back.has(id)) && !isArchived(block) && open(parentOf(id)!);
  };
  /** The outermost block around `id`, which has a place on the page also when it is deleted. */
  const outer = (id: string): string =>
    parentOf(id) === PAGE_PARENT ? id : outer(parentOf(id) ?? PAGE_PARENT);
  const move = (id: string, parent: string, after: string | null): BlockOp => {
    parents.set(id, parent);
    return { op: 'move', id, parent, after };
  };
  const placed = ops.flatMap((op): BlockOp[] => {
    if (op.op === 'restore') {
      const { id } = op;
      const parent = parentOf(id);
      // A table's row stays in its table.
      if (!parent || tree.get(id)!.type === ROW_TYPE || !tree.get(parent) || open(parent))
        return [op];
      return [op, move(id, PAGE_PARENT, outer(parent))];
    }
    // A heading that others moved into a topic, or a topic they took away or archived, stays as it is.
    const was = tree.get(op.id);
    const heading = was?.type === 'heading' && !was.deleted && was.parent === PAGE_PARENT;
    if (op.op === 'topic' && !heading) return [];
    if (op.op === 'untopic' && (was?.type !== 'topic' || was.deleted || isArchived(was))) return [];
    if (op.op === 'props' && !heading && ops.some((one) => one.op === 'topic' && one.id === op.id))
      return [];
    if (op.op === 'topic' && op.through !== undefined && op.through !== op.id) {
      // Up to the last one that still follows the heading, before any other topic.
      const page = placesIn(tree, PAGE_PARENT).map((id) => tree.get(id)!);
      const rest = page.slice(page.findIndex((block) => block.id === op.id) + 1);
      const end = rest.findIndex((block) => block.type === 'topic' && !block.deleted);
      const held = new Set(places.get(op.id));
      const last = (end < 0 ? rest : rest.slice(0, end)).findLast(({ id }) => held.has(id));
      return [{ ...op, through: last?.id ?? op.id }];
    }
    if (op.op !== 'move' || !tree.get(op.id)) return [op];
    const { id, parent, after } = op;
    if (tree.get(parent) && !open(parent)) return [move(id, PAGE_PARENT, outer(parent))];
    // A topic that is a heading by now holds nothing: what was in it follows it, where it stands.
    const flat = tree.get(parent)?.type === 'heading';
    const holder = flat ? parentOf(parent)! : parent;
    if (after !== null && parentOf(after) === holder) return [move(id, holder, after)];
    const order = places.get(parent) ?? [];
    const near = order
      .slice(0, after === null ? 0 : Math.max(0, order.indexOf(after)))
      .findLast((one) => one !== id && parentOf(one) === holder);
    return [move(id, holder, near ?? (flat ? parent : null))];
  });
  // Blocks that went into a topic and out again meanwhile may stand on the other side of one that
  // comes back, so the topics take their places again, in the order they had.
  const order = places.get(PAGE_PARENT) ?? [];
  const topics = order.filter((id) => back.has(id) && tree.get(id)?.type === 'topic');
  let now = topics.length ? placesIn(tree, PAGE_PARENT) : [];
  for (const id of topics) {
    const known = now.filter((one) => order.includes(one));
    const near = order.slice(0, order.indexOf(id)).findLast((one) => now.includes(one)) ?? null;
    if (near === (known[known.indexOf(id) - 1] ?? null)) continue;
    placed.push(move(id, PAGE_PARENT, near));
    now = now.filter((one) => one !== id);
    now.splice(near === null ? 0 : now.indexOf(near) + 1, 0, id);
  }
  return placed;
}

/** The ops that undo `ops`, made from the tree before they were applied, in reverse order. */
export function inverseOps(before: BlockTree, ops: readonly BlockOp[]): BlockOp[] {
  return ops
    .map((op): BlockOp | BlockOp[] => {
      switch (op.op) {
        case 'insert':
          return { op: 'delete', id: op.id };
        case 'delete':
          return { op: 'restore', id: op.id };
        case 'restore':
          return { op: 'delete', id: op.id };
        case 'text':
          if ('set' in op) {
            // The text comes back with the marks it had, which the replaced characters lost.
            const was = before.get(op.id);
            return [
              { op: 'text', id: op.id, set: op.base, base: op.set, overlap: 'both' },
              ...(was?.text === op.base ? marksBack(was, ops) : []),
            ];
          }
          if ('format' in op) {
            // Marks that go with text the same batch inserts or replaces leave with that text.
            if (
              ops.some(
                (other) =>
                  other.id === op.id &&
                  (other.op === 'insert' || (other.op === 'text' && 'set' in other)),
              )
            )
              return [];
            // The mark cleared on the range, then set back where it was.
            const { from, to, mark } = op.format;
            const valued = !isFlag(mark);
            return [
              { op: 'text', id: op.id, format: { from, to, mark, value: valued ? null : false } },
              ...(before.get(op.id)?.marks ?? [])
                .filter((run) => run.mark === mark && run.from < to && run.to > from)
                .map((run): BlockOp => ({
                  op: 'text',
                  id: op.id,
                  format: {
                    from: Math.max(run.from, from),
                    to: Math.min(run.to, to),
                    mark,
                    value: run.value ?? true,
                  },
                })),
            ];
          }
          // The editor sends whole text and marks, never these; they come from agents.
          throw new Error('Only whole-text and format edits are undone here.');
        case 'table':
          switch (op.action) {
            case 'add-row':
              // A row of a table the same batch inserts leaves with that table.
              return ops.some((other) => other.op === 'insert' && other.id === op.id)
                ? []
                : { op: 'table', id: op.id, action: 'remove-row', row: op.row };
            case 'remove-row':
              return { op: 'restore', id: op.row };
            case 'set-cell':
              return {
                op: 'table',
                id: op.id,
                action: 'set-cell',
                row: op.row,
                column: op.column,
                text: op.base ?? before.get(op.row)?.cells?.[op.column] ?? '',
                base: op.text,
                overlap: 'both',
              };
            default: {
              // A column goes back where it was: after the column that was before it, or first.
              const was = tableColumns(before.get(op.id)?.props ?? {});
              const index = was.findIndex(
                (c) => c.id === (op.action === 'add-column' ? op.column.id : op.column),
              );
              const after = index > 0 ? was[index - 1]!.id : null;
              switch (op.action) {
                case 'add-column':
                  return { op: 'table', id: op.id, action: 'remove-column', column: op.column.id };
                case 'rename-column':
                  return {
                    op: 'table',
                    id: op.id,
                    action: 'rename-column',
                    column: op.column,
                    name: was[index]?.name ?? '',
                  };
                case 'move-column':
                  return {
                    op: 'table',
                    id: op.id,
                    action: 'move-column',
                    column: op.column,
                    after,
                  };
                case 'remove-column':
                  if (index < 0) throw new Error(`${op.column} is not a column of ${op.id}`);
                  return {
                    op: 'table',
                    id: op.id,
                    action: 'add-column',
                    column: was[index]!,
                    after,
                  };
              }
            }
          }
        case 'move': {
          // Back where it was drawn: after the sibling that was before it, or first.
          // One that the same batch brings back goes to its place among the deleted ones.
          const back = ops.some((other) => other.op === 'restore' && other.id === op.id);
          const parent = back ? before.get(op.id)?.parent : before.parentOf(op.id);
          if (parent === undefined) throw new Error('That block is not on the page.');
          return { op: 'move', id: op.id, parent, after: placeBefore(before, parent, op.id) };
        }
        case 'retype': {
          // One step back: the type and props it had, and the marks code took off.
          const block = before.get(op.id);
          if (!block) throw new Error('That block is not on the page.');
          return [
            { op: 'retype', id: op.id, type: block.type as BlockType, props: { ...block.props } },
            ...(op.type === 'code' || op.type === 'question'
              ? markOps(op.id, block.marks, 0, [...(block.text ?? '')].length, 0)
              : []),
          ];
        }
        case 'topic':
          return { op: 'untopic', id: op.id };
        case 'untopic': {
          // Through its last block, also a deleted one, since a heading may be in it; then who it was
          // given to.
          const { owner } = before.get(op.id)!.props;
          return [
            { op: 'topic', id: op.id, through: placesIn(before, op.id).at(-1) ?? op.id },
            ...(owner !== undefined
              ? [{ op: 'props' as const, id: op.id, set: { owner }, unset: [] }]
              : []),
          ];
        }
        case 'props': {
          const block = before.get(op.id);
          if (!block) throw new Error('That block is not on the page.');
          const touched = [...Object.keys(op.set), ...op.unset];
          const set: Record<string, unknown> = {};
          const unset: string[] = [];
          for (const key of new Set(touched))
            if (Object.hasOwn(block.props, key)) set[key] = block.props[key];
            else unset.push(key);
          return { op: 'props', id: op.id, set, unset };
        }
      }
    })
    .reverse()
    .flat();
}

/** The deepest indent a list item or to-do takes (the validator's `indent` bound). */
export const MAX_INDENT = 2;

/** A list item's or to-do's indent, as drawn: an integer from 0 to `MAX_INDENT`. */
export function indentOf(block: BlockRecord): 0 | 1 | 2 {
  const indent = block.props.indent;
  return indent === 1 || indent === 2 ? indent : 0;
}

/** The numbers of the numbered items among `siblings`, by ID. Items of one indent count on across
 * deeper ones between them; another block, a shallower item or another kind of item starts anew. */
export function listNumbers(siblings: readonly BlockRecord[]): Map<string, number> {
  const numbers = new Map<string, number>();
  /** How far each indent has counted. */
  let counted: number[] = [];
  for (const block of siblings) {
    if (block.type !== 'list' && block.type !== 'todo') {
      counted = [];
      continue;
    }
    const indent = indentOf(block);
    counted.length = Math.min(counted.length, indent + 1);
    const numbered = block.type === 'list' && block.props.style === 'number';
    counted[indent] = numbered ? (counted[indent] ?? 0) + 1 : 0;
    if (numbered) numbers.set(block.id, counted[indent]);
  }
  return numbers;
}

/** Tab (`by` 1) or Shift+Tab (`by` -1) on a list item or to-do: its indent moves one step, within
 * 0 and `MAX_INDENT`. No op when it is already at that edge, or the block takes no indent. */
export function indentBlock(tree: BlockTree, id: string, by: 1 | -1): BlockOp[] {
  const block = tree.get(id);
  if (!block || (block.type !== 'list' && block.type !== 'todo')) return [];
  const now = indentOf(block);
  const next = Math.max(0, Math.min(MAX_INDENT, now + by));
  if (next === now) return [];
  return [
    next === 0
      ? { op: 'props', id, set: {}, unset: ['indent'] }
      : { op: 'props', id, set: { indent: next }, unset: [] },
  ];
}

/** A question's kinds, as the validator takes them. */
export const QUESTION_KINDS = ['single', 'multiple', 'short'] as const;
export type QuestionKind = (typeof QUESTION_KINDS)[number];
/** The validator's bounds on a question's choices: how many, and UTF-8 bytes in each. */
export const QUESTION_CHOICES = 20;
export const QUESTION_CHOICE_BYTES = 256;
/** The validator's bounds on a question's title, in code points, and on its description, in UTF-8
 * bytes (#7436). A longer title made before the bound may stay and be shortened. */
export const QUESTION_TITLE_POINTS = 200;
export const QUESTION_DESCRIPTION_BYTES = 2000;

/** A new question's props (#6194): a single choice, with "Other" always on, as the spec has every
 * choice question. Its title is the block's text. */
export const newQuestionProps = (): Record<string, unknown> => ({
  kind: 'single',
  choices: [],
  other: true,
});

/** Turn into question…'s question as its editor leaves it on Done (#7452). */
export interface QuestionDraft {
  readonly title: string;
  readonly description: string;
  readonly kind: QuestionKind;
  readonly choices: readonly string[];
}

/** A text block turned into a question in place (#7452): its title when the editor changed it,
 * then one retype with the question's complete props, as one gesture, so one undo takes both back.
 * The ID stays, so threads and mentions keep pointing at it. Nothing for what the validator refuses
 * (a blank or long title, a blank or long description) or a block that is not a text block. */
export function turnIntoQuestion(tree: BlockTree, id: string, draft: QuestionDraft): BlockOp[] {
  const block = tree.get(id);
  const from: readonly string[] = QUESTION_RETYPE_TYPES;
  if (!block || !tree.visible(id) || !from.includes(block.type)) return [];
  const title = draft.title.replace(/\s*\n\s*/g, ' ').trim();
  const description = questionDescription(draft.description);
  if (
    !title ||
    Array.from(title).length > QUESTION_TITLE_POINTS ||
    !description ||
    new TextEncoder().encode(description).length > QUESTION_DESCRIPTION_BYTES
  )
    return [];
  const choices = draft.choices.map(questionChoice).filter(Boolean).slice(0, QUESTION_CHOICES);
  const props =
    draft.kind === 'short'
      ? { kind: draft.kind, description }
      : { kind: draft.kind, choices, other: true, description };
  const base = block.text ?? '';
  return [
    ...(title === base ? [] : [{ op: 'text', id, set: title, base, overlap: 'both' } as const]),
    { op: 'retype', id, type: 'question', props },
  ];
}

/** What the question editor changes: its title, its description, its kind or its choices. */
export type QuestionEdit =
  | { readonly title: string }
  | { readonly description: string }
  | { readonly kind: QuestionKind }
  | { readonly choices: readonly string[] };

/** One choice as the validator keeps it: trimmed, without control characters, at most
 * `QUESTION_CHOICE_BYTES` UTF-8 bytes, cut on a character. */
export function questionChoice(value: string): string {
  // eslint-disable-next-line no-control-regex
  let choice = value.replace(/[\u0000-\u001f\u007f-\u009f]/g, ' ').trim();
  const encoder = new TextEncoder();
  while (encoder.encode(choice).length > QUESTION_CHOICE_BYTES)
    choice = Array.from(choice).slice(0, -1).join('').trimEnd();
  return choice;
}

/** A description as the validator keeps it: plain text with its line breaks, trimmed. */
export function questionDescription(value: string): string {
  // eslint-disable-next-line no-control-regex
  return value.replace(/[\u0000-\u0009\u000b-\u001f\u007f-\u009f]/g, ' ').trim();
}

/** What the batch validator refuses for a question (#7436). */
export type QuestionRefusal = 'undescribed' | 'description-kept' | 'title-long';

/** Why the serve would refuse `ops` for a question (#7436), or nothing: a titled question made
 * without a description, a description removed or blanked
 * (the undo of a first description), or a title made longer past its limit. The page then says so
 * in a person's words and sends nothing, so nothing is drawn and taken back. */
export function questionRefusal(
  tree: BlockTree,
  ops: readonly BlockOp[],
): QuestionRefusal | undefined {
  const points = (value: string) => Array.from(value).length;
  for (const op of ops) {
    if (op.op === 'insert') {
      if (op.type !== 'question') continue;
      const title = op.text ?? '';
      if (points(title) > QUESTION_TITLE_POINTS) return 'title-long';
      if (title.trim() && !described(op.props?.description)) return 'undescribed';
      continue;
    }
    if (op.op !== 'props' && op.op !== 'text') continue;
    const block = tree.get(op.id);
    if (block?.type !== 'question' || block.deleted) continue;
    if (op.op === 'props') {
      const blanked = 'description' in op.set && !described(op.set.description);
      const removed = op.unset.includes('description') && described(block.props.description);
      if (blanked || removed) return 'description-kept';
    } else if ('set' in op) {
      const after = points(op.set);
      if (after > QUESTION_TITLE_POINTS && after > points(block.text ?? '')) return 'title-long';
    }
  }
  return undefined;
}

/** The ops one question edit sends. Empty choices are left out and at most `QUESTION_CHOICES` are
 * kept; a choice kind keeps "Other" on. No op when nothing changes, and none for what the validator
 * refuses: a title grown past its bound, a blank description or one past its bound (the editor
 * says so and keeps the text). */
export function editQuestion(block: BlockRecord, edit: QuestionEdit): BlockOp[] {
  if (block.type !== 'question') return [];
  const id = block.id;
  if ('title' in edit) {
    const base = block.text ?? '';
    // A title is one line of plain text.
    const title = edit.title.replace(/\s*\n\s*/g, ' ');
    const points = Array.from(title).length;
    if (points > QUESTION_TITLE_POINTS && points > Array.from(base).length) return [];
    return title === base ? [] : [{ op: 'text', id, set: title, base, overlap: 'both' }];
  }
  if ('description' in edit) {
    const description = questionDescription(edit.description);
    if (
      !description ||
      description === block.props.description ||
      new TextEncoder().encode(description).length > QUESTION_DESCRIPTION_BYTES
    )
      return [];
    return [{ op: 'props', id, set: { description }, unset: [] }];
  }
  if ('kind' in edit) {
    const other = edit.kind !== 'short' && block.props.other !== true;
    if (block.props.kind === edit.kind && !other) return [];
    return [
      { op: 'props', id, set: { kind: edit.kind, ...(other && { other: true }) }, unset: [] },
    ];
  }
  const choices = edit.choices.map(questionChoice).filter(Boolean).slice(0, QUESTION_CHOICES);
  const now = Array.isArray(block.props.choices) ? block.props.choices : [];
  if (choices.length === now.length && choices.every((choice, at) => choice === now[at])) return [];
  return [{ op: 'props', id, set: { choices }, unset: [] }];
}
