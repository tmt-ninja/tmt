/**
 * When a mockup's sandboxed frame may start (#7354 follow-up): near the viewport, a few at a time,
 * and not while the page scrolls. A page of many mockups otherwise cold-starts every sandbox at once
 * on open, and a start mid-scroll costs the scroll its frames. One observer watches every waiting
 * stage; a start holds its place until its frame draws or fails. A frame that has started stays
 * started: it keeps its state, its scroll and its export.
 */
export interface StartQueue {
  /** Wait for `node` to come near the viewport and a free place; `start` receives the `done` to
   * call once the frame has drawn or failed. The returned function gives the request up. */
  request(node: Element, start: (done: () => void) => void): () => void;
}

interface Waiter {
  node: Element;
  near: boolean;
  start(done: () => void): void;
}

/**
 * `observe` reports each watched node's nearness; `limit` is how many may start at once; `ready`
 * says whether a start may happen now, and when it may not, calls `resume` once it may.
 */
export function createStartQueue(
  observe: (changed: (node: Element, near: boolean) => void) => {
    watch(node: Element): void;
    unwatch(node: Element): void;
  },
  limit: () => number,
  ready: (resume: () => void) => boolean = () => true,
): StartQueue {
  const waiting = new Map<Element, Waiter>();
  let running = 0;
  const pump = () => {
    if (running >= limit() || !ready(pump)) return;
    for (const waiter of waiting.values()) {
      if (running >= limit()) return;
      if (!waiter.near) continue;
      waiting.delete(waiter.node);
      watcher.unwatch(waiter.node);
      running++;
      let held = true;
      waiter.start(() => {
        if (!held) return;
        held = false;
        running--;
        pump();
      });
    }
  };
  const watcher = observe((node, near) => {
    const waiter = waiting.get(node);
    if (!waiter) return;
    waiter.near = near;
    pump();
  });
  return {
    request(node, start) {
      const waiter: Waiter = { node, near: false, start };
      waiting.set(node, waiter);
      watcher.watch(node);
      return () => {
        if (waiting.get(node) !== waiter) return;
        waiting.delete(node);
        watcher.unwatch(node);
      };
    },
  };
}

/**
 * The nearest ancestor that scrolls `node` up and down, or null for the document. A box that only
 * scrolls sideways computes `overflow-y: auto` as well; taken as the root, it held every stage
 * near, so every frame started at once after the page opened.
 */
export function scrollerOf(node: Element): Element | null {
  for (let parent = node.parentElement; parent; parent = parent.parentElement) {
    const overflow = getComputedStyle(parent).overflowY;
    if (
      (overflow === 'auto' || overflow === 'scroll' || overflow === 'overlay') &&
      parent.scrollHeight > parent.clientHeight
    )
      return parent;
  }
  return null;
}

/** How long the page must stop scrolling before a frame starts. */
const SCROLL_SETTLE_MS = 150;

/** Whether no scroll has happened for a moment; `resume` runs once the page settles. */
function scrollSettled(): (resume: () => void) => boolean {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let resumes: (() => void)[] = [];
  let listening = false;
  const settle = () => {
    timer = undefined;
    const due = resumes;
    resumes = [];
    for (const resume of due) resume();
  };
  return (resume) => {
    if (!listening && typeof document !== 'undefined') {
      listening = true;
      // Scroll events do not bubble; capturing on the document hears every scroller.
      document.addEventListener(
        'scroll',
        () => {
          clearTimeout(timer);
          timer = setTimeout(settle, SCROLL_SETTLE_MS);
        },
        { capture: true, passive: true },
      );
    }
    if (timer === undefined) return true;
    if (!resumes.includes(resume)) resumes.push(resume);
    return false;
  };
}

/**
 * The page's queue: within 600px of what its scroller shows, two at a time, one at phone width,
 * once scrolling has stopped.
 * Each scroller gets its own observer: a margin on the document's viewport does not reach past a
 * scrolling ancestor's clip, so a page that scrolls in a box would start only what is in view.
 */
export const mockupStarts: StartQueue = createStartQueue(
  (changed) => {
    if (typeof IntersectionObserver !== 'function')
      // Without an observer (an old engine), every stage counts as near.
      return { watch: (node) => changed(node, true), unwatch: () => {} };
    const observers = new Map<Element | null, IntersectionObserver>();
    const watched = new Map<Element, IntersectionObserver>();
    const report = (entries: IntersectionObserverEntry[]) => {
      for (const entry of entries) changed(entry.target, entry.isIntersecting);
    };
    return {
      watch(node) {
        const root = scrollerOf(node);
        let observer = observers.get(root);
        if (!observer) {
          observer = new IntersectionObserver(report, { root, rootMargin: '600px 0px' });
          observers.set(root, observer);
        }
        watched.set(node, observer);
        observer.observe(node);
      },
      unwatch(node) {
        watched.get(node)?.unobserve(node);
        watched.delete(node);
      },
    };
  },
  () => (globalThis.matchMedia?.('(max-width: 600px)').matches ? 1 : 2),
  scrollSettled(),
);
