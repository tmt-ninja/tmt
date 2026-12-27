import { text as strings } from './strings.js';

/** A changed block's own "Updated just now", which ends by itself. */
const updateTimers = new WeakMap<HTMLElement, number>();
export function clearRecentUpdate(block: HTMLElement) {
  window.clearTimeout(updateTimers.get(block));
  delete block.dataset.recentUpdate;
  updateTimers.delete(block);
}
export function markRecentUpdate(block: HTMLElement) {
  window.clearTimeout(updateTimers.get(block));
  block.dataset.recentUpdate = strings.updatedJustNow;
  updateTimers.set(
    block,
    window.setTimeout(() => clearRecentUpdate(block), 3000),
  );
}
