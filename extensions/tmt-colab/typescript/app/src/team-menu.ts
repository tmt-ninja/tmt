import { MAX_MENU_DEPTH, shellCount, type ShellMenuItem } from '@tmt/browser-ui/shell';
import type { TeamAgent, TeamNode, TeamTree } from './team-work-model.js';
import type { PageSummary } from './transport.js';
import { text } from './strings.js';

/** The Teams row's own id; a team row is `team:<page>`, an agent page row `agent:<page>`. */
export const TEAMS_ROW = 'teams';
/** Rows under Teams before agent pages give way to the Team view, then sub-teams too. */
export const TEAM_MENU_ROWS = 200;
/** The filter appears once Teams has this many rows below it. */
const FILTER_FROM = 8;

export interface TeamMenuInput {
  tree: TeamTree;
  /** The page on screen, if any. */
  currentPage?: string;
  /** The Team view is on screen. */
  teamView: boolean;
  /** Row ids drawn open. */
  open: ReadonlySet<string>;
  pageHref(pageId: string): string;
  teamHref: string;
  toggle(id: string): void;
  newTeamPage(): void;
}

const needsYou = (count: number) => (count > 0 ? { count: shellCount(count) } : {});
/** An agent's pages under one team: its own page first. */
const agentPages = (agent: TeamAgent) => (agent.own ? [agent.own, ...agent.owned] : agent.owned);
/** Needs-you on the agent pages under a team, at any depth: the tree counts Work pages only. */
const agentNeeds = (node: TeamNode): number =>
  node.agents.flatMap(agentPages).reduce((sum, page) => sum + (page.summary?.needsYou ?? 0), 0) +
  node.children.reduce((sum, child) => sum + agentNeeds(child), 0);

/**
 * The capsule menu's Teams row (#7522): one row per team Work page from the owner list's team tree,
 * sub-teams under their team and, after them, its agents. An agent whose own page sits under the
 * team is one row that opens that page, with the pages it owns there under it; otherwise each page
 * it owns there is a row named by the agent.
 * A team row is named by its team, its page title the tooltip; counts are needs-you for everyone
 * below. Rows deeper than the rail draws join their deepest drawn team, named by their path, and a
 * tree past `TEAM_MENU_ROWS` leaves agent pages, then sub-teams, to the Team view, and says so.
 */
export function teamMenu(input: TeamMenuInput): ShellMenuItem {
  const { tree, currentPage, open } = input;
  const opened = (id: string, children: ShellMenuItem[]) =>
    children.length ? { children, expanded: open.has(id), toggle: () => input.toggle(id) } : {};
  const pageRow = (page: PageSummary, label: string, note: string): ShellMenuItem => ({
    id: `agent:${page.id}`,
    label,
    note,
    icon: 'user',
    href: input.pageHref(page.id),
    current: page.id === currentPage,
    ...needsYou(page.summary?.needsYou ?? 0),
  });
  const agentRows = (agent: TeamAgent, depth: number, prefix: string): ShellMenuItem[] => {
    if (!agent.own)
      return agent.owned.map((page) => pageRow(page, `${prefix}${agent.name}`, page.title));
    const row = pageRow(agent.own, `${prefix}${agent.name}`, agent.own.title);
    if (depth >= MAX_MENU_DEPTH)
      return [
        row,
        ...agent.owned.map((page) =>
          pageRow(page, `${prefix}${agent.name} › ${page.title}`, page.title),
        ),
      ];
    const owned = agent.owned.map((page) => pageRow(page, page.title, agent.name));
    return [{ ...row, ...opened(row.id, owned) }];
  };
  // Every row a node would draw, depth-first, for the row budget.
  const size = (node: TeamNode, agents: boolean): number =>
    1 +
    (agents ? node.agents.reduce((sum, agent) => sum + agentPages(agent).length, 0) : 0) +
    node.children.reduce((sum, child) => sum + size(child, agents), 0);
  const all = (agents: boolean) => tree.roots.reduce((sum, root) => sum + size(root, agents), 0);
  const agents = all(true) <= TEAM_MENU_ROWS;
  const nested = agents || all(false) <= TEAM_MENU_ROWS;
  const teamRow = (node: TeamNode, depth: number, prefix = ''): ShellMenuItem[] => {
    const id = `team:${node.page.id}`;
    const row = {
      id,
      label: `${prefix}${node.team}`,
      // A team's mark, as an agent row has its own: sibling labels line up.
      icon: 'users' as const,
      note: node.page.title,
      href: input.pageHref(node.page.id),
      current: node.page.id === currentPage,
      ...needsYou(node.needsYou + agentNeeds(node)),
    };
    const below = (into: string) => [
      ...(nested ? node.children : []).flatMap((child) => teamRow(child, depth + 1, into)),
      ...(agents ? node.agents.flatMap((agent) => agentRows(agent, depth + 1, into)) : []),
    ];
    // The rail draws MAX_MENU_DEPTH levels under the menu's own row: deeper rows follow this one.
    if (depth >= MAX_MENU_DEPTH) return [row, ...below(`${prefix}${node.team} › `)];
    return [{ ...row, ...opened(id, below('')) }];
  };
  const teams = tree.roots.flatMap((root) => teamRow(root, 1));
  return {
    id: TEAMS_ROW,
    label: text.teamWork.menu.row,
    icon: 'users',
    href: input.teamHref,
    current: input.teamView,
    ...needsYou(tree.roots.reduce((sum, root) => sum + agentNeeds(root), tree.totals.needsYou)),
    ...(teams.length
      ? agents
        ? {}
        : { note: text.teamWork.menu.more }
      : { note: text.teamWork.menu.empty }),
    ...opened(TEAMS_ROW, teams),
    filter: { label: text.teamWork.menu.filter, from: FILTER_FROM },
    actions: [{ label: text.teamWork.menu.add, icon: 'plus', onActivate: input.newTeamPage }],
  };
}

/** The row ids above a page's row, Teams first, so arriving on the page opens them. */
export function teamMenuPath(tree: TeamTree, pageId: string): string[] {
  const path = (node: TeamNode, above: string[]): string[] | undefined => {
    const here = [...above, `team:${node.page.id}`];
    if (node.page.id === pageId) return above;
    for (const agent of node.agents) {
      if (agent.own?.id === pageId || (!agent.own && agent.owned.some((p) => p.id === pageId)))
        return here;
      if (agent.own && agent.owned.some((page) => page.id === pageId))
        return [...here, `agent:${agent.own.id}`];
    }
    for (const child of node.children) {
      const found = path(child, here);
      if (found) return found;
    }
    return undefined;
  };
  for (const root of tree.roots) {
    const found = path(root, [TEAMS_ROW]);
    if (found) return found;
  }
  return [];
}
