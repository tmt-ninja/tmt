/**
 * Where somebody reads must not move when a block above it grows after the first screen (#9083).
 */

/** The block a link or reference opened the page at, until the person moves on from it. */
let landing: HTMLElement | undefined;

export function landOn(target: HTMLElement) {
  landing = target;
  const leave = new AbortController();
  const left = () => {
    if (landing === target) landing = undefined;
    leave.abort();
  };
  for (const type of ['wheel', 'touchmove', 'pointerdown', 'keydown'])
    window.addEventListener(type, left, { capture: true, passive: true, signal: leave.signal });
}

function scrollerOf(node: Element): Element {
  for (let at = node.parentElement; at && at !== document.body; at = at.parentElement)
    if (/auto|scroll/.test(getComputedStyle(at).overflowY) && at.scrollHeight > at.clientHeight)
      return at;
  return document.scrollingElement ?? document.documentElement;
}

/**
 * Runs `grow`, which changes the height of `block` at once, and keeps the reading place on the
 * screen. That is the block somebody landed on, or else what follows `block` when `block` starts
 * above the line where a link's target comes to rest. A page at its top grows downward.
 */
export function keepReadingPlace(block: HTMLElement, grow: () => void) {
  const scroller = scrollerOf(block);
  const margin = getComputedStyle(block.closest('[data-block-id]') ?? block).scrollMarginTop;
  const top = scroller === document.scrollingElement ? 0 : scroller.getBoundingClientRect().top;
  const landed = landing?.isConnected ? landing : undefined;
  // Somebody who types in the block reads its own lines, which stay above what grows.
  const typing = block.contains(document.activeElement);
  const above =
    !typing &&
    scroller.scrollTop > 0 &&
    block.getBoundingClientRect().top < top + (parseFloat(margin) || 0);
  const place = landed
    ? () => landed.getBoundingClientRect().top
    : above
      ? () => block.getBoundingClientRect().bottom
      : undefined;
  const before = place?.();
  grow();
  // Where the browser anchors the scroll itself, nothing is left to add.
  if (place && before !== undefined) {
    const moved = place() - before;
    if (moved) scroller.scrollTop += moved;
  }
}
