import { expect, it } from 'vite-plus/test';
import {
  addressSelector,
  carriesThreadFragment,
  listedPage,
  pageHandle,
  pageSelector,
  shortLocation,
  shortLocationPrefix,
  shortPageId,
  shortPageUrl,
  validPagePrefix,
  workNumber,
} from '../src/short-links.js';
import { FrozenAsk } from '../src/ask-intent.js';
import { destination, selection } from './ask-fixtures.js';
it('a historical Ask link names no page for certain once another ID starts the same', () => {
  const page = '12345678-0000-4000-8000-000000000001';
  const historical = shortPageId({ pageId: page });
  expect(historical).toBe('12345678');
  expect(listedPage([{ pageId: page }], historical)).toBe(page);
  // The owner says how much of the ID is its own now. The other page may be a deleted one, which
  // no list has, so the old link opens neither by itself.
  const grown = { pageId: page, shortLength: 10 };
  expect(listedPage([grown], historical)).toBeUndefined();
  expect(shortPageId(grown)).toBe('12345678-0');
  expect(listedPage([grown], '12345678-0')).toBe(page);
  expect(listedPage([grown], page)).toBe(page);
  expect(shortPageUrl('http://127.0.0.1:1234', page, historical)).toBe(
    'http://127.0.0.1:1234/page/12345678',
  );
});
it('rejects malformed, foreign-page or oversized prefixes', () => {
  for (const bad of [
    '1234567',
    '123456780',
    'FFFFFFFF',
    '12345678/',
    '12345678-0000-4000-8000-0000000000010',
  ])
    expect(validPagePrefix(bad)).toBe(false);
  expect(() => shortPageUrl('https://example.test', selection().page, '12345678')).toThrow();
});
it('freezes the short public owner link while preserving full scope IDs and secret rejection', () => {
  const admitted = { ...selection(), shortId: '00000000' };
  const frozen = FrozenAsk.capture(admitted, destination(), {
    operationId: '00000000-0000-4000-8000-000000000009',
    issuedAt: 1700000000000,
  });
  expect(frozen.view.message).toContain('Link: https://example.test/page/00000000\n');
  expect(frozen.view.message).not.toContain('#space=');
  expect(() =>
    FrozenAsk.capture(
      { ...admitted, url: 'https://example.test/x/colab/read#seed=secret' },
      destination(),
      { operationId: '00000000-0000-4000-8000-000000000009', issuedAt: 1700000000000 },
    ),
  ).toThrow();
});
it('distinguishes public selectors from every named app route', () => {
  for (const name of [
    '',
    'settings',
    'work',
    'work/list',
    'all',
    'templates',
    'design',
    'blocked',
    'short',
    'pages',
    'pages/12345678',
    '12345678/',
  ]) {
    expect(addressSelector('/page/' + name)).toBeUndefined();
  }
  expect(addressSelector('/page/w-116')).toBe('w-116');
  expect(addressSelector('/page/12345678')).toBe('12345678');
  expect(addressSelector('/page/t-8f4a')).toBe('t-8f4a');
  expect(addressSelector('/page/T-8F4')).toBeUndefined();
  expect(addressSelector('/colab/p/W-116')).toBeUndefined();
});
it('writes one public address and still reads links in old page text', () => {
  expect(shortLocation('12345678')).toBe('/page/12345678');
  expect(() => shortLocation('short')).toThrow();
  expect(shortLocationPrefix('/p/12345678', false)).toBe('12345678');
  expect(shortLocationPrefix('/colab/p/12345678', false)).toBeUndefined();
  expect(shortLocationPrefix('/colab/p/12345678', true)).toBe('12345678');
  expect(shortLocationPrefix('/p/12345678', true)).toBe('12345678');
  expect(shortLocationPrefix('/colab/pages/12345678', true)).toBeUndefined();
});
it('carries a thread fragment on the short location, or on the page route inside the app', () => {
  const page = '/page/pages/12345678-0000-4000-8000-000000000001';
  expect(carriesThreadFragment('/p/12345678', false)).toBe(true);
  expect(carriesThreadFragment('/colab/p/12345678', false)).toBe(false);
  expect(carriesThreadFragment(page, false)).toBe(false);
  expect(carriesThreadFragment(page, true)).toBe(true);
  expect(carriesThreadFragment('/page/short/12345678', true)).toBe(true);
  expect(carriesThreadFragment('/page/W-116', true)).toBe(true);
  expect(carriesThreadFragment('/colab/p/W-116', false)).toBe(false);
  expect(carriesThreadFragment('/colab/', true)).toBe(false);
  expect(carriesThreadFragment('/p/12345678', true)).toBe(false);
});
it('names a numbered page by its work number in every short link (#7677)', () => {
  const page = '12345678-0000-4000-8000-000000000001';
  expect(workNumber('w-116')).toBe('W-116');
  for (const bad of ['W-0', 'W-01', 'W-', 'W116', 'WWWWWWW-1', '12345678', 'W-1x'])
    expect(workNumber(bad)).toBeUndefined();
  expect(pageSelector('W-116')).toBe('W-116');
  expect(pageSelector('12345678')).toBe('12345678');
  expect(pageSelector('ABCDEF12')).toBeUndefined();
  expect(pageHandle({ pageId: page, workNumber: 'W-116' })).toBe('W-116');
  expect(pageHandle({ pageId: page })).toBe('12345678');
  expect(pageHandle({ pageId: page, workNumber: 'not a number' })).toBe('12345678');
  const listed = [{ pageId: page, workNumber: 'W-116' }];
  expect(listedPage(listed, 'w-116')).toBe(page);
  expect(listedPage(listed, 'W-11')).toBeUndefined();
  expect(shortLocation('W-7')).toBe('/page/W-7');
  expect(() => shortLocation('w-7')).toThrow();
  expect(shortLocationPrefix('/colab/p/W-116', true)).toBe('W-116');
  expect(shortPageUrl('https://example.test', page, 'W-116')).toBe(
    'https://example.test/page/W-116',
  );
  expect(() => shortPageUrl('https://example.test', page, 'w-116')).toThrow();
  const admitted = { ...selection(), shortId: 'W-116' };
  expect(FrozenAsk.capture(admitted, destination()).view.message).toContain(
    'Link: https://example.test/page/W-116\n',
  );
});
