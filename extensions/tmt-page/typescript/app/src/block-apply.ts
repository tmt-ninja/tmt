import { textMerge } from '@tmt/colab-client';
import {
  type BlockOp,
  type BlockRecord,
  canHold,
  isColumnId,
  PAGE_PARENT,
  type Parent,
  ROW_TYPE,
  tableColumns,
} from './block-model.js';
import { formatMarks, inlinedThrough, marksThrough } from './block-marks.js';
import { posBetween } from './block-pos.js';
import { keepsProp } from './blocks.js';

/** `entry` with `marks`, which a record leaves out when there are none (as the reader does). */
function marked({ marks: _was, ...entry }: BlockRecord, marks: BlockRecord['marks']): BlockRecord {
  return marks?.length ? { ...entry, marks } : entry;
}

/**
 * `ops` applied to `blocks` as the serve applies a batch (#6005): a new or moved block lands after
 * `after` (first with `null`), a whole-text op merges from its base with `textMerge` (marks kept
 * on the characters it keeps), a format op marks its range, a delete
 * is only a mark, and a table op edits its rows, cells or columns. The editor draws the page with this tab's batches on their way applied, so a
 * gesture shows at once. A batch the serve would refuse (an op on a block it does not hold, an
 * `after` that is not a child of the parent) throws, and the caller draws without it.
 */
export function applyOps(blocks: readonly BlockRecord[], ops: readonly BlockOp[]): BlockRecord[] {
  const map = new Map(blocks.map((entry) => [entry.id, entry]));
  const siblingsOf = (parent: string) => siblingsIn(map, parent);
  // The children that inserts in a row go between: a large paste reads and sorts the page once.
  let run: { parent: Parent; siblings: BlockRecord[] } | undefined;
  const held = (id: string) => {
    const current = map.get(id);
    if (!current) throw new Error(`${id} is not on the page`);
    return current;
  };
  for (const op of ops) {
    if (op.op !== 'insert' && op.op !== 'text') run = undefined;
    switch (op.op) {
      case 'insert': {
        if (map.has(op.id)) throw new Error(`${op.id} is already on the page`);
        if (run?.parent !== op.parent) run = { parent: op.parent, siblings: siblingsOf(op.parent) };
        const { at, pos } = placeAfter(run.siblings, op.parent, op.after);
        const entry: BlockRecord = {
          id: op.id,
          type: op.type,
          parent: op.parent,
          pos,
          props: op.props ?? {},
          ...(op.text !== undefined && { text: op.text }),
          deleted: false,
        };
        map.set(op.id, entry);
        const parent = map.get(op.parent)?.type;
        // One that its parent cannot hold is drawn at the top level instead.
        if (op.parent === PAGE_PARENT || (parent && canHold(parent, op.type)))
          run.siblings.splice(at, 0, entry);
        else run = undefined;
        break;
      }
      case 'move':
        map.set(op.id, {
          ...held(op.id),
          parent: op.parent,
          pos: placeAfter(
            siblingsOf(op.parent).filter((b) => b.id !== op.id),
            op.parent,
            op.after,
          ).pos,
        });
        break;
      case 'retype': {
        const current = held(op.id);
        map.set(op.id, {
          ...current,
          type: op.type,
          props: op.props ? { ...op.props } : retypedProps(current.props, op.type, op.level),
          // Code and a question's title are plain (#7452).
          ...((op.type === 'code' || op.type === 'question') && { marks: [] }),
        });
        break;
      }
      case 'topic': {
        const current = held(op.id);
        const takes = topicTakes(siblingsOf(PAGE_PARENT), op.id, op.through);
        if (!takes) throw new Error(`${op.id} cannot become a topic there`);
        map.set(op.id, { ...current, type: 'topic', props: topicProps(current.props) });
        for (const id of takes) map.set(id, { ...held(id), parent: op.id });
        break;
      }
      case 'untopic': {
        const current = held(op.id);
        if (current.type !== 'topic' || current.deleted || current.props.archived)
          throw new Error(`${op.id} is not an open topic`);
        const next = siblingsOf(PAGE_PARENT).find(
          (b) => b.pos > current.pos && !(b.deleted && b.type === 'topic'),
        )?.pos;
        const children = siblingsOf(op.id);
        // Right after the heading, before a deleted block of the page too, so that a topic made of
        // it again takes only these. Their places stay when they fit there.
        const fit = children.every(
          ({ pos }, at) =>
            pos > (children[at - 1]?.pos ?? current.pos) && (next === undefined || pos < next),
        );
        let last = current.pos;
        for (const child of children) {
          last = fit ? child.pos : posBetween(last, next);
          map.set(child.id, { ...child, parent: PAGE_PARENT, pos: last });
        }
        map.set(op.id, { ...current, type: 'heading', props: topicProps(current.props) });
        break;
      }
      case 'props': {
        const current = held(op.id);
        const props = { ...current.props, ...op.set };
        for (const key of op.unset) delete props[key];
        map.set(op.id, { ...current, props });
        break;
      }
      case 'text': {
        const current = held(op.id);
        const was = current.text ?? '';
        if ('format' in op) {
          map.set(op.id, marked(current, formatMarks(was, current.marks, op.format)));
          break;
        }
        if (!('set' in op)) throw new Error('Only whole-text and format edits are applied here.');
        const text = textMerge.merge(op.base, was, op.set, op.overlap).text;
        map.set(op.id, marked({ ...current, text }, marksThrough(was, text, current.marks)));
        break;
      }
      case 'delete':
      case 'restore':
        map.set(op.id, { ...held(op.id), deleted: op.op === 'delete' });
        break;
      case 'table':
        tableOp(map, held, op);
        break;
    }
  }
  return [...map.values()];
}

/** What a heading and a topic both have. */
const topicProps = ({ code, progress }: BlockRecord['props']): BlockRecord['props'] => ({
  ...(code !== undefined && { code }),
  ...(progress !== undefined && { progress }),
});

/** The blocks that heading `id` takes when it becomes a topic, or nothing when it cannot, as the
 * serve's `TopicHolds` says. `siblings` are the page's own blocks in order. */
export function topicTakes(
  siblings: readonly BlockRecord[],
  id: string,
  through?: string,
): string[] | undefined {
  const heading = ({ type, props, deleted }: BlockRecord) =>
    type === 'heading' && props.level !== 3 && !deleted;
  const at = siblings.findIndex((block) => block.id === id);
  if (at < 0 || !heading(siblings[at]!)) return undefined;
  if (through === id) return [];
  const ids: string[] = [];
  for (const block of siblings.slice(at + 1)) {
    // A deleted one goes along, so it comes back where it was; a deleted topic has no place in one.
    if (block.type === 'topic') {
      if (block.deleted) continue;
      break;
    }
    if (through === undefined && heading(block)) break;
    ids.push(block.id);
    if (block.id === through) return ids;
  }
  return through === undefined ? ids : undefined;
}

/** All that has a place under `parent`, in order. A deleted block keeps its place there, as on the
 * serve: what goes after it is drawn also when somebody deleted it meanwhile (#9376). */
const siblingsIn = (map: ReadonlyMap<string, BlockRecord>, parent: string): BlockRecord[] =>
  [...map.values()]
    .filter((block) => block.parent === parent)
    .sort((a, b) => (a.pos < b.pos ? -1 : a.pos > b.pos ? 1 : a.id < b.id ? -1 : 1));
function placeAfter(siblings: readonly BlockRecord[], parent: string, after: string | null) {
  const at = after === null ? 0 : siblings.findIndex((b) => b.id === after) + 1;
  if (after !== null && at === 0) throw new Error(`${after} is not in ${parent}`);
  const from = siblings[at - 1]?.pos;
  // Two writers can give two blocks one position: the new one goes after both, as on the serve.
  const next = siblings.slice(at).find(({ pos }) => from === undefined || pos > from);
  return { at, pos: posBetween(from, next?.pos) };
}

/** A row op on `map`: a row lands after `after` among the table's rows (last when left out), and a
 * cell merges from its base as text does. */
function tableOp(
  map: Map<string, BlockRecord>,
  held: (id: string) => BlockRecord,
  op: Extract<BlockOp, { op: 'table' }>,
) {
  const table = held(op.id);
  if (table.type !== 'table') throw new Error(`${op.id} is not a table`);
  const row = (id: string) => {
    const current = held(id);
    if (current.type !== ROW_TYPE || current.parent !== op.id)
      throw new Error(`${id} is not a row of ${op.id}`);
    return current;
  };
  const columns = tableColumns(table.props);
  const column = (id: string) => {
    if (!columns.some((c) => c.id === id)) throw new Error(`${id} is not a column of ${op.id}`);
  };
  switch (op.action) {
    case 'add-row': {
      if (map.has(op.row)) throw new Error(`${op.row} is already on the page`);
      const rows = siblingsIn(map, op.id);
      const after = op.after === undefined ? (rows.at(-1)?.id ?? null) : op.after;
      const cells = { ...op.cells };
      for (const id of Object.keys(cells)) column(id);
      map.set(op.row, {
        id: op.row,
        type: ROW_TYPE,
        parent: op.id,
        pos: placeAfter(rows, op.id, after).pos,
        props: {},
        cells,
        deleted: false,
      });
      break;
    }
    case 'remove-row':
      map.set(op.row, { ...row(op.row), deleted: true });
      break;
    case 'set-cell': {
      const current = row(op.row);
      column(op.column);
      const was = current.cells?.[op.column] ?? '';
      const merged = textMerge.merge(op.base ?? was, was, op.text, op.overlap).text;
      const { [op.column]: kept, ...others } = current.cellMarks ?? {};
      const { text, marks } = inlinedThrough(was, merged, kept, op);
      const cellMarks = marks.length ? { ...others, [op.column]: marks } : others;
      const { cellMarks: _held, ...entry } = current;
      map.set(op.row, {
        ...entry,
        cells: { ...current.cells, [op.column]: text },
        ...(Object.keys(cellMarks).length && { cellMarks }),
      });
      break;
    }
    default: {
      // A column edit rewrites the table's `columns` prop, as the serve does.
      const next = [...columns];
      const at = (id: string) => {
        const index = next.findIndex((c) => c.id === id);
        if (index < 0) throw new Error(`${id} is not a column of ${op.id}`);
        return index;
      };
      const place = (after: string | null | undefined) =>
        after === undefined ? next.length : after === null ? 0 : at(after) + 1;
      switch (op.action) {
        case 'add-column':
          if (!isColumnId(op.column.id)) throw new Error(`${op.column.id} is not a column ID`);
          if (next.some((c) => c.id === op.column.id))
            throw new Error(`${op.column.id} is already a column of ${op.id}`);
          next.splice(place(op.after), 0, op.column);
          break;
        case 'rename-column':
          next[at(op.column)] = { ...next[at(op.column)]!, name: op.name };
          break;
        case 'move-column': {
          const [moved] = next.splice(at(op.column), 1);
          next.splice(place(op.after), 0, moved!);
          break;
        }
        case 'remove-column':
          next.splice(at(op.column), 1);
          break;
      }
      map.set(op.id, { ...table, props: { ...table.props, columns: next } });
    }
  }
}

/** A retype's props when it names none (#6742): those both types have whose value the new type
 * allows, and a heading's `level`. The serve applies the same rule (`blocks::ops` retype,
 * `schema::keeps_prop`), from the props it holds then. */
export function retypedProps(
  props: Readonly<Record<string, unknown>>,
  type: string,
  level: number | undefined,
): Record<string, unknown> {
  const kept = Object.fromEntries(
    Object.entries(props).filter(([key, value]) => keepsProp(type, key, value)),
  );
  return level === undefined ? kept : { ...kept, level };
}
