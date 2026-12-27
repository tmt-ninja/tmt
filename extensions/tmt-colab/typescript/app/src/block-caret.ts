import { isArchived, PAGE_PARENT, TEXT_TYPES } from './block-model.js';
import type { BlockTree } from './block-tree.js';

/**
 * Where the caret goes when an arrow key leaves a line or a block (#9057). The drawn page answers:
 * which line the caret is on, which place of a text is nearest to an x, and what lies above and
 * below. Nothing here moves the caret or holds state; `useBlockEditing` does both.
 */

/** A node's text as it is drawn: a line break element is one line feed. */
export const drawnText = (node: Node): string =>
  node.nodeType === Node.TEXT_NODE
    ? (node as Text).data
    : node.nodeName === 'BR'
      ? '\n'
      : [...node.childNodes].map(drawnText).join('');

/** The innermost element in `host` that draws exactly `text`; a marker or a checkbox, whose name
 * may repeat the text, sits beside it. */
export function textElement(host: Element, text: string): Element | undefined {
  const same = (at: Element) => drawnText(at) === text && at.getClientRects().length > 0;
  let found: Element | undefined = [host, ...host.querySelectorAll('*')].find(same);
  for (let at = found; at; at = [...at.children].find(same)) found = at;
  return found;
}

export type Direction = 'up' | 'down' | 'left' | 'right';

const RTL = /[\u0590-\u08ff\ufb1d-\ufdff\ufe70-\ufeff]/u;
const LETTER = /\p{L}/u;

/** Where ← or → leaves a text at scalar `at`: `left` for the block before it, `right` for the one
 * after, or nothing inside the text. Hebrew and Arabic start at the right, so there → goes back. */
export function wayOut(
  text: string,
  at: number,
  key: 'left' | 'right',
): 'left' | 'right' | undefined {
  const letters = [...text];
  if (!letters.length) return key;
  const rtl = (all: string[]) => RTL.test(all.find((one) => LETTER.test(one)) ?? '');
  if (at === 0 && key === (rtl(letters) ? 'right' : 'left')) return 'left';
  if (at === letters.length && key === (rtl(letters.reverse()) ? 'left' : 'right')) return 'right';
  return undefined;
}

interface Line {
  top: number;
  bottom: number;
}
/** One drawn character: its text node (or line break element) and place in it. */
interface Spot {
  node: Node;
  /** Where the node's text starts in the whole text, in UTF-16 units. */
  start: number;
  size: number;
}

function spots(root: Node): Spot[] {
  const out: Spot[] = [];
  let start = 0;
  const visit = (node: Node) => {
    const size =
      node.nodeType === Node.TEXT_NODE ? (node as Text).length : node.nodeName === 'BR' ? 1 : 0;
    if (size) {
      out.push({ node, start, size });
      start += size;
    } else for (const child of node.childNodes) visit(child);
  };
  visit(root);
  return out;
}

function charBox(all: readonly Spot[], at: number): DOMRect | undefined {
  const spot = all.find((one) => at < one.start + one.size);
  if (!spot) return undefined;
  if (spot.node instanceof Element) return spot.node.getBoundingClientRect();
  const range = document.createRange();
  range.setStart(spot.node, at - spot.start);
  range.setEnd(spot.node, at - spot.start + 1);
  // A character at a soft wrap can have a box on both lines; the one with ink is its own.
  const boxes = [...range.getClientRects()];
  return boxes.find((box) => box.width > 0) ?? boxes.at(-1);
}

const middle = (box: Line) => (box.top + box.bottom) / 2;

/** The drawn lines of a text, top to bottom. An empty text is one line: its own box. */
function lines(root: Element): Line[] {
  const range = document.createRange();
  const out: Line[] = [];
  // Only the characters' boxes: a range over the element also gives the box of the whole paragraph.
  const boxes = spots(root)
    .flatMap(({ node }) => {
      if (node instanceof Element) return [node.getBoundingClientRect()];
      range.selectNodeContents(node);
      return [...range.getClientRects()];
    })
    .filter((box) => box.height > 0);
  boxes.sort((a, b) => a.top - b.top);
  for (const box of boxes) {
    const last = out.at(-1);
    // Inline code and marks differ in height on one line; their middles stay inside it.
    if (last && middle(box) < last.bottom) last.bottom = Math.max(last.bottom, box.bottom);
    else out.push({ top: box.top, bottom: box.bottom });
  }
  return out.length ? out : [root.getBoundingClientRect()];
}

const isText = (root: Element) => drawnText(root) !== '';

/** The scalar offset on `line` nearest to `x`. Found from the characters' own boxes, so it also
 * works for text outside the window or under a bar. */
function nearest(root: Element, line: Line, x: number): number {
  const all = spots(root);
  const text = drawnText(root);
  // How many characters lie before the place: those on lines above, and on this line left of `x`.
  let low = 0;
  let high = text.length;
  while (low < high) {
    const at = (low + high) >> 1;
    const box = charBox(all, at);
    const before =
      !!box &&
      (middle(box) < line.top ||
        (middle(box) <= line.bottom && text[at] !== '\n' && (box.left + box.right) / 2 <= x));
    if (before) low = at + 1;
    else high = at;
  }
  // Past the end of a wrapped line the offset is also the next line's start, where the browser
  // would draw it: stay before the last character of this line.
  const next = low < text.length ? charBox(all, low) : undefined;
  const last = low > 0 ? charBox(all, low - 1) : undefined;
  if (
    next &&
    last &&
    middle(next) > line.bottom &&
    middle(last) >= line.top &&
    text[low - 1] !== '\n'
  )
    low--;
  return Array.from(text.slice(0, low)).length;
}

/** The caret as drawn (the moving end of a selection): its x and its line. */
function caretBox(root: Element): (Line & { x: number }) | undefined {
  const selection = root.ownerDocument.getSelection();
  const node = selection?.focusNode;
  if (!selection || !node || !root.contains(node)) return undefined;
  const range = root.ownerDocument.createRange();
  range.setStart(node, selection.focusOffset);
  const box = [...range.getClientRects()].at(-1);
  if (box) return { x: box.left, top: box.top, bottom: box.bottom };
  // No box beside a line break or in an empty text.
  if (node.nodeType === Node.TEXT_NODE) {
    // An empty line of a text with line feeds: the feed at the caret stands on it.
    const all = spots(root);
    const spot = all.find((one) => one.node === node);
    const feed = spot && charBox(all, spot.start + selection.focusOffset);
    return feed && { x: feed.left, top: feed.top, bottom: feed.bottom };
  }
  const beside = node instanceof Element ? node.childNodes[selection.focusOffset] : undefined;
  const at = beside instanceof Element ? beside : isText(root) ? undefined : root;
  const edge = at?.getBoundingClientRect() ?? undefined;
  return edge && { x: edge.left, top: edge.top, bottom: edge.bottom };
}

/** The caret's x now, to walk along. */
export const caretX = (root: Element): number | undefined => caretBox(root)?.x;

/** The place one drawn line up or down at `x`, or nothing at the text's edge. */
export function lineStep(root: Element, direction: 'up' | 'down', x: number): number | undefined {
  const caret = caretBox(root);
  if (!caret || !isText(root)) return undefined;
  const all = lines(root);
  const beyond =
    direction === 'up'
      ? all.filter((line) => middle(line) < caret.top).at(-1)
      : all.find((line) => middle(line) > caret.bottom);
  return beyond && nearest(root, beyond, x);
}

/** The place where the caret enters a text, on the line it then stands on, scrolled into sight:
 * from above the first line at `x`, from below the last; `right` its start and `left` its end. */
export function entry(root: Element, direction: Direction, x: number): number {
  const all = lines(root);
  const line = direction === 'down' || direction === 'right' ? all[0]! : all.at(-1)!;
  reveal(root, line);
  if (!isText(root) || direction === 'right') return 0;
  if (direction === 'left') return [...drawnText(root)].length;
  // The page may have scrolled: the line is where it is now.
  const now = lines(root);
  return nearest(root, direction === 'down' ? now[0]! : now.at(-1)!, x);
}

/** UTF-16 `from..to` of the text drawn in `root` as a DOM range. */
export function textRange(root: Element, from: number, to: number): Range | undefined {
  const all = spots(root);
  const place = (at: number): [Node, number] | undefined => {
    const spot = all.find((one) => at <= one.start + one.size);
    if (!(spot?.node instanceof Element)) return spot && [spot.node, at - spot.start];
    const parent = spot.node.parentNode!;
    return [parent, [...parent.childNodes].indexOf(spot.node) + at - spot.start];
  };
  const start = place(from);
  const end = place(to);
  if (!start || !end) return undefined;
  const range = root.ownerDocument.createRange();
  range.setStart(...start);
  range.setEnd(...end);
  return range;
}

/** Put the caret at scalar `at` of the text drawn in `root`. */
export function placeCaret(root: Element, at: number): void {
  const offset = [...drawnText(root)].slice(0, at).join('').length;
  const place = textRange(root, offset, offset);
  if (place) root.ownerDocument.getSelection()?.collapse(place.startContainer, place.startOffset);
}

/** Scroll so that the caret stands clear of the page's bars, by the room its block asks for. */
export function revealCaret(root: Element): void {
  const caret = caretBox(root);
  if (caret) reveal(root, caret);
}
function reveal(root: Element, caret: Line): void {
  const block = root.closest('[data-block-id]');
  if (!block) return;
  const style = getComputedStyle(block);
  const top = parseFloat(style.scrollMarginTop) || 0;
  const bottom = innerHeight - (parseFloat(style.scrollMarginBottom) || 0);
  const delta = caret.top < top ? caret.top - top : Math.max(0, caret.bottom - bottom);
  if (delta) window.scrollBy({ top: delta, behavior: 'instant' });
}

/** What the caret meets on its way down the page. */
export type Stop =
  | { kind: 'text'; id: string; element: Element }
  | { kind: 'cell'; id: string; row: string; column: string; element: Element }
  /** A block without a text of its own (a picture, a mockup, a line, a question). */
  | { kind: 'block'; id: string; element: Element };

const drawn = (element: Element) => element.getClientRects().length > 0;

/** The blocks a key can reach, in reading order: a closed card's content is not drawn. A person can
 * open and close a card without a page write, so the document answers, not the tree. */
export function drawnBlocks(root: Element, tree: BlockTree): HTMLElement[] {
  return [
    ...root.querySelectorAll<HTMLElement>(
      '[data-block-id]:not(details[data-slot="card-block"]:not([open]) *)',
    ),
  ].filter((block) => tree.visible(block.dataset.blockId!));
}

/** The block that stands for `id` on the screen: its card while that is closed (#9057). */
export function drawnAs(tree: BlockTree, id: string): string {
  const parent = tree.get(id)?.parent;
  if (parent === undefined || parent === PAGE_PARENT) return id;
  const card = document.querySelector(`[data-block-id="${CSS.escape(parent)}"]`);
  return card?.querySelector('details[data-slot="card-block"]:not([open])') ? parent : id;
}

/** Every stop of the caret. A card is none itself: the caret goes to the text inside it. */
export function stops(root: Element, tree: BlockTree): Stop[] {
  return drawnBlocks(root, tree).flatMap((element): Stop[] => {
    const id = element.dataset.blockId!;
    const block = tree.get(id);
    if (!block || block.type === 'card' || element.dataset.deletedDraft) return [];
    if (block.type === 'table') {
      const cells = [...element.querySelectorAll<HTMLElement>('[data-cell-row]')].filter(
        (cell) => cell.closest('[data-block-id]') === element && drawn(cell.closest('td, th')!),
      );
      if (cells.length)
        return cells.map((cell) => ({
          kind: 'cell',
          id,
          row: cell.dataset.cellRow!,
          column: cell.dataset.cellColumn!,
          element: cell,
        }));
    }
    return [
      {
        // An archived topic is a line that is read only (#9479).
        kind:
          TEXT_TYPES.has(block.type) && block.text !== undefined && !isArchived(block)
            ? 'text'
            : 'block',
        id,
        element,
      },
    ];
  });
}

/** The stop after `from` in `direction`. Up and down in a table keep the column. */
export function nextStop(
  all: readonly Stop[],
  from: Pick<Stop, 'id'> & { row?: string; column?: string },
  key: Direction,
  x: number,
): Stop | undefined {
  const at = all.findIndex(
    (stop) =>
      stop.id === from.id &&
      (stop.kind !== 'cell' || (stop.row === from.row && stop.column === from.column)),
  );
  if (at < 0) return undefined;
  const forward = key === 'down' || key === 'right';
  const rest = forward ? all.slice(at + 1) : all.slice(0, at).reverse();
  if (key === 'left' || key === 'right') return rest[0];
  const next = rest.find(
    (stop) => stop.kind !== 'cell' || stop.id !== from.id || stop.row !== from.row,
  );
  if (next?.kind !== 'cell') return next;
  const row = all.filter(
    (stop) => stop.kind === 'cell' && stop.id === next.id && stop.row === next.row,
  );
  if (next.id === from.id)
    return row.find((stop) => stop.kind === 'cell' && stop.column === from.column) ?? next;
  // Into a table: the column under the caret, else the nearest one.
  const away = (stop: Stop) => {
    const box = stop.element.closest('td, th')!.getBoundingClientRect();
    return Math.max(box.left - x, x - box.right, 0);
  };
  return row.reduce((best, stop) => (away(stop) < away(best) ? stop : best));
}
