// The bars that lie on the board (#9466): the tools at its foot, the style of what is selected, and
// what else can be added.
import type { LucideIcon } from 'lucide-react';
import {
  ArrowUpRight,
  Circle,
  Copy,
  Diamond,
  Eraser,
  Frame,
  Hand,
  Image as ImageIcon,
  Keyboard,
  LayoutGrid,
  Minus,
  MousePointer2,
  PanelsTopLeft,
  Pencil,
  Plus,
  Redo2,
  Spline,
  Square,
  StickyNote,
  Trash2,
  Type,
  Undo2,
  X,
  Zap,
} from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { COLORS, type Color, type Place } from './structure.js';

export type Tool =
  | 'selection'
  | 'rectangle'
  | 'diamond'
  | 'ellipse'
  | 'arrow'
  | 'line'
  | 'freedraw'
  | 'text'
  | 'image'
  | 'eraser'
  | 'hand'
  | 'frame'
  | 'laser';
/** In the order of their number keys: the place is the number, and the last one is 0. A phone shows
 * the ones marked so; the rest is under More. */
const TOOLS: readonly (readonly [Tool, string, LucideIcon, phone?: boolean])[] = [
  ['selection', 'Select', MousePointer2, true],
  ['rectangle', 'Box', Square],
  ['diamond', 'Diamond', Diamond],
  ['ellipse', 'Ellipse', Circle],
  ['arrow', 'Arrow', ArrowUpRight, true],
  ['line', 'Line', Minus],
  ['freedraw', 'Pen', Pencil, true],
  ['text', 'Text', Type, true],
  ['image', 'Picture', ImageIcon],
  ['eraser', 'Eraser', Eraser],
];

export function BoardTools({
  tool,
  pick,
  note,
  undo,
  more,
}: {
  tool: string;
  pick(tool: Tool): void;
  note(): void;
  undo(redo: boolean): void;
  /** Rows of the menu under +, below the tools that a phone has no room for. */
  more(close: () => void): ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const bar = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const away = (event: PointerEvent) => {
      if (!bar.current?.contains(event.target as Node)) setOpen(false);
    };
    // The board keeps the keys while the menu is open, so its Escape is heard before the board's.
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      event.preventDefault();
      event.stopPropagation();
      setOpen(false);
    };
    document.addEventListener('pointerdown', away, true);
    document.addEventListener('keydown', escape, true);
    return () => {
      document.removeEventListener('pointerdown', away, true);
      document.removeEventListener('keydown', escape, true);
    };
  }, [open]);
  const close = () => setOpen(false);
  return (
    <div ref={bar} className="board-tools board-float" role="toolbar" aria-label="Drawing tools">
      <button
        type="button"
        className="board-tool board-wide-only"
        aria-pressed={tool === 'hand'}
        aria-label="Move the board"
        aria-keyshortcuts="H"
        title="Move the board · H, or hold Space"
        onClick={() => pick('hand')}
      >
        <Hand aria-hidden="true" />
      </button>
      <i className="board-rule board-wide-only" />
      {TOOLS.map(([type, label, Icon, phone], at) => {
        const number = (at + 1) % 10;
        return (
          <button
            key={type}
            type="button"
            className={phone ? 'board-tool' : 'board-tool board-wide-only'}
            aria-pressed={tool === type}
            aria-label={label}
            aria-keyshortcuts={`${number}`}
            title={`${label} · ${number}`}
            onClick={() => pick(type)}
          >
            <Icon aria-hidden="true" />
            <span className="board-key" aria-hidden="true">
              {number}
            </span>
          </button>
        );
      })}
      <i className="board-rule board-wide-only" />
      <button
        type="button"
        className="board-tool board-wide-only"
        aria-label="Note"
        aria-keyshortcuts="N"
        title="Note · N"
        onClick={note}
      >
        <StickyNote aria-hidden="true" />
        <span className="board-key" aria-hidden="true">
          N
        </span>
      </button>
      <button
        type="button"
        className="board-tool"
        aria-label="More to add"
        title="More"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <Plus aria-hidden="true" />
      </button>
      <i className="board-rule board-wide-only" />
      <button
        type="button"
        className="board-tool"
        aria-label="Undo"
        title="Undo"
        onClick={() => undo(false)}
      >
        <Undo2 aria-hidden="true" />
      </button>
      <button
        type="button"
        className="board-tool board-wide-only"
        aria-label="Redo"
        title="Redo"
        onClick={() => undo(true)}
      >
        <Redo2 aria-hidden="true" />
      </button>
      {open && (
        <div className="board-menu board-float" role="group" aria-label="More to add">
          <div className="board-phone-only">
            {TOOLS.filter(([, , , phone]) => !phone).map(([type, label, icon]) => (
              <MenuRow
                key={type}
                icon={icon}
                label={label}
                onPress={() => {
                  close();
                  pick(type);
                }}
              />
            ))}
            <MenuRow
              icon={StickyNote}
              label="Note"
              onPress={() => {
                close();
                note();
              }}
            />
            <MenuRow icon={Redo2} label="Redo" onPress={() => undo(true)} />
            <hr />
          </div>
          <MenuRow
            icon={Frame}
            label="Frame"
            keyName="F"
            onPress={() => {
              close();
              pick('frame');
            }}
          />
          <MenuRow
            icon={Zap}
            label="Laser pointer"
            keyName="K"
            onPress={() => {
              close();
              pick('laser');
            }}
          />
          {more(close)}
        </div>
      )}
    </div>
  );
}

const COMMAND = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘' : 'Ctrl ';
const KEYS: readonly (readonly [string, string])[] = [
  ...TOOLS.map(([, label], at) => [label, `${(at + 1) % 10}`] as const),
  ['Note', 'N'],
  ['Frame', 'F'],
  ['Laser pointer', 'K'],
  ['Move the board', 'Space + drag'],
  ['Nearer, farther', `${COMMAND}+  ${COMMAND}−`],
  ['See everything', 'Shift 1'],
  ['Write in a box', 'Enter'],
  ['Duplicate', `${COMMAND}D`],
  ['Undo', `${COMMAND}Z`],
  ['Delete', 'Delete'],
  ['Let go, then close', 'Esc'],
];
/** The keys of the board. It lies on the board, so the page and the conversation stay in sight. */
export function KeyList({ close }: { close(): void }) {
  return (
    <div className="board-list board-float" role="group" aria-label="Keys of the board">
      <b>Keys</b>
      <button type="button" className="board-icon" aria-label="Close the keys" onClick={close}>
        <X aria-hidden="true" />
      </button>
      <dl>
        {KEYS.map(([label, key]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd>{key}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

export function MenuRow({
  icon: Icon = PanelsTopLeft,
  label,
  keyName,
  pressed,
  onPress,
}: {
  icon?: LucideIcon;
  label: string;
  keyName?: string;
  pressed?: boolean;
  onPress(): void;
}) {
  return (
    <button type="button" className="board-row" aria-pressed={pressed} onClick={onPress}>
      <Icon aria-hidden="true" />
      <span>{label}</span>
      {keyName && <kbd>{keyName}</kbd>}
      {pressed && <span aria-hidden="true">✓</span>}
    </button>
  );
}
export const MENU_ICONS = {
  tidy: LayoutGrid,
  copy: Copy,
  mockup: PanelsTopLeft,
  keys: Keyboard,
  hand: Spline,
};

export interface Selected {
  /** The selection on the board's surface, in its pixels. */
  readonly at: Place;
  /** Something lies under the selection, and nothing over it. */
  readonly above: boolean;
  readonly color: Color | undefined;
  readonly hand: boolean;
}
/** It stands under the selection, else over it, and never leaves the board. */
export function StyleBar({
  selected,
  room,
  paint,
  line,
  copy,
  remove,
}: {
  selected: Selected;
  room: readonly [width: number, height: number];
  paint(color: Color): void;
  line(hand: boolean): void;
  copy(): void;
  remove(): void;
}) {
  const bar = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState<readonly [number, number]>([330, 46]);
  useLayoutEffect(() => {
    const { offsetWidth: width, offsetHeight: height } = bar.current!;
    setSize([width, height]);
  }, [room]);
  const EDGE = 10;
  /** The tools at the foot of the board. */
  const FOOT = 70;
  const [x, y, width, height] = selected.at;
  const below = y + height + 16;
  const above = y - size[1] - 16;
  const lowest = room[1] - FOOT - size[1];
  const fits = above >= EDGE;
  const top =
    fits && (selected.above || below > lowest) ? above : Math.min(below, Math.max(EDGE, lowest));
  const left = Math.max(EDGE, Math.min(x + width / 2 - size[0] / 2, room[0] - size[0] - EDGE));
  return (
    <div
      ref={bar}
      className="board-style board-float"
      role="toolbar"
      aria-label="Style of the selection"
      style={{ left, top }}
    >
      {(Object.keys(COLORS) as Color[]).map((name) => (
        <button
          key={name}
          type="button"
          className="board-color"
          data-color={name}
          aria-label={name}
          title={name}
          aria-pressed={selected.color === name}
          onClick={() => paint(name)}
        />
      ))}
      <i className="board-rule" />
      {([false, true] as const).map((hand) => (
        <button
          key={`${hand}`}
          type="button"
          className="board-line"
          aria-label={hand ? 'Drawn by hand' : 'Straight lines'}
          title={hand ? 'Drawn by hand' : 'Straight lines'}
          aria-pressed={selected.hand === hand}
          onClick={() => line(hand)}
        >
          <svg width="22" height="12" aria-hidden="true">
            <path d={hand ? 'M1 7c5-5 6 4 10 0s6 2 10-2' : 'M1 6h20'} />
          </svg>
        </button>
      ))}
      <i className="board-rule" />
      <button
        type="button"
        className="board-line"
        aria-label="Duplicate"
        title="Duplicate"
        onClick={copy}
      >
        <Copy aria-hidden="true" />
      </button>
      <button
        type="button"
        className="board-line"
        aria-label="Delete"
        title="Delete"
        onClick={remove}
      >
        <Trash2 aria-hidden="true" />
      </button>
    </div>
  );
}
