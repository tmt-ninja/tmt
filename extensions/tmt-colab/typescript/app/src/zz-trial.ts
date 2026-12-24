// Throwaway (#9038): each part of the prototype can be switched off, to measure it alone.
const off = (() => {
  try {
    return (sessionStorage.getItem('zz-off') ?? '').split(',');
  } catch {
    return [];
  }
})();
export const trial = (part: 'frame' | 'screen' | 'pass' | 'empty-frame') => !off.includes(part);

/** What the person had on screen when they left a page: how many of its blocks reach down to there. */
export const seenBlocks = new Map<string, number>();
export function noteSeenBlocks(page: string) {
  const rows = document.querySelectorAll('[data-comment-lane] > [data-block-id]');
  let [low, high] = [0, rows.length];
  while (low < high) {
    const middle = (low + high) >> 1;
    if (rows[middle]!.getBoundingClientRect().top < innerHeight) low = middle + 1;
    else high = middle;
  }
  if (low) seenBlocks.set(page, low + 2);
}
