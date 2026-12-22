import { createMemoryHistory } from '@tanstack/react-router';
import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test';
import { localTransport, type PageTransport } from '../src/transport.js';

const id = (n: number) => `10000000-0000-4000-8000-00000000000${n}`;
let transport: PageTransport;
let router: ReturnType<typeof import('../src/router.js').createAppRouter>;

beforeEach(async () => {
  const location = new URL('http://localhost/');
  const history = { state: null, pushState() {}, replaceState() {} };
  const window = Object.assign(new EventTarget(), { location, history, scrollTo() {} });
  for (const [name, value] of Object.entries({ location, history, window, self: window }))
    vi.stubGlobal(name, value);
  vi.stubGlobal('document', new EventTarget());
  vi.stubGlobal('addEventListener', window.addEventListener.bind(window));
  const { createAppRouter } = await import('../src/router.js');
  transport = localTransport(
    'Release fixture',
    [1, 2, 3].map((n) => ({
      id: id(n),
      title: `Page ${n}`,
      source: `<p>${n}</p>`,
      sharing: 'private' as const,
      layout: 'column' as const,
    })),
  );
  router = createAppRouter(transport);
  router.update({ ...router.options, history: createMemoryHistory({ initialEntries: ['/'] }) });
}, 15_000);
afterEach(() => {
  router.history.destroy();
  vi.unstubAllGlobals();
});

const go = (n: number, hash?: string) =>
  router.navigate({ to: '/pages/$pageId', params: { pageId: id(n) }, ...(hash && { hash }) });
const shown = () => router.state.matches.at(-1)!;
/** The title of the page a match still holds. */
const held = (match: { loaderData?: unknown }) =>
  (match.loaderData as { snapshot?: { title: string } } | undefined)?.snapshot?.title;
async function open(n: number, hash?: string) {
  await go(n, hash);
  await router.load();
  expect(shown()).toMatchObject({ params: { pageId: id(n) }, status: 'success' });
  return shown();
}

it('keeps the open page and lets go of every page left behind', async () => {
  const first = await open(1);
  expect(held(first)).toBe('Page 1');
  const second = await open(2);
  expect([held(first), held(second)]).toEqual([undefined, 'Page 2']);
  // Staying on the page, as an anchor does, keeps it.
  await open(2, 'here');
  expect([held(second), held(shown())]).toEqual(['Page 2', 'Page 2']);
  const third = await open(3);
  expect([held(first), held(second), held(third)]).toEqual([undefined, undefined, 'Page 3']);
});

it('Back and Forward load a page just left again', async () => {
  const load = vi.spyOn(transport, 'page');
  const first = await open(1);
  await open(2);
  for (const [move, n] of [
    ['back', 1],
    ['forward', 2],
  ] as const) {
    router.history[move]();
    await router.load();
    expect(shown()).toMatchObject({ params: { pageId: id(n) }, status: 'success' });
    expect(held(shown())).toBe(`Page ${n}`);
  }
  expect(held(first)).toBeUndefined();
  expect(load.mock.calls.map(([page]) => page)).toEqual([id(1), id(2), id(1), id(2)]);
});

/** Holds the next load of a page until the test settles it. */
function holdNext() {
  const read = transport.page;
  let settle!: (failure?: Error) => void;
  const gate = new Promise<void>((resolve, reject) => {
    settle = (failure) => (failure ? reject(failure) : resolve());
  });
  const load = vi.spyOn(transport, 'page').mockImplementationOnce(async (...args) => {
    await gate;
    return read(...args);
  });
  return { settle, started: () => vi.waitFor(() => expect(load).toHaveBeenCalled()) };
}

it('keeps the page on screen while the next one loads, and when the reader stays after all', async () => {
  const first = await open(1);
  const next = holdNext();
  void go(2);
  await next.started();
  expect(held(first)).toBe('Page 1');
  await open(1);
  expect(held(shown())).toBe('Page 1');
  next.settle();
  await router.load();
  expect(shown().params).toEqual({ pageId: id(1) });
  expect(held(shown())).toBe('Page 1');
});

it('keeps the page on screen until a failed load replaces it, and Back opens it again', async () => {
  const first = await open(1);
  const next = holdNext();
  const left = go(2);
  await next.started();
  expect(held(first)).toBe('Page 1');
  next.settle(new Error('Page unavailable'));
  await left;
  expect(router.state.matches.some((match) => match.status === 'error')).toBe(true);
  router.history.back();
  await router.load();
  expect(shown()).toMatchObject({ params: { pageId: id(1) }, status: 'success' });
  expect(held(shown())).toBe('Page 1');
});

it('a loader rerun on the open page never empties the page in use', async () => {
  const first = await open(1);
  const next = holdNext();
  const rerun = router.invalidate();
  await next.started();
  expect([held(first), held(shown())]).toEqual(['Page 1', 'Page 1']);
  next.settle();
  await rerun;
  expect(shown()).toMatchObject({ params: { pageId: id(1) }, status: 'success' });
  expect(held(shown())).toBe('Page 1');
});
