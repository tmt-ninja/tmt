import { expect, it } from 'vite-plus/test';
import { createStartQueue, isPageScroll, watchPerScroller } from '../src/mockup-start-queue.js';

/** A queue over a hand-driven observer: `near` moves a node into or out of the start margin. */
function queue(limit = 2) {
  const watched = new Set<Element>();
  let changed!: (node: Element, near: boolean) => void;
  // A hand-driven scroll: while it runs, no stage starts; settling resumes the queue.
  let scrolling = false;
  let resume: (() => void) | undefined;
  const starts = createStartQueue(
    (report) => {
      changed = report;
      return { watch: (node) => watched.add(node), unwatch: (node) => watched.delete(node) };
    },
    () => limit,
    (next) => {
      if (scrolling) resume = next;
      return !scrolling;
    },
  );
  const started: { node: Element; done(): void }[] = [];
  const request = (node: Element) => starts.request(node, (done) => started.push({ node, done }));
  const near = (node: Element, value = true) => changed(node, value);
  const scroll = () => (scrolling = true);
  const settle = () => {
    scrolling = false;
    resume?.();
  };
  return { request, near, started, watched, scroll, settle };
}
const node = (name: string) => ({ name }) as unknown as Element;

it('starts only stages near the viewport, two at a time, the next once one has drawn', () => {
  const q = queue(2);
  const [a, b, c, far] = ['a', 'b', 'c', 'far'].map(node);
  for (const stage of [a!, b!, c!, far!]) q.request(stage);
  expect(q.started).toEqual([]);
  for (const stage of [a!, b!, c!]) q.near(stage);
  expect(q.started.map((entry) => entry.node)).toEqual([a, b]);
  // A started stage is no longer watched: it stays started out of view.
  expect(q.watched.has(a!)).toBe(false);
  q.started[0]!.done();
  // Done twice frees one place, never two.
  q.started[0]!.done();
  expect(q.started.map((entry) => entry.node)).toEqual([a, b, c]);
  // B and C hold both places: a stage coming near now waits for one of them.
  q.near(far!);
  expect(q.started.map((entry) => entry.node)).toEqual([a, b, c]);
  expect(q.watched.has(far!)).toBe(true);
});

it('passes over a stage that moved away again, starts one at phone width, and forgets a cancelled one', () => {
  const q = queue(1);
  const [a, b, c] = ['a', 'b', 'c'].map(node);
  q.request(a!);
  const cancelB = q.request(b!);
  q.request(c!);
  q.near(a!);
  q.near(b!);
  q.near(c!);
  expect(q.started.map((entry) => entry.node)).toEqual([a]);
  // B scrolled away before a place came free: C, still near, goes first.
  q.near(b!, false);
  q.started[0]!.done();
  expect(q.started.map((entry) => entry.node)).toEqual([a, c]);
  cancelB();
  expect(q.watched.has(b!)).toBe(false);
  q.near(b!);
  q.started[1]!.done();
  expect(q.started.map((entry) => entry.node)).toEqual([a, c]);
});

it('starts no stage while the page scrolls, and the near ones once it settles', () => {
  const q = queue(2);
  const [a, b, c] = ['a', 'b', 'c'].map(node);
  for (const stage of [a!, b!, c!]) q.request(stage);
  q.scroll();
  q.near(a!);
  q.near(b!);
  expect(q.started).toEqual([]);
  q.settle();
  expect(q.started.map((entry) => entry.node)).toEqual([a, b]);
  // A finished frame frees a place mid-scroll; the next start still waits for the scroll to end.
  q.near(c!);
  q.scroll();
  q.started[0]!.done();
  expect(q.started.map((entry) => entry.node)).toEqual([a, b]);
  q.settle();
  expect(q.started.map((entry) => entry.node)).toEqual([a, b, c]);
});

it('keeps one observer per scroller and drops it with its last node, so a removed scroller is not held', () => {
  const alive = new Map<Element | null, Set<Element>>();
  let made = 0;
  let reportTo!: IntersectionObserverCallback;
  const near: [Element, boolean][] = [];
  const page = node('page');
  const box = node('box');
  const rootOf = new Map<Element, Element | null>();
  const watch = watchPerScroller(
    (stage, value) => near.push([stage, value]),
    (root, report) => {
      made += 1;
      reportTo = report;
      const nodes = new Set<Element>();
      alive.set(root, nodes);
      return {
        observe: (stage) => nodes.add(stage),
        unobserve: (stage) => nodes.delete(stage),
        disconnect: () => alive.delete(root),
      };
    },
    (stage) => rootOf.get(stage) ?? null,
  );
  const [a, b, c] = ['a', 'b', 'c'].map(node);
  rootOf.set(a!, page).set(b!, page).set(c!, box);
  for (const stage of [a!, b!, c!]) watch.watch(stage);
  expect(made).toBe(2);
  expect([...alive.keys()]).toEqual([page, box]);
  reportTo([{ target: c!, isIntersecting: true } as IntersectionObserverEntry], {} as never);
  expect(near).toEqual([[c, true]]);
  watch.unwatch(a!);
  expect([...alive.keys()]).toEqual([page, box]);
  watch.unwatch(b!);
  expect([...alive.keys()]).toEqual([box]);
  // The scroller's next stage gets a fresh observer; giving a stage up twice changes nothing.
  watch.unwatch(b!);
  watch.watch(a!);
  expect(made).toBe(3);
  expect([...alive.get(page)!]).toEqual([a]);
});

it('ignores horizontal mockup-well scroll events when gating page scroll settle (#8043)', () => {
  const well = { classList: { contains: (name: string) => name === 'tmt-block-mockup-well' } };
  const page = { classList: { contains: () => false } };
  expect(isPageScroll(well as unknown as EventTarget)).toBe(false);
  expect(isPageScroll(page as unknown as EventTarget)).toBe(true);
  expect(isPageScroll(null)).toBe(true);
});

it('reports an already-visible stage near synchronously while off-screen stages wait (#8064)', () => {
  const near: [Element, boolean][] = [];
  const scroller = {
    getBoundingClientRect: () => ({
      top: 0,
      left: 0,
      bottom: 900,
      right: 1440,
      width: 1440,
      height: 900,
    }),
  } as unknown as Element;
  const visible = {
    getBoundingClientRect: () => ({
      top: 100,
      left: 200,
      bottom: 300,
      right: 600,
      width: 400,
      height: 200,
    }),
  } as unknown as Element;
  const far = {
    getBoundingClientRect: () => ({
      top: 3000,
      left: 200,
      bottom: 3200,
      right: 600,
      width: 400,
      height: 200,
    }),
  } as unknown as Element;
  const watch = watchPerScroller(
    (stage, value) => near.push([stage, value]),
    () => ({ observe() {}, unobserve() {}, disconnect() {} }),
    () => scroller,
  );
  watch.watch(visible);
  watch.watch(far);
  expect(near).toEqual([[visible, true]]);
});
