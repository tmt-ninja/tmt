import { describe, expect, it } from 'vite-plus/test';
import {
  classifyPageLink,
  pageLinkRequest,
  shortLinkRoute,
  shownLink,
} from '../src/page-link-request.js';

const space = '10000000-0000-4000-8000-000000000001';
const page = '20000000-0000-4000-8000-000000000001';
const base = `https://owner.example/r/abcdefghijklmnop/x/colab/#space=${space}`;

describe('untrusted page link admission', () => {
  it('requires the closed shape, exact render and bounded UTF-8 href', () => {
    const value = {
      type: 'colab.render.link',
      renderId: 'current',
      href: '/p/20000000',
      newTab: false,
    };
    expect(pageLinkRequest(value, 'current')).toBe(true);
    for (const invalid of [
      null,
      [],
      { ...value, extra: true },
      { ...value, renderId: 'old' },
      { ...value, newTab: 1 },
      { ...value, href: 'x'.repeat(8193) },
      { ...value, href: '字'.repeat(3000) },
    ])
      expect(pageLinkRequest(invalid, 'current')).toBe(false);
  });
  it('admits same-space short links and cosmetic fragments without a page-supplied base', () => {
    expect(classifyPageLink('/p/20000000#details', base, space)).toMatchObject({
      kind: 'internal',
      route: '/short/20000000',
      anchor: 'details',
      label: '/page/20000000#details',
    });
    expect(classifyPageLink('/p/20000000', base, space)).toMatchObject({
      kind: 'internal',
      route: '/short/20000000',
    });
    expect(
      classifyPageLink(
        `${base}&path=${encodeURIComponent(`/pages/${page}`)}&anchor=details`,
        base,
        space,
      ),
    ).toMatchObject({ kind: 'internal', route: `/pages/${page}`, anchor: 'details' });
  });
  it('routes the app short location only inside the one TMT web app', () => {
    for (const href of [
      '/page/20000000#details',
      '/colab/p/20000000#details',
      '/p/20000000#details',
    ])
      expect(classifyPageLink(href, base, space, true)).toMatchObject({
        kind: 'internal',
        route: '/short/20000000',
        anchor: 'details',
      });
    expect(classifyPageLink('/colab/p/20000000', base, space, false)).toEqual({ kind: 'refused' });
    expect(classifyPageLink('/colab/p/short', base, space, true)).toEqual({ kind: 'refused' });
    expect(shortLinkRoute('/colab/p/20000000', '', true)).toMatchObject({ prefix: '20000000' });
    expect(shortLinkRoute('/colab/p/W-116', '', true)).toMatchObject({ route: '/short/W-116' });
    expect(shortLinkRoute('/colab/p/w-116', '', true)).toMatchObject({ route: '/short/W-116' });
    expect(shortLinkRoute('/colab/p/ABCDEF12', '', true)).toBeUndefined();
    expect(shortLinkRoute('/colab/p/20000000', '', false)).toBeUndefined();
    expect(shortLinkRoute('/colab/pages/20000000', '', true)).toBeUndefined();
  });
  it('opens the shell page route, a block on it too, on an http loopback door as on https (#6749)', () => {
    for (const door of ['http://127.0.0.1:4173', 'https://owner.example']) {
      const shellBase = `${door}/colab/pages/${space.replace('1000', '3000')}`;
      expect(
        classifyPageLink(`${door}/colab/pages/${page}#block-b-1`, shellBase, space, true),
      ).toMatchObject({ kind: 'internal', route: `/pages/${page}`, anchor: 'block-b-1' });
      expect(classifyPageLink(`/colab/pages/${page}`, shellBase, space, true)).toMatchObject({
        kind: 'internal',
        route: `/pages/${page}`,
      });
      // Only inside the shell, only a page id, never with a query or an anchor it cannot read.
      for (const href of [
        `/colab/pages/${page}?seed=secret`,
        '/colab/pages/20000000',
        `/colab/pages/${page}/more`,
        `/colab/pages/${page}#%E0%A4%A`,
        `/colab/pages/${page}#-block`,
      ])
        expect(classifyPageLink(href, shellBase, space, true)).toEqual({ kind: 'refused' });
      expect(classifyPageLink(`/colab/pages/${page}`, shellBase, space, false)).toEqual({
        kind: 'refused',
      });
    }
  });
  it.each([
    '/p/short',
    '/p/20000000?seed=secret',
    '/p/20000000#space=other',
    `${base}&path=%2Fpages%2F${page}&seed=secret`,
    `${base}&path=%2Fpages%2F${page}&space=${space}`,
    `${base.replace(space, page)}&path=%2Fpages%2F${page}`,
    'javascript:alert(1)',
    'data:text/html,hello',
    'file:///tmp/secret',
    'colab-attachment:20000000',
    'https://user:password@example.com/',
    'https://example.com/\nsecret',
    'https:\\example.com',
    'http://elsewhere.example/',
    'http://2130706433/',
    'http://127.1/',
    'http://[0:0::1]/',
  ])('refuses %s without navigation', (href) => {
    expect(classifyPageLink(href, base, space)).toEqual({ kind: 'refused' });
  });
  it.each([
    'https://outside.example/path?q=complete#fragment',
    'http://localhost:1234/path',
    'http://127.0.0.1/path',
    'http://[::1]/path',
  ])('external allowed URLs always remain external: %s', (href) => {
    expect(classifyPageLink(href, base, space)).toEqual({
      kind: 'external',
      href: new URL(href).href,
    });
  });
  it('a reader without same-space app authority never receives an internal navigation target', () => {
    expect(classifyPageLink('/p/20000000', base)).toMatchObject({ kind: 'external' });
  });
});

it("prints a reader link's fragment, its bearer seed, as an ellipsis and every other link in full (#7354)", () => {
  const reader = 'http://127.0.0.1:9001/read/Ab_9-xyz#v=1&page=p&seed=c2VjcmV0LXNlZWQ';
  expect(shownLink(reader)).toEqual({ origin: 'http://127.0.0.1:9001', rest: '/read/Ab_9-xyz#…' });
  expect(shownLink('https://example.com/docs/a?b=1#part')).toEqual({
    origin: 'https://example.com',
    rest: '/docs/a?b=1#part',
  });
  expect(shownLink('http://127.0.0.1:9001/read/Ab_9-xyz')).toEqual({
    origin: 'http://127.0.0.1:9001',
    rest: '/read/Ab_9-xyz',
  });
});
