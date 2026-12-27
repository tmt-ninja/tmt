/** Optional host-owned grouping; the shared placer retains viewport and lifetime ownership. */
export interface IconActionTooltipPlacement {
  /** The element the tooltip places against; the control itself when omitted. */
  anchor?(): HTMLElement | null;
  /** `above` for a dock along the window's bottom; `start` beside a column along its end edge. */
  side: 'above' | 'start';
}

const activeTooltips = new WeakMap<Document | HTMLElement, () => void>();

/** Help has one ephemeral owner per document, independent of menu/dialog state. */
export function claimIconActionTooltip(
  owner: Document | HTMLElement,
  dismiss: () => void,
): () => void {
  activeTooltips.get(owner)?.();
  activeTooltips.set(owner, dismiss);
  return () => {
    if (activeTooltips.get(owner) === dismiss) activeTooltips.delete(owner);
  };
}

interface TooltipViewport {
  left: number;
  top: number;
  width: number;
  height: number;
}

export function iconActionTooltipPosition(
  anchor: Pick<DOMRect, 'left' | 'right' | 'top' | 'bottom'>,
  tooltipWidth: number,
  tooltipHeight: number,
  viewport: TooltipViewport,
  gutter: number,
  side?: 'above' | 'start',
): { left: number; top: number; maxWidth: number; maxHeight: number } {
  if (side === 'start') {
    // Beside the anchor, toward the start: the label's token gap is its end padding here, and it
    // centres on the anchor, held inside the viewport.
    const maxWidth = Math.max(0, anchor.left - viewport.left - gutter);
    const maxHeight = Math.max(0, viewport.height - gutter * 2);
    const height = Math.min(tooltipHeight, maxHeight);
    return {
      left: anchor.left - Math.min(tooltipWidth, maxWidth),
      top: Math.max(
        viewport.top + gutter,
        Math.min(
          (anchor.top + anchor.bottom - height) / 2,
          viewport.top + viewport.height - gutter - height,
        ),
      ),
      maxWidth,
      maxHeight,
    };
  }
  const maxWidth = Math.max(0, viewport.width - gutter * 2);
  const width = Math.min(tooltipWidth, maxWidth);
  const leftEdge = viewport.left + gutter;
  const belowTop = Math.max(viewport.top, anchor.bottom);
  const below = Math.max(0, viewport.top + viewport.height - gutter - belowTop);
  // The default below tooltip already carries its token gap as top padding. A dock's
  // explicit above placement needs that same gap outside the bottom of the painted label.
  const offset = side === 'above' ? gutter : 0;
  const above = Math.max(0, anchor.top - viewport.top - gutter - offset);
  const flipped = side === 'above' || (tooltipHeight > below && above > below);
  const maxHeight = flipped ? above : below;
  const placedTop = flipped ? anchor.top - offset - Math.min(tooltipHeight, maxHeight) : belowTop;
  const top = side === 'above' ? Math.max(viewport.top + gutter, placedTop) : placedTop;
  return {
    left: Math.max(
      leftEdge,
      Math.min(
        (anchor.left + anchor.right - width) / 2,
        viewport.left + viewport.width - gutter - width,
      ),
    ),
    top,
    maxWidth,
    maxHeight,
  };
}

// Placement lasts only as long as the caller's visible manual popover.
export function placeIconActionTooltip(
  anchor: HTMLElement,
  tooltip: HTMLElement,
  side?: 'above' | 'start',
): () => void {
  const view = anchor.ownerDocument.defaultView;
  if (!view) return () => {};
  const viewport = view.visualViewport;
  const scope = anchor.closest<HTMLElement>('[data-tmt-ds-scope]');
  const place = () => {
    const box = anchor.getBoundingClientRect();
    if (!anchor.isConnected || !box.width || !box.height) {
      if (tooltip.matches(':popover-open')) tooltip.hidePopover();
      if (scope) tooltip.hidden = true;
      return;
    }
    // Beside a column along the window's end, the token gap sits between the label and its control.
    tooltip.style.padding = side === 'start' ? '0 var(--tmt-ui-toggle-gap) 0 0' : '';
    const padding = view.getComputedStyle(tooltip);
    const gutter =
      Number.parseFloat(side === 'start' ? padding.paddingRight : padding.paddingTop) || 0;
    const scopeBox = scope?.getBoundingClientRect();
    const bounds = scopeBox ?? {
      left: viewport?.offsetLeft ?? 0,
      top: viewport?.offsetTop ?? 0,
      width: viewport?.width ?? view.innerWidth,
      height: viewport?.height ?? view.innerHeight,
    };
    tooltip.style.maxWidth = `${Math.max(0, bounds.width - gutter * 2)}px`;
    const tooltipBox = tooltip.getBoundingClientRect();
    const next = iconActionTooltipPosition(
      box,
      tooltipBox.width,
      // Read the full content height even after a previous placement constrained it.
      Math.max(tooltipBox.height, tooltip.scrollHeight),
      bounds,
      gutter,
      side,
    );
    // A transformed ancestor (for example an animated dialog) can be the fixed-position
    // containing block inside the scope; viewport coordinates must be relative to that block.
    const containing = scope
      ? (tooltip.offsetParent?.getBoundingClientRect() ?? scopeBox)
      : undefined;
    tooltip.style.left = `${next.left - (containing?.left ?? 0)}px`;
    tooltip.style.top = `${next.top - (containing?.top ?? 0)}px`;
    tooltip.style.maxHeight = `${next.maxHeight}px`;
  };
  place();
  const observer = new ResizeObserver(place);
  observer.observe(anchor);
  observer.observe(tooltip);
  if (scope) observer.observe(scope);
  view.addEventListener('resize', place);
  view.addEventListener('scroll', place, true);
  viewport?.addEventListener('resize', place);
  viewport?.addEventListener('scroll', place);
  return () => {
    observer.disconnect();
    view.removeEventListener('resize', place);
    view.removeEventListener('scroll', place, true);
    viewport?.removeEventListener('resize', place);
    viewport?.removeEventListener('scroll', place);
  };
}

const escapeFocus = new WeakSet<Document>();
function guardEscapeFocus(document: Document) {
  escapeFocus.add(document);
  const clear = () => {
    escapeFocus.delete(document);
    document.removeEventListener('keydown', nextKey, true);
  };
  const nextKey = (event: KeyboardEvent) => {
    if (event.key !== 'Escape') clear();
  };
  document.addEventListener('keydown', nextKey, true);
  document.defaultView?.requestAnimationFrame(clear);
}

const givenFocus = new WeakSet<Document>();
/** Runs `give`, and the focus that a surface gives in it opens no help: nobody moved there, and the
 * help would cover what the surface says. Moving to the control afterwards shows it as always. */
export function giveFocusWithoutHelp(document: Document, give: () => void): void {
  givenFocus.add(document);
  try {
    give();
  } finally {
    givenFocus.delete(document);
  }
}

/** Internal binding shared by icon renderers; activation and its busy fence stay with the caller. */
export function bindIconActionTooltip(
  wrapper: HTMLElement,
  button: HTMLElement,
  tooltip: HTMLElement,
  placement?: IconActionTooltipPlacement,
) {
  const document = button.ownerDocument;
  const view = document.defaultView!;
  const scope = wrapper.closest<HTMLElement>('[data-tmt-ds-scope]');
  if (scope) {
    tooltip.removeAttribute('popover');
    tooltip.hidden = true;
  }
  const isOpen = () => (scope ? !tooltip.hidden : tooltip.matches(':popover-open'));
  let hovered = false;
  let focused = false;
  let dismissed = false;
  let disposed = false;
  let expanded = button.getAttribute('aria-expanded') === 'true';
  let returnGuard = false;
  let returnFrame: number | undefined;
  let release: (() => void) | undefined;
  let position: (() => void) | undefined;
  const close = () => {
    position?.();
    position = undefined;
    release?.();
    release = undefined;
    document.removeEventListener('keydown', escape, true);
    if (scope) {
      tooltip.hidden = true;
      tooltip.removeAttribute('data-tmt-ds-open');
    } else if (tooltip.matches(':popover-open')) tooltip.hidePopover();
  };
  const dismiss = () => {
    dismissed = true;
    close();
  };
  const escape = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || !isOpen() || (scope && !scope.contains(event.target as Node)))
      return;
    dismiss();
    guardEscapeFocus(document);
  };
  const paint = () => {
    const open =
      !disposed &&
      (hovered || focused) &&
      !dismissed &&
      !expanded &&
      button.isConnected &&
      button.getClientRects().length > 0;
    if (!open) {
      close();
      return;
    }
    if (isOpen()) return;
    const anchor = placement?.anchor ? placement.anchor() : button;
    if (!anchor?.isConnected) return;
    release = claimIconActionTooltip(scope ?? document, dismiss);
    if (scope) {
      tooltip.hidden = false;
      tooltip.setAttribute('data-tmt-ds-open', '');
    } else tooltip.showPopover();
    position = placeIconActionTooltip(anchor, tooltip, placement?.side);
    document.addEventListener('keydown', escape, true);
  };
  const clearReturnGuard = () => {
    returnGuard = false;
    document.removeEventListener('keydown', returnKey, true);
    if (returnFrame !== undefined) view.cancelAnimationFrame(returnFrame);
    returnFrame = undefined;
  };
  const returnKey = (event: KeyboardEvent) => {
    if (event.key !== 'Escape') clearReturnGuard();
  };
  const refresh = () => {
    const next = button.getAttribute('aria-expanded') === 'true';
    if (expanded && !next) {
      clearReturnGuard();
      returnGuard = true;
      document.addEventListener('keydown', returnKey, true);
      returnFrame = view.requestAnimationFrame(clearReturnGuard);
    }
    expanded = next;
    if (expanded) dismissed = true;
    paint();
  };
  const move = () => {
    if (!hovered) {
      hovered = true;
      dismissed = false;
    }
    refresh();
  };
  const leave = () => {
    hovered = false;
    refresh();
  };
  const focus = () => {
    if (!button.matches(':focus-visible')) return;
    focused = true;
    expanded = button.getAttribute('aria-expanded') === 'true';
    dismissed = expanded || returnGuard || escapeFocus.has(document) || givenFocus.has(document);
    paint();
  };
  const blur = () => {
    focused = false;
    refresh();
  };
  wrapper.addEventListener('pointermove', move);
  wrapper.addEventListener('pointerleave', leave);
  button.addEventListener('focus', focus);
  button.addEventListener('blur', blur);
  return {
    refresh,
    dismiss,
    dispose() {
      if (disposed) return;
      disposed = true;
      close();
      clearReturnGuard();
      wrapper.removeEventListener('pointermove', move);
      wrapper.removeEventListener('pointerleave', leave);
      button.removeEventListener('focus', focus);
      button.removeEventListener('blur', blur);
    },
  };
}
