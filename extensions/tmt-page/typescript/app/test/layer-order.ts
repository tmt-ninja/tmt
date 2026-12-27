/** Check the current position without Playwright scrolling the target into view. */
export function receivesCenterHit(node: Element): boolean {
  const box = node.getBoundingClientRect();
  return node.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
}

/**
 * What paints on top where a full-screen viewer's top-right meets the open side panel (#7193):
 * `viewer`, `side panel`, or the tag of whatever else is there. A modal turns pointer events off
 * outside itself and hit testing skips such nodes, so the probe lifts that for its one hit.
 * Self-contained: Playwright runs it in the page.
 */
export function topmostAtViewerCorner(viewer: Element): string {
  const panel = document.querySelector('.tmt-side-panel');
  if (!panel) return 'no side panel';
  const own = viewer.getBoundingClientRect();
  const beside = panel.getBoundingClientRect();
  const right = Math.min(own.right, beside.right);
  const top = Math.max(own.top, beside.top);
  if (
    right - Math.max(own.left, beside.left) < 16 ||
    Math.min(own.bottom, beside.bottom) - top < 16
  )
    return 'no overlap';
  const lifted = document.body.style.pointerEvents;
  document.body.style.pointerEvents = 'auto';
  const hit = document.elementFromPoint(right - 8, top + 8);
  document.body.style.pointerEvents = lifted;
  if (hit && viewer.contains(hit)) return 'viewer';
  return hit?.closest('.tmt-side-panel') ? 'side panel' : (hit?.tagName.toLowerCase() ?? 'nothing');
}
