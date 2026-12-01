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

/** Position cosmetic controls in the reserved lane. Measure first, then write offsets. */
export function placeStructuredComments(
  documentBox: HTMLElement,
  annotations: ReadonlyMap<string, readonly StructuredAnnotation[]> | undefined,
  textOf: (id: string) => string | undefined,
) {
  const viewport = documentBox.getBoundingClientRect();
  const rtl = getComputedStyle(documentBox).direction === 'rtl';
  const markers: { node: HTMLElement; rowTop: number; top: number }[] = [];
  const rows = [...documentBox.querySelectorAll<HTMLElement>('[data-block-id]')].flatMap((row) => {
    const id = row.dataset.blockId!;
    const buttons = row.querySelectorAll<HTMLElement>(
      ':scope > .structured-annotation-markers > [data-structured-marker]',
    );
    const action = row.querySelector<HTMLElement>(':scope > .structured-comment-action');
    if (!buttons.length && !action) return [];
    const box = row.getBoundingClientRect();
    const text = textOf(id);
    for (const node of buttons) {
      const quote = annotations
        ?.get(id)
        ?.find((item) => item.id === node.dataset.structuredMarker)?.quote;
      const top = text && quote ? structuredQuoteLine(row, text, quote) : undefined;
      markers.push({ node, rowTop: box.top, top: Math.max(box.top, top ?? box.top) });
    }
    return [
      {
        row,
        action,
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
      },
    ];
  });
  let next = -Infinity;
  for (const marker of markers.sort((a, b) => a.top - b.top)) {
    marker.top = Math.max(marker.top, next);
    next = marker.top + FRAME_MARKER_TARGET;
    marker.node.style.setProperty('--colab-comment-top', `${marker.top - marker.rowTop}px`);
  }
  let firstMarker = 0;
  for (const { row, action, top, inline, bridge } of rows.sort((a, b) => a.top - b.top)) {
    row.style.setProperty('--colab-comment-inline', `${inline}px`);
    if (!action) continue;
    while (firstMarker < markers.length && markers[firstMarker]!.top + FRAME_MARKER_TARGET <= top)
      firstMarker++;
    let place = top;
    for (let i = firstMarker; i < markers.length; i++) {
      const marker = markers[i]!;
      if (marker.top >= place + FRAME_MARKER_TARGET) break;
      place = Math.max(place, marker.top + FRAME_MARKER_TARGET);
    }
    action.style.setProperty('--colab-comment-top', `${place - top}px`);
    action.style.setProperty('--colab-comment-bridge', `${bridge}px`);
  }
}

export const SIDE_RAIL_WIDTH = 56;
export const SIDE_PANEL_WIDTH = 384;
export const OUTLINE_STRIP_WIDTH = 40;
export const OUTLINE_HTML_STRIP_WIDTH = 36;
export const OUTLINE_PINNED_COLUMN = 240;
export const OUTLINE_GAP = 40;
export const OUTLINE_SHELL_START_LANE = 80;
export const OUTLINE_EMBEDDED_START_INSET = 24;
export const OUTLINE_LAYOUT_END_PAD = 12;
export const OUTLINE_MIN_CONTENT = 640;

/** Right-edge clearance reserved for the comment marker lane plus its outer pad. */
export const OUTLINE_LAYOUT_END = FRAME_MARKER_LANE + OUTLINE_LAYOUT_END_PAD;

/** Top padding above `.page-mobile-title .page-title-row` (`--tmt-ui-space-l`, 24px). */
export const OUTLINE_TITLE_GAP = 24;
/** Fallback shell bar height when no live bar element is mounted (`--tmt-ui-header-wide-height`). */
export const OUTLINE_DEFAULT_BAR_HEIGHT = 56;

export type PinnedOutlineKind = 'structured-shell' | 'structured-embedded' | 'html-column';

/**
 * Minimum workspace width (inside the shell, after the side rail and any open panel) needed to show
 * the pinned outline as an inline column beside the content without overlapping the marker lane
 * (#7108).
 */
export function pinnedOutlineMinWidth(kind: PinnedOutlineKind): number {
  if (kind === 'html-column') {
    return (
      FRAME_AUTHOR_COLUMN + 2 * (FRAME_MARKER_FOOTPRINT + OUTLINE_PINNED_COLUMN) - FRAME_MARKER_LANE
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

/** Derive the outline's sticky top (`px`) from the shell's live bar height (#7108). */
export function outlineBarTop(barHeight: number): number {
  if (!Number.isFinite(barHeight) || barHeight <= 0) return 0;
  return Math.round(barHeight);
}

/** Derive the outline content's top (`px`) aligned with the page title row (#7108). */
export function outlineContentTop(barHeight: number, titleGap = OUTLINE_TITLE_GAP): number {
  return outlineBarTop(barHeight) + Math.max(0, Math.round(titleGap));
}

/** Derive the outline's available height (`px`) between the live bar and viewport bottom (#7108). */
export function outlineMaxHeight(
  viewportHeight: number,
  barHeight: number,
  bottomInset = 0,
): number {
  if (!Number.isFinite(viewportHeight) || viewportHeight <= 0) return 0;
  return Math.max(
    0,
    Math.round(viewportHeight - outlineBarTop(barHeight) - Math.max(0, bottomInset)),
  );
}
