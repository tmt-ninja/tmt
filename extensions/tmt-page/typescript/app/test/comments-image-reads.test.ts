// @vitest-environment jsdom
import { RouterProvider } from '@tanstack/react-router';
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import type { AttachmentBinding } from '../src/attachment-service.js';
import { AttachmentReadError } from '../src/attachments.js';
import type { DraftStore, StoredDraft } from '../src/draft-store.js';
import { createAppRouter } from '../src/router.js';
import { text } from '../src/strings.js';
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
  mountRenderer: async (
    _host: HTMLElement,
    _source: string,
    options: { onState(state: string): void },
  ) => {
    options.onState('ready');
    return {
      setTheme() {},
      setFit() {},
      setTaskCheckboxes() {},
      editLocks() {},
      highlight() {},
      slots() {},
      threadReferences() {},
      questions() {},
      // This renderer has no scrollable frame to move when a panel takes space.
      holdPlace: () => () => {},
      scrollAnchor() {},
      scrollOutline() {},
      focusThread() {},
      select() {},
      scrollReading() {},
      reveal: async () => false,
      selectionMode() {},
      clearSelection() {},
      templateRules() {},
      images() {},
      anchorRectangle: () => undefined,
      update: async () => 'applied',
      refreshDesign: async () => 'applied',
      release() {},
      destroy() {},
    };
  },
}));

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

const png = Uint8Array.from(
  atob(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  ),
  (c) => c.charCodeAt(0),
);

function commentThread(pageId: string, threadId: string, messageId: string): ThreadView {
  const comment: CommentView = {
    ref: { writer: id(2), id: messageId },
    threadId,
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
    ref: { writer: id(2), id: threadId },
    threadId,
    revision: '1',
    anchor: { exact: 'Hello', prefix: '', suffix: '' },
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
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

function trustedClick(element: HTMLElement) {
  const key = Object.keys(element).find((name) => name.startsWith('__reactProps$'));
  const props = key
    ? (element as unknown as Record<string, Record<string, unknown>>)[key]
    : undefined;
  const onClick = props?.onClick as
    | ((event: { isTrusted: boolean; preventDefault(): void }) => void)
    | undefined;
  expect(onClick).toBeTypeOf('function');
  onClick!({ isTrusted: true, preventDefault() {} });
}

function setupReload() {
  const space = 'a'.repeat(32);
  const pageId = id(20);
  const threadId = id(2);
  const messageId = id(21);
  const threadDraftKey = `${id(2)}:${threadId}`;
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
  sessionStorage.setItem('tmt:colab:side-panel', 'comments');

  stubIntersection();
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
    failing: 0,
    pending: [] as Array<() => void>,
    releaseDrafts: (_saved: ReadonlyMap<string, StoredDraft> = new Map()) => {},
  };
  const draftsGate = deferred<ReadonlyMap<string, StoredDraft> | undefined>();
  state.releaseDrafts = (saved = new Map()) => draftsGate.resolve(saved);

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

  const thread = commentThread(pageId, threadId, messageId);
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
    host.querySelector('[data-testid="comments-panel"] [data-testid="message-attachment"]');
  const images = () =>
    host.querySelectorAll('[data-testid="comments-panel"] img[src^="data:image/png;base64,"]')
      .length;
  const composer = () =>
    host.querySelector<HTMLElement>('[data-testid="comments-panel"] [role="combobox"]');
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
    threadId,
    threadDraftKey,
    tile,
    images,
    composer,
    settle,
    finishAll,
    async mountAndOpenThread() {
      await act(async () => {
        root.render(createElement(RouterProvider, { router }));
      });
      await settle();
      await settle();
      const card = host.querySelector<HTMLButtonElement>('[data-testid="comments-list"] button');
      expect(card).not.toBeNull();
      await act(async () => {
        card!.click();
      });
      await settle();
      await settle();
    },
  };
}

test('clean reload with Comments open keeps one tile element, issues one read, and loads the kept draft into the composer', async () => {
  const app = setupReload();
  await app.mountAndOpenThread();
  const firstTile = app.tile();
  expect(firstTile).not.toBeNull();
  expect(app.state.reads).toEqual(['preview-dot.png head:1']);
  expect(app.composer()?.textContent?.trim()).toBe('');

  await act(async () => {
    app.state.releaseDrafts(new Map([[app.threadDraftKey, { value: 'Kept comment draft' }]]));
  });
  await app.settle();
  await app.finishAll();

  expect(app.state.reads).toEqual(['preview-dot.png head:1']);
  expect(app.tile()).toBe(firstTile);
  expect(app.images()).toBe(1);
  expect(app.composer()?.textContent?.trim()).toBe('Kept comment draft');
});

test('restoring an unconfirmed comment draft onto the active thread updates the composer without remounting tiles or rereading images', async () => {
  const app = setupReload();
  await app.mountAndOpenThread();
  const firstTile = app.tile();
  expect(firstTile).not.toBeNull();

  await act(async () => {
    app.state.releaseDrafts(
      new Map([
        [
          'unconfirmed:comment:recovery-1',
          {
            value: 'Recovered reply text',
            destination: { writer: id(2), id: app.threadId },
          },
        ],
      ]),
    );
  });
  await app.settle();
  await app.finishAll();

  expect(app.state.reads).toEqual(['preview-dot.png head:1']);
  expect(app.tile()).toBe(firstTile);
  expect(app.images()).toBe(1);

  const buttons = [
    ...app.host.querySelectorAll<HTMLButtonElement>('[data-testid="saved-drafts"] button'),
  ];
  expect(buttons.map((button) => button.textContent?.trim())).toContain(
    text.messageInterruptedRestore,
  );
  const restore = buttons.find(
    (button) => button.textContent?.trim() === text.messageInterruptedRestore,
  );
  await act(async () => {
    trustedClick(restore!);
  });
  await app.settle();
  await app.finishAll();

  expect(app.state.reads).toEqual(['preview-dot.png head:1']);
  expect(app.tile()).toBe(firstTile);
  expect(app.images()).toBe(1);
  expect(app.composer()?.textContent?.trim()).toBe('Recovered reply text');
});
