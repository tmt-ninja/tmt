import type { BlockPlaces } from './block-places.js';
import type { BlockSelection } from './block-selection.js';
import { pageSearch } from './reading-link.js';

/** What a person left on a page: ids and places only, never text or anything drawn (#9145). */
export interface LeftPage {
  /** How far down the window was. */
  depth?: number;
  /** Where the blocks of a page of blocks stood: it goes back to a block, not to a depth. */
  blocks?: BlockPlaces;
  /** How high the frame of an HTML page was: that place exists before the frame measures itself. */
  frameHeight?: number;
  /** The open Comments panel: its thread, or none for its list. */
  discussion?: { thread: string | null; listing: boolean };
  selection?: BlockSelection;
  /** The text that was being typed in, and the caret's place in it. */
  caret?: { id: string; at: number; cell?: { table: string; column: string } };
}

/** The pages this window left, each for as long as it has a tab. Only a press on that tab gives a
 * page back as it was; a link, a first opening, Back and Forward do not (#9038). */
export class LeftPages {
  #open = new Set<string>();
  #pages = new Map<string, LeftPage>();
  #back?: { id: string; page: LeftPage };
  #routed?: string;

  /** The pages that have a tab now. What was kept of any other goes. */
  open(ids: readonly string[]) {
    this.#open = new Set(ids);
    for (const id of this.#pages.keys()) if (!this.#open.has(id)) this.#pages.delete(id);
  }
  /** Notes how a part of the page is left; a page without a tab is not kept. */
  note(id: string, part: LeftPage) {
    if (this.#open.has(id)) this.#pages.set(id, { ...this.#pages.get(id), ...part });
  }
  /** The next page to open: gone back to by its tab, or opened anew. */
  opening(id: string, back: boolean) {
    const page = back ? this.#pages.get(id) : undefined;
    this.#back = page && { id, page };
  }
  /** The page that this document was reloaded on. */
  reloaded(id: string, page: LeftPage) {
    this.#back = { id, page };
  }
  /** The router has placed the window for this page, and does not move it any more. It can say so of
   * the page before while the next one is on its way: that one keeps its place. */
  routed(id: string | undefined) {
    this.#routed = id;
  }
  /** The page has come and stands in its place. Before the router's turn that is not final: the
   * place is kept for it. */
  placed(id: string) {
    if (this.#routed !== id) return;
    this.take(id, 'depth');
    this.take(id, 'blocks');
  }
  /** Another page than the one pressed for is shown: nothing is given back. */
  shown(id: string | undefined) {
    if (this.#back?.id !== id) this.#back = undefined;
    this.#routed = undefined;
  }
  /** The person went on elsewhere since the press: the page may not take the keyboard from there, so
   * its selection and caret stay behind. */
  elsewhere() {
    if (!this.#back) return;
    const { id, page } = this.#back;
    this.#back = { id, page: { ...page, selection: undefined, caret: undefined } };
  }
  /** How the page on its way in was left, while it is gone back to. */
  back(id: string): LeftPage | undefined {
    return this.#back?.id === id ? this.#back.page : undefined;
  }
  /** Gives a part back once, so nothing that is drawn again later undoes what the person did since. */
  take<Part extends keyof LeftPage>(id: string, part: Part): LeftPage[Part] {
    const page = this.back(id);
    const value = page?.[part];
    if (page && value !== undefined) this.#back = { id, page: { ...page, [part]: undefined } };
    return value;
  }
}

export const leftPages = new LeftPages();

const RELOAD = 'tmt-colab-reload-place';
type Entry = { __TSR_key?: string } | null;
/** The address says where in the page it opens: at a thread, a block or a reading. An owner route
 * without a public address has the page itself in its fragment too (`ownerReadingHref`). */
const namesPlace = () =>
  [...new URLSearchParams(location.hash.slice(1)).keys()].some(
    (key) => key !== 'space' && key !== 'path',
  ) || Object.keys(pageSearch(Object.fromEntries(new URLSearchParams(location.search)))).length > 0;

/** Keeps where the page stands for a reload of this history entry (#9599). An address that names a
 * place opens there again instead. */
export function keepForReload(id: string, { depth, blocks, frameHeight }: LeftPage) {
  const key = (history.state as Entry)?.__TSR_key;
  if (!key || !depth || namesPlace()) return;
  const places = blocks && { ...blocks, sizes: [...blocks.sizes] };
  try {
    sessionStorage.setItem(RELOAD, JSON.stringify({ key, id, depth, frameHeight, blocks: places }));
  } catch {
    // Without storage the page opens at its top.
  }
}

/** The same address opened again keeps its history entry, yet it is an opening, not a reload. */
const openedAnew = () =>
  performance
    .getEntriesByType('navigation')
    .some((entry) => (entry as PerformanceNavigationTiming).type === 'navigate');

/** Gives the reloaded page back as it was left, once. */
export function takeReload(pages: LeftPages = leftPages) {
  try {
    const kept = sessionStorage.getItem(RELOAD);
    sessionStorage.removeItem(RELOAD);
    if (!kept || openedAnew() || namesPlace()) return;
    const { key, id, blocks, ...page } = JSON.parse(kept);
    if (key !== (history.state as Entry)?.__TSR_key) return;
    pages.reloaded(id, {
      ...page,
      blocks: blocks && { ...blocks, sizes: new Map(blocks.sizes) },
    });
  } catch {
    // What cannot be read is no place.
  }
}
