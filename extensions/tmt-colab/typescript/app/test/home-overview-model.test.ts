import { expect, it } from 'vite-plus/test';
import type { PageSummary } from '../src/transport.js';
import { HOME_RECENT, homeGreeting, homeOverview } from '../src/home-overview-model.js';

const now = new Date(2026, 11, 5, 9, 30);
const page = (
  id: string,
  minutesAgo: number | null,
  extra: Partial<PageSummary> & { waiting?: boolean; status?: string } = {},
): PageSummary => {
  const { waiting, status, ...rest } = extra;
  return {
    id,
    title: id,
    sharing: 'private',
    retentionDays: null,
    expiresAtMs: null,
    warnings: [],
    lastUpdateAtMs: minutesAgo === null ? null : now.getTime() - minutesAgo * 60_000,
    summary:
      waiting === undefined && status === undefined
        ? undefined
        : ({ comments: 0, needsYou: 0, waiting: !!waiting, status } as PageSummary['summary']),
    ...rest,
  };
};

it('greets by the local hour', () => {
  expect(homeGreeting(new Date(2026, 11, 5, 4, 59))).toBe('evening');
  expect(homeGreeting(new Date(2026, 11, 5, 5, 0))).toBe('morning');
  expect(homeGreeting(new Date(2026, 11, 5, 11, 59))).toBe('morning');
  expect(homeGreeting(new Date(2026, 11, 5, 12, 0))).toBe('afternoon');
  expect(homeGreeting(new Date(2026, 11, 5, 18, 0))).toBe('evening');
});

it('lists active pages that need you, waiting ones first, each newest first', () => {
  const overview = homeOverview(
    [
      page('needs-old', 50, { status: 'needs-you' }),
      page('waiting-old', 40, { waiting: true }),
      page('quiet', 1, { waiting: false, status: 'discussing' }),
      page('needs-new', 5, { status: 'needs-you' }),
      page('waiting-new', 30, { waiting: true }),
      page('archived', 2, { waiting: true, archived: true }),
      page('shell', 3, { waiting: true, pageType: 'shell' }),
      page('unsummarized', 4),
    ],
    now,
  );
  expect(overview.greeting).toBe('morning');
  expect(overview.needs.map((p) => p.id)).toEqual([
    'waiting-new',
    'waiting-old',
    'needs-new',
    'needs-old',
  ]);
  expect(overview.waiting).toBe(2);
});

it('shows the three most recently updated active pages, an unknown update time last', () => {
  const overview = homeOverview(
    [
      page('unknown', null),
      page('a', 10),
      page('archived', 0, { archived: true }),
      page('b', 1),
      page('c', 100),
      page('d', 5),
    ],
    now,
  );
  expect(HOME_RECENT).toBe(3);
  expect(overview.recent.map((p) => p.id)).toEqual(['b', 'd', 'a']);
  expect(homeOverview([page('unknown', null), page('a', 10)], now).recent.map((p) => p.id)).toEqual(
    ['a', 'unknown'],
  );
});

it('an empty space has nothing to show', () => {
  expect(homeOverview([], now)).toEqual({ greeting: 'morning', needs: [], waiting: 0, recent: [] });
});
