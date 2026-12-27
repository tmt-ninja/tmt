/**
 * The frame geometry the page lays its own chrome around (#7064). The frame owns these numbers:
 * `page-frame.css` sets the marker lane and the reading column, and the frame runtime draws a framed
 * page's 24px markers 4px after the column. `test/frame-geometry.test.ts` keeps these equal to them.
 */
import type { QuoteSelector } from './thread-records.js';

export const FRAME_MARKER_GAP = 4;
export const FRAME_MARKER_TARGET = 24;
export const FRAME_MARKER_LANE = FRAME_MARKER_GAP + FRAME_MARKER_TARGET;
export const FRAME_AUTHOR_COLUMN = 1280;
/** What a framed page's marker takes after its column: its 4px offset and its 24px button. */
export const FRAME_MARKER_FOOTPRINT = FRAME_MARKER_LANE;

export interface StructuredAnnotation {
  id: string;
  ordinal: number;
  open: boolean;
  quote?: QuoteSelector;
}

/** Locate a quote in the drawn block text, never in a checkbox, tool label, or another block. */
export function structuredQuoteLine(
  block: HTMLElement,
  text: string,
  quote: QuoteSelector,
): number | undefined {
  const walker = block.ownerDocument.createTreeWalker(
    block,
    NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT,
    {
      acceptNode(node) {
        return (node instanceof Text || node.nodeName === 'BR') &&
          node.parentElement?.closest('[data-block-id]') === block &&
          !node.parentElement.closest('button, [aria-hidden="true"], [data-slot="block-handle"]')
          ? NodeFilter.FILTER_ACCEPT
          : NodeFilter.FILTER_SKIP;
      },
    },
  );
  // Whitespace was folded when the quote was saved. Keep DOM endpoints while folding it here.
  let rendered = '';
  const positions: ({ node: Text; offset: number } | undefined)[] = [];
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (!(node instanceof Text)) {
      if (rendered && !rendered.endsWith(' ')) {
        rendered += ' ';
        positions.push(undefined);
      }
      continue;
    }
    for (let offset = 0; offset < node.length; offset++) {
      const char = node.data[offset]!;
      if (/\s/u.test(char)) {
        if (!rendered || rendered.endsWith(' ')) continue;
        rendered += ' ';
      } else rendered += char;
      positions.push({ node, offset });
    }
  }
  const folded = (value: string) => value.replace(/\s+/gu, ' ');
  const body = folded(text).trim();
  const base = rendered.indexOf(body);
  if (!body || base < 0 || rendered.indexOf(body, base + 1) >= 0) return;
  const exact = folded(quote.exact).trim();
  if (!exact) return;
  const prefix = folded(quote.prefix);
  const suffix = folded(quote.suffix);
  const matches: number[] = [];
  const contextual: number[] = [];
  for (let at = body.indexOf(exact); at >= 0; at = body.indexOf(exact, at + 1)) {
    matches.push(at);
    if (
      at >= prefix.length &&
      body.startsWith(prefix, at - prefix.length) &&
      body.startsWith(suffix, at + exact.length)
    )
      contextual.push(at);
  }
  const match = contextual.length === 1 ? contextual : matches;
  if (match.length !== 1) return;
  const first = positions[base + match[0]!];
  const last = positions[base + match[0]! + exact.length - 1];
  if (!first || !last) return;
  const range = block.ownerDocument.createRange();
  range.setStart(first.node, first.offset);
  range.setEnd(last.node, last.offset + 1);
  return [...range.getClientRects()].find((rect) => rect.width > 0 && rect.height > 0)?.top;
}

/** What changed on the page since its comment controls were placed. */
export interface CommentPlacesChange {
  /** The blocks whose own drawing changed. */
  blocks: ReadonlySet<string>;
  /** The blocks whose action made room for a marker, from the placing before. */
  moved: ReadonlySet<string>;
}

/** Position cosmetic controls in the reserved lane. Measure first, then write offsets. An offset is
 * written on the control that reads it: on the block it would be inherited, and every element of
 * every block would be styled again whenever the page's width changes (#9128).
 *
 * Every offset is from the control's own block, so a block that only moves with the text above it
 * keeps its own. After a `change` at the same width, only the changed blocks, those with comments
 * and the ones beside a marker are measured: a key does not measure the whole page (#9184).
 * Returns the blocks whose action makes room for a marker. */
export function placeStructuredComments(
  documentBox: HTMLElement,
  annotations: ReadonlyMap<string, readonly StructuredAnnotation[]> | undefined,
  textOf: (id: string) => string | undefined,
  change?: CommentPlacesChange,
): ReadonlySet<string> {
  const all = documentBox.querySelectorAll<HTMLElement>('[data-block-id]');
  const boxes = new Map<number, DOMRect>();
  const boxOf = (at: number) => {
    const box = boxes.get(at) ?? all[at]!.getBoundingClientRect();
    boxes.set(at, box);
    return box;
  };
  const markers: { node: HTMLElement; row: number; top: number }[] = [];
  const rows = new Set<number>();
  all.forEach((row, at) => {
    const id = row.dataset.blockId!;
    const noted = annotations?.get(id);
    if (change && !noted && !change.blocks.has(id) && !change.moved.has(id)) return;
    rows.add(at);
    const buttons = row.querySelectorAll<HTMLElement>(
      ':scope > .structured-annotation-markers > [data-structured-marker]',
    );
    const text = buttons.length ? textOf(id) : undefined;
    for (const node of buttons) {
      const quote = noted?.find((item) => item.id === node.dataset.structuredMarker)?.quote;
      const top = text && quote ? structuredQuoteLine(row, text, quote) : undefined;
      markers.push({ node, row: at, top: Math.max(boxOf(at).top, top ?? -Infinity) });
    }
  });
  let next = -Infinity;
  for (const marker of markers.sort((a, b) => a.top - b.top)) {
    marker.top = Math.max(marker.top, next);
    next = marker.top + FRAME_MARKER_TARGET;
    // The blocks beside it, up and down the page: their actions may have to make room.
    for (let at = marker.row - 1; at >= 0; at--) {
      if (boxOf(at).top <= marker.top - FRAME_MARKER_TARGET) break;
      rows.add(at);
    }
    for (let at = marker.row + 1; at < all.length && boxOf(at).top < next; at++) rows.add(at);
  }
  const controls = [...rows].flatMap((at) => {
    const row = all[at]!;
    const lane = row.querySelector<HTMLElement>(':scope > .structured-annotation-markers');
    const action = row.querySelector<HTMLElement>(':scope > .structured-comment-action');
    return lane || action ? [{ at, id: row.dataset.blockId!, lane, action }] : [];
  });
  // Reading a box lays out the whole page: blocks without a control need none (#9243).
  if (!controls.length) return new Set();
  const viewport = documentBox.getBoundingClientRect();
  const rtl = getComputedStyle(documentBox).direction === 'rtl';
  const placed = controls.map(({ at, ...control }) => {
    const box = boxOf(at);
    return {
      ...control,
      top: box.top,
      inline: rtl
        ? box.right - viewport.left - FRAME_MARKER_TARGET
        : viewport.right - FRAME_MARKER_TARGET - box.left,
      bridge: Math.max(
        0,
        rtl
          ? box.left - viewport.left - FRAME_MARKER_TARGET
          : viewport.right - FRAME_MARKER_TARGET - box.right,
      ),
    };
  });
  for (const { node, row, top } of markers)
    node.style.setProperty('--colab-comment-top', `${top - boxOf(row).top}px`);
  const moved = new Set<string>();
  let firstMarker = 0;
  for (const { id, lane, action, top, inline, bridge } of placed.sort((a, b) => a.top - b.top)) {
    lane?.style.setProperty('--colab-comment-inline', `${inline}px`);
    if (!action) continue;
    action.style.setProperty('--colab-comment-inline', `${inline}px`);
    while (firstMarker < markers.length && markers[firstMarker]!.top + FRAME_MARKER_TARGET <= top)
      firstMarker++;
    let place = top;
    for (let i = firstMarker; i < markers.length; i++) {
      const marker = markers[i]!;
      if (marker.top >= place + FRAME_MARKER_TARGET) break;
      place = Math.max(place, marker.top + FRAME_MARKER_TARGET);
    }
    if (place > top) moved.add(id);
    action.style.setProperty('--colab-comment-top', `${place - top}px`);
    action.style.setProperty('--colab-comment-bridge', `${bridge}px`);
  }
  return moved;
}

export const OUTLINE_STRIP_WIDTH = 40;
export const OUTLINE_PINNED_COLUMN = 240;
export const OUTLINE_GAP = 40;
export const OUTLINE_SHELL_START_LANE = 80;
export const OUTLINE_EMBEDDED_START_INSET = 24;
export const OUTLINE_LAYOUT_END_PAD = 12;
export const OUTLINE_MIN_CONTENT = 640;

/** Right-edge clearance reserved for the comment marker lane plus its outer pad. */
export const OUTLINE_LAYOUT_END = FRAME_MARKER_LANE + OUTLINE_LAYOUT_END_PAD;

const OUTLINE_SCREEN_INSET = 16;
const OUTLINE_MIN_READING_WIDTH = 560;
const FRAME_READING_GUTTER = 16;

/** A screen-edge HTML strip leaves the fixed rail compensation and both author gutters intact. */
export function htmlOutlineStripFits(availableWidth: number, railWidth: number): boolean {
  return (
    availableWidth >=
    OUTLINE_MIN_READING_WIDTH + railWidth + 2 * (FRAME_MARKER_LANE + FRAME_READING_GUTTER)
  );
}

export type PinnedOutlineKind = 'structured-shell' | 'structured-embedded' | 'html-column';

/** Minimum workspace width (inside the shell, after the side rail and any open panel) needed to show
 * the pinned outline as an inline column beside the content without overlapping the marker lane.
 */
export function pinnedOutlineMinWidth(kind: PinnedOutlineKind): number {
  if (kind === 'html-column') {
    return (
      OUTLINE_SCREEN_INSET * 2 +
      OUTLINE_PINNED_COLUMN +
      OUTLINE_MIN_READING_WIDTH +
      FRAME_MARKER_LANE +
      FRAME_READING_GUTTER
    );
  }
  const trackStart =
    kind === 'structured-shell'
      ? OUTLINE_SHELL_START_LANE + OUTLINE_GAP
      : OUTLINE_EMBEDDED_START_INSET;
  return (
    trackStart + OUTLINE_MIN_CONTENT + OUTLINE_GAP + OUTLINE_PINNED_COLUMN + OUTLINE_LAYOUT_END
  );
}

/** Whether `availableWidth` fits the pinned outline as an inline column (#7108). */
export function pinnedOutlineFits(availableWidth: number, kind: PinnedOutlineKind): boolean {
  if (!Number.isFinite(availableWidth) || availableWidth <= 0) return false;
  return availableWidth >= pinnedOutlineMinWidth(kind);
}

/**
 * Compute the scrollTop that centers an item inside a vertically scrollable container, clamped to
 * `[0, max(0, scrollHeight - clientHeight)]` (#7108).
 */
export function centeredScrollTop({
  itemOffsetTop,
  itemHeight,
  clientHeight,
  scrollHeight,
}: {
  itemOffsetTop: number;
  itemHeight: number;
  clientHeight: number;
  scrollHeight: number;
}): number {
  const maxScroll = Math.max(0, scrollHeight - clientHeight);
  if (maxScroll === 0) return 0;
  const centered = itemOffsetTop - (clientHeight - itemHeight) / 2;
  return Math.max(0, Math.min(maxScroll, Math.round(centered)));
}

/** Determine whether a scrollable container has overflowing content above and/or below (#7108). */
export function scrollEdgeFade({
  scrollTop,
  clientHeight,
  scrollHeight,
}: {
  scrollTop: number;
  clientHeight: number;
  scrollHeight: number;
}): { moreTop: boolean; moreBottom: boolean } {
  return {
    moreTop: scrollTop > 1,
    moreBottom: scrollTop + clientHeight < scrollHeight - 1,
  };
}
