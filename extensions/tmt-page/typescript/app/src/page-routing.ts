import type { PageHint } from './reading-link.js';

/**
 * Where an open page sends the reader: a link inside the document or another page. The route's
 * implementation lives with the router; a page shown somewhere else supplies its own, so the page
 * itself never reaches for the router (#4192).
 */
export interface PageRouting {
  /** A link inside the document to a page route, optionally at one element of it. */
  open(route: string, anchor?: string): void;
  /** The address of a page, optionally at one reading or element (the work band and Needs you
   * link to these). */
  pageHref(pageId: string, hint?: PageHint): string;
}
