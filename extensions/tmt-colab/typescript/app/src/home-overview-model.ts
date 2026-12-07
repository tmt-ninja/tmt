import { needsYou } from './list-stage.js';
import type { PageSummary } from './transport.js';

/** How many recently updated pages Home shows, one card per column. */
export const HOME_RECENT = 3;

export type HomeGreeting = 'morning' | 'afternoon' | 'evening';

/** What Home shows (n3, #7113), taken only from the page list Home already reads. */
export interface HomeOverview {
  greeting: HomeGreeting;
  /** Active pages that need the reader: waiting ones first, then the most recently updated. */
  needs: PageSummary[];
  /** How many of `needs` have an item waiting on the reader's answer. */
  waiting: number;
  /** The most recently updated active pages, newest first. */
  recent: PageSummary[];
}

export function homeGreeting(now: Date): HomeGreeting {
  const hour = now.getHours();
  return hour >= 5 && hour < 12 ? 'morning' : hour >= 12 && hour < 18 ? 'afternoon' : 'evening';
}

const updated = (page: PageSummary) => page.lastUpdateAtMs ?? -Infinity;
const newestFirst = (a: PageSummary, b: PageSummary) => updated(b) - updated(a);

export function homeOverview(pages: readonly PageSummary[], now: Date): HomeOverview {
  const active = pages.filter((page) => !page.archived && page.pageType !== 'shell');
  const needs = active
    .filter(needsYou)
    .sort(
      (a, b) => Number(!!b.summary?.waiting) - Number(!!a.summary?.waiting) || newestFirst(a, b),
    );
  return {
    greeting: homeGreeting(now),
    needs,
    waiting: needs.filter((page) => page.summary?.waiting).length,
    recent: [...active].sort(newestFirst).slice(0, HOME_RECENT),
  };
}
