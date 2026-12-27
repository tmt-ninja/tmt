import { expect, it, vi } from 'vite-plus/test';
import { checkShellMenu, MAX_MENU_DEPTH, type ShellMenuItem } from '@tmt/browser-ui/shell';
import { TEAM_MENU_ROWS, TEAMS_ROW, teamMenu, teamMenuPath } from '../src/team-menu.js';
import { teamTree } from '../src/team-work-model.js';
import type { PageSummary } from '../src/transport.js';

const page = (
  id: string,
  fields: {
    team?: string;
    agent?: string;
    owner?: string;
    parent?: string;
    needsYou?: number;
  } = {},
  extra: Partial<PageSummary> = {},
) =>
  ({
    id,
    title: `${id} title`,
    lastUpdateAtMs: null,
    summary: {
      comments: 0,
      waiting: false,
      needsYou: fields.needsYou ?? 0,
      ...(fields.team || fields.agent || fields.owner
        ? {
            fields: {
              ...(fields.team ? { team: fields.team } : {}),
              ...(fields.agent ? { agent: { id: `${fields.agent}-id`, name: fields.agent } } : {}),
              ...(fields.owner ? { owner: { id: `${fields.owner}-id`, name: fields.owner } } : {}),
            },
          }
        : {}),
      ...(fields.parent ? { parent: { page: fields.parent, index: 0 } } : {}),
    },
    ...extra,
  }) as unknown as PageSummary;

const pages = [
  page('core', { team: 'tmt-core' }),
  page('pm', { team: 'tmt-core-pm', parent: 'core', needsYou: 1 }),
  page('pm-agent', { agent: 'pm-1', parent: 'pm' }),
  page('gui', { team: 'tmt-gui' }),
  // An agent page under a plain sub-page still joins the nearest team.
  page('folder', { parent: 'gui' }),
  page('gui-4-page', { agent: 'gui-4', parent: 'folder', needsYou: 2 }),
  page('gui-6-page', { agent: 'gui-6', parent: 'gui' }),
  // Neither a team nor under one: not in the menu.
  page('loose', { agent: 'gui-9' }),
  page('archived', { team: 'tmt-go' }, { archived: true }),
];

function build(open: string[] = [], current?: string, openInTab?: (id: string) => void) {
  const toggle = vi.fn();
  const newTeamPage = vi.fn();
  const item = teamMenu({
    tree: teamTree(pages),
    currentPage: current,
    teamView: false,
    open: new Set(open),
    pageHref: (id) => `/pages/${id}`,
    openInTab,
    teamHref: '/?view=team',
    toggle,
    newTeamPage,
  });
  return { item, toggle, newTeamPage };
}
const outline = (item: ShellMenuItem, depth = 0): string[] => [
  `${'>'.repeat(depth)}${item.label}${item.count ? ` (${item.count.text})` : ''}`,
  ...(item.children ?? []).flatMap((child) => outline(child, depth + 1)),
];

it('lists teams under Teams, sub-teams, then the pages agents own, with needs-you below (#7522)', () => {
  const { item, toggle, newTeamPage } = build();
  expect(outline(item)).toEqual([
    'Teams (3)',
    '>tmt-core (1)',
    '>>tmt-core-pm (1)',
    '>>>pm-1',
    '>tmt-gui (2)',
    '>>gui-4 (2)',
    '>>gui-6',
  ]);
  const gui = item.children![1]!;
  expect(gui).toMatchObject({
    id: 'team:gui',
    note: 'gui title',
    href: '/pages/gui',
    expanded: false,
  });
  expect(gui.children![0]).toMatchObject({
    id: 'agent:gui-4-page',
    label: 'gui-4',
    note: 'gui-4-page title',
    icon: 'user',
  });
  // Folding asks the host by row id; the add opens New page.
  gui.toggle!();
  expect(toggle).toHaveBeenCalledWith('team:gui');
  item.actions![0]!.onActivate();
  expect(newTeamPage).toHaveBeenCalledOnce();
  expect(item.filter).toEqual({ label: 'Filter teams and agents', from: 8 });
  expect(() => checkShellMenu({ title: 'Colab', groups: [{ items: [item] }] })).not.toThrow();
});

it('marks the page on screen and opens the rows above it on arrival (#7522)', () => {
  const tree = teamTree(pages);
  expect(teamMenuPath(tree, 'gui-4-page')).toEqual([TEAMS_ROW, 'team:gui']);
  expect(teamMenuPath(tree, 'pm-agent')).toEqual([TEAMS_ROW, 'team:core', 'team:pm']);
  expect(teamMenuPath(tree, 'core')).toEqual([TEAMS_ROW]);
  expect(teamMenuPath(tree, 'loose')).toEqual([]);
  const { item } = build([TEAMS_ROW, 'team:gui'], 'gui-4-page');
  expect(item.expanded).toBe(true);
  expect(item.children![1]!.expanded).toBe(true);
  expect(item.children![1]!.children![0]!.current).toBe(true);
  expect(item.children![0]!.expanded).toBe(false);
});

it('says so when no page holds a team, keeping New team page (#7522)', () => {
  const item = teamMenu({
    tree: teamTree([page('loose')]),
    teamView: true,
    open: new Set([TEAMS_ROW]),
    pageHref: (id) => `/pages/${id}`,
    teamHref: '/?view=team',
    toggle: () => {},
    newTeamPage: () => {},
  });
  expect(item).toMatchObject({ current: true, note: 'No page holds a team yet' });
  expect(item.children).toBeUndefined();
  expect(item.actions?.[0]?.label).toBe('New team page');
});

it('keeps within the rail: deeper teams follow their deepest drawn team, by path (#7522)', () => {
  const chain = Array.from({ length: MAX_MENU_DEPTH + 2 }, (_, level) =>
    page(`t${level}`, { team: `team-${level}`, ...(level ? { parent: `t${level - 1}` } : {}) }),
  );
  const item = teamMenu({
    tree: teamTree([
      ...chain,
      page('deep-agent', { agent: 'deep', parent: `t${MAX_MENU_DEPTH + 1}` }),
    ]),
    teamView: false,
    open: new Set(),
    pageHref: (id) => `/pages/${id}`,
    teamHref: '/?view=team',
    toggle: () => {},
    newTeamPage: () => {},
  });
  expect(() => checkShellMenu({ title: 'Colab', groups: [{ items: [item] }] })).not.toThrow();
  // The agent page under the deepest team keeps its whole path too.
  expect(outline(item).slice(-4)).toEqual([
    '>>>>team-3',
    '>>>>team-3 › team-4',
    '>>>>team-3 › team-4 › team-5',
    '>>>>team-3 › team-4 › team-5 › deep',
  ]);
});

it('leaves agent pages, then sub-teams, to the Team view past the row budget (#7522)', () => {
  const many = (count: number, owner: boolean) =>
    Array.from({ length: count }, (_, index) =>
      owner
        ? page(`agent-${index}`, { agent: `agent-${index}`, parent: 'gui' })
        : page(`sub-${index}`, { team: `sub-${index}`, parent: 'gui' }),
    );
  const menu = (list: PageSummary[]) =>
    teamMenu({
      tree: teamTree([page('gui', { team: 'tmt-gui' }), ...list]),
      teamView: false,
      open: new Set(),
      pageHref: (id) => `/pages/${id}`,
      teamHref: '/?view=team',
      toggle: () => {},
      newTeamPage: () => {},
    });
  expect(outline(menu(many(TEAM_MENU_ROWS - 1, true))).length).toBe(TEAM_MENU_ROWS + 1);
  const teamsOnly = menu([...many(TEAM_MENU_ROWS, true), ...many(3, false)]);
  expect(teamsOnly.note).toBe('More rows are in the Team view');
  expect(outline(teamsOnly)).toEqual(['Teams', '>tmt-gui', '>>sub-0', '>>sub-1', '>>sub-2']);
  const rootsOnly = menu(many(TEAM_MENU_ROWS, false));
  expect(outline(rootsOnly)).toEqual(['Teams', '>tmt-gui']);
  expect(rootsOnly.note).toBe('More rows are in the Team view');
});

it('offers a tab on every team and agent row but the page on screen, and only on a page', () => {
  const openInTab = vi.fn();
  const rows = (item: ShellMenuItem): ShellMenuItem[] =>
    (item.children ?? []).flatMap((child) => [child, ...rows(child)]);
  const all = rows(build([], 'gui', openInTab).item);
  const current = all.find((row) => row.id === 'team:gui');
  expect(current?.actions).toBeUndefined();
  expect(current?.openInTab).toBeUndefined();
  const others = all.filter((row) => row.id !== 'team:gui');
  expect(others.length).toBeGreaterThan(2);
  for (const row of others) {
    expect(row.actions?.map((action) => action.label)).toEqual(['Open in new tab']);
    // The row's button and Cmd/Ctrl-click on the row itself.
    for (const activate of [row.actions![0]!.onActivate, row.openInTab!]) {
      openInTab.mockClear();
      activate();
      expect(openInTab).toHaveBeenCalledExactlyOnceWith(row.id.slice(row.id.indexOf(':') + 1));
    }
  }
  const off = rows(build([], undefined).item);
  expect(off.every((row) => row.actions === undefined && row.openInTab === undefined)).toBe(true);
});
