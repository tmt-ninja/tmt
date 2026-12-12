import type { PageSummary } from './transport.js';

/**
 * The multi-level team Work page (#7314), derived from the owner list alone: a Work page is a page
 * with a `team` work field, the team tree is the sub-page links between Work pages, and a member
 * without a squad is an assignee of to-dos on a lead's Work page. Every count includes everyone
 * below. No Ops roster is read: an agent page's row names its agent's teams, as the owner's last
 * agent-page sync read them (#7522).
 */

/** Done of all, the needs-you count and the newest update, for one row or a whole subtree. */
export interface TeamCounts {
  done: number;
  total: number;
  needsYou: number;
  lastMs?: number;
}

/**
 * A direct member of a Work page's team: a sub-lead with a Work page, an agent with a page of its
 * own (#7522), or an assignee. An agent opens its own page and counts its own to-dos, the pages it
 * owns and the to-dos assigned to its name on this Work page.
 */
export type TeamMember =
  | ({ kind: 'lead'; name: string; pageId: string } & TeamCounts)
  | ({ kind: 'agent'; name: string; pageId: string; agentId: string } & TeamCounts)
  | ({ kind: 'assignee'; name: string; pageId: string; blockId: string } & TeamCounts);

/** An agent under a Work page (#7522): its own page, if it sits there, and the pages it owns there. */
export interface TeamAgent {
  id: string;
  /** The live name its own page holds, else the name its pages' owner field holds. */
  name: string;
  own?: PageSummary;
  /** Pages the agent owns under this Work page, in list order. */
  owned: PageSummary[];
}

/** One Work page in the tree, its counts including everyone below. */
export interface TeamNode extends TeamCounts {
  page: PageSummary;
  team: string;
  /** The Work page this one is under, if any. */
  parent?: string;
  children: TeamNode[];
  members: TeamMember[];
  /** Agents whose own or owned pages have this as their nearest Work page (#7522), in list order. */
  agents: TeamAgent[];
}

export interface TeamTree {
  /** Work pages under no other Work page. */
  roots: TeamNode[];
  /** Every Work page by its page ID. */
  byPage: ReadonlyMap<string, TeamNode>;
  /** Pages in no Work page's subtree and not Work pages themselves (#7314 "Other pages"). */
  others: PageSummary[];
  /** The whole tree's counts: Home's three cards. */
  totals: TeamCounts;
}

const teamOf = (page: PageSummary) => page.summary?.fields?.team;
/** The agent a page is the own page of, or else the agent that owns it. */
const agentOf = (page: PageSummary) => page.summary?.fields?.agent ?? page.summary?.fields?.owner;

const newer = (a: number | undefined, b: number | undefined) =>
  a === undefined ? b : b === undefined ? a : Math.max(a, b);

function add(into: TeamCounts, from: TeamCounts) {
  into.done += from.done;
  into.total += from.total;
  into.needsYou += from.needsYou;
  into.lastMs = newer(into.lastMs, from.lastMs);
}

/** The nearest Work page above `page` along its sub-page links, guarding against a loop. */
function workAncestor(
  page: PageSummary,
  byId: ReadonlyMap<string, PageSummary>,
): string | undefined {
  const seen = new Set([page.id]);
  let parent = page.summary?.parent?.page;
  while (parent && !seen.has(parent)) {
    seen.add(parent);
    const above = byId.get(parent);
    if (!above) return undefined;
    if (teamOf(above) && !above.archived) return above.id;
    parent = above.summary?.parent?.page;
  }
  return undefined;
}

/** A Work page a page's Chat joins (#7314). */
export interface WorkPageRef {
  pageId: string;
  team: string;
  title: string;
}

/**
 * The nearest Work page above `pageId` (#7314), whose Chat a page under it joins; none for a Work
 * page itself or a page under no team. The list keeps a page's last summary while the owner refolds
 * it (`rememberPages`), so a page without one was never summarised and names no team or parent.
 * `known` is a Work page the caller has read itself, such as the page on screen.
 */
export function nearestWorkPage(
  pageId: string,
  pages: readonly PageSummary[],
  known?: WorkPageRef,
): WorkPageRef | undefined {
  const byId = new Map(
    pages
      .filter((page) => !page.archived && page.pageType !== 'shell')
      .map((page) => [page.id, page]),
  );
  const page = byId.get(pageId);
  if (!page || pageId === known?.pageId) return undefined;
  if (teamOf(page)) return undefined;
  const seen = new Set([pageId]);
  let parent = page.summary?.parent?.page;
  while (parent && !seen.has(parent)) {
    seen.add(parent);
    if (parent === known?.pageId) return known;
    const above = byId.get(parent);
    if (!above) return undefined;
    const team = teamOf(above);
    if (team) return { pageId: above.id, team, title: above.title };
    parent = above.summary?.parent?.page;
  }
  return undefined;
}

/** Each assignee's to-dos on one Work page, in page order of first appearance. */
function assignees(page: PageSummary): TeamMember[] {
  const rows = new Map<string, Extract<TeamMember, { kind: 'assignee' }>>();
  for (const todo of page.summary?.todos ?? []) {
    if (!todo.assignee) continue;
    let row = rows.get(todo.assignee);
    if (!row) {
      row = {
        kind: 'assignee',
        name: todo.assignee,
        pageId: page.id,
        blockId: todo.id,
        done: 0,
        total: 0,
        needsYou: 0,
      };
      rows.set(todo.assignee, row);
    }
    row.total += 1;
    if (todo.checked) row.done += 1;
    else if (todo.ask === 'needs-you') row.needsYou += 1;
    row.lastMs = newer(row.lastMs, todo.doneAtMs);
  }
  return [...rows.values()];
}

/** One page's own counts: its to-dos, needs-you and newest update. */
const pageCounts = (page: PageSummary): TeamCounts => ({
  done: page.summary?.todoCount?.done ?? 0,
  total: page.summary?.todoCount?.total ?? 0,
  needsYou: page.summary?.needsYou ?? 0,
  lastMs: page.lastUpdateAtMs ?? undefined,
});

/**
 * A Work page's agents with a page of their own (#7522): those whose page sits under it and those
 * its team lists by membership, wherever their page sits. An assignee row of the same name joins
 * its agent's row, so a name appears once.
 */
function agentMembers(
  node: TeamNode,
  ownPages: readonly PageSummary[],
  ownedBy: ReadonlyMap<string, PageSummary[]>,
): TeamMember[] {
  const here = node.agents.flatMap((agent) => (agent.own ? [agent.own] : []));
  const listed = ownPages.filter(
    (page) => !here.includes(page) && page.summary?.teams?.includes(node.team),
  );
  return [...here, ...listed].map((page) => {
    const agent = page.summary!.fields!.agent!;
    const counts = pageCounts(page);
    for (const owned of ownedBy.get(agent.id) ?? []) add(counts, pageCounts(owned));
    const assigned = node.members.find(
      (member) => member.kind === 'assignee' && member.name === agent.name,
    );
    if (assigned) {
      add(counts, assigned);
      node.members = node.members.filter((member) => member !== assigned);
    }
    return {
      kind: 'agent',
      name: agent.name,
      pageId: page.id,
      agentId: agent.id,
      done: counts.done,
      total: counts.total,
      needsYou: counts.needsYou,
      ...(counts.lastMs === undefined ? {} : { lastMs: counts.lastMs }),
    };
  });
}

/** The team tree of the owner list's live pages. */
export function teamTree(pages: readonly PageSummary[]): TeamTree {
  const live = pages.filter((page) => !page.archived && page.pageType !== 'shell');
  const byId = new Map(live.map((page) => [page.id, page]));
  const byPage = new Map<string, TeamNode>();
  for (const page of live) {
    const team = teamOf(page);
    if (!team) continue;
    byPage.set(page.id, {
      page,
      team,
      parent: workAncestor(page, byId),
      children: [],
      members: assignees(page),
      agents: [],
      // Its own to-dos and waiting questions; the subtree is added below.
      ...pageCounts(page),
    });
  }
  const ownPages: PageSummary[] = [];
  const ownedBy = new Map<string, PageSummary[]>();
  for (const page of live) {
    const agent = agentOf(page);
    if (byPage.has(page.id) || !agent) continue;
    const own = page.summary?.fields?.agent !== undefined;
    if (own) ownPages.push(page);
    else ownedBy.set(agent.id, [...(ownedBy.get(agent.id) ?? []), page]);
    const work = workAncestor(page, byId);
    if (!work) continue;
    const agents = byPage.get(work)!.agents;
    let entry = agents.find((item) => item.id === agent.id);
    if (!entry) agents.push((entry = { id: agent.id, name: agent.name, owned: [] }));
    if (own) Object.assign(entry, { own: page, name: agent.name });
    else entry.owned.push(page);
  }
  const roots: TeamNode[] = [];
  for (const node of byPage.values())
    if (node.parent) byPage.get(node.parent)!.children.push(node);
    else roots.push(node);
  // Children first, so each node adds subtrees that already include everyone below.
  const settled = new Set<TeamNode>();
  const settle = (node: TeamNode) => {
    if (settled.has(node)) return;
    settled.add(node);
    for (const child of node.children) {
      settle(child);
      add(node, child);
    }
    const agents = agentMembers(node, ownPages, ownedBy);
    node.members = [
      ...node.children.map((child): TeamMember => ({
        kind: 'lead',
        name: child.team,
        pageId: child.page.id,
        done: child.done,
        total: child.total,
        needsYou: child.needsYou,
        ...(child.lastMs === undefined ? {} : { lastMs: child.lastMs }),
      })),
      ...agents,
      ...node.members,
    ];
  };
  roots.forEach(settle);
  const totals: TeamCounts = { done: 0, total: 0, needsYou: 0 };
  for (const root of roots) add(totals, root);
  const others = live.filter((page) => !byPage.has(page.id) && !workAncestor(page, byId));
  return { roots, byPage, others, totals };
}
