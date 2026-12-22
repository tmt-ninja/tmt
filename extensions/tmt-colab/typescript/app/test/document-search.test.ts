import { expect, it } from 'vite-plus/test';
import { documentIds, keepTabs, tabSearch, tabValue } from '../src/document-search.js';

const id = (n: number) => `c000000${n}-1111-4111-8111-000000000001`;
const [a, b, c] = [id(1), id(2), id(3)];

it('reads only page IDs and one place for the open page', () => {
  expect(tabSearch({ tabs: `${a},-,${b}` })).toEqual({ tabs: `${a},-,${b}` });
  expect(tabSearch({ tabs: `${a},${a},-,-` })).toEqual({ tabs: `${a},-` });
  for (const tabs of ['', `${a},`, `${a},W-116`, `${a},../x`, a.toUpperCase(), 7, [a], undefined])
    expect(tabSearch({ tabs })).toEqual({});
  expect(tabSearch({ tabs: Array.from({ length: 200 }, () => a).join(',') })).toEqual({});
});

it('keeps tab order across the address, with the open page in its own place', () => {
  const value = tabValue([a, b, c], b);
  expect(value).toBe(`${a},-,${c}`);
  expect(documentIds({ tabs: value }, b)).toEqual([a, b, c]);
  // The same set at another page: that page takes the tab the reader was in.
  expect(documentIds({ tabs: value }, id(4))).toEqual([a, id(4), c]);
  // An open page is never listed twice, and a set without a place still shows the open page.
  expect(documentIds({ tabs: value }, a)).toEqual([a, c]);
  expect(documentIds({ tabs: `${a},${b}` }, b)).toEqual([a, b]);
  expect(documentIds({ tabs: `${a},${b}` }, c)).toEqual([c, a, b]);
  expect(documentIds({}, a)).toEqual([a]);
});

it('writes nothing for one page or a set the address cannot hold', () => {
  expect(tabValue([a], a)).toBeUndefined();
  const many = Array.from({ length: 120 }, (_, n) => `${String(n).padStart(8, '0')}${a.slice(8)}`);
  expect(tabValue(many, many[0])).toBeUndefined();
});

it('carries the set through a navigation unless that navigation names one', () => {
  const search: { tabs?: string; anchor?: string } = { tabs: `-,${b}`, anchor: 'old' };
  expect(keepTabs({ search, next: () => ({ anchor: 'new' }) })).toEqual({
    anchor: 'new',
    tabs: `-,${b}`,
  });
  expect(keepTabs({ search, next: () => ({ tabs: undefined }) }).tabs).toBeUndefined();
  expect(keepTabs({ search, next: () => ({ tabs: `-,${c}` }) }).tabs).toBe(`-,${c}`);
  expect(keepTabs({ search: {}, next: () => ({}) })).toEqual({});
});
