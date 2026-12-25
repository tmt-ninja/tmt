/** Document tabs (#7522) over the real router as the TMT app hosts it at `/colab/`. Every page opens
 * through a binding that only counts, so a test can see which pages hold a live connection. */
import { createRoot, type Root } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { hostInShell } from '../src/entry.js';
import type { ManagementPort } from '../src/management.js';
import { createAppRouter, shellLocation } from '../src/router.js';
import type { ThreadView } from '../src/thread-records.js';
import {
  localTransport,
  type PageSnapshot,
  type PageSummary,
  type PageView,
} from '../src/transport.js';

import { sheetPages, type SheetPage } from './sheet-pages.js';

const id = (n: number) => `c01${String(n).padStart(5, '0')}-1111-4111-8111-000000000001`;
const lead = id(1);
const page = (
  n: number,
  title: string,
  fields: { team?: string; owner?: string; parent?: string; needsYou?: number } = {},
): PageSummary => ({
  id: id(n),
  title,
  sharing: 'private',
  summary: {
    comments: 0,
    waiting: false,
    needsYou: fields.needsYou ?? 0,
    ...(fields.team || fields.owner
      ? {
          fields: {
            ...(fields.team ? { team: fields.team } : {}),
            ...(fields.owner ? { owner: { id: id(9), name: fields.owner } } : {}),
          },
        }
      : {}),
    ...(fields.parent ? { parent: { page: fields.parent, index: 0 } } : {}),
  } as PageSummary['summary'],
});
const listed = [
  page(1, 'GUI squad board', { team: 'tmt-gui' }),
  page(2, 'Chat panel follow-ups', { owner: 'gui-6', parent: lead, needsYou: 1 }),
  page(3, 'Core decisions', { team: 'tmt-core' }),
  page(4, 'Release plan', { parent: lead }),
  // Enough for the strip to overflow, the first with a title no tab can hold.
  page(5, 'Go rewrite: progress, open decisions and the order the last extensions move in'),
  page(6, 'Settings notes'),
  page(7, 'Blog draft'),
  page(8, 'Nightly report'),
  page(9, 'Install checks: a second long title that the overflow list has to cut short as well'),
];

/** Eleven more, for a window with many tabs: short, Chinese and equal titles, and pages of blocks. */
const crowd = [
  // Shared, so its bar says a word the others do not.
  {
    ...page(10, '專案討論與進度追蹤：這一週要決定的事情和下一步', { team: 'tmt-gui', needsYou: 2 }),
    sharing: 'link' as const,
  },
  page(11, 'QA', { owner: 'gui-6' }),
  page(12, '週報', { team: 'tmt-core' }),
  page(13, 'Untitled'),
  page(14, 'Untitled'),
  { ...page(15, 'Topic 15'), icon: '🧭' },
  { ...page(16, 'Topic 16'), archived: true },
  ...Array.from({ length: 4 }, (_, at) => page(17 + at, `Topic ${17 + at}`)),
];
const WORDS = 'The words of a page that a team has kept for some weeks. '.repeat(4);
/** 131 threads of a page, one with 281 comments. */
const discussion = (pageId: string): ThreadView[] =>
  Array.from({ length: 131 }, (_, index): ThreadView => {
    const at = String(1_760_000_000_000 + index * 1000);
    const key = (n: number) => `${n.toString(16).padStart(8, '0')}-2222-4222-8222-000000000002`;
    const common = {
      version: 1 as const,
      spaceId: id(8),
      pageId,
      epoch: '1',
      senderDevice: id(9),
      deviceName: 'Asker browser',
      revision: '1',
      at,
      deleted: false,
    };
    const ref = { writer: id(9), id: key(index) };
    return {
      ...common,
      kind: 'thread',
      threadId: ref.id,
      createdAt: at,
      anchor: { exact: `Paragraph ${1 + (index % 44)}.`, prefix: '', suffix: '' },
      resolved: false,
      ref,
      comments: Array.from({ length: index ? 10 : 281 }, (_, n) => ({
        ...common,
        kind: 'comment' as const,
        messageId: key(1000 + index * 300 + n),
        thread: ref,
        body: `Reply ${n}. ${WORDS.repeat(5)}`.slice(0, 1150),
        ref: { writer: id(9), id: key(1000 + index * 300 + n) },
      })),
    };
  });
/** One thread on each of these passages of a sheet page; the last two are on one line. */
const sheetThreads = (pageId: string): ThreadView[] =>
  ['Passage 1 of the page.', 'Passage 2 of the page.', 'Passage 3 of', 'the page. The team'].map(
    (exact, index) => ({
      ...discussion(pageId)[index + 1]!,
      anchor: { exact, prefix: index === 3 ? 'Passage 3 of ' : '', suffix: '' },
    }),
  );
/** Pages of blocks; every other page is HTML. */
const blockPages = [id(3), id(11), id(15)];

let root: Root | undefined;
let opened: string[] = [];
let live: string[] = [];
/** Pages opened since the mount, and the ones still connected, by their number. */
export const connections = () => ({ opened, live });
let bindings: WeakRef<object>[] = [];
/** Bindings of the pages opened since the mount that are still in memory. */
export const held = () => bindings.filter((binding) => binding.deref()).length;

/** `unread` is a page whose title the list has not read yet. A page's load takes `wait` and the
 * list's `listWait` milliseconds; `many` adds the pages of a window with twenty tabs, and `large` gives
 * the first and third page 45 blocks or paragraphs and 131 threads, about 1.85 MB of comments. A page
 * in `agents`, by its number, has an owner agent in that state, which each visit reads anew. */
export function mountTabs(
  url: string,
  unread?: string,
  {
    wait = 0,
    listWait = 0,
    many = false,
    blocks,
    large = false,
    sheet,
    comments = true,
    agents = {},
  }: {
    wait?: number;
    listWait?: number;
    many?: boolean;
    large?: boolean;
    blocks?: PageSnapshot['blocks'];
    /** The first page is this HTML page with a design of its own. */
    sheet?: SheetPage;
    comments?: boolean;
    agents?: Record<number, 'working' | 'idle' | 'unknown' | 'ended'>;
  } = {},
) {
  const agentOf = (pageId: string) =>
    Object.entries(agents).find(([number]) => id(Number(number)) === pageId);
  const pages = many ? [...listed, ...crowd] : listed;
  root?.unmount();
  document.getElementById('tabs-fixture')?.remove();
  document.getElementById('root')?.setAttribute('hidden', '');
  const host = document.createElement('div');
  host.id = 'tabs-fixture';
  document.body.append(host);
  opened = [];
  live = [];
  bindings = [];
  history.replaceState(null, '', url);
  hostInShell(null);
  shellLocation();
  const transport = localTransport(
    'Colab',
    pages.map((row): PageSnapshot => ({
      ...row,
      ...(many && (blockPages.includes(row.id) || (blocks && row.id !== lead))
        ? {
            pageType: 'blocks' as const,
            blocks:
              blocks ??
              Object.fromEntries(
                Array.from({ length: large && row.id === id(3) ? 45 : 1 }, (_, at) => [
                  id(90 + at),
                  {
                    type: 'paragraph' as const,
                    parent: 'root' as const,
                    pos: `A${String.fromCharCode(65 + Math.floor(at / 26), 65 + (at % 26))}`,
                    props: {},
                    text: {
                      s: at ? `Paragraph ${at}. ${WORDS}` : `Body of ${row.title}`,
                      marks: [],
                    },
                  },
                ]),
              ),
          }
        : {}),
      ...(large && [id(1), id(3)].includes(row.id) ? { threads: discussion(row.id) } : {}),
      ...(sheet && row.id === lead
        ? {
            source: sheetPages[sheet],
            ...(comments ? { threads: sheetThreads(row.id) } : {}),
          }
        : {
            layout: 'column' as const,
            source: `<h1>${row.title}</h1><p>Body of ${row.title}</p>${row.id === lead ? `<a href="/colab/pages/${id(4)}">Plan</a>` : ''}<div style="height:2400px"></div>`,
          }),
    })),
  );
  const open = transport.page;
  transport.page = async (pageId, signal) => {
    const name = pages.find((row) => row.id === pageId)!.title;
    if (wait) await new Promise((done) => setTimeout(done, wait));
    const snapshot = await open(pageId, signal);
    opened = [...opened, name];
    live = [...live, name];
    let subscribers = 0;
    const close = () => void (live = live.filter((held) => held !== name));
    const agent = agentOf(pageId);
    const page = {
      ...snapshot,
      ...(agent ? { creationRecipient: { machineId: id(8), agentId: id(9) } } : {}),
      binding: {
        ...(agent
          ? {
              ask: {
                observeDestinations: async () => {
                  await new Promise((done) => setTimeout(done, 120));
                  return {
                    kind: 'ready',
                    checkedAt: Date.now(),
                    destinations: [
                      {
                        machine: id(8),
                        agent: id(9),
                        agentName: `Agent ${agent[0]}`,
                        activity: { state: agent[1], sinceMs: 0 },
                      },
                    ],
                  };
                },
              },
            }
          : {}),
        // As a live page does, the connection closes with its last subscriber.
        subscribe: (publish: (view: PageView) => void) => {
          subscribers += 1;
          // One page is a template, so it has a chip of its own in the bar.
          if (many && pageId === id(10))
            queueMicrotask(() =>
              publish({
                source: snapshot.source,
                title: snapshot.title,
                layout: snapshot.layout,
                template: { name: snapshot.title, description: '' },
              }),
            );
          return () => {
            subscribers -= 1;
            if (subscribers === 0) close();
          };
        },
        edit: async () => {
          throw new Error('The fixture binding does not save');
        },
        export: async () => {
          throw new Error('The fixture binding does not export');
        },
        close,
      } as PageSnapshot['binding'],
    };
    bindings.push(new WeakRef(page.binding!));
    return page;
  };
  transport.spaceHome = async () => {
    if (listWait) await new Promise((done) => setTimeout(done, listWait));
    return {
      title: 'Colab',
      pages: pages.map((row) =>
        row.id === unread ? { ...row, title: '', titleMissing: true, workNumber: 'W-3' } : row,
      ),
    };
  };
  // The one page the space no longer has, which its list does not name.
  transport.namedPages = async (selector) => ({
    pages: id(0).startsWith(selector) ? [{ pageId: id(0), deleted: true }] : [],
    more: false,
  });
  // The Teams menu shows for a signed-in owner; nothing here uses the port.
  Object.assign(transport, { management: {} as ManagementPort });
  root = createRoot(host);
  root.render(<RouterProvider router={createAppRouter(transport)} />);
}
