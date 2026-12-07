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
  [
    'shell owner fragment',
    '/colab/' + ownerFragment,
    'shell',
    '/colab' + pagePath,
    '/pages/$pageId',
  ],
  [
    'mounted owner history',
    '/r/abcdefghijklmnop/x/colab/' + ownerFragment,
    'mounted',
    pagePath,
    '/pages/$pageId',
  ],
  ['public short link', '/p/10000000', 'mounted', '/short/10000000', '/short/$prefix'],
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

it('the preview root loads Home without rewriting its URL', async () => {
  const router = await start('/', 'preview');
  try {
    await router.load();
    router.history.flush();
    expect(window.location.hash).toBe('');
    expect(router.state.matches.at(-1)).toMatchObject({
      routeId: '/',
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

// #7113: `/` is Home; Work keeps its home and list at their own addresses.
it.each([
  ['Home', '/', '/'],
  ['Work home', '/#/work', '/work/'],
  ['Work list', '/#/work/list', '/work/list'],
] as const)('the %s route matches its own page', async (_name, href, route) => {
  const router = await start(href, 'preview');
  try {
    expect(router.matchRoutes(router.state.location).at(-1)?.routeId).toBe(route);
  } finally {
    router.history.destroy();
  }
});

it.each([
  ['the bare mount opens Home', '/colab/', '/', '/', '/colab/'],
  ['?work=home opens Work home', '/colab/?work=home', '/work', '/work/', '/colab/?work=home'],
  [
    '?work=list opens Work list',
    '/colab/?work=list',
    '/work/list',
    '/work/list',
    '/colab/?work=list',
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
