/** An ordinary page with sub-pages, opened through the real route; never imported by production. */
import { createRoot, type Root } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { createAppRouter } from '../src/router.js';
import type { PageSummary, PageView } from '../src/transport.js';
import { SaveOutcomeUnknown, SaveRefused } from '../src/save.js';
import { localTransport, type PageBinding, type PageSnapshot } from '../src/transport.js';
import { rememberPages } from '../src/quick-switcher-source.js';
import type { PageState } from '../src/bootstrap.js';
import { subpages, type StoredWork } from '../src/work.js';
import { applyWorkAction } from './work-apply.js';

const attribution = { writerId: '10000000-0000-4000-8000-000000000001', timeMs: 1_000 };
const id = (n: number) => `20000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
/** This page's direct sub-pages, a three-level branch, and pages that are free, attached
 * elsewhere, or above this page. */
export const PAGES = {
  remote: id(1),
  invites: id(2),
  machines: id(3),
  draft: id(4),
  machinesDetail: id(11),
  pairing: id(12),
  inviteCopy: id(13),
  qa: id(14),
  columns: id(21),
  inviteText: id(31),
  machineRows: id(41),
  machineFilter: id(42),
  machineEmpty: id(43),
  dataPlan: id(51),
  adminPrototype: id(52),
  launch: id(53),
  elsewhere: id(54),
  made: id(99),
} as const;
const THIS = 'notes';

export interface WorkPageHook {
  /** Every write the panel sent, with the page it went to. */
  calls: { page: string; action: string; body: unknown }[];
  /** The next attach or create on this page is refused with this code and message. */
  refuse?: { code: string; message: string; childPage?: string };
  /** The next attach on this page has an outcome nobody knows. */
  unknownAttach?: boolean;
  metadataCaptures?: number;
  /** The next rename finds the page changed on another device (#6709). */
  renameStale?: boolean;
  changeWorkOwner?(): void;
  /** Archives or unarchives a page as the owner list then reports it (#5867). */
  setArchived?(page: string, archived: boolean): void;
}
declare global {
  interface Window {
    __workPage?: WorkPageHook;
  }
}

type Row = {
  id: string;
  title: string;
  state: PageState;
  parent?: { page: string; index: number };
  archived?: boolean;
  /** For the Add window's `project:` and `by:` filters (#5868). */
  projects?: string[];
  author?: string;
};
function rows(): Row[] {
  const p = PAGES;
  const under = (page: string, index: number) => ({ page, index });
  return [
    { id: p.remote, title: 'Remote pages v2', state: 'in-progress', parent: under(THIS, 0) },
    { id: p.invites, title: 'Invites tab', state: 'done', parent: under(THIS, 1) },
    { id: p.machines, title: 'Machines list', state: 'in-progress', parent: under(THIS, 2) },
    { id: p.draft, title: 'Release notes draft', state: 'done', parent: under(THIS, 3) },
    { id: p.machinesDetail, title: 'Machines detail', state: 'done', parent: under(p.remote, 0) },
    { id: p.pairing, title: 'Pairing flow', state: 'todo', parent: under(p.remote, 1) },
    { id: p.inviteCopy, title: 'Invite copy', state: 'in-progress', parent: under(p.remote, 2) },
    { id: p.qa, title: 'QA pass', state: 'done', parent: under(p.remote, 3) },
    {
      id: p.columns,
      title: 'Device list columns',
      state: 'done',
      parent: under(p.machinesDetail, 0),
    },
    { id: p.inviteText, title: 'Invite text', state: 'done', parent: under(p.invites, 0) },
    { id: p.machineRows, title: 'Machine rows', state: 'done', parent: under(p.machines, 0) },
    { id: p.machineFilter, title: 'Machine filter', state: 'todo', parent: under(p.machines, 1) },
    {
      id: p.machineEmpty,
      title: 'Machine empty state',
      state: 'todo',
      parent: under(p.machines, 2),
    },
    {
      id: p.dataPlan,
      title: 'Remote data plan design',
      state: 'todo',
      projects: ['pm'],
      author: 'Atlas',
    },
    { id: p.adminPrototype, title: 'Remote admin prototype', state: 'todo', projects: ['pm'] },
    { id: p.launch, title: 'Remote launch', state: 'in-progress' },
    { id: p.elsewhere, title: 'Remote copy deck', state: 'todo', parent: under(p.launch, 1) },
  ];
}
const linked = (): StoredWork => ({
  version: 2,
  order: [PAGES.remote, PAGES.invites, PAGES.machines, PAGES.draft],
});

let root: Root | undefined;
/** This page's title; the `filled` scenario gives it one that cannot fit. */
let pageTitle = 'Release plan';
/** This page's icon (#6997), as the owner's picker last set it. */
let pageIcon: string | undefined;

/**
 * `scenario`: `tree` has four direct sub-pages and a three-level branch; `empty` has none;
 * `filled` is `tree` with long titles, a parent two levels below the top and one archived sub-page.
 * `owner` true is the owner device: this page's binding and every other page's commit writes, and
 * the owner list follows them as the serve would. `tall` gives the page content taller than the
 * viewport, for the pinned-band checks.
 */
export function mountWorkPage(
  owner = false,
  scenario: 'tree' | 'empty' | 'many' | 'filled' | 'work-fields' = 'tree',
  tall = false,
  /** `needs-you`: the serve's state counts the page's waiting question, and its `ownState` (what the
   * page's own status shows, #6997) does not. */
  activityState?: 'working' | 'possibly-stalled' | 'unknown' | 'waiting-ci' | 'needs-you',
  /** The bar's status details filled (#6652): a long blocked reason, three PRs and eight projects;
   * or minimal, with no owner, fields or PR. */
  fill?: 'long' | 'minimal',
) {
  root?.unmount();
  document.getElementById('root')!.style.display = 'none';
  let host = document.getElementById('work-page-fixture');
  if (!host) {
    host = document.createElement('div');
    host.id = 'work-page-fixture';
    document.body.append(host);
  }
  root = createRoot(host);
  const hook: WorkPageHook = { calls: [] };
  window.__workPage = hook;
  const list = rows();
  if (scenario === 'many')
    list.push(
      ...Array.from({ length: 60 }, (_, index): Row => ({
        id: id(200 + index),
        title: `Available page ${String(index + 1).padStart(2, '0')}`,
        state: 'todo',
      })),
    );
  if (scenario === 'empty')
    for (const row of list) if (row.parent?.page === THIS) delete row.parent;
  pageTitle =
    scenario === 'filled'
      ? 'Release plan for the hosted reader, device pairing and the November sharing rollout'
      : fill === 'long'
        ? 'Release plan for the hosted reader and pairing'
        : 'Release plan';
  /** A filled page is shared: the bar holds its Shared mark beside the long title (#6675). */
  const sharing = fill === 'long' ? ('link' as const) : ('private' as const);
  if (scenario === 'filled') {
    const row = (page: string) => list.find((value) => value.id === page)!;
    Object.assign(row(PAGES.launch), {
      title: 'Remote launch and device pairing rollout for the November release',
      parent: { page: id(55), index: 0 },
    });
    row(PAGES.remote).title = 'Remote pages v2 with the hosted reader and its sharing settings';
    row(PAGES.draft).archived = true;
    list.push(
      {
        id: id(55),
        title: 'Q4 platform programme',
        state: 'in-progress',
        parent: { page: id(56), index: 0 },
      },
      { id: id(56), title: '2026 roadmap', state: 'in-progress' },
    );
  }
  let current: StoredWork | undefined = scenario !== 'empty' ? linked() : undefined;
  let manualState: PageState = 'in-progress';
  const source = tall
    ? `<h1>Release plan</h1>${'<p>Plan paragraph.</p>'.repeat(120)}`
    : '<h1>Release plan</h1>';
  const starter = {
    [id(201)]: {
      type: 'heading',
      parent: 'root',
      pos: 'A',
      props: { level: 2 },
      text: { s: 'Requirements', marks: [] },
    },
    [id(202)]: {
      type: 'paragraph',
      parent: 'root',
      pos: 'B',
      props: {},
      text: { s: 'Review the release and confirm the remaining work.', marks: [] },
    },
    [id(203)]: {
      type: 'heading',
      parent: 'root',
      pos: 'C',
      props: { level: 2 },
      text: { s: 'Decisions', marks: [] },
    },
    // The sections' work (#6687): Requirements two of three to-dos checked, Decisions an open
    // to-do and a waiting question, as `workFacts.sections` says.
    ...Object.fromEntries(
      (
        [
          ['B1', 'todo', { checked: true }, 'Confirm the scope'],
          ['B2', 'todo', { checked: true }, 'List the risks'],
          ['B3', 'todo', { checked: false }, 'Sign off the plan'],
          ['D1', 'todo', { checked: false }, 'Pick the date'],
          [
            'D2',
            'question',
            { kind: 'short', description: 'The notes are ready.' },
            'Ship this week?',
          ],
        ] as const
      ).map(([pos, type, props, s], index) => [
        id(210 + index),
        { type, parent: 'root', pos, props, text: { s, marks: [] } },
      ]),
    ),
    [id(204)]: {
      type: 'paragraph',
      parent: 'root',
      pos: 'D',
      props: {},
      text: { s: 'Ship after the checks pass.', marks: [] },
    },
    // A tall page of blocks scrolls its heading under the bar (#6997).
    ...(tall
      ? Object.fromEntries(
          Array.from({ length: 60 }, (_, index) => [
            id(600 + index),
            {
              type: 'paragraph',
              parent: 'root',
              pos: `E${String(index).padStart(2, '0')}`,
              props: {},
              text: { s: 'Plan paragraph.', marks: [] },
            },
          ]),
        )
      : {}),
  };
  const directory = [
    { id: id(88), name: 'gui-3' },
    { id: id(89), name: 'gui-agy' },
  ];
  let assigned = directory.find((agent) => agent.id === id(88));
  const view = (): PageView => ({
    title: pageTitle,
    ...(pageIcon ? { icon: pageIcon } : {}),
    ...(scenario === 'work-fields' ? { originalAuthor: 'Ben Hsieh' } : {}),
    source,
    ...(scenario === 'work-fields'
      ? {
          pageType: 'blocks' as const,
          blocks: starter,
          // The question block waits because its registered question has no answer (#6997).
          questions: [
            {
              id: id(214),
              title: 'Ship this week?',
              state: 'open' as const,
              attribution: { writerId: id(4), timeMs: 1 },
            },
          ],
          threads: [],
        }
      : {}),
    state: manualState,
    pageState: manualState,
    workFacts: {
      state:
        activityState ??
        (fill === 'minimal' ? 'discussing' : scenario === 'work-fields' ? 'blocked' : 'working'),
      ...(activityState === 'needs-you' ? { ownState: 'working' as const } : {}),
      known: true,
      pulls:
        fill === 'long'
          ? [41, 42, 43].map((number, index) => ({
              url: `https://github.com/example/project/pull/${number}`,
              fact: {
                state: (['open', 'merged', 'merged'] as const)[index]!,
                checks: (['PENDING', 'SUCCESS', 'SUCCESS'] as const)[index]!,
                released: index === 2,
                tag: index === 2 ? 'v1.2.3' : null,
                observedAtMs: 1000000,
              },
            }))
          : fill !== 'minimal' &&
              scenario === 'work-fields' &&
              (!activityState || activityState === 'waiting-ci')
            ? [
                {
                  url: 'https://github.com/example/project/pull/42',
                  fact: {
                    state: activityState === 'waiting-ci' ? 'open' : 'merged',
                    checks: 'SUCCESS',
                    released: activityState === 'waiting-ci' ? null : true,
                    tag: activityState === 'waiting-ci' ? null : 'v1.2.3',
                    observedAtMs: 1000000,
                  },
                },
              ]
            : [],
      activity: {
        state: activityState === 'unknown' ? ('unknown' as const) : ('working' as const),
        lastActivityMs: activityState === 'possibly-stalled' ? 1000000 : 9880000,
        observedAtMs: 10000000,
      },
      lastActivityAtMs: 9880000,
      // Sections are progress (#6619): the starter's two headings, one with a question waiting.
      ...(scenario === 'work-fields'
        ? {
            sections: [
              {
                id: id(201),
                title: 'Requirements',
                level: 2,
                done: 2,
                total: 3,
                state: 'working' as const,
              },
              {
                id: id(203),
                title: 'Decisions',
                level: 2,
                done: 0,
                total: 1,
                state: 'needs-you' as const,
                questions: 1,
              },
            ],
          }
        : {}),
      asOfMs: 10000000,
    },
    ...(scenario === 'work-fields' && fill !== 'minimal'
      ? {
          priority: 'high' as const,
          owner: assigned,
          next: 'Review the mockup',
          ...(activityState
            ? {}
            : {
                blocked:
                  fill === 'long'
                    ? 'Waiting for Core to decide whether the reader keeps its own session, and for Remote to publish the paired door that carries it'
                    : 'Waiting for Core',
              }),
        }
      : {}),
    ...(current ? { work: current } : {}),
  });
  const summary = (row: Row): PageSummary => ({
    id: row.id,
    title: row.title,
    state: row.state,
    sharing: 'private',
    ...(scenario === 'work-fields' && row.id === PAGES.remote ? { workNumber: 'COLAB-129' } : {}),
    ...(row.archived ? { archived: true } : {}),
    ...(row.projects ? { projects: row.projects } : {}),
    ...(row.parent || row.author
      ? {
          summary: {
            comments: 0,
            waiting: false,
            needsYou: 0,
            ...(row.parent ? { parent: row.parent } : {}),
            ...(row.author ? { author: row.author } : {}),
            ...(scenario === 'work-fields' && row.id === PAGES.remote
              ? {
                  fields: {
                    priority: 'high' as const,
                    owner: { id: id(88), name: 'gui-3' },
                    next: 'Review the mockup',
                    blocked: 'Waiting for Core',
                  },
                }
              : {}),
          },
        }
      : {}),
  });
  const listed = (): PageSummary[] => [
    {
      id: THIS,
      title: pageTitle,
      state: manualState,
      sharing,
      ...(scenario === 'work-fields'
        ? {
            workNumber: 'COLAB-128',
            projects:
              fill === 'long'
                ? ['Colab', 'Core', 'Web Ops', 'Remote', 'Design', 'Release', 'Docs', 'Pairing']
                : ['Colab'],
          }
        : {}),
      summary: {
        comments: 0,
        waiting: false,
        needsYou: 0,
        parent: { page: PAGES.launch, index: 0 },
      },
    },
    ...list.map(summary),
  ];
  let publish: ((value: PageView) => void) | undefined;
  hook.changeWorkOwner = () => {
    assigned = undefined;
    publish?.(view());
  };
  const settle = () => new Promise((resolve) => setTimeout(resolve, 30));
  /** The serve's effect of this page's list on the owner list: each listed page's parent link. */
  const reflect = () => {
    const order = current ? subpages(current) : [];
    for (const row of list) {
      const index = order.indexOf(row.id);
      if (index >= 0) row.parent = { page: THIS, index };
      else if (row.parent?.page === THIS) delete row.parent;
    }
  };
  const ownerControls: Partial<PageBinding> = {
    canWork: () => true,
    canMetadata: () => true,
    metadataRevision: async (shown, scope) => {
      hook.metadataCaptures = (hook.metadataCaptures ?? 0) + 1;
      if (scope === 'team' && shown.owner?.id !== assigned?.id)
        throw new SaveRefused('COLAB_STALE_BASE', 'Page metadata changed.');
      return `v1:${'a'.repeat(64)}`;
    },
    metadata: async (action, body) => {
      hook.calls.push({ page: THIS, action, body });
      if (action === 'page.title') {
        if (hook.renameStale) {
          hook.renameStale = false;
          throw new SaveRefused('COLAB_STALE_BASE', 'Page metadata changed.');
        }
        pageTitle = String(body.title);
      } else if (action === 'page.icon') pageIcon = (body.icon as string | null) ?? undefined;
      else if (action === 'page.set' && 'owner' in body)
        assigned = directory.find((agent) => agent.id === body.owner);
      else manualState = body.state as PageState;
      publish?.(view());
    },
    async work(action, body) {
      hook.calls.push({ page: THIS, action, body });
      await settle();
      if (action === 'subpage.attach' && hook.unknownAttach) {
        hook.unknownAttach = false;
        throw new SaveOutcomeUnknown('fixture-attach');
      }
      if (hook.refuse && (action === 'subpage.attach' || action === 'subpage.create')) {
        const { code, message, childPage } = hook.refuse;
        hook.refuse = undefined;
        throw new SaveRefused(code, message, undefined, childPage);
      }
      const base = current ?? { version: 2 as const, order: [] };
      if (action === 'subpage.create') {
        // The serve makes the page, its heading the typed title, and attaches it in one write.
        list.push({ id: PAGES.made, title: String(body.title), state: 'todo' });
        current = applyWorkAction(base, 'subpage.attach', { pageId: PAGES.made }, attribution);
        reflect();
        publish?.(view());
        return { childPage: PAGES.made };
      }
      current = applyWorkAction(base, action, body, attribution);
      reflect();
      publish?.(view());
      return {};
    },
  };
  const binding: PageBinding = {
    subscribe(next) {
      publish = next;
      next(view());
      return () => {};
    },
    ...(owner ? ownerControls : {}),
    async edit() {
      return { merged: false };
    },
    async export() {
      throw new Error('No export in this fixture');
    },
    close() {},
  };
  /** Another page, opened only for one owner write: its state, or detaching one of its sub-pages. */
  const otherBinding = (row: Row): PageBinding => ({
    subscribe(next) {
      next({ title: row.title, source: '<p>Other page</p>', state: row.state });
      return () => {};
    },
    canWork: () => owner,
    canMetadata: () => owner,
    metadataRevision: async (shown) => {
      if ((shown.pageState ?? 'todo') !== row.state)
        throw new SaveRefused('COLAB_STALE_BASE', 'Page metadata changed.');
      return `v1:${'b'.repeat(64)}`;
    },
    metadata: async (action, body) => {
      hook.calls.push({ page: row.id, action, body });
      await settle();
      row.state = body.state as PageState;
    },
    async work(action, body) {
      hook.calls.push({ page: row.id, action, body });
      await settle();
      const child = list.find((page) => page.parent?.page === row.id && page.id === body.pageId);
      if (action === 'subpage.detach' && child) delete child.parent;
      return {};
    },
    async edit() {
      return { merged: false };
    },
    async export() {
      throw new Error('No export in this fixture');
    },
    close() {},
  });
  const transport = localTransport('Review space', [
    {
      id: THIS,
      title: pageTitle,
      source,
      sharing,
      binding,
      ...(scenario === 'work-fields'
        ? {
            pageType: 'blocks' as const,
            blocks: starter,
            workNumber: 'COLAB-128',
            priority: 'high' as const,
            owner: { id: id(88), name: 'gui-3' },
          }
        : {}),
    },
  ]);
  const routed = {
    ...transport,
    ...(owner && scenario === 'work-fields'
      ? {
          management: {
            agents: async () => directory,
            read: async () => {
              throw new Error('Not used by this fixture');
            },
            prepare: async () => {
              throw new Error('Not used by this fixture');
            },
            send: async () => {
              throw new Error('Not used by this fixture');
            },
            verify: async () => {
              throw new Error('Not used by this fixture');
            },
            setProjects: async () => {},
            manageProject: async () => {},
            setPinned: async () => {},
            newPage: async () => {
              throw new Error('Not used by this fixture');
            },
            setDefaultTemplate: async () => 'starter',
            readTemplates: async () => ({ default: 'starter', templates: [] }),
          },
        }
      : {}),
    async spaceHome() {
      return { title: 'Review space', pages: listed() };
    },
    async page(pageId: string, signal?: AbortSignal): Promise<PageSnapshot> {
      if (pageId === THIS) return transport.page(pageId, signal);
      const row = list.find((page) => page.id === pageId);
      if (!row) throw new Error('No such page');
      return {
        ...summary(row),
        source: '<p>Other page</p>',
        pageState: row.state,
        binding: otherBinding(row),
      };
    },
    backendName: 'Studio Mac',
  };
  rememberPages(routed, undefined, listed());
  hook.setArchived = (page, archived) => {
    const row = list.find((value) => value.id === page)!;
    row.archived = archived;
    // Archiving never detaches: the parent link stays, and the owner list says archived.
    rememberPages(routed, undefined, listed());
  };
  // Start on the actual page, so the router assigns its history key to this entry (#7570).
  history.replaceState(null, '', `#/pages/${THIS}`);
  root.render(<RouterProvider router={createAppRouter(routed)} />);
}
