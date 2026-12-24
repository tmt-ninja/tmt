// @vitest-environment jsdom
import { RouterProvider } from '@tanstack/react-router';
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import type { AttachmentBinding } from '../src/attachment-service.js';
import { AttachmentReadError } from '../src/attachments.js';
import type { DraftStore } from '../src/draft-store.js';
import { MessageAttachments } from '../src/message-attachments.js';
import { createAppRouter } from '../src/router.js';
import type { CommentView, ThreadView } from '../src/thread-records.js';
import type { PageBinding, PageSnapshot, PageTransport, PageView } from '../src/transport.js';
import { id } from './ask-fixtures.js';

// The design system loader pulls browser-only inline CSS.
vi.mock('../src/design-system.js', () => ({
  BUILT_IN_SYSTEM: undefined,
  builtIn: () => false,
  followedSystem: () => undefined,
  loadDesignFrame: async () => {},
  pinContent: () => '',
  readerDesignSystem: () => undefined,
}));
vi.mock('../src/renderer.js', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../src/renderer.js')>()),
  PageRenderer: class {
    render() {}
    destroy() {}
    highlights() {}
    scrollAnchor() {}
    focusThread() {}
  },
}));

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

const png = Uint8Array.from(
  atob(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  ),
  (c) => c.charCodeAt(0),
);

function chatThread(pageId: string, messageId: string): ThreadView {
  const comment: CommentView = {
    ref: { writer: id(2), id: messageId },
    threadId: id(2),
    messageId,
    revision: '1',
    body: 'Image note',
    at: '1700000000000',
    deleted: false,
    attachments: [
      {
        version: 1,
        attachmentId: id(10),
        space: id(1),
        page: pageId,
        epoch: id(1),
        namespace: 'own',
        objectId: id(11),
        authorDevice: id(2),
        membershipRevision: '1',
        source: { kind: 'message', writerId: id(2), messageId, messageRevision: '1' },
        envelopeHash: '0'.repeat(64),
        signature: 'AAAA',
        payloadSha256: '0'.repeat(64),
        payloadBytes: String(png.length),
        plaintextBytes: String(png.length),
        filename: 'preview-dot.png',
        mediaType: 'image/png',
      },
    ],
  } as unknown as CommentView;
  return {
    ref: { writer: id(2), id: id(2) },
    threadId: id(2),
    revision: '1',
    anchor: null,
    resolved: false,
    deleted: false,
    comments: [comment],
  } as unknown as ThreadView;
}

function stubIntersection() {
  const observed = new Set<() => void>();
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(
        private report: (
          entries: Pick<
            IntersectionObserverEntry,
            'isIntersecting' | 'intersectionRatio' | 'boundingClientRect'
          >[],
        ) => void,
      ) {}
      private shows: Array<() => void> = [];
      observe() {
        const show = () =>
          this.report([
            {
              isIntersecting: true,
              intersectionRatio: 1,
              boundingClientRect: new DOMRect(0, 0, 10, 10),
            },
          ]);
        this.shows.push(show);
        observed.add(show);
        queueMicrotask(show);
      }
      disconnect() {
        for (const show of this.shows) observed.delete(show);
        this.shows = [];
      }
    },
  );
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 10, 10));
  return {
    notifyAll: () => observed.forEach((show) => show()),
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

function setupReload({ failing = 0 }: { failing?: number } = {}) {
  const space = 'a'.repeat(32);
  const pageId = id(20);
  const messageId = id(21);
  const initial = { url: location.href, state: history.state };
  const meta = document.createElement('meta');
  meta.name = 'tmt-colab-mount';
  meta.content = '/r/abcdefghijklmnop/x/colab/';
  document.head.append(meta);
  history.replaceState(
    null,
    '',
    `/r/abcdefghijklmnop/x/colab/#space=${space}&path=%2Fpages%2F${pageId}`,
  );
  sessionStorage.setItem('tmt:colab:side-panel', 'chat');

  const io = stubIntersection();
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: false,
    media: query,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  }));
  vi.stubGlobal('scrollTo', () => {});
  Object.defineProperty(document, 'fonts', {
    configurable: true,
    value: { status: 'loaded', ready: Promise.resolve() },
  });

  const state = {
    scope: 'head:1',
    reads: [] as string[],
    failing,
    pending: [] as Array<() => void>,
    releaseDrafts: () => {},
  };
  const draftsGate = deferred<ReadonlyMap<string, never> | undefined>();
  state.releaseDrafts = () => draftsGate.resolve(new Map<string, never>());

  const drafts: DraftStore = {
    load: () => draftsGate.promise,
    apply: async () => true,
  };

  const attachments = {
    scope: () => state.scope,
    limits: async () => ({ payloadBytes: 1024 }),
    upload: async () => {
      throw new Error('unused');
    },
    resume: async () => {
      throw new Error('unused');
    },
    discard: async () => {},
    open: async (_reference, descriptor) => {
      state.reads.push(`${descriptor.filename} ${state.scope}`);
      const gate = deferred<void>();
      state.pending.push(() => gate.resolve());
      await gate.promise;
      if (state.failing-- > 0) throw new AttachmentReadError('unavailable');
      return png.slice();
    },
  } satisfies AttachmentBinding;

  const thread = chatThread(pageId, messageId);
  const view: PageView = {
    source: '<p>Hello</p>',
    title: 'Reload page',
    discussionPending: false,
    ownData: true,
    threads: [thread],
    asks: [],
    threadPresentations: [],
  };
  let publish!: (next: PageView) => void;
  const binding: PageBinding = {
    subscribe(next) {
      publish = next;
      queueMicrotask(() => publish(view));
      return () => {};
    },
    edit: async () => ({ merged: false }),
    export: async () => {
      throw new Error('unused');
    },
    close() {},
    discussion: {
      deviceId: id(99),
      attachments,
    } as unknown as PageBinding['discussion'],
  };
  const snapshot: PageSnapshot = {
    id: pageId,
    title: 'Reload page',
    sharing: 'private',
    source: '<p>Hello</p>',
    discussionPending: true,
    binding,
  };
  const transport: PageTransport = {
    drafts,
    spaceHome: async () => ({
      title: 'Studio',
      pages: [{ id: pageId, title: 'Reload page', sharing: 'private' }],
    }),
    page: async () => snapshot,
  };

  const host = document.body.appendChild(document.createElement('main'));
  const root = createRoot(host);
  const router = createAppRouter(transport, space, [{ pageId }]);

  onTestFinished(async () => {
    await act(async () => root.unmount());
    router.history.destroy();
    host.remove();
    meta.remove();
    sessionStorage.removeItem('tmt:colab:side-panel');
    history.replaceState(initial.state, '', initial.url);
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
  const tile = () =>
    host.querySelector('[data-testid="chat-panel"] [data-testid="message-attachment"]');
  const images = () =>
    host.querySelectorAll('[data-testid="chat-panel"] img[src^="data:image/png;base64,"]').length;
  const finishAll = async () => {
    for (let left = 10; left > 0; left--) {
      const batch = state.pending.splice(0);
      for (const done of batch) done();
      await settle();
    }
  };

  return {
    state,
    host,
    io,
    tile,
    images,
    settle,
    finishAll,
    async mount() {
      await act(async () => {
        root.render(createElement(RouterProvider, { router }));
      });
      await settle();
      await settle();
    },
  };
}

test('clean reload with Chat open keeps one tile element and issues one read when drafts resolve', async () => {
  const app = setupReload();
  await app.mount();
  const firstTile = app.tile();
  expect(firstTile).not.toBeNull();
  expect(app.state.reads).toEqual(['preview-dot.png head:1']);

  await act(async () => {
    app.state.releaseDrafts();
  });
  await app.settle();
  await app.finishAll();

  expect(app.state.reads).toEqual(['preview-dot.png head:1']);
  expect(app.tile()).toBe(firstTile);
  expect(app.images()).toBe(1);
});

test('sustained faults across drafts resolving stop after one automatic retry (2 reads total)', async () => {
  const app = setupReload({ failing: 10 });
  await app.mount();
  expect(app.tile()).not.toBeNull();
  expect(app.state.reads).toHaveLength(1);

  await act(async () => {
    app.state.releaseDrafts();
  });
  await app.settle();
  await app.finishAll();

  expect(app.state.reads).toHaveLength(2);
  expect(app.images()).toBe(0);
  expect(app.host.querySelectorAll('[data-testid="chat-panel"] [role="alert"]')).toHaveLength(1);
  expect(
    app.host.querySelectorAll('[data-testid="chat-panel"] .attachment-tile-failure button'),
  ).toHaveLength(1);
});

test('a disclosure scope change during reload still revalidates access', async () => {
  const app = setupReload();
  await app.mount();
  expect(app.state.reads).toEqual(['preview-dot.png head:1']);

  app.state.scope = 'head:2';
  await act(async () => {
    app.state.releaseDrafts();
  });
  await app.settle();
  await app.finishAll();

  expect(app.state.reads).toEqual(['preview-dot.png head:1', 'preview-dot.png head:2']);
  expect(app.images()).toBe(1);
});

test('re-observing a tile during its quiet retry does not start a third automatic read', async () => {
  const io = stubIntersection();
  const comment = chatThread(id(20), id(22)).comments[0];
  const state = {
    reads: 0,
    failing: 10,
    pending: [] as Array<() => void>,
  };
  const binding = {
    scope: () => 'head:1',
    async open() {
      state.reads++;
      const gate = deferred<void>();
      state.pending.push(() => gate.resolve());
      await gate.promise;
      if (state.failing-- > 0) throw new AttachmentReadError('unavailable');
      return png.slice();
    },
  } as unknown as AttachmentBinding;

  const host = document.body.appendChild(document.createElement('main'));
  const root = createRoot(host);
  onTestFinished(async () => {
    await act(async () => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });
  const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
  await act(async () => root.render(createElement(MessageAttachments, { comment, binding })));
  await settle();
  expect(state.reads).toBe(1);

  // First attempt fails -> queues quiet retry (Attempt 2).
  state.pending.shift()!();
  await settle();
  expect(state.reads).toBe(2);

  // Tile re-enters observation while Attempt 2 is still in flight.
  io.notifyAll();
  await settle();
  expect(state.reads).toBe(2);

  while (state.pending.length) {
    state.pending.shift()!();
    await settle();
  }
  expect(state.reads).toBe(2);
  expect(host.querySelectorAll('[role="alert"]')).toHaveLength(1);
});
