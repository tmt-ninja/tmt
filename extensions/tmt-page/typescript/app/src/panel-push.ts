import { useMemo, type RefObject } from 'react';
import { flushSync } from 'react-dom';
import type { BrowserSidePanelPush, BrowserSidePanelShift } from '@tmt/browser-ui/side-rail';

/** What on the page moves when the side panel takes room or gives it back (#8816). */
interface PanelPushHost {
  workspace(): HTMLElement | null;
  /** The bottom edge of the bar over the page. */
  inset(): number;
  /** Reads again what the page decides from its width, such as where its outline stands. */
  measure(): void;
  /** Keeps the line an HTML page shows at the top of the window; the result is called once the page
   * has its new width, with how far the page is moved. */
  holdFrame(): ((by: number) => void) | undefined;
}

/** The reading column's left edge: a page of blocks draws it, an HTML page mirrors its frame's. */
function columnStart(workspace: HTMLElement): number | undefined {
  const column = workspace.querySelector<HTMLElement>('.structured-page-stage, .html-shell-column');
  return column
    ? column.getBoundingClientRect().left + parseFloat(getComputedStyle(column).paddingInlineStart)
    : undefined;
}

/** Where the line at the top of the window is, as the page wraps it now. */
function topLine(workspace: HTMLElement, inset: number): (() => number) | undefined {
  if (window.scrollY <= 0) return;
  const blocks = workspace.querySelectorAll<HTMLElement>('.structured-page-stage [data-block-id]');
  for (const block of blocks) {
    const box = block.getBoundingClientRect();
    if (box.top >= window.innerHeight) return;
    // A block that holds others is passed over for the first of them in sight.
    if (box.bottom <= inset + 1 || block.querySelector('[data-block-id]')) continue;
    const caret =
      box.top < inset ? document.caretPositionFromPoint?.(textStart(block), inset + 1) : null;
    if (caret?.offsetNode instanceof Text && block.contains(caret.offsetNode)) {
      const range = document.createRange();
      range.setStart(caret.offsetNode, caret.offset);
      return () => range.getBoundingClientRect().top;
    }
    return () => block.getBoundingClientRect().top;
  }
}

function textStart(block: HTMLElement) {
  const range = document.createRange();
  range.selectNodeContents(block);
  return range.getBoundingClientRect().left + 2;
}

/** The page takes its final width once. The line at the top of the window stays there, and the
 * parts of the page that stand elsewhere now are moved from where they were by the panel. */
function panelPush(host: PanelPushHost): BrowserSidePanelPush {
  // The line of the last movement, and where it was left. While the reader has not moved it, the
  // next one holds the same words: the first of the line that wraps there now can be others, and
  // opening and closing would then drift by a line.
  let held: { line: () => number; top: number } | undefined;
  return (apply) => {
    const workspace = host.workspace();
    if (!workspace) {
      apply();
      return [];
    }
    // Only measure the tools of this page. A drawer can have its own rail.
    const controls = [
      workspace.querySelector<HTMLElement>('.page-outline'),
      workspace.parentElement?.querySelector<HTMLElement>(':scope > .tmt-side-rail'),
    ].flatMap((element) =>
      element?.getClientRects().length
        ? [{ element, left: element.getBoundingClientRect().left }]
        : [],
    );
    const start = columnStart(workspace);
    const line =
      held && Math.abs(held.line() - held.top) < 1 ? held.line : topLine(workspace, host.inset());
    const top = line?.();
    const settleFrame = host.holdFrame();
    apply();
    flushSync(() => host.measure());
    const by = start === undefined ? 0 : start - (columnStart(workspace) ?? start);
    const drift = line && top !== undefined ? line() - top : 0;
    settleFrame?.(by);
    if (drift) window.scrollBy({ top: drift, behavior: 'instant' });
    held = line && { line, top: line() };
    const shifts: BrowserSidePanelShift[] = [];
    for (const element of workspace.querySelectorAll<HTMLElement>(
      ':scope > .page-mobile-title, .structured-page-stage, .canvas > :not(.structured-layout, .html-outline)',
    ))
      shifts.push({ element, by });
    for (const { element, left } of controls)
      if (element.getClientRects().length)
        shifts.push({ element, by: left - element.getBoundingClientRect().left });
    return shifts;
  };
}

/** Measure around one layout change. A second press starts from the visible position,
 * even if the previous slide has not yet finished. The rail animates its own width. */
export function moveOutline(push: BrowserSidePanelPush) {
  let running: Animation[] = [];
  return (change: () => void) => {
    const shifts = push(() => {
      running.forEach((animation) => animation.cancel());
      running = [];
      flushSync(change);
    });
    if (matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    for (const { element, by } of shifts) {
      if (Math.abs(by) < 0.5 || element.matches('.page-outline, .tmt-side-rail')) continue;
      running.push(
        element.animate(
          { translate: [`${by}px 0`, '0px 0'] },
          { duration: 180, easing: 'cubic-bezier(0.2, 0, 0, 1)' },
        ),
      );
    }
  };
}

/** `panelPush` over the page's refs. It is made here, not in the page view: a closure in there would
 * keep the page of the render that made it in memory after another page has opened. */
export function usePanelPush(
  workspace: HTMLElement | null,
  bar: RefObject<HTMLElement | null>,
  widthReaders: RefObject<ReadonlySet<() => void>>,
  renderer: RefObject<{ holdPlace(): (by: number) => void } | null>,
): BrowserSidePanelPush {
  return useMemo(
    () =>
      panelPush({
        workspace: () => workspace,
        inset: () => bar.current?.getBoundingClientRect().bottom ?? 0,
        measure: () => widthReaders.current.forEach((read) => read()),
        holdFrame: () => renderer.current?.holdPlace(),
      }),
    [workspace, bar, widthReaders, renderer],
  );
}
