import { validReadingId } from './reading-link.js';

/** The open page's place in `tabs=`. The path already names that page, so an ordinary navigation
 * that keeps the set shows the next page in the same tab, as a browser tab does. Work and the page
 * list have no open page: there `-<page>` names the one the reader left, whose place the next page
 * they open takes. */
const PLACE = '-';
/** Long enough for more than a hundred pages, short enough for every server's address limit. */
const MAX_TABS = 4096;

/** The document tabs an address carries (#7522): page IDs only. A pasted set supplies no title,
 * binding or admission, and one malformed entry drops the whole set. */
export function tabSearch(search: Record<string, unknown>): { tabs?: string } {
  const { tabs } = search;
  if (typeof tabs !== 'string' || tabs.length > MAX_TABS) return {};
  const slots = tabs.split(',');
  return slots.every(
    (slot) => slot === PLACE || validReadingId(slot.startsWith(PLACE) ? slot.slice(1) : slot),
  )
    ? { tabs: [...new Set(slots)].join(',') }
    : {};
}
const slotsOf = (search: Record<string, unknown>) => tabSearch(search).tabs?.split(',') ?? [];

/** The pages open beside `current`, in tab order. It always has a tab: its own, else the place, else
 * one at the end. */
export function documentIds(search: Record<string, unknown>, current: string): string[] {
  const slots = slotsOf(search);
  const own = slots.includes(current);
  const ids = slots.flatMap((slot) => {
    if (!slot.startsWith(PLACE)) return [slot];
    if (!own) return [current];
    return slot === PLACE ? [] : [slot.slice(1)];
  });
  return [...new Set([...ids, current])];
}

/** Whether the set still names the page the reader left for a list, which only a list's may. */
export const namesPlace = (search: Record<string, unknown>) =>
  slotsOf(search).some((slot) => slot.startsWith(PLACE) && slot !== PLACE);

/** The tabs a list shows, and the page the reader left for it. `left` is what this window knows; the
 * address says it once it is written. */
export function listDocuments(
  search: Record<string, unknown>,
  left?: string,
): { ids: string[]; place?: string; unnamed: boolean } {
  const slots = slotsOf(search);
  const slot = slots.find((one) => one.startsWith(PLACE));
  const place = slot === PLACE ? left : slot?.slice(1);
  const ids = slots.flatMap((one) =>
    one.startsWith(PLACE) ? (one === slot && place ? [place] : []) : [one],
  );
  return { ids: [...new Set(ids)], place, unnamed: slot === PLACE && place !== undefined };
}

/** The `tabs=` value for a set shown at `current`; none for a page on its own or a set too long. */
export function tabValue(ids: readonly string[], current: string): string | undefined {
  return ids.length < 2 ? undefined : joined(ids, (id) => (id === current ? PLACE : id));
}

/** The value for a set shown on a list; none when only the page the reader left is in it. */
export function listTabValue(ids: readonly string[], place?: string): string | undefined {
  return ids.every((id) => id === place)
    ? undefined
    : joined(ids, (id) => (id === place ? PLACE + id : id));
}

function joined(ids: readonly string[], slot: (id: string) => string): string | undefined {
  const value = ids.map(slot).join(',');
  return value.length <= MAX_TABS ? value : undefined;
}

/** Every navigation keeps the tab set unless it names one itself, even as undefined. */
export function keepTabs<T extends { tabs?: string }>({
  search,
  next,
}: {
  search: T;
  next(search: T): T;
}): T {
  const result = next(search);
  return 'tabs' in result || !search.tabs ? result : { ...result, tabs: search.tabs };
}
