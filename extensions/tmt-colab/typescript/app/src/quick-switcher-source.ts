import { isDesignSystemPage } from './design-system-pages.js';
import { useEffect, useMemo, useSyncExternalStore } from 'react';
import { readRecentlyOpened } from './recently-opened.js';
import type { PageSummary, PageTransport } from './transport.js';

/** What a quick switcher can show: nothing while closed, then the page list and the device's
 * recently opened pages. `failed` only when the list could not be read and there is nothing to show. */
export type SwitcherSource =
  | { state: 'idle' }
  | { state: 'loading' }
  | { state: 'ready'; pages: readonly PageSummary[]; opened: ReadonlyMap<string, number> }
  | { state: 'failed' };

const IDLE: SwitcherSource = { state: 'idle' };
const LOADING: SwitcherSource = { state: 'loading' };
const FAILED: SwitcherSource = { state: 'failed' };
type Cached = Extract<SwitcherSource, { state: 'ready' }>;

/** The last list read per transport and space, so the next opening shows it at once. */
const cache = new WeakMap<PageTransport, Map<string | undefined, Cached>>();

const NO_OPENED: ReadonlyMap<string, number> = new Map();
/** The list this transport and space last loaded (the space home), without reading anything. */
export function rememberedPages(
  transport: PageTransport,
  space: string | undefined,
): readonly PageSummary[] | undefined {
  return cache.get(transport)?.get(space)?.pages;
}
/** Readers of the remembered list that never read it themselves (the shell's module menu). */
const rememberedListeners = new Set<() => void>();
export function onRememberedPages(listener: () => void): () => void {
  rememberedListeners.add(listener);
  return () => void rememberedListeners.delete(listener);
}
/**
 * A list this transport and space already loaded elsewhere (the space home), so a switcher opened
 * before it ever read one still shows it at once. The opened pages stay what a switcher last read,
 * or none yet. Design-system pages belong to the Design tab (#5866): the remembered list, and so
 * the menu's counts and every watcher, never holds them. After a write the owner lists the
 * written page without a summary until it has refolded it (`stateError: 'page-unavailable'`); the
 * list keeps that page's last summary meanwhile, so its team, parent and progress never blink out.
 */
export function rememberPages(
  transport: PageTransport,
  space: string | undefined,
  listed: readonly PageSummary[],
) {
  const last = new Map(
    (cache.get(transport)?.get(space)?.pages ?? []).map((page) => [page.id, page.summary]),
  );
  const pages = listed
    .filter((page) => !isDesignSystemPage(page))
    .map((page) => {
      const kept = !page.summary && page.stateError === 'page-unavailable' && last.get(page.id);
      return kept ? { ...page, summary: kept } : page;
    });
  let spaces = cache.get(transport);
  if (!spaces) cache.set(transport, (spaces = new Map()));
  spaces.set(space, { state: 'ready', pages, opened: spaces.get(space)?.opened ?? NO_OPENED });
  for (const listener of rememberedListeners) listener();
  watchers
    .get(transport)
    ?.get(space)
    ?.forEach((watcher) => watcher(pages));
}
/** Nothing of the space stays once this browser may not open it any more (#8762). */
export function forgetPages(transport: PageTransport) {
  if (cache.delete(transport)) for (const listener of rememberedListeners) listener();
}
const watchers = new WeakMap<
  PageTransport,
  Map<string | undefined, Set<(pages: readonly PageSummary[]) => void>>
>();
/** Calls `watcher` with each list this transport and space remembers from now on, so a view that
 * only shows the list's data follows a read another view makes instead of making its own. */
export function watchRememberedPages(
  transport: PageTransport,
  space: string | undefined,
  watcher: (pages: readonly PageSummary[]) => void,
): () => void {
  let spaces = watchers.get(transport);
  if (!spaces) watchers.set(transport, (spaces = new Map()));
  let set = spaces.get(space);
  if (!set) spaces.set(space, (set = new Set()));
  set.add(watcher);
  return () => {
    set.delete(watcher);
    // A space nobody watches keeps no empty set, unless a later watcher already replaced it.
    if (set.size === 0 && spaces.get(space) === set) spaces.delete(space);
  };
}

/**
 * One switcher's read of the owner list, for one transport and space. `open()` starts a read and
 * `close()` ends it: a result that arrives after a close, a reopen or a new store is dropped. A
 * cached list is shown immediately and refreshed in the background; a refresh that fails keeps it.
 */
export class SwitcherSourceStore {
  #snapshot: SwitcherSource = IDLE;
  #generation = 0;
  #listeners = new Set<() => void>();
  constructor(
    private readonly transport: PageTransport,
    private readonly space: string | undefined,
    private readonly readOpened: typeof readRecentlyOpened = readRecentlyOpened,
  ) {}
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => void this.#listeners.delete(listener);
  };
  getSnapshot = () => this.#snapshot;
  /** What the first render of an open switcher shows: the cached list, else loading. The same
   * object until the cache changes. */
  initial(): SwitcherSource {
    return cache.get(this.transport)?.get(this.space) ?? LOADING;
  }
  #set(next: SwitcherSource) {
    if (next === this.#snapshot) return;
    this.#snapshot = next;
    for (const listener of this.#listeners) listener();
  }
  open() {
    const generation = ++this.#generation;
    this.#set(this.initial());
    void (async () => {
      const [list, opened] = await Promise.allSettled([
        this.transport.spaceHome(),
        this.readOpened(this.space),
      ]);
      if (generation !== this.#generation) return;
      if (list.status === 'fulfilled') {
        rememberPages(this.transport, this.space, list.value.pages);
        const ready: Cached = {
          state: 'ready',
          pages: rememberedPages(this.transport, this.space)!,
          opened: opened.status === 'fulfilled' ? opened.value : NO_OPENED,
        };
        cache.get(this.transport)!.set(this.space, ready);
        this.#set(ready);
      } else if (this.#snapshot.state !== 'ready') this.#set(FAILED);
    })();
  }
  close() {
    this.#generation++;
    this.#set(IDLE);
  }
}

/**
 * The data a quick switcher ranks. While `open` is false it is `idle` and reads nothing. Opening
 * reads the page list and the recently opened pages again; the first render after opening already
 * shows the cached list when there is one. A change of `transport` or `space` starts a new read.
 */
export function useSwitcherSource(
  open: boolean,
  transport: PageTransport,
  space: string | undefined,
): SwitcherSource {
  const store = useMemo(() => new SwitcherSourceStore(transport, space), [transport, space]);
  useEffect(() => {
    if (!open) return;
    store.open();
    return () => store.close();
  }, [open, store]);
  const snapshot = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);
  if (!open) return IDLE;
  return snapshot.state === 'idle' ? store.initial() : snapshot;
}
