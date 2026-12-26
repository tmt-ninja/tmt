import { binary, decodeText, encodeBinary, text } from '@tmt/colab-client';
import { boardFrame, boardLine } from '../src/board/line.js';
import { applyOps, type BoardOp, type Item, type Items } from '../src/board/record.js';

const PART_BYTES = 32 * 1024;
interface Kept {
  items: Items;
  gone: Map<string, Item>;
  revision: number;
  last: Map<string, number>;
}

export interface BoardTrial {
  /** The Chat's board has one red picture. */
  readonly red?: boolean;
  /** The pictures that are read, or stored, wait until `release`. */
  readonly hold?: 'read' | 'add';
  /** The page keeps a board that is not there. */
  readonly missing?: boolean;
}
/** One red point, as a PNG. */
const RED =
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg';

/** Keeps the boards of one page for a browser test, as the serve does. It holds no rules: those are
 * tested against the real one. */
export function serveBoards(page: string, trial: BoardTrial = {}) {
  const boards = new Map<string, Kept>();
  const files = new Map<string, { kind: string; parts: Uint8Array[] }>();
  if (trial.red) {
    const file = '00000000-0000-4000-8000-00000000000f';
    files.set(file, { kind: 'image/png', parts: [binary(RED, PART_BYTES)] });
    const items = new Map([['red', { id: 'red', kind: 'picture', file, at: [0, 0, 200, 100] }]]);
    boards.set('chat', { items, gone: new Map(), revision: 2, last: new Map() });
  }
  let held: (() => void)[] | undefined = trial.hold && [];
  let parts: Uint8Array[] = [];
  let writer = '';
  const tell = (frame: Record<string, unknown>) => setTimeout(() => boardFrame(page, frame));
  const whole = (type: string, value: unknown) => {
    const raw = text(JSON.stringify(value));
    const count = Math.max(1, Math.ceil(raw.length / PART_BYTES));
    for (let index = 0; index < count; index++)
      tell({
        type,
        index,
        count,
        bytes: encodeBinary(raw.slice(index * PART_BYTES, (index + 1) * PART_BYTES)),
      });
  };
  const keptOf = (board: string) => {
    const kept = boards.get(board) ?? {
      items: new Map(),
      gone: new Map(),
      revision: 1,
      last: new Map(),
    };
    boards.set(board, kept);
    return kept;
  };
  boardLine(page, {
    send(type, fields) {
      const board = fields.board as string;
      if (held && type === `board-file-${trial.hold}`) {
        held.push(() => this.send(type, fields));
        return;
      }
      if (type === 'board-join' && trial.missing) {
        tell({ type: 'board-refused', board, number: '0', code: 'COLAB_STATE_MISSING' });
      } else if (type === 'board-join') {
        writer = fields.writer as string;
        const { items, revision, last } = keptOf(board);
        whole('board-joined', {
          board,
          revision,
          last: last.get(writer) ?? 0,
          known: true,
          whole: true,
          items: Object.fromEntries(items),
        });
      } else if (type === 'board-change') {
        if (fields.bytes) parts.push(binary(fields.bytes, PART_BYTES));
        if (fields.bytes && parts.length < (fields.count as number)) return;
        const { number, ops } = (fields.change ??
          JSON.parse(decodeText(Uint8Array.from(parts.flatMap((part) => [...part]))))) as {
          number: number;
          ops: BoardOp[];
        };
        parts = [];
        const kept = keptOf(board);
        const made = ops.flatMap((op): BoardOp[] => {
          const back = 'restore' in op ? kept.gone.get(op.id) : undefined;
          return back ? [{ id: op.id, put: back }] : 'restore' in op ? [] : [op];
        });
        for (const op of made) {
          const old = kept.items.get(op.id);
          if ('delete' in op && old) kept.gone.set(op.id, old);
        }
        kept.items = applyOps(kept.items, made);
        kept.last.set(writer, number);
        whole('board-changed', {
          board,
          change: { revision: ++kept.revision, writer, number, ops: made },
        });
      } else if (type === 'board-file-add') {
        const file = fields.file as string;
        const index = fields.index as number;
        if (!index) files.set(file, { kind: 'image/png', parts: [] });
        files.get(file)!.parts[index] = binary(fields.bytes, PART_BYTES);
        tell({ type: 'board-file-added', board, file, next: index + 1 });
      } else if (type === 'board-file-read') {
        const file = fields.file as string;
        const index = fields.index as number;
        const { kind, parts: all } = files.get(file)!;
        const bytes = encodeBinary(all[index]!);
        tell({ type: 'board-file-part', board, file, index, count: all.length, kind, bytes });
      }
    },
  });
  return {
    release() {
      const waited = held ?? [];
      held = undefined;
      for (const send of waited) send();
    },
  };
}
