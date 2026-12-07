/** Isolated screen presentations; no real space, device or transport is opened. */
import { createRoot, type Root } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { createAppRouter } from '../src/router.js';
import { ReaderApp, type ReaderState } from '../src/reader-app.js';
import { MountedNotice } from '../src/mounted-app.js';
import { text } from '../src/strings.js';
import { localTransport, type PageSnapshot } from '../src/transport.js';
import { ReopenFailedError } from '../src/registration.js';
import { SessionLimitError } from '../src/session-limit-error.js';

export type RecoveryFailure =
  | 'uncertain'
  | 'capacity'
  | 'ended'
  | 'gone'
  | 'denied'
  | 'mismatch'
  | 'missing'
  | 'revoked'
  | 'expired';

function recoveryFailure(kind: RecoveryFailure): Error {
  switch (kind) {
    case 'uncertain':
      return new Error(text.reconnectFailed);
    case 'capacity':
      return new SessionLimitError(8);
    case 'ended':
      return new Error('REMOTE_SESSION_ENDED');
    case 'gone':
      return new Error('Page unavailable');
    case 'denied':
      return new Error('REMOTE_SCOPE_DENIED');
    case 'missing':
      return new ReopenFailedError('unpaired');
    case 'mismatch':
    case 'revoked':
    case 'expired':
      return new ReopenFailedError(kind);
  }
}

let root: Root | undefined;
const id = 'a19c0460-1111-4111-8111-000000000001';
const source = `<!doctype html><style>body{margin:0;background:#fff;color:#343b58;font:16px/1.7 system-ui}main{max-width:900px;margin:auto;padding:40px}section{padding:36px 0;border-top:1px solid #dde2ee}</style><main><h1>Release notes</h1>${Array.from({ length: 12 }, (_, index) => `<section><h2>Working note ${index + 1}</h2><p>A clear place to read and share work. The header stays close while the document scrolls.</p></section>`).join('')}</main>`;
export type Screen =
  | 'pages'
  | 'archived'
  | 'empty'
  | 'page'
  | 'error'
  | 'reconnect-error'
  | 'reconnect-terminal'
  | 'not-found'
  | 'mounted-opening'
  | 'mounted-failed'
  | 'reader'
  | 'reader-opening'
  | 'reader-invalid'
  | 'reader-older'
  | 'reader-ended'
  | 'reader-failed';

export async function mount(screen: Screen, failure: RecoveryFailure = 'uncertain') {
  document.getElementById('root')!.style.display = 'none';
  let host = document.getElementById('chrome-fixture');
  if (!host) {
    host = document.createElement('div');
    host.id = 'chrome-fixture';
    document.body.append(host);
  }
  root?.unmount();
  root = createRoot(host);
  if (screen.startsWith('reader')) {
    await import('../src/reader-style.css');
    const state: ReaderState =
      screen === 'reader'
        ? { kind: 'ready', view: { title: 'Release notes', source } }
        : {
            kind: screen.slice('reader-'.length) as
              | 'opening'
              | 'invalid'
              | 'older'
              | 'ended'
              | 'failed',
          };
    root.render(<ReaderApp state={state} />);
  } else if (screen.startsWith('mounted-')) {
    const state = screen === 'mounted-opening' ? 'loading' : 'failed';
    root.render(<MountedNotice state={state} />);
  } else {
    const pages: PageSnapshot[] = Array.from(
      { length: screen === 'empty' ? 0 : 24 },
      (_, index) => ({
        id: index === 0 ? id : `b${String(index).padStart(7, '0')}-1111-4111-8111-000000000001`,
        title: index === 1 ? '' : index === 0 ? 'Release notes' : `Working notes ${index + 1}`,
        source,
        sharing: 'private',
        archived: screen === 'archived',
        retentionDays: 30,
        expiresAtMs: null,
        lastUpdateAtMs: null,
        warnings: [],
      }),
    );
    const transport = localTransport('Studio pages', pages);
    const router = createAppRouter({
      ...transport,
      backendName: 'Studio Mac',
      management: {
        read: async () => {
          throw new Error('No management in layout fixture');
        },
        prepare: async () => {
          throw new Error('No writes in layout fixture');
        },
        send: async () => {
          throw new Error('No sends in layout fixture');
        },
        verify: async () => {
          throw new Error('No writes in layout fixture');
        },
        manageProject: async () => {},
        setPinned: async () => {},
        newPage: async () => {
          throw new Error('not in this fixture');
        },
        setDefaultTemplate: async () => 'starter',
        readTemplates: async () => ({ default: 'starter', templates: [] }),
        setProjects: async () => {
          throw new Error('No writes in layout fixture');
        },
      },
      spaceHome: async () => {
        if (screen === 'reconnect-error') throw new Error(text.reconnectFailed);
        return { title: 'Studio pages', pages };
      },
      page: async (pageId, signal) => {
        const snapshot = await transport.page(pageId, signal);
        if (screen !== 'reconnect-terminal') return snapshot;
        return {
          ...snapshot,
          binding: {
            subscribe: (_, failed) => {
              failed(recoveryFailure(failure));
              return () => {};
            },
            edit: async () => {
              throw new Error('No edits in failure fixture');
            },
            export: async () => {
              throw new Error('No exports in failure fixture');
            },
            close: () => {},
          },
        };
      },
    });
    location.hash =
      screen === 'page' || screen === 'reconnect-terminal'
        ? `/pages/${id}`
        : screen === 'error'
          ? '/blocked'
          : screen === 'not-found'
            ? '/missing'
            : screen === 'pages'
              ? // The list opens on In progress, and these pages have not reported their tasks.
                '/work/list?stage=all'
              : // The archived and empty lists are the list too; a bare address opens Home (#7113).
                screen === 'archived' || screen === 'empty'
                ? '/work/list'
                : '/';
    root.render(<RouterProvider router={router} />);
  }
}
