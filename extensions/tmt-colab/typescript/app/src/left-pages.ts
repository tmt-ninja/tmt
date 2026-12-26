import type { BlockPlaces } from './block-places.js';
import type { BlockSelection } from './block-selection.js';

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
  /** Another page than the one pressed for is shown: nothing is given back. */
  shown(id: string | undefined) {
    if (this.#back?.id !== id) this.#back = undefined;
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
