import { afterEach, expect, it, vi } from 'vite-plus/test';
import { localTransport } from '../src/transport.js';

afterEach(() => vi.unstubAllGlobals());

const space = 'a'.repeat(32);
const page = '10000000-0000-4000-8000-000000000001';
const pagePath = `/pages/${page}`;
const ownerFragment = `#space=${space}&path=${encodeURIComponent(pagePath)}`;

async function start(path: string, entry: 'shell' | 'mounted' | 'preview') {
  // Shell admission belongs to the module instance in a tab.
  vi.resetModules();
  const location = new URL(path, 'http://localhost');
  const replaceState: History['replaceState'] = (state, _unused, href) => {
    history.state = state;
    if (href != null) location.href = new URL(href, location).href;
  };
  const history = { state: null, pushState: replaceState, replaceState };
  vi.stubGlobal('location', location);
  vi.stubGlobal('history', history);
  vi.stubGlobal('document', new EventTarget());
  const window = Object.assign(new EventTarget(), { location, history });
  vi.stubGlobal('window', window);
  vi.stubGlobal('self', window);
  vi.stubGlobal('addEventListener', window.addEventListener.bind(window));
  if (entry === 'shell')
    (await import('../src/entry.js')).hostInShell(
      new URL('/r/abcdefghijklmnop/x/colab/', location),
    );
  const { createAppRouter, shellLocation } = await import('../src/router.js');
  if (entry === 'shell') shellLocation();
  return createAppRouter(
    localTransport('Routing fixture', []),
    entry === 'preview' ? undefined : space,
  );
}

it.each([
  ['older door', `/colab/p/${page}`, 'shell', '/colab' + pagePath, '/pages/$pageId'],
  ['shell owner fragment', '/page/' + ownerFragment, 'shell', '/page' + pagePath, '/pages/$pageId'],
  [
    'mounted owner history',
    '/r/abcdefghijklmnop/x/colab/' + ownerFragment,
    'mounted',
    pagePath,
    '/pages/$pageId',
  ],
  ['public short link', '/page/10000000', 'mounted', '/short/10000000', '/short/$prefix'],
] as const)(
  '%s matches the page route before loading',
  async (_name, href, entry, path, route) => {
    const router = await start(href, entry);
    try {
      expect(router.history.location.pathname).toBe(path);
      expect(router.matchRoutes(router.state.location).at(-1)?.routeId).toBe(route);
    } finally {
      router.history.destroy();
    }
  },
  15_000,
);

it('the preview root loads Work without rewriting its URL', async () => {
  const router = await start('/', 'preview');
  try {
    await router.load();
    router.history.flush();
    expect(window.location.hash).toBe('');
    expect(router.history.location.pathname).toBe('/');
    expect(router.state.matches.at(-1)).toMatchObject({ routeId: '/_work/', status: 'success' });
    expect(router.state.matches.find((match) => match.routeId === '/_work')).toMatchObject({
      status: 'success',
      loaderData: { pages: [] },
    });
  } finally {
    router.history.destroy();
  }
});

it('the explicit All pages alias redirects to Work List with its validated search', async () => {
  const router = await start('/#/all?stage=done', 'preview');
  try {
    await router.load();
    router.history.flush();
    expect(window.location.hash).toBe('#/work/list?stage=done');
  } finally {
    router.history.destroy();
  }
});

it.each([
  ['Work', '/', '/', '/_work/'],
  ['old Work', '/#/work', '/work', '/work'],
  ['Work list', '/#/work/list', '/work/list', '/_work/work/list'],
] as const)('the %s route matches its own page', async (_name, href, pathname, route) => {
  const router = await start(href, 'preview');
  try {
    expect(router.history.location.pathname).toBe(pathname);
    expect(router.matchRoutes(router.state.location).at(-1)?.routeId).toBe(route);
  } finally {
    router.history.destroy();
  }
});

it('replaces old Work with the root and keeps the query', async () => {
  const router = await start('/#/work?view=pages&project=Colab&period=month', 'preview');
  try {
    await router.load();
    router.history.flush();
    expect(router.state.matches.at(-1)?.routeId).toBe('/_work/');
    expect(router.history.location.pathname).toBe('/');
    expect(router.history.location.state.__TSR_index ?? 0).toBe(0);
    expect(Object.fromEntries(new URLSearchParams(router.history.location.search))).toEqual({
      view: 'pages',
      project: 'Colab',
      period: 'month',
    });
  } finally {
    router.history.destroy();
  }
});

it('reads and emits the Work view search on public and owner entries', async () => {
  const publicRouter = await start('/page/?view=team', 'mounted');
  try {
    expect(publicRouter.history.location.search).toBe('?view=team');
    expect(publicRouter.history.createHref('/?view=team')).toBe('/page/?view=team');
  } finally {
    publicRouter.history.destroy();
  }
  const ownerRouter = await start(
    `/r/abcdefghijklmnop/x/colab/#space=${space}&path=${encodeURIComponent('/?view=todos')}`,
    'mounted',
  );
  try {
    expect(ownerRouter.history.location.pathname).toBe('/');
    expect(ownerRouter.history.location.search).toBe('?view=todos');
  } finally {
    ownerRouter.history.destroy();
  }
});

it.each([
  ['the bare mount opens Work', '/page/', '/', '/_work/', '/page/'],
  [
    '?work=list opens Work list',
    '/page/?work=list',
    '/work/list',
    '/_work/work/list',
    '/page/?work=list',
  ],
] as const)(
  'public mount: %s, and links back to the same address',
  async (_name, href, path, route, address) => {
    const router = await start(href, 'mounted');
    try {
      expect(router.history.location.pathname).toBe(path);
      expect(router.matchRoutes(router.state.location).at(-1)?.routeId).toBe(route);
      expect(router.history.createHref(path)).toBe(address);
    } finally {
      router.history.destroy();
    }
  },
  15_000,
);
