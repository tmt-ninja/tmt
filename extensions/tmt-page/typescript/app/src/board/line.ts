// Where a page's connection and its whiteboards meet (#9466). A page loads only this for its boards;
// the rest comes when somebody opens one.

/** The connection that the page is on, once its serve has said that it keeps boards. */
export interface BoardLine {
  send(type: string, fields: Record<string, unknown>): void;
  /** This browser may give a board a page of its own. One over Remote edits pages and makes none. */
  readonly keeps?: boolean;
}
export interface BoardPort {
  connect(line: BoardLine): void;
  disconnect(): void;
  receive(frame: Record<string, unknown>): void;
}
/** A serve tells only those tabs of boards that offer this. */
export const BOARD_PROTOCOL = 'colab-board-v1';

const lines = new Map<string, BoardLine>();
const ports = new Map<string, BoardPort>();

/** A new connection of the page, or the end of this one. Another one can stand already. */
export function boardLine(page: string, line: BoardLine, ended = false) {
  if (!ended) {
    lines.set(page, line);
    ports.get(page)?.connect(line);
  } else if (lines.get(page) === line) {
    lines.delete(page);
    ports.get(page)?.disconnect();
  }
}
export function boardFrame(page: string, frame: Record<string, unknown>) {
  if (frame.type === 'board-picture') return drawAsked?.(frame.ask as string);
  if (frame.type !== 'board-drawn') return ports.get(page)?.receive(frame);
  for (const hear of drawn) hear(page, frame.board as string);
}

/** Draws the picture that an agent asked for. A tab has one page, so the last one draws. */
export function onAsked(draw: (ask: string) => void) {
  drawAsked = draw;
  return () => {
    if (drawAsked === draw) drawAsked = undefined;
  };
}
let drawAsked: ((ask: string) => void) | undefined;

/** Hears of each board of a page that an agent draws on, also of those that are closed. */
export function onDrawn(hear: (page: string, board: string) => void) {
  drawn.add(hear);
  return () => void drawn.delete(hear);
}
const drawn = new Set<(page: string, board: string) => void>();

/** The page's open board. There is one at a time, and the one before it ends. */
export function takeBoardLine(page: string, port: BoardPort) {
  ports.get(page)?.disconnect();
  ports.set(page, port);
  const line = lines.get(page);
  if (line) port.connect(line);
  return () => {
    if (ports.get(page) !== port) return;
    ports.delete(page);
    lines.get(page)?.send('board-leave', {});
  };
}
