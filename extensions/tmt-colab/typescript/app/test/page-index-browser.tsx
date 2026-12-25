/** Page-index presentations with deterministic metadata and no real transport effects. */
import { Profiler, StrictMode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { createAppRouter } from '../src/router.js';
import { localTransport, type PageSnapshot } from '../src/transport.js';

export const indexNow = Date.UTC(2026, 9, 9, 0, 0);
let root: Root | undefined;
let reread: (() => Promise<void>) | undefined;
/** The list read again, as Home does while pages have no summary yet. */
export const readListAgain = () => reread!();
let initialUpdateLabels: string[] | undefined;
export const firstUpdateLabels = () => initialUpdateLabels;
function page(index: number, changes: Partial<PageSnapshot> = {}): PageSnapshot {
  return {
    id: `c${String(index).padStart(7, '0')}-1111-4111-8111-000000000001`,
    title: `Page ${String(index).padStart(3, '0')}`,
    sharing: 'private',
    archived: false,
    source: '<h1>Local page fixture</h1>',
    lastUpdateAtMs: indexNow - index * 60000,
    retentionDays: 30,
    ...changes,
  };
}

export async function mountPageIndex(
  size: 'few' | 'many' | 'missing',
  unknownUpdateAtMs: number | null = null,
) {
  document.getElementById('root')!.style.display = 'none';
  let host = document.getElementById('index-fixture');
  if (!host) {
    host = document.createElement('div');
    host.id = 'index-fixture';
    document.body.append(host);
  }
  root?.unmount();
  root = createRoot(host);
  initialUpdateLabels = undefined;
  const container = host;
  missingTitleReads.length = 0;
  const pages =
    size === 'missing'
      ? Array.from({ length: 30 }, (_, i) =>
          page(i + 1, {
            title: i === 0 ? 'Cached title' : 'Untitled page',
            titleMissing: i !== 0,
          }),
        )
      : size === 'many'
        ? // The scroll fixture has no background worker to fill missing summaries. Give it the
          // completed list so Home does not keep requesting the same 200 pages during keyboard input.
          Array.from({ length: 200 }, (_, index) =>
            page(200 - index, { summary: { comments: 0, waiting: false, needsYou: 0 } }),
          )
        : [
            page(1, { title: 'Older notes', lastUpdateAtMs: indexNow - 86400000 * 3 }),
            page(3, {
              title: 'Beta update',
              sharing: 'public',
              lastUpdateAtMs: indexNow - 3600000,
            }),
            page(2, { title: 'Alpha update', sharing: 'link', lastUpdateAtMs: indexNow - 3600000 }),
            page(4, { title: 'Archived notes', archived: true }),
            page(5, { title: '', archived: true, lastUpdateAtMs: unknownUpdateAtMs }),
          ];
  const transport = localTransport('Studio pages', pages);
  const router = createAppRouter({
    ...transport,
    ...(size === 'missing'
      ? {
          readTitle: async (
            id: string,
            budget: { remainingBytes: number },
            signal: AbortSignal,
          ) => {
            signal.throwIfAborted();
            const node = document.querySelector<HTMLElement>(`[data-page-id="${id}"] a`)!;
            const rect = node.getBoundingClientRect();
            missingTitleReads.push({ id, visible: rect.bottom > 0 && rect.top < innerHeight });
            budget.remainingBytes -= 64;
            return `Loaded ${id}`;
          },
        }
      : {}),
    management: {
      read: async () => {
        throw new Error('No management in index fixture');
      },
      prepare: async () => {
        throw new Error('No writes in index fixture');
      },
      send: async () => {
        throw new Error('No sends in index fixture');
      },
      verify: async () => {
        throw new Error('No writes in index fixture');
      },
      manageProject: async () => {},
      setPinned: async () => {},
      newPage: async () => {
        throw new Error('not in this fixture');
      },
      setDefaultTemplate: async () => 'starter',
      readTemplates: async () => ({ default: 'starter', templates: [] }),
      setProjects: async () => {
        throw new Error('No writes in index fixture');
      },
    },
    spaceHome: async () => ({ title: 'Studio pages', pages }),
  });
  reread = () => router.invalidate();
  // The list opens on In progress; these pages have not reported tasks and the index is the subject.
  location.hash = '/work/list?stage=all';
  const content = (
    <Profiler
      id="page-index"
      onRender={() => {
        const times = container.querySelectorAll('.page-list-table [data-page-id] time');
        if (times.length && initialUpdateLabels === undefined) {
          // Capture the first committed DOM before passive effects can correct it.
          initialUpdateLabels = Array.from(times, (time) => time.textContent ?? '');
        }
      }}
    >
      <RouterProvider router={router} />
    </Profiler>
  );
  root.render(size === 'missing' ? <StrictMode>{content}</StrictMode> : content);
  const mounted = root;
  return () => {
    mounted.unmount();
    router.history.destroy();
    if (root === mounted) root = undefined;
  };
}

const missingTitleReads: { id: string; visible: boolean }[] = [];
export const titleReadCalls = () => structuredClone(missingTitleReads);
