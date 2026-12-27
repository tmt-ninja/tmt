// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vite-plus/test';
import { keepForReload, LeftPages, takeReload } from '../src/left-pages.js';
import { ownerReadingHref } from '../src/reading-link.js';

const blocks = {
  order: ['a', 'b'],
  sizes: new Map([['a', [40, 32]]] as const),
  anchor: { id: 'b', top: -12 },
};
const visit = (key: string, hash = '') => history.replaceState({ __TSR_key: key }, '', '/' + hash);

afterEach(() => {
  sessionStorage.clear();
  vi.restoreAllMocks();
});

it('gives a reloaded page its place, once', () => {
  visit('k1');
  keepForReload('page', { depth: 900, blocks });
  const pages = new LeftPages();
  takeReload(pages);
  expect(pages.back('other')).toBeUndefined();
  expect(pages.back('page')).toEqual({ depth: 900, blocks });
  const again = new LeftPages();
  takeReload(again);
  expect(again.back('page')).toBeUndefined();
});

it('keeps nothing for another visit, for the top or where the address names a place', () => {
  const taken = () => {
    const pages = new LeftPages();
    takeReload(pages);
    return pages.back('page');
  };
  visit('k1');
  keepForReload('page', { depth: 900, blocks });
  visit('k2');
  expect(taken()).toBeUndefined();
  keepForReload('page', { depth: 0, blocks });
  expect(taken()).toBeUndefined();
  visit('k2', '#t=1');
  keepForReload('page', { depth: 900, blocks });
  expect(taken()).toBeUndefined();
  visit('k2', '?anchor=block-1');
  keepForReload('page', { depth: 900, blocks });
  expect(taken()).toBeUndefined();
  visit('k2');
  sessionStorage.setItem('tmt-colab-reload-place', '{');
  expect(taken()).toBeUndefined();
});

it('tells the page in the fragment of an owner route from a place in it', () => {
  const taken = (path: string) => {
    visit('k1', ownerReadingHref(path, '', 'S'));
    keepForReload('page', { depth: 900, blocks });
    const pages = new LeftPages();
    takeReload(pages);
    return pages.back('page')?.depth;
  };
  const route = '/pages/00000000-0000-4000-8000-000000000001';
  expect(taken(route)).toBe(900);
  expect(taken(`${route}?anchor=block-1`)).toBeUndefined();
  expect(taken(`${route}?read=00000000-0000-4000-8000-000000000002`)).toBeUndefined();
  visit('k1', '#block-1');
  keepForReload('page', { depth: 900, blocks });
  expect(sessionStorage).toHaveLength(0);
});

it('keeps the place until both the router and the page have settled', () => {
  const page = { depth: 900, blocks };
  // The page comes first: the router still moves the window.
  const early = new LeftPages();
  early.reloaded('page', page);
  early.placed('page');
  expect(early.back('page')).toEqual(page);
  early.routed('page');
  early.placed('page');
  expect(early.back('page')?.depth).toBeUndefined();
  expect(early.back('page')?.blocks).toBeUndefined();
  // The router comes first: the page still finds its place, once.
  const late = new LeftPages();
  late.reloaded('page', page);
  late.routed('page');
  expect(late.back('page')).toEqual(page);
  late.placed('page');
  expect(late.back('page')?.depth).toBeUndefined();
});

it('keeps the place while the router still speaks of the page before', () => {
  const pages = new LeftPages();
  pages.open(['page', 'before']);
  pages.note('page', { depth: 600 });
  pages.opening('page', true);
  pages.shown('page');
  pages.routed('before');
  pages.placed('page');
  expect(pages.back('page')).toEqual({ depth: 600 });
  pages.routed('page');
  pages.placed('page');
  expect(pages.back('page')?.depth).toBeUndefined();
});

it('opens the same address at its top when it is not a reload', () => {
  const taken = (type: string) => {
    vi.spyOn(performance, 'getEntriesByType').mockReturnValue([{ type } as never]);
    visit('k1');
    keepForReload('page', { depth: 900, blocks });
    const pages = new LeftPages();
    takeReload(pages);
    return pages.back('page')?.depth;
  };
  expect(taken('navigate')).toBeUndefined();
  expect(taken('reload')).toBe(900);
});
