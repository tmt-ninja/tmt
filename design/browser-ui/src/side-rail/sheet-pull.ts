/** On a phone the panel is a sheet over the page. A pull on a part of it that has nothing to scroll,
 * such as its tabs or a short list, stays in the sheet and does not scroll the page behind (#9429).
 * A list that scrolls stops at its own ends by `overscroll-behavior`; Safari does not apply that
 * to a list that is too short to scroll. */
const PHONE = '(max-width: 760px)';

/** The parts from the touched element up to the sheet hold one that scrolls. */
function scrolls(target: EventTarget | null, sheet: HTMLElement): boolean {
  let part = target instanceof Node ? target : null;
  for (; part && part !== sheet; part = part.parentNode) {
    if (!(part instanceof HTMLElement)) continue;
    const { overflowX, overflowY } = getComputedStyle(part);
    if (/auto|scroll/.test(overflowY) && part.scrollHeight > part.clientHeight) return true;
    if (/auto|scroll/.test(overflowX) && part.scrollWidth > part.clientWidth) return true;
  }
  return false;
}

export function keepPullInSheet(sheet: HTMLElement): () => void {
  const keep = (event: WheelEvent | TouchEvent) => {
    // Two fingers, or a wheel with Control, change the page's size.
    const zooms = event instanceof WheelEvent ? event.ctrlKey : event.touches.length > 1;
    if (zooms || !event.cancelable || !matchMedia(PHONE).matches) return;
    if (!scrolls(event.target, sheet)) event.preventDefault();
  };
  // Not passive: the browser waits for the answer before it scrolls the page.
  sheet.addEventListener('wheel', keep, { passive: false });
  sheet.addEventListener('touchmove', keep, { passive: false });
  return () => {
    sheet.removeEventListener('wheel', keep);
    sheet.removeEventListener('touchmove', keep);
  };
}
