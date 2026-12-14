import { validReadingId } from './reading-link.js';

// Only page identities travel in the address. A pasted set cannot supply titles or bindings.
export function tabSearch(search: Record<string, unknown>): { tabs?: string } {
  const { tabs } = search;
  if (typeof tabs !== 'string' || tabs.length > 4096) return {};
  const ids = tabs.split(',');
  return ids.every(validReadingId) ? { tabs: [...new Set(ids)].join(',') } : {};
}

export function documentIds(search: Record<string, unknown>, current?: string): string[] {
  const ids = tabSearch(search).tabs?.split(',') ?? [];
  return current && !ids.includes(current) ? [current, ...ids] : ids;
}

export function tabValue(ids: readonly string[], current?: string) {
  return ids.length && (ids.length > 1 || ids[0] !== current) ? ids.join(',') : undefined;
}

// Extract only a well-formed set before applying the strict, single-target hint grammar.
export function takeTabs(params: URLSearchParams) {
  const values = params.getAll('tabs');
  if (values.length !== 1) return;
  const { tabs } = tabSearch({ tabs: values[0] });
  if (tabs) params.delete('tabs');
  return tabs;
}
