import { validReadingId } from './reading-link.js';

/** The open page's place in `tabs=`. The path already names that page, so an ordinary navigation
 * that keeps the set shows the next page in the same tab, as a browser tab does. */
const CURRENT = '-';
/** Long enough for more than a hundred pages, short enough for every server's address limit. */
const MAX_TABS = 4096;

/** The document tabs an address carries (#7522): page IDs only. A pasted set supplies no title,
 * binding or admission, and one malformed entry drops the whole set. */
export function tabSearch(search: Record<string, unknown>): { tabs?: string } {
  const { tabs } = search;
  if (typeof tabs !== 'string' || tabs.length > MAX_TABS) return {};
  const slots = tabs.split(',');
  return slots.every((slot) => slot === CURRENT || validReadingId(slot))
    ? { tabs: [...new Set(slots)].join(',') }
    : {};
}

/** The pages open in this window, in tab order. The open page is always one of them. */
export function documentIds(search: Record<string, unknown>, current: string): string[] {
  const slots = tabSearch(search).tabs?.split(',') ?? [];
  const named = slots.includes(CURRENT) || slots.includes(current);
  return [
    ...new Set((named ? slots : [current, ...slots]).map((s) => (s === CURRENT ? current : s))),
  ];
}

/** The `tabs=` value for a set shown at `current`; none for a page on its own or a set too long. */
export function tabValue(ids: readonly string[], current: string): string | undefined {
  if (ids.length < 2) return undefined;
  const value = ids.map((id) => (id === current ? CURRENT : id)).join(',');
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
