import { Link } from '@tanstack/react-router';
import { BrowserProgressBar } from '@tmt/browser-ui/react';
import { ChevronDown, ChevronRight } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { text } from './strings.js';
import {
  teamTree,
  type TeamCounts,
  type TeamMember,
  type TeamNode,
  type TeamTree,
} from './team-work-model.js';
import type { PageTransport } from './transport.js';
import type { StoredWork } from './work.js';
import { useLinkedPages } from './work-stages.js';
import './team-work.css';

const t = text.teamWork;

/** A short age, as the mockup's rows write it. */
function age(at: number | undefined, now: number): string {
  if (at === undefined) return '';
  const minutes = Math.max(0, Math.round((now - at) / 60_000));
  if (minutes < 1) return 'now';
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.round(minutes / 60);
  return hours < 24 ? `${hours} h` : `${Math.round(hours / 24)} d`;
}

/** Done of all as a bar and a percentage; a dash with nothing to count. */
function Progress({ counts }: { counts: TeamCounts }) {
  if (!counts.total)
    return (
      <span className="team-work-progress" data-empty="">
        —
      </span>
    );
  const share = counts.done / counts.total;
  return (
    <span className="team-work-progress">
      <BrowserProgressBar size="s" share={share} label={t.progress(counts.done, counts.total)} />
      <span aria-hidden="true">{Math.round(share * 100)}%</span>
    </span>
  );
}

/** One row: the name, how many it leads, progress, the needs-you count and its age. */
function Row({
  name,
  leads,
  detail,
  counts,
  now,
  depth,
  toggle,
  link,
}: {
  name: string;
  leads?: number;
  detail?: string;
  counts: TeamCounts;
  now: number;
  depth: number;
  toggle?: ReactNode;
  link: ReactNode;
}) {
  return (
    <div className="team-work-row" data-depth={depth}>
      <span className="team-work-toggle">{toggle}</span>
      <span className="team-work-mark" aria-hidden="true">
        {name.slice(0, 1).toUpperCase()}
      </span>
      <span className="team-work-name">
        {link}
        {leads ? <span className="team-work-leads">{t.lead(leads)}</span> : null}
        {detail && <span className="team-work-detail">{detail}</span>}
      </span>
      <Progress counts={counts} />
      <span className="team-work-needs">
        {counts.needsYou > 0 ? <span>{t.needsYou(counts.needsYou)}</span> : null}
      </span>
      <span className="team-work-age">{age(counts.lastMs, now)}</span>
    </div>
  );
}

function MemberRow({
  member,
  now,
  depth,
  leads,
}: {
  member: TeamMember;
  now: number;
  depth: number;
  leads?: number;
}) {
  return (
    <Row
      name={member.name}
      leads={leads}
      detail={member.kind === 'agent' ? text.agentPages.member : undefined}
      counts={member}
      now={now}
      depth={depth}
      link={
        <Link
          to="/pages/$pageId"
          params={{ pageId: member.pageId }}
          search={member.kind === 'assignee' ? { anchor: `block-${member.blockId}` } : {}}
          title={member.name}
          aria-label={member.kind === 'assignee' ? t.openTodos(member.name) : t.open(member.name)}
        >
          {member.name}
        </Link>
      }
    />
  );
}

/** A Work page and, when open, its direct members: sub-leads (themselves expandable) and assignees. */
function NodeRows({
  node,
  tree,
  open,
  onToggle,
  now,
  depth,
}: {
  node: TeamNode;
  tree: TeamTree;
  open: ReadonlySet<string>;
  onToggle(pageId: string): void;
  now: number;
  depth: number;
}) {
  const expanded = open.has(node.page.id);
  const members = node.members.length;
  return (
    <li>
      <Row
        name={node.team}
        leads={members}
        detail={node.page.title}
        counts={node}
        now={now}
        depth={depth}
        toggle={
          members ? (
            <button
              type="button"
              aria-expanded={expanded}
              aria-label={expanded ? t.collapse(node.team) : t.expand(node.team)}
              onClick={() => onToggle(node.page.id)}
            >
              {expanded ? <ChevronDown aria-hidden="true" /> : <ChevronRight aria-hidden="true" />}
            </button>
          ) : null
        }
        link={
          <Link
            to="/pages/$pageId"
            params={{ pageId: node.page.id }}
            title={node.team}
            aria-label={t.open(node.team)}
          >
            {node.team}
          </Link>
        }
      />
      {expanded && members > 0 && (
        <ul>
          {node.members.map((member) =>
            member.kind === 'lead' ? (
              <NodeRows
                key={member.pageId}
                node={tree.byPage.get(member.pageId)!}
                tree={tree}
                open={open}
                onToggle={onToggle}
                now={now}
                depth={depth + 1}
              />
            ) : (
              <li key={`${member.pageId}:${member.name}`}>
                <MemberRow member={member} now={now} depth={depth + 1} />
              </li>
            ),
          )}
        </ul>
      )}
    </li>
  );
}

/** Work home's team tree (#7314 Ⓑ): three cards over the whole tree, then the leads who report to
 * the reader, each expandable to the next level. */
export function TeamTreeView({
  tree,
  open,
  onToggle,
  now,
  updatedToday,
}: {
  tree: TeamTree;
  open: ReadonlySet<string>;
  onToggle(pageId: string): void;
  now: number;
  updatedToday: number;
}) {
  if (!tree.roots.length) return <p className="work-home-none">{t.noTeams}</p>;
  const share = tree.totals.total ? Math.round((tree.totals.done / tree.totals.total) * 100) : 0;
  return (
    <div className="team-work" data-team-tree>
      <ul className="work-home-overview" aria-label={t.view}>
        <li>
          <span>{t.waitingCard}</span>
          <span className="tmt-ui-work-count-number">{t.questions(tree.totals.needsYou)}</span>
        </li>
        <li>
          <span>{t.progressCard}</span>
          <span className="tmt-ui-work-count-number">{tree.totals.total ? `${share}%` : '—'}</span>
        </li>
        <li>
          <span>{t.updatedCard}</span>
          <span className="tmt-ui-work-count-number">{t.pagesCount(updatedToday)}</span>
        </li>
      </ul>
      <p className="team-work-caption">
        {t.direct(tree.roots.length)} · {t.expandHint}
      </p>
      <ul className="team-work-tree">
        {tree.roots.map((node) => (
          <NodeRows
            key={node.page.id}
            node={node}
            tree={tree}
            open={open}
            onToggle={onToggle}
            now={now}
            depth={0}
          />
        ))}
      </ul>
    </div>
  );
}

/** A Work page's My team (#7314 Ⓐ/Ⓒ): its direct members, and the way up when it has a parent. */
export function MyTeam({ node, tree, now }: { node: TeamNode; tree: TeamTree; now: number }) {
  const parent = node.parent ? tree.byPage.get(node.parent) : undefined;
  return (
    <section className="team-work team-work-mine" aria-label={t.myTeam} data-my-team>
      {parent && (
        <p className="team-work-up">
          {t.up}{' '}
          <Link to="/pages/$pageId" params={{ pageId: parent.page.id }}>
            {t.workPageOf(parent.team)}
          </Link>
        </p>
      )}
      <h2>
        {t.myTeam} <span>{t.directMembers(node.members.length)}</span>
      </h2>
      {node.members.length ? (
        <ul className="team-work-tree">
          {node.members.map((member) => (
            <li key={`${member.kind}:${member.pageId}:${member.name}`}>
              <MemberRow
                member={member}
                now={now}
                depth={0}
                leads={
                  member.kind === 'lead'
                    ? tree.byPage.get(member.pageId)?.members.length
                    : undefined
                }
              />
            </li>
          ))}
        </ul>
      ) : (
        <p className="work-home-none">{t.nobody}</p>
      )}
    </section>
  );
}

/** My team on the page that is a team's Work page, from the owner list the page already follows;
 * nothing on any other page, or before the list is read. */
export function PageMyTeam({
  transport,
  space,
  pageId,
  work,
}: {
  transport: PageTransport;
  space: string | undefined;
  pageId: string;
  work: StoredWork | undefined;
}) {
  const { pages } = useLinkedPages(transport, space, work);
  const tree = useMemo(() => (pages ? teamTree(pages) : undefined), [pages]);
  const [now] = useState(() => Date.now());
  const node = tree?.byPage.get(pageId);
  return tree && node ? <MyTeam node={node} tree={tree} now={now} /> : null;
}
