import { binary, decodeText, encodeBinary, text } from '@tmt/colab-client';
import { boardFrame, boardLine } from '../src/board/line.js';
import {
  applyOps,
  type AppliedBoardChange,
  type BoardOp,
  type Item,
  type Items,
} from '../src/board/record.js';

const PART_BYTES = 32 * 1024;
interface Kept {
  items: Items;
  gone: Map<string, Item>;
  revision: number;
  last: Map<string, number>;
  drawn: AppliedBoardChange[];
}

export interface BoardTrial {
  /** The Chat's board has one red picture. */
  readonly red?: boolean;
  /** The pictures that are read, or stored, wait until `release`. */
  readonly hold?: 'read' | 'add';
  /** The page keeps a board that is not there. */
  readonly missing?: boolean;
  /** The comment with this board was deleted. */
  readonly gone?: string;
  /** Is told of what the tab sends. */
  heard?(type: string): void;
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
    boards.set('chat', { items, gone: new Map(), revision: 2, last: new Map(), drawn: [] });
  }
  let held: (() => void)[] | undefined = trial.hold && [];
  let holds = `board-file-${trial.hold}`;
  let parts: Uint8Array[] = [];
  let writer = '';
  let refusal: string | undefined;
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
    const kept: Kept = boards.get(board) ?? {
      items: new Map(),
      gone: new Map(),
      revision: 1,
      last: new Map(),
      drawn: [],
    };
    boards.set(board, kept);
    return kept;
  };
  const pages = new Map<string, { page: string; workNumber: string }>();
  boardLine(page, {
    keeps: true,
    send(type, fields) {
      const board = fields.board as string;
      trial.heard?.(type);
      if (held && type === holds) {
        held.push(() => this.send(type, fields));
        return;
      }
      if (type === 'board-join' && trial.missing) {
        tell({ type: 'board-refused', board, number: '0', code: 'COLAB_STATE_MISSING' });
      } else if (type === 'board-join' && trial.gone === board) {
        const message = 'This comment is not there any more.';
        tell({ type: 'board-refused', board, number: '0', code: 'COLAB_THREAD_GONE', message });
      } else if (type === 'board-join') {
        writer = fields.writer as string;
        const { items, gone, revision, last, drawn } = keptOf(board);
        whole('board-joined', {
          board,
          revision,
          last: last.get(writer) ?? 0,
          known: true,
          whole: true,
          items: Object.fromEntries(items),
          kept: pages.get(board),
          drawn,
          gone: Object.fromEntries(gone),
        });
      } else if (type === 'board-keep') {
        if (!keptOf(board).items.size)
          return void tell({
            type: 'board-keep-refused',
            board,
            code: 'COLAB_INVALID',
            message: 'Draw something first.',
          });
        const made = pages.get(board) ?? {
          page: `00000000-0000-4000-8000-0000000000${(0xaa + pages.size).toString(16)}`,
          workNumber: `TMT-${321 + pages.size}`,
        };
        pages.set(board, made);
        tell({ type: 'board-kept', board, kept: made });
      } else if (type === 'board-change') {
        if (fields.bytes) parts.push(binary(fields.bytes, PART_BYTES));
        if (fields.bytes && parts.length < (fields.count as number)) return;
        const { number, ops } = (fields.change ??
          JSON.parse(decodeText(Uint8Array.from(parts.flatMap((part) => [...part]))))) as {
          number: number;
          ops: BoardOp[];
        };
        parts = [];
        if (refusal) {
          tell({ type: 'board-refused', board, number: `${number}`, code: refusal });
          refusal = undefined;
          return;
        }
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
  /** The next change is not taken. */
  const refuse = (code: string) => {
    refusal = code;
  };
  /** What an agent's command does: new things in one change, with what takes them back. */
  const draw = (board: string, agent: string, items: readonly Item[]) => {
    const kept = keptOf(board);
    const change = {
      revision: ++kept.revision,
      writer: 'agent',
      number: kept.revision,
      agent,
      ops: items.map((item) => ({ id: item.id, put: { ...item, by: agent } })),
      undo: items.map(({ id }) => ({ id, delete: true as const })),
    };
    kept.items = applyOps(kept.items, change.ops);
    kept.drawn.push(change);
    whole('board-changed', { board, change });
    tell({ type: 'board-drawn', board, agent });
  };
  return {
    draw,
    refuse,
    /** What the tab sends of this type waits until `release`. */
    hold(type: string) {
      [held, holds] = [[], type];
    },
    release() {
      const waited = held ?? [];
      held = undefined;
      for (const send of waited) send();
    },
  };
}
