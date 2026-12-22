import { createMemoryHistory } from '@tanstack/react-router';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import { localTransport } from '../src/transport.js';

afterEach(() => vi.unstubAllGlobals());

const id = (n: number) => `10000000-0000-4000-8000-00000000000${n}`;

it('keeps the open page and lets go of every page left behind', async () => {
  const location = new URL('http://localhost/');
  const history = { state: null, pushState() {}, replaceState() {} };
  const window = Object.assign(new EventTarget(), { location, history, scrollTo() {} });
  for (const [name, value] of Object.entries({ location, history, window, self: window }))
    vi.stubGlobal(name, value);
  vi.stubGlobal('document', new EventTarget());
  vi.stubGlobal('addEventListener', window.addEventListener.bind(window));
  const { createAppRouter } = await import('../src/router.js');
  const router = createAppRouter(
    localTransport(
      'Release fixture',
      [1, 2, 3].map((n) => ({
        id: id(n),
        title: `Page ${n}`,
        source: `<p>${n}</p>`,
        sharing: 'private' as const,
        layout: 'column' as const,
      })),
    ),
  );
  router.update({ ...router.options, history: createMemoryHistory({ initialEntries: ['/'] }) });
  const open = async (n: number) => {
    await router.navigate({ to: '/pages/$pageId', params: { pageId: id(n) } });
    await router.load();
    const match = router.state.matches.at(-1)!;
    expect(match).toMatchObject({ routeId: '/pages/$pageId', status: 'success' });
    return match;
  };
  const held = (match: { loaderData?: unknown }) =>
    (match.loaderData as { snapshot?: { title: string } }).snapshot?.title;
  const first = await open(1);
  expect(held(first)).toBe('Page 1');
  const second = await open(2);
  expect([held(first), held(second)]).toEqual([undefined, 'Page 2']);
  // Staying on the page, as a tab switch or an anchor does, keeps it.
  await router.navigate({ to: '/pages/$pageId', params: { pageId: id(2) }, hash: 'here' });
  await router.load();
  expect(held(second)).toBe('Page 2');
  const third = await open(3);
  expect([held(first), held(second), held(third)]).toEqual([undefined, undefined, 'Page 3']);
}, 15_000);
