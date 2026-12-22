/** Document tabs (#7522) over the real router as the TMT app hosts it at `/colab/`. Every page opens
 * through a binding that only counts, so a test can see which pages hold a live connection. */
import { createRoot, type Root } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { hostInShell } from '../src/entry.js';
import type { ManagementPort } from '../src/management.js';
import { createAppRouter, shellLocation } from '../src/router.js';
import { localTransport, type PageSnapshot, type PageSummary } from '../src/transport.js';

const id = (n: number) => `c010000${n}-1111-4111-8111-000000000001`;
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
const pages = [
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

let root: Root | undefined;
let opened: string[] = [];
let live: string[] = [];
/** Pages opened since the mount, and the ones still connected, by their number. */
export const connections = () => ({ opened, live });
let bindings: WeakRef<object>[] = [];
/** Bindings of the pages opened since the mount that are still in memory. */
export const held = () => bindings.filter((binding) => binding.deref()).length;

/** `unread` is a page whose title the list has not read yet. */
export function mountTabs(url: string, unread?: string) {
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
      layout: 'column',
      source: `<h1>${row.title}</h1><p>Body of ${row.title}</p>${row.id === lead ? `<a href="/colab/pages/${id(4)}">Plan</a>` : ''}<div style="height:2400px"></div>`,
    })),
  );
  const open = transport.page;
  transport.page = async (pageId, signal) => {
    const name = pages.find((row) => row.id === pageId)!.title;
    const snapshot = await open(pageId, signal);
    opened = [...opened, name];
    live = [...live, name];
    let subscribers = 0;
    const close = () => void (live = live.filter((held) => held !== name));
    const page = {
      ...snapshot,
      binding: {
        // As a live page does, the connection closes with its last subscriber.
        subscribe: () => {
          subscribers += 1;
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
      },
    };
    bindings.push(new WeakRef(page.binding));
    return page;
  };
  transport.spaceHome = async () => ({
    title: 'Colab',
    pages: pages.map((row) =>
      row.id === unread ? { ...row, title: '', titleMissing: true, workNumber: 'W-3' } : row,
    ),
    pageIds: [
      ...pages.map((row) => ({ pageId: row.id, deleted: false })),
      { pageId: id(0), deleted: true },
    ],
  });
  // The Teams menu shows for a signed-in owner; nothing here uses the port.
  Object.assign(transport, { management: {} as ManagementPort });
  root = createRoot(host);
  root.render(<RouterProvider router={createAppRouter(transport)} />);
}
