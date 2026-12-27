// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test';
import type { NamedTopic } from '../src/bootstrap.js';
import { documentIds, tabValue } from '../src/document-search.js';
import { hostInShell } from '../src/entry.js';
import { createAppRouter, shellLocation } from '../src/router.js';
import { localTransport } from '../src/transport.js';

// No views mount here. The design system loads browser-only inline CSS.
vi.mock('../src/design-system.js', () => ({}));

/** The address of a page inside the TMT app (#8075): its work number when it has one, over a router
 * that knows the page by its ID only. */
const space = 'a'.repeat(32);
const plan = '10000000-0000-4000-8000-000000000001';
const notes = '20000000-0000-4000-8000-000000000002';
const plain = '30000000-0000-4000-8000-000000000003';
const thread = '00000000-0000-4000-8000-000000000004';
const numbers: Record<string, string> = { [plan]: 'W-116', [notes]: 'COLAB-7' };

/** The pages of archived topics, which no list has: where the topic was, and its code there. */
const archivedTopics: Record<string, { page: string; code: string }> = {};

let router: ReturnType<typeof createAppRouter> | undefined;
let reads: string[] = [];
let catalogs = 0;
let stop: (() => void) | undefined;

/** Opens an address as a fresh document does. `known` is the catalog the paired start hands over. */
async function open(url: string, known = true, topics?: readonly NamedTopic[]) {
  close();
  history.replaceState(history.state, '', url);
  hostInShell(new URL('/r/abcdefghijklmnop/x/colab/', location.href));
  shellLocation();
  const transport = localTransport(
    'Numbers',
    [plan, notes, plain].map((id) => ({
      id,
      title: id,
      sharing: 'private' as const,
      source: '<h1>Page</h1>',
      workNumber: numbers[id],
    })),
  );
  const listed = [plan, notes, plain]
    .filter((id) => !archivedTopics[id])
    .map((pageId) => ({ pageId, workNumber: numbers[pageId] }));
  const spaceHome = transport.spaceHome;
  transport.spaceHome = async () => {
    catalogs++;
    const home = await spaceHome();
    return {
      ...home,
      pages: home.pages
        .filter(({ id }) => !archivedTopics[id])
        .map((page) => ({ ...page, workNumber: numbers[page.id] })),
    };
  };
  const page = transport.page;
  transport.page = async (id, signal) => {
    reads.push(id);
    return { ...(await page(id, signal)), workNumber: numbers[id], topicOf: archivedTopics[id] };
  };
  if (topics) {
    // As the serve: those with that code, else those whose ID starts with its digits.
    transport.namedTopics = async (selector) => {
      const exact = topics.filter(({ code }) => code === selector);
      const starts = topics.filter(({ topicId }) =>
        topicId.replaceAll('-', '').toUpperCase().startsWith(selector.slice(2)),
      );
      return { topics: exact.length ? exact : starts, more: false };
    };
    transport.namedPages = async (selector) => ({
      pages: Object.entries(numbers).flatMap(([pageId, number]) =>
        number === selector ? [{ pageId, deleted: false }] : [],
      ),
      more: false,
    });
  }
  reads = [];
  catalogs = 0;
  router = createAppRouter(transport, space, known ? listed : []);
  // The mounted app loads each location its history reports.
  stop = router.history.subscribe(() => void router!.load());
  await router.load();
}
function close() {
  stop?.();
  router?.history.destroy();
  stop = router = undefined;
}
const address = () => location.pathname + location.search + location.hash;
const shown = () => {
  const match = router!.state.matches.at(-1)!;
  if (match.status !== 'success') return undefined;
  // The page itself, not only its route: rewriting the address must not let go of it (#8638).
  return (match.loaderData as { snapshot?: { id: string } }).snapshot?.id;
};
/** The address and the page it shows, once both have settled. */
const at = (url: string, page: string) =>
  vi.waitFor(() => expect([address(), shown()]).toEqual([url, page]));

beforeEach(() => history.replaceState(null, '', '/'));
afterEach(close);

it.each([
  ['a number', '/page/W-116', '/page/W-116', plan],
  [
    'an owner fragment',
    `/page/#path=/pages/${plan}&anchor=risks`,
    '/page/W-116?anchor=risks',
    plan,
  ],
  ['a preview fragment', '/page/#/short/30000000', `/page/${plain}`, plain],
  ['a number in lower case', '/page/w-116', '/page/W-116', plan],
  ['a full ID', `/page/${plan}`, '/page/W-116', plan],
  ['an ID prefix', '/page/10000000', '/page/W-116', plan],
  ['an ID without a number', `/page/${plain}`, `/page/${plain}`, plain],
  ['a prefix without a number', '/page/30000000', `/page/${plain}`, plain],
  ['a plain heading', '/page/W-116#r%69sks', '/page/W-116?anchor=risks', plan],
  ['a bare block', `/page/${plan}#block-${thread}`, `/page/W-116?anchor=block-${thread}`, plan],
  ['a malformed escape', '/page/W-116#%zz', '/page/W-116', plan],
  ['an invalid anchor', '/page/W-116#bad%2Fpath', '/page/W-116', plan],
  ['a number with a hint', '/page/W-116#anchor=risks', '/page/W-116?anchor=risks', plan],
  ['an ID with a hint', `/page/${plan}?anchor=risks`, '/page/W-116?anchor=risks', plan],
  ['a number with a thread', `/page/W-116#t=${thread}`, `/page/W-116#t=${thread}`, plan],
  ['an ID with a thread', `/page/${plan}#t=${thread}`, `/page/W-116#t=${thread}`, plan],
])('%s opens its page once and shows its address', async (_name, start, end, page) => {
  for (const known of [true, false]) {
    await open(start, known);
    await at(end, page);
    expect(reads).toEqual([page]);
    // The address it shows is one a reload opens.
    await open(address(), known);
    await at(end, page);
  }
});

it.each([
  ['a number', '/page/W-116'],
  ['a full ID', `/page/${plan}`],
])('%s keeps its document tabs, also after a reload', async (_name, path) => {
  const tabs = `?tabs=${plain},-,${notes}`;
  for (const known of [true, false]) {
    await open(path + tabs, known);
    for (const reload of [false, true]) {
      if (reload) await open(location.pathname + location.search, known);
      await vi.waitFor(() =>
        expect([decodeURIComponent(address()), shown()]).toEqual([`/page/W-116${tabs}`, plan]),
      );
      expect(documentIds(router!.state.location.search, plan)).toEqual([plain, plan, notes]);
      expect(reads).toEqual([plan]);
    }
  }
});

it('switching document tabs shows each page by its own address', async () => {
  await open(`/page/W-116?tabs=-%2C${plain}`);
  await at(`/page/W-116?tabs=-%2C${plain}`, plan);
  await router!.navigate({
    to: '/pages/$pageId',
    params: { pageId: plain },
    search: { tabs: tabValue([plan, plain], plain) },
  });
  await at(`/page/${plain}?tabs=${plan}%2C-`, plain);
  history.back();
  await at(`/page/W-116?tabs=-%2C${plain}`, plan);
});

it('a known number opens without reading the catalog', async () => {
  await open('/page/W-116');
  await at('/page/W-116', plan);
  expect(catalogs).toBe(0);
  await router!.navigate({ to: '/short/$prefix', params: { prefix: 'COLAB-7' }, search: {} });
  await at('/page/COLAB-7', notes);
  expect(catalogs).toBe(0);
});

it('keeps query parameters when translating a plain block fragment at startup', () => {
  history.replaceState(null, '', `/page/${plan}?read=1#block-${thread}`);
  shellLocation();
  expect(address()).toBe(`/page/${plan}?read=1&anchor=block-${thread}`);
});

it('opening a block link on the current page applies the hint without a reload', async () => {
  await open('/page/W-116');
  await at('/page/W-116', plan);
  const fromLocation = router!.state.location;
  location.hash = '#anchor=block-' + thread;
  await at('/page/W-116?anchor=block-' + thread, plan);
  await vi.waitFor(() =>
    expect(router!.state.location.search).toMatchObject({ anchor: 'block-' + thread }),
  );
  // The block has positioned itself by the time the router finishes rendering.
  const rendered = () =>
    router!.emit({
      type: 'onRendered',
      fromLocation,
      toLocation: router!.state.location,
      pathChanged: false,
      hrefChanged: true,
      hashChanged: false,
    });
  const scroll = vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
  try {
    rendered();
    expect(scroll).not.toHaveBeenCalled();
    expect(reads).toEqual([plan]);
    // Scrolling beyond the target before Back gives Forward a position of its own.
    vi.stubGlobal('scrollY', 2204);
    document.dispatchEvent(new Event('scroll'));
    history.back();
    await at('/page/W-116', plan);
    await vi.waitFor(() => expect(router!.state.location.search).not.toHaveProperty('anchor'));
    rendered();
    scroll.mockClear();
    vi.stubGlobal('scrollY', 0);
    history.forward();
    await at('/page/W-116?anchor=block-' + thread, plan);
    await vi.waitFor(() => expect(router!.state.location.search).toHaveProperty('anchor'));
    rendered();
    expect(scroll).toHaveBeenCalledWith(expect.objectContaining({ top: 2204 }));
  } finally {
    vi.unstubAllGlobals();
    scroll.mockRestore();
  }
});

it('a link in the page to the page itself keeps it open', async () => {
  await open('/page/W-116');
  await at('/page/W-116', plan);
  await router!.navigate({
    to: '/short/$prefix',
    params: { prefix: 'W-116' },
    search: { anchor: 'risks' },
  });
  await at('/page/W-116?anchor=risks', plan);
  expect(reads).toEqual([plan]);
});

it('a block a numbered link names keeps its place: the redirect leaves the scroll alone', async () => {
  for (const known of [true, false]) {
    await open('/page/', known);
    const commit = vi.spyOn(router!, 'commitLocation');
    await router!.navigate({
      to: '/short/$prefix',
      params: { prefix: 'W-116' },
      search: { anchor: `block-${thread}` },
      resetScroll: false,
    });
    await at(`/page/W-116?anchor=block-${thread}`, plan);
    expect(commit.mock.lastCall![0].resetScroll).toBe(false);
  }
});

it('Back and Forward return to the same pages, with and without a number', async () => {
  await open(`/page/${plan}`);
  await at('/page/W-116', plan);
  await router!.navigate({ to: '/pages/$pageId', params: { pageId: plain } });
  await at(`/page/${plain}`, plain);
  await router!.navigate({ to: '/pages/$pageId', params: { pageId: notes } });
  await at('/page/COLAB-7', notes);
  const length = history.length;
  history.back();
  await at(`/page/${plain}`, plain);
  history.back();
  await at('/page/W-116', plan);
  history.forward();
  await at(`/page/${plain}`, plain);
  history.forward();
  await at('/page/COLAB-7', notes);
  expect(history.length).toBe(length);
});

it('a link names a numbered page by its number and keeps its search and fragment', async () => {
  await open('/page/');
  const href = (path: string) => router!.history.createHref(path);
  expect(href(`/page/pages/${plan}?anchor=risks#t=${thread}`)).toBe(
    `/page/W-116?anchor=risks#t=${thread}`,
  );
  expect(href(`/page/pages/${plain}?anchor=risks`)).toBe(`/page/${plain}?anchor=risks`);
  expect(href('/page/short/10000000')).toBe('/page/10000000');
  expect(href('/page/topics/T-8F4A?anchor=risks')).toBe('/page/T-8F4A?anchor=risks');
  expect(href('/page/short/T-8F4A')).toBe('/page/T-8F4A');
  expect(href('/page/work/list')).toBe('/page/work/list');
});

it('an unknown number stays in the address and opens no page', async () => {
  await open('/page/W-999');
  await vi.waitFor(() => expect(router!.state.matches.at(-1)!.status).toBe('error'));
  expect(address()).toBe('/page/W-999');
  expect(reads).toEqual([]);
});

// A project's letter can be T, so a work number can be a topic's code too (#9479).
it('a number that a topic also has asks which, whatever this window has opened before', async () => {
  const topic = {
    pageId: notes,
    topicId: thread,
    code: 'T-1234',
    title: 'A topic',
    archived: false,
  };
  numbers[plan] = 'T-1234';
  const asks = () =>
    vi.waitFor(() => {
      const match = router!.state.matches.at(-1)!;
      expect([location.pathname, match.status, match.loaderData]).toMatchObject([
        '/page/T-1234',
        'success',
        { pages: [{ id: plan }], topics: [{ topicId: thread }] },
      ]);
    });
  try {
    for (const known of [true, false]) {
      await open('/page/T-1234', known, [topic]);
      await asks();
      expect(reads).toEqual([]);
    }
    // The page is known here, and still the address asks: on a link, after Back, and on a reload.
    await router!.navigate({ to: '/pages/$pageId', params: { pageId: plan } });
    await vi.waitFor(() => expect(shown()).toBe(plan));
    await router!.navigate({ to: '/pages/$pageId', params: { pageId: plain } });
    await at(`/page/${plain}`, plain);
    await router!.navigate({ to: '/short/$prefix', params: { prefix: 'T-1234' }, search: {} });
    await asks();
    history.back();
    await at(`/page/${plain}`, plain);
    history.forward();
    await asks();
    await open(address(), true, [topic]);
    await asks();
    // Without such a topic the number opens its page.
    await open('/page/T-1234', true, []);
    await at('/page/T-1234', plan);
  } finally {
    numbers[plan] = 'W-116';
  }
});

it.each([
  ['its code', 'T-200000', 'T-200000', 'T-200000'],
  ['a code from before, which is shorter', 'T-2000', 'T-2000', 'T-2000'],
  ['more of its ID', 't-20000000', 'T-200000', 'T-20000000'],
  ['its page number', 'COLAB-7', 'T-2000', 'T-200000'],
  ['its ID', notes, 'T-200000', 'T-200000'],
])('an archived topic opened by %s keeps a topic address (#9479)', async (_, by, code, end) => {
  archivedTopics[notes] = { page: plan, code };
  const topic = { pageId: notes, topicId: notes, code, title: 'Launch', archived: true };
  try {
    await open(`/page/${by}`, true, [topic]);
    await at(`/page/${end}`, notes);
    expect(reads).toEqual([notes]);
    // A place in it does not open it again, nor does the list that is read then change its name.
    location.hash = 'risks';
    await vi.waitFor(() => expect(router!.state.location.hash).toBe('risks'));
    expect([location.pathname, shown(), reads]).toEqual([`/page/${end}`, notes, [notes]]);
    await router!.navigate({ to: '/all' });
    await router!.navigate({ to: '/pages/$pageId', params: { pageId: notes } });
    await at(`/page/${end}`, notes);
    // The address is one that a reload opens.
    await open(address(), true, [topic]);
    await at(`/page/${end}`, notes);
    // Brought back as a page of its own, it is one with a number.
    delete archivedTopics[notes];
    await open(`/page/${notes}`, true, []);
    await at('/page/COLAB-7', notes);
  } finally {
    delete archivedTopics[notes];
  }
});

it.each([
  ['its page number', 'COLAB-7'],
  ['its ID', notes],
])(
  'an archived topic opened by %s has an address that no other topic has (#9479)',
  async (_, by) => {
    archivedTopics[notes] = { page: plan, code: 'T-2000' };
    const named = { title: 'Launch', archived: true };
    const topics = [
      { ...named, pageId: notes, topicId: notes, code: 'T-2000' },
      // Another one has exactly the digits that the first one's ID starts with.
      { ...named, pageId: plain, topicId: thread, code: 'T-200000', archived: false },
    ];
    const whole = `/page/T-${notes.replaceAll('-', '').toUpperCase()}`;
    try {
      await open(`/page/${by}`, true, topics);
      await at(whole, notes);
      await open(address(), true, topics);
      await at(whole, notes);
    } finally {
      delete archivedTopics[notes];
    }
  },
);
