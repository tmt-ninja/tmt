import { expect, it } from 'vite-plus/test';
import { nearestWorkPage, teamTree } from '../src/team-work-model.js';
import { validateWorkSearch } from '../src/work-home-model.js';
import type { PageSummary } from '../src/transport.js';

type Summary = NonNullable<PageSummary['summary']>;
const page = (
  id: string,
  summary: Omit<Partial<Summary>, 'parent'> & { team?: string; parent?: string } = {},
  extra: Partial<PageSummary> = {},
) => {
  const { team, parent, ...rest } = summary;
  return {
    id,
    title: id,
    lastUpdateAtMs: null,
    summary: {
      comments: 0,
      waiting: false,
      needsYou: 0,
      ...(team ? { fields: { team } } : {}),
      ...(parent ? { parent: { page: parent, index: 0 } } : {}),
      ...rest,
    },
    ...extra,
  } as unknown as PageSummary;
};
const todo = (id: string, assignee: string, checked: boolean, ask?: 'needs-you') => ({
  id,
  text: id,
  checked,
  assignee,
  ...(ask ? { ask } : {}),
});

it('builds the team tree from Work pages and their sub-page links, summing everyone below', () => {
  const tree = teamTree([
    page('lead', { team: 'tmt-gui', todoCount: { done: 1, total: 2 }, needsYou: 1 }),
    // A sub-lead under a plain sub-page still counts under the nearest Work page above it.
    page('folder', { parent: 'lead' }),
    page('sub', {
      team: 'gui-design',
      parent: 'folder',
      todoCount: { done: 3, total: 4 },
      needsYou: 2,
      todos: [todo('t1', 'gui-7', true), todo('t2', 'gui-7', false, 'needs-you')],
    }),
    page('loose', {}),
    page('gone', { team: 'old' }, { archived: true }),
  ]);
  expect(tree.roots.map((node) => node.team)).toEqual(['tmt-gui']);
  const lead = tree.byPage.get('lead')!;
  expect(lead).toMatchObject({ done: 4, total: 6, needsYou: 3 });
  expect(lead.members).toEqual([
    { kind: 'lead', name: 'gui-design', pageId: 'sub', done: 3, total: 4, needsYou: 2 },
  ]);
  const sub = tree.byPage.get('sub')!;
  expect(sub.parent).toBe('lead');
  // A member without a squad: their to-dos on the lead's page, and the first one to jump to.
  expect(sub.members).toEqual([
    {
      kind: 'assignee',
      name: 'gui-7',
      pageId: 'sub',
      blockId: 't1',
      done: 1,
      total: 2,
      needsYou: 1,
    },
  ]);
  expect(tree.totals).toMatchObject({ done: 4, total: 6, needsYou: 3 });
  // Under no Work page: listed as other pages. Archived Work pages are out of the tree.
  expect(tree.others.map((item) => item.id)).toEqual(['loose']);
  expect(tree.byPage.has('gone')).toBe(false);
});

it('survives a sub-page loop and keeps an empty team empty', () => {
  const tree = teamTree([page('a', { team: 'a-team', parent: 'b' }), page('b', { parent: 'a' })]);
  expect(tree.roots.map((node) => node.team)).toEqual(['a-team']);
  expect(tree.byPage.get('a')!.members).toEqual([]);
  expect(tree.totals).toMatchObject({ done: 0, total: 0, needsYou: 0 });
});

it('keeps the tree expansion in the Work URL and drops what is not a page ID (#7314)', () => {
  const id = '00000000-0000-4000-8000-000000000001';
  expect(validateWorkSearch({ open: [id, id, 'not-an-id', 7] }).open).toEqual([id]);
  expect(validateWorkSearch({ open: 'x' }).open).toBeUndefined();
  // The existing keys still read as before.
  expect(validateWorkSearch({ period: 'month', open: [id] })).toMatchObject({
    period: 'month',
    open: [id],
  });
});

it('opens New page from the Work URL only for create=true (#7522)', () => {
  expect(validateWorkSearch({ view: 'team', create: true })).toMatchObject({
    view: 'team',
    create: true,
  });
  for (const create of ['true', 1, false, undefined])
    expect(validateWorkSearch({ create }).create).toBeUndefined();
});

it('a page joins the Chat of the nearest Work page above it (#7314)', () => {
  const pages = [
    page('lead', { team: 'tmt-gui' }),
    page('sub', { team: 'gui-4', parent: 'lead' }),
    page('folder', { parent: 'sub' }),
    page('note', { parent: 'folder' }),
    page('loose', {}),
  ];
  expect(nearestWorkPage('note', pages)).toEqual({ pageId: 'sub', team: 'gui-4', title: 'sub' });
  expect(nearestWorkPage('folder', pages)).toMatchObject({ pageId: 'sub' });
  // A Work page keeps its own Chat; a page under no team does too.
  expect(nearestWorkPage('sub', pages)).toBeUndefined();
  expect(nearestWorkPage('loose', pages)).toBeUndefined();
});

it('the Work page on screen counts as one whatever the list says of it (#7314)', () => {
  const lead = page('lead', { team: 'tmt-gui' });
  const note = page('note', { parent: 'lead' });
  const unlisted = { ...lead, summary: undefined };
  expect(nearestWorkPage('note', [unlisted, note])).toBeUndefined();
  const known = { pageId: 'lead', team: 'tmt-gui', title: 'GUI squad' };
  expect(nearestWorkPage('note', [unlisted, note], known)).toBe(known);
  expect(nearestWorkPage('lead', [unlisted, note], known)).toBeUndefined();
});

it('lists an agent with a page of its own under every team it is in, its name once (#7522)', () => {
  const builder = { id: '50000000-0000-4000-8000-0000000000b1', name: 'builder' };
  const tree = teamTree([
    page('gui', { team: 'tmt-gui', todos: [todo('t1', 'builder', false, 'needs-you')] }),
    page('core', { team: 'tmt-core' }),
    page('go', { team: 'tmt-go' }),
    // In two squads, so its page sits at the top level: both teams list it by membership.
    page(
      'builder-page',
      {
        fields: { agent: builder },
        teams: ['tmt-core', 'tmt-gui'],
        todoCount: { done: 1, total: 2 },
      },
      { lastUpdateAtMs: 5 },
    ),
    // A page it owns, elsewhere: counted with it.
    page('builder-task', {
      fields: { owner: builder },
      parent: 'go',
      todoCount: { done: 0, total: 1 },
      needsYou: 1,
    }),
  ]);
  const gui = tree.byPage.get('gui')!;
  // The to-do assigned to its name on the Work page joins its row.
  expect(gui.members).toEqual([
    {
      kind: 'agent',
      name: 'builder',
      pageId: 'builder-page',
      agentId: builder.id,
      done: 1,
      total: 4,
      needsYou: 2,
      lastMs: 5,
    },
  ]);
  expect(tree.byPage.get('core')!.members).toMatchObject([
    { kind: 'agent', pageId: 'builder-page', done: 1, total: 3, needsYou: 1 },
  ]);
  // Not in tmt-go: its owned page there is placement, not membership.
  expect(tree.byPage.get('go')!.members).toEqual([]);
  expect(tree.byPage.get('go')!.agents).toEqual([
    { id: builder.id, name: 'builder', owned: [expect.objectContaining({ id: 'builder-task' })] },
  ]);
  expect(tree.others.map((item) => item.id)).toEqual(['builder-page']);
});

it('an agent page under its team is one agent with the pages it owns there (#7522)', () => {
  const reviewer = { id: '50000000-0000-4000-8000-0000000000c1', name: 'reviewer' };
  const tree = teamTree([
    page('core', { team: 'tmt-core' }),
    page('review-1', { fields: { owner: { ...reviewer, name: 'old name' } }, parent: 'core' }),
    page('reviewer-page', { fields: { agent: reviewer }, parent: 'core' }),
    page('review-2', { fields: { owner: reviewer }, parent: 'reviewer-page' }),
  ]);
  const core = tree.byPage.get('core')!;
  // The own page's live name wins over a stale owner name.
  expect(core.agents).toMatchObject([
    {
      id: reviewer.id,
      name: 'reviewer',
      own: { id: 'reviewer-page' },
      owned: [{ id: 'review-1' }, { id: 'review-2' }],
    },
  ]);
  expect(core.members).toMatchObject([
    { kind: 'agent', name: 'reviewer', pageId: 'reviewer-page' },
  ]);
});
