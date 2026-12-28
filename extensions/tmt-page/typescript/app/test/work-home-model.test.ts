import { expect, it } from 'vite-plus/test';
import sectionVectors from '../../../contracts/vectors/sections-v1.json';
import { blockTree } from '../src/block-projection.js';
import type { BlockEntry } from '../src/blocks.js';
import { activity } from '../src/bootstrap.js';
import type { PageSummary } from '../src/transport.js';
import {
  activityOwners,
  byTodoAttention,
  doneChart,
  inProgress,
  waitingQuestionPages,
  overview,
  projectSections,
  recentlyDone,
  workItems,
} from '../src/work-home-model.js';
import {
  htmlOutlineSections,
  liveSections,
  outlineSectionCounts,
  sectionCountLabels,
  pageTodoGroups,
  sectionMark,
  sectionProgress,
  sectionTotals,
  stuckSection,
} from '../src/section-view.js';

const DAY = 86_400_000;
const now = new Date(2026, 10, 17, 15, 0).getTime();
let n = 0;
function page(
  status: string,
  extra: Omit<Partial<PageSummary>, 'summary'> & { summary?: Record<string, unknown> } = {},
) {
  n += 1;
  return {
    id: `p${n}`,
    title: `Page ${n}`,
    sharing: 'private',
    lastUpdateAtMs: now - n * 60_000,
    projects: [],
    ...extra,
    summary: { comments: 0, waiting: false, needsYou: 0, status, ...extra.summary },
  } as PageSummary;
}

it('sorts question-only Work rows by age and then stable title', () => {
  const waiting = (title: string, askedAtMs?: number, extra: Partial<PageSummary> = {}) =>
    page('working', {
      ...extra,
      title,
      summary: { waitingQuestion: { count: 2, prompt: 'Which choice?', askedAtMs } },
    });
  const rows = [
    waiting('Zebra'),
    waiting('B dated', now - DAY),
    waiting('Alpha'),
    waiting('A oldest', now - 2 * DAY),
    waiting('Archived', now - 3 * DAY, { archived: true }),
    waiting('Shell', now - 3 * DAY, { pageType: 'shell' }),
    page('needs-you', { title: 'Mixed waiting', summary: { waiting: true, needsYou: 3 } }),
    page('blocked', { title: 'Only blocked' }),
  ];
  expect(waitingQuestionPages(rows).map(({ page }) => page.title)).toEqual([
    'A oldest',
    'B dated',
    'Alpha',
    'Zebra',
  ]);
});

it('validates bounded Work question data without changing the mixed waiting count', () => {
  const summary = { comments: 0, waiting: true, needsYou: 4 };
  const question = { count: 2, prompt: 'Which option?', asker: 'gui-lead', askedAtMs: 123 };
  expect(() => activity({ ...summary, waitingQuestion: question })).not.toThrow();
  expect(() =>
    activity({ ...summary, waitingQuestion: { count: 1, prompt: 'Legacy prompt' } }),
  ).not.toThrow();
  for (const bad of [
    { ...question, count: 0 },
    { ...question, count: 51 },
    { ...question, prompt: 'a'.repeat(201) },
    { ...question, prompt: 'First\nsecond' },
    { ...question, askedAtMs: -1 },
    { ...question, asker: 'a'.repeat(65) },
    { ...question, asker: 'two\nlines' },
    { ...question, extra: true },
  ]) {
    expect(() => activity({ ...summary, waitingQuestion: bad })).toThrow();
  }
});

it('lists trackers and working pages, prioritizing waiting sections over newest activity', () => {
  const tracker = (id: string, state: string, lastUpdateAtMs: number) =>
    page('blocked', {
      id,
      lastUpdateAtMs,
      summary: { sections: [{ id: 'one', title: 'Review', level: 2, done: 0, total: 1, state }] },
    });
  const working = page('working', { id: 'working', lastUpdateAtMs: now });
  const recent = tracker('recent', 'working', now - 1);
  const waiting = tracker('waiting', 'needs-you', now - 3);
  const olderWaiting = tracker('older waiting', 'needs-you', now - 4);
  const excluded = [
    page('blocked', { id: 'blocked without sections', lastUpdateAtMs: now }),
    page('working', { id: 'archived', archived: true, lastUpdateAtMs: now }),
    page('done', {
      id: 'finished tracker',
      lastUpdateAtMs: now,
      summary: { sections: recent.summary?.sections },
    }),
  ];
  const rows = workItems([recent, olderWaiting, ...excluded, working, waiting]);
  expect(inProgress(rows).map(({ pageId }) => pageId)).toEqual([
    'waiting',
    'older waiting',
    'working',
    'recent',
  ]);
});

it('keeps page counts separate and lists only open numbered to-dos that are assigned or awaiting the owner', () => {
  const pages = [
    page('working', {
      summary: {
        todos: [
          { id: 'a', text: 'Reply', checked: false, number: 'C-2', assignee: 'gui-2' },
          { id: 'b', text: 'Line', checked: true },
          {
            id: 'c',
            text: 'Ship',
            checked: true,
            number: 'C-3',
            doneAtMs: now - 1,
            assignee: 'gui-3',
          },
          { id: 'd', text: 'Someday', checked: false, number: 'C-4' },
          { id: 'h', text: 'Old Ask', checked: true, number: 'C-8', ask: 'needs-you' },
          {
            id: 'i',
            text: 'Released PR',
            checked: false,
            number: 'C-9',
            assignee: 'gui-3',
            pullStatus: 'done',
          },
          {
            id: 'j',
            text: 'Checked with CI still pending',
            checked: true,
            number: 'C-10',
            assignee: 'gui-3',
            pullStatus: 'waiting-ci',
          },
          // To-dos an Ask made read the Ask's state.
          { id: 'e', text: 'Asked', checked: false, number: 'C-5', assignee: 'gui-4', ask: 'sent' },
          {
            id: 'f',
            text: 'Replied',
            checked: false,
            number: 'C-6',
            ask: 'needs-you',
            pullStatus: 'blocked',
          },
          {
            id: 'g',
            text: 'Handled',
            checked: false,
            number: 'C-7',
            assignee: 'gui-4',
            ask: 'answered',
          },
        ],
      },
    }),
    page('done', { archived: true }),
    { id: 'x', title: 'No summary', sharing: 'private' } as PageSummary,
  ];
  const pageItems = workItems(pages);
  expect(overview(pageItems).open).toBe(1);
  expect(doneChart(pageItems, 'week', now).total).toBe(0);
  expect(projectSections(pageItems, [], now)[0].open).toHaveLength(1);
  expect(recentlyDone(pageItems, 10)).toEqual([]);
  const items = workItems(pages, 'todos');
  expect(items.map((item) => [item.key.split(':')[1], item.status])).toEqual([
    ['a', 'discussing'],
    ['e', 'working'],
    ['f', 'needs-you'],
    ['g', 'working'],
  ]);
  expect(items.find((item) => item.key.endsWith(':g'))?.next).toBe('Answered');
  expect([...items].sort(byTodoAttention)[0]).toMatchObject({
    blockId: 'f',
    pageTitle: pages[0].title,
  });
  expect(workItems(pages, 'order').find((item) => item.blockId === 'd')).toBeDefined();
});

it('carries the counted sections of a page as its one number, bar and stuck section (#6619)', () => {
  const sections = [
    { id: 'a', title: 'Plan', level: 2, done: 3, total: 3, state: 'done' },
    { id: 'b', title: 'Build', level: 3, done: 1, total: 2, state: 'waiting-ci' },
    { id: 'c', title: 'Ask', level: 2, done: 0, total: 3, state: 'needs-you' },
    { id: 'e', title: 'Later', level: 2, done: 0, total: 2, state: 'not-started' },
  ] as const;
  const [item] = workItems([page('working', { summary: { sections } })]);
  expect(item.sections).toEqual(sections);
  expect(sectionTotals(item.sections!)).toEqual({ done: 1, total: 4 });
  expect(
    item.sections!.map((section) => [sectionMark(section).shape, sectionMark(section).count]),
  ).toEqual([
    ['dot', '3/3'],
    ['half', '1/2 · Waiting on a PR'],
    ['target', '0/3 · Needs you'],
    ['ring', '0/2'],
  ]);
  // The page outline and headings draw the same sections as one continuous bar (#6997): its share of
  // checked to-dos, whole in the waiting tone for a section that needs you, and the count with its
  // word only when the word says more.
  const bars = (section: Parameters<typeof sectionProgress>[0]) => {
    const view = sectionProgress(section);
    return [view.short, view.count, view.share, view.tone ?? ''];
  };
  // Progress is mechanical: a section with every to-do checked says its count, 3/3, not a word.
  expect(item.sections!.map(bars)).toEqual([
    ['3/3', '3/3', 1, ''],
    ['1/2', '1/2 · Waiting on a PR', 0.5, ''],
    // A section waiting on the reader keeps its real progress; its questions are a separate mark.
    ['0/3', '0/3 · Needs you', 0, ''],
    ['0/2', '0/2', 0, ''],
  ]);
  expect(sectionProgress({ ...sections[2], questions: 2 }).questions).toBe(2);
  // A section whose only open item is a question has no count beside its "? N".
  expect(
    sectionProgress({
      id: 'q',
      title: 'Q',
      level: 2,
      done: 0,
      total: 0,
      state: 'needs-you',
      questions: 1,
    }).short,
  ).toBe('');
  const section = { id: 's', title: 'S', level: 2 };
  // A long section keeps one bar and its exact count, however many to-dos it holds.
  expect(bars({ ...section, done: 137, total: 412, state: 'working' })).toEqual([
    '137/412',
    '137/412',
    137 / 412,
    '',
  ]);
  // A blocked section's bar and word take the blocked tone.
  expect(bars({ ...section, done: 1, total: 3, state: 'blocked' })).toEqual([
    'Blocked',
    '1/3 · Blocked',
    1,
    'blocked',
  ]);
  // Done without every to-do checked (a released pull request) says its word over a whole bar.
  expect(bars({ ...section, done: 1, total: 3, state: 'done' })).toEqual(['Done', 'Done', 1, '']);
  expect(bars({ ...section, done: 0, total: 0, state: 'done' })).toEqual(['Done', 'Done', 1, '']);
  // A section with no to-dos has an empty bar and says its word.
  expect(bars({ ...section, done: 0, total: 0, state: 'waiting-release' })).toEqual([
    'Waiting for release',
    'Waiting for release',
    0,
    '',
  ]);
  expect(stuckSection(item.sections!)?.title).toBe('Ask');
  // An HTML page's sections take the frame's visible headings in order; one it hides is left out.
  expect(
    htmlOutlineSections(
      [
        { id: 'h1', title: 'Plan', level: 2, done: 0, total: 0, state: 'needs-you' },
        { id: 'h2', title: 'Hidden', level: 2, done: 0, total: 0, state: 'working' },
        { id: 'h3', title: 'Plan', level: 3, done: 0, total: 0, state: 'working' },
      ],
      [
        { id: '0', title: 'Plan', level: 2 },
        { id: '1', title: 'Intro', level: 3 },
        { id: '2', title: 'Plan', level: 3 },
      ],
    ).map((section) => section.id),
  ).toEqual(['0', '2']);
  // A page without counted sections carries none.
  expect(workItems([page('working')])[0].sections).toBeUndefined();
});

it('counts open pages and groups CI and release waits', () => {
  const items = workItems([
    page('working', { summary: { fields: { owner: { id: 'g2', name: 'gui-2' } } } }),
    page('waiting-ci'),
    page('waiting-release'),
    page('blocked', { summary: { blockedSinceMs: now - 2 * DAY } }),
    page('blocked', { summary: { blockedSinceMs: now - DAY } }),
    page('done'),
  ]);
  const seen = overview(items);
  expect(seen.open).toBe(5);
  expect(seen.counts).toMatchObject({ working: 1, waiting: 2, blocked: 2, discussing: 0 });
  expect(activityOwners(items)).toEqual(['g2']);
});

it('orders a project by attention and hides one with nothing open or recently done', () => {
  const items = workItems([
    page('working', { projects: ['Colab'], workNumber: 'COLAB-1' }),
    page('needs-you', { projects: ['Colab'], workNumber: 'COLAB-2' }),
    page('working', {
      projects: ['Colab'],
      workNumber: 'COLAB-3',
      summary: { fields: { priority: 'high' } },
    }),
    page('blocked', { projects: ['Colab'], workNumber: 'COLAB-4' }),
    page('done', { projects: ['Old'], summary: { doneAtMs: now - 9 * DAY } }),
    page('discussing'),
  ]);
  const sections = projectSections(items, ['Old', 'Colab'], now);
  expect(sections.map((section) => section.name ?? 'none')).toEqual(['Colab', 'none']);
  expect(sections[0].prefix).toBe('COLAB');
  expect(sections[0].open.map((item) => item.number)).toEqual([
    'COLAB-4',
    'COLAB-2',
    'COLAB-3',
    'COLAB-1',
  ]);
});

it('counts done work per day against the period before, and lists the newest first', () => {
  const items = workItems([
    page('done', { summary: { doneAtMs: now - 60_000 } }),
    page('done', { summary: { doneAtMs: now - 2 * DAY } }),
    page('done', { summary: { doneAtMs: now - 8 * DAY } }),
    page('working'),
  ]);
  const week = doneChart(items, 'week', now);
  expect(week.cells).toHaveLength(7);
  expect(week.cells.at(-1)).toMatchObject({ count: 1, current: true });
  expect([week.total, week.previous]).toEqual([2, 1]);
  expect(doneChart(items, 'today', now).cells).toHaveLength(16);
  expect(recentlyDone(items, 10).map((item) => item.doneAtMs)).toEqual([
    now - 60_000,
    now - 2 * DAY,
    now - 8 * DAY,
  ]);
  const today = week.cells.at(-1)!;
  expect(recentlyDone(items, 10, today)).toHaveLength(1);
});

it('a page that is not known as done counts as done in no number, though its time is kept', () => {
  for (const status of ['unchecked', 'unknown', 'waiting-ci']) {
    const items = workItems([
      page(status, { summary: { doneAtMs: now - 30_000 } }),
      page(status, { summary: { doneAtMs: now - 8 * DAY } }),
    ]);
    const week = doneChart(items, 'week', now);
    expect([week.total, week.previous, week.cells.at(-1)!.count], status).toEqual([0, 0, 0]);
    expect(doneChart(items, 'today', now).total).toBe(0);
    expect(recentlyDone(items, 10)).toEqual([]);
    expect(overview(items).open).toBe(2);
  }
});

it('an open structured page counts its sections from the blocks it holds (#6687)', () => {
  const block = (id: string, type: string, props: Record<string, unknown> = {}, text?: string) => ({
    id,
    type,
    parent: 'root',
    pos: id,
    props,
    ...(text === undefined ? {} : { text }),
  });
  const blocks = [
    // A retired hand-marked done (#6997) counts its to-dos like any heading.
    block('a', 'heading', { level: 2, progress: 'done' }, 'Plan'),
    block('a1', 'todo', { checked: false }),
    block('b', 'heading', { level: 2 }, 'Build'),
    block('b1', 'todo', { checked: true }),
    block('c', 'heading', { level: 3 }, 'Ship'),
    block('c1', 'todo', { checked: false }),
    block('c2', 'paragraph', {}, 'See https://github.com/example/project/pull/42.'),
    block('d', 'heading', { level: 2, progress: 'off' }, 'Notes'),
    block('d1', 'todo', { checked: false }),
    block('e', 'heading', { level: 2 }, 'Ask'),
    block('e1', 'question', { state: 'waiting' }),
    block('f', 'heading', { level: 2 }, 'Prose'),
  ] as unknown as Parameters<typeof liveSections>[0];
  // The serve last saw Ship waiting on its PR; nothing else it said survives the blocks.
  const served = [
    { id: 'b', title: 'Build', level: 2, done: 0, total: 2, state: 'not-started' },
    { id: 'c', title: 'Ship', level: 3, done: 0, total: 1, state: 'waiting-ci' },
  ] as const;
  expect(
    liveSections(blocks, served, new Set(['e1'])).map(({ id, done, total, state }) => [
      id,
      `${done}/${total}`,
      state,
    ]),
  ).toEqual([
    ['a', '0/1', 'not-started'],
    // Build holds its sub-section Ship: one of two checked.
    ['b', '1/2', 'working'],
    ['c', '0/1', 'waiting-ci'],
    ['e', '0/0', 'needs-you'],
  ]);
  // A section whose PR facts are not read yet is unchecked, not guessed.
  expect(liveSections(blocks, undefined).find((section) => section.id === 'c')?.state).toBe(
    'unchecked',
  );
});

it('a topic block counts what it holds, and nothing after it (#9479)', () => {
  const block = (id: string, type: string, parent: string, props = {}, text = '') => ({
    id,
    type,
    parent,
    pos: id,
    props,
    text,
    deleted: false,
  });
  const blocks = [
    block('t', 'topic', 'root', {}, 'Launch'),
    block('t1', 'todo', 't', { checked: true }, 'one'),
    block('h', 'heading', 't', { level: 2 }, 'Plan'),
    block('c', 'card', 't'),
    block('c1', 'todo', 'c', {}, 'two'),
    block('z', 'todo', 'root', {}, 'after it'),
    block('n', 'heading', 'root', { level: 2 }, 'Next'),
    block('n1', 'todo', 'root', {}, 'three'),
  ] as unknown as Parameters<typeof liveSections>[0];
  expect(
    liveSections(blocks, undefined).map(({ id, level, done, total }) => [id, level, done, total]),
  ).toEqual([
    ['t', 2, 1, 2],
    ['h', 2, 0, 1],
    ['n', 2, 0, 1],
  ]);
  expect(outlineSectionCounts(blocks).map(({ id, total }) => [id, total])).toEqual([
    ['t', 2],
    ['h', 1],
    ['n', 1],
  ]);
  expect(
    pageTodoGroups(blocks).map(({ id, level, todos }) => [id, level, todos.map((todo) => todo.id)]),
  ).toEqual([
    [undefined, 0, ['z']],
    ['t', 2, ['t1']],
    ['h', 2, ['c1']],
    ['n', 2, ['n1']],
  ]);
});

it('the open page counts the shared section vectors as the serve does (#6687)', () => {
  for (const vector of sectionVectors.cases) {
    const blocks = blockTree(vector.blocks as unknown as Record<string, BlockEntry>).tree.flat();
    // No served facts: a section with a pull request is what the fold alone decides.
    const waiting = new Set((vector as { waiting?: string[] }).waiting ?? []);
    expect(liveSections(blocks, undefined, waiting), vector.name).toEqual(vector.sections);
  }
});

it('outlineSectionCounts counts past 64 headings while liveSections keeps the 64-section contract cap (#7108)', () => {
  const blocks = Array.from({ length: 72 }, (_, index) => [
    { id: `h${index}`, type: 'heading', props: { level: 2 }, text: `Section ${index + 1}` },
    { id: `t${index}`, type: 'todo', props: { checked: true }, text: `Done ${index + 1}` },
  ]).flat() as unknown as Parameters<typeof liveSections>[0];
  const sections = liveSections(blocks, undefined);
  expect(sections).toHaveLength(64);
  expect(sectionTotals(sections)).toEqual({ done: 64, total: 64 });
  const counts = outlineSectionCounts(blocks);
  expect(counts).toHaveLength(72);
  expect(counts[71]).toEqual({ id: 'h71', done: 1, total: 1 });
});

it('pageTodoGroups lists each to-do once under its nearest heading, nesting subsections (#7157)', () => {
  const blocks = [
    { id: 't0', type: 'todo', props: {}, text: 'Before any heading' },
    { id: 'h1', type: 'heading', props: { level: 2 }, text: 'Launch' },
    { id: 't1', type: 'todo', props: { checked: true }, text: 'Freeze the branch' },
    { id: 'h2', type: 'heading', props: { level: 3 }, text: 'Notes' },
    { id: 't2', type: 'todo', props: {}, text: 'Write the notes' },
    { id: 'p1', type: 'paragraph', props: {}, text: 'Not a to-do' },
    { id: 'h3', type: 'heading', props: { level: 2 }, text: 'Empty' },
    { id: 'h4', type: 'heading', props: { level: 2 }, text: 'Parent only through a subsection' },
    { id: 'h5', type: 'heading', props: { level: 3 }, text: 'Child' },
    { id: 't3', type: 'todo', props: {}, text: 'Child work' },
  ] as unknown as Parameters<typeof pageTodoGroups>[0];
  expect(pageTodoGroups(blocks)).toEqual([
    { level: 0, todos: [{ id: 't0', text: 'Before any heading', checked: false }] },
    {
      id: 'h1',
      title: 'Launch',
      level: 2,
      todos: [{ id: 't1', text: 'Freeze the branch', checked: true }],
    },
    {
      id: 'h2',
      title: 'Notes',
      level: 3,
      todos: [{ id: 't2', text: 'Write the notes', checked: false }],
    },
    { id: 'h4', title: 'Parent only through a subsection', level: 2, todos: [] },
    {
      id: 'h5',
      title: 'Child',
      level: 3,
      todos: [{ id: 't3', text: 'Child work', checked: false }],
    },
  ]);
  expect(pageTodoGroups([])).toEqual([]);
});

it('sectionCountLabels names each heading as the outline does: past the cap, none with progress off (#7157)', () => {
  const blocks = [
    ...Array.from({ length: 65 }, (_, i) => [
      { id: `h${i}`, type: 'heading', props: { level: 2 }, text: `Section ${i}` },
      { id: `t${i}`, type: 'todo', props: { checked: i === 64 }, text: 'Work' },
    ]).flat(),
    { id: 'off', type: 'heading', props: { level: 2, progress: 'off' }, text: 'Notes' },
    { id: 'toff', type: 'todo', props: {}, text: 'Not counted' },
  ] as unknown as Parameters<typeof liveSections>[0];
  const live = liveSections(blocks, undefined);
  const labels = sectionCountLabels(live, outlineSectionCounts(blocks));
  expect(live).toHaveLength(64);
  expect(labels.get('h0')).toBe(sectionProgress(live[0]!).count);
  expect(labels.get('h64')).toBe('1/1');
  expect(labels.has('off')).toBe(false);
});
