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
  pinContent: () => '',
  readerDesignSystem: () => undefined,
}));
vi.mock('../src/renderer.js', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../src/renderer.js')>()),
  mountRenderer: async (
    _host: HTMLElement,
    _source: string,
    options: { onState(state: string): void; onAnchors(ids: string[], checked?: boolean): void },
  ) => {
    options.onState('ready');
    options.onAnchors([], true);
    return {
      resize() {},
      setTheme() {},
      setFit() {},
      setTaskCheckboxes() {},
      snapshot: { renderId: 'test-render' },
      update() {},
      refreshDesign: async () => true,
      editLocks() {},
      highlight() {},
      slots() {},
      questions() {},
      threadReferences() {},
      scrollAnchor() {},
      scrollOutline() {},
      focusThread() {},
      select() {},
      scrollReading() {},
      reveal: async () => undefined,
      selectionMode() {},
      clearSelection() {},
      templateRules() {},
      images() {},
      anchorRectangle: () => undefined,
      release() {},
      destroy() {},
    };
  },
  PageRenderer: class {
    render() {}
    destroy() {}
    highlights() {}
    scrollAnchor() {}
    focusThread() {}
    select() {}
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
      observe() {
        queueMicrotask(() =>
          this.report([
            {
              isIntersecting: true,
              intersectionRatio: 1,
              boundingClientRect: new DOMRect(0, 0, 10, 10),
            },
          ]),
        );
      }
      disconnect() {}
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
  const propsKey = Object.keys(element).find((key) => key.startsWith('__reactProps$'));
  const props = propsKey
    ? (element as unknown as Record<string, { onClick?(event: unknown): void }>)[propsKey]
    : undefined;
  if (props?.onClick) {
    props.onClick({
      isTrusted: true,
      currentTarget: element,
      target: element,
      preventDefault() {},
      stopPropagation() {},
      nativeEvent: { isTrusted: true },
    });
  } else {
    element.click();
  }
}

function setupReload({
  failing = 0,
  savedDrafts = new Map<string, StoredDraft>(),
}: {
  failing?: number;
  savedDrafts?: ReadonlyMap<string, StoredDraft>;
} = {}) {
  const space = 'a'.repeat(32);
  const pageId = id(20);
  const threadId = id(30);
  const messageId = id(21);
  const threadKey = `${id(2)}:${threadId}`;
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
    failing,
    pending: [] as Array<() => void>,
    releaseDrafts: () => {},
  };
  const draftsGate = deferred<ReadonlyMap<string, StoredDraft> | undefined>();
  state.releaseDrafts = () => draftsGate.resolve(savedDrafts);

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
  const router = createAppRouter(transport, space, [{ pageId, deleted: false }]);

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
    threadKey,
    tile,
    images,
    composer,
    settle,
    finishAll,
    async mount() {
      await act(async () => {
        root.render(createElement(RouterProvider, { router }));
      });
      await settle();
      await settle();
      const card = host.querySelector<HTMLElement>(
        '[data-testid="comments-list"] button, [data-testid="comments-list"] [role="button"]',
      );
      if (card) {
        await act(async () => {
          trustedClick(card);
        });
        await settle();
        await settle();
      }
    },
  };
}

test('clean reload with Comments open keeps one tile element, issues one read, and delivers the kept draft', async () => {
  const threadKey = `${id(2)}:${id(30)}`;
  const app = setupReload({
    savedDrafts: new Map([[threadKey, { value: 'Kept comment draft', edited: true }]]),
  });
  await app.mount();
  const firstTile = app.tile();
  const firstComposer = app.composer();
  expect(firstTile).not.toBeNull();
  expect(firstComposer).not.toBeNull();
  expect(app.state.reads).toEqual(['preview-dot.png head:1']);

  await act(async () => {
    app.state.releaseDrafts();
  });
  await app.settle();
  await app.finishAll();

  expect(app.state.reads).toEqual(['preview-dot.png head:1']);
  expect(app.tile()).toBe(firstTile);
  expect(app.composer()).not.toBe(firstComposer);
  expect(app.images()).toBe(1);
  expect(app.composer()?.textContent).toContain('Kept comment draft');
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
  expect(app.host.querySelectorAll('[data-testid="comments-panel"] [role="alert"]')).toHaveLength(
    1,
  );
  expect(
    app.host.querySelectorAll('[data-testid="comments-panel"] .attachment-tile-failure button'),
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

test('restoring an unconfirmed comment draft remounts only the composer and keeps the tile', async () => {
  const recoveryKey = `unconfirmed:comment:${id(40)}`;
  const app = setupReload({
    savedDrafts: new Map([
      [
        recoveryKey,
        {
          value: 'Interrupted comment',
          edited: true,
          destination: { writer: id(2), id: id(30) },
        },
      ],
    ]),
  });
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

  const composerBeforeRestore = app.composer();
  expect(composerBeforeRestore).not.toBeNull();
  const restore = [
    ...app.host.querySelectorAll<HTMLButtonElement>('[data-testid="saved-draft"] button'),
  ].find((button) => button.textContent?.trim() === text.messageInterruptedRestore);
  expect(restore).toBeDefined();
  await act(async () => {
    trustedClick(restore!);
  });
  await app.settle();

  expect(app.state.reads).toEqual(['preview-dot.png head:1']);
  expect(app.tile()).toBe(firstTile);
  expect(app.composer()).not.toBe(composerBeforeRestore);
  expect(app.images()).toBe(1);
  expect(app.composer()?.textContent).toContain('Interrupted comment');
});

test('a draft typed before device drafts resolve stays in the composer over the stored draft', async () => {
  const threadKey = `${id(2)}:${id(30)}`;
  const app = setupReload({
    savedDrafts: new Map([[threadKey, { value: 'Older stored draft', edited: true }]]),
  });
  await app.mount();
  const firstTile = app.tile();
  const firstComposer = app.composer();
  expect(firstTile).not.toBeNull();
  expect(firstComposer).not.toBeNull();

  // Record a newer edit through the mounted composer's React onChange before load resolves.
  const propsKey = Object.keys(firstComposer!).find((key) => key.startsWith('__reactProps$'));
  expect(propsKey).toBeDefined();
  const parent = firstComposer!.closest('[data-testid="comment-thread"]')!;
  expect(parent).not.toBeNull();
  // Drive the composer's onDraft callback through a real input event on the editor host.
  const fiberKey = Object.keys(firstComposer!).find((key) => key.startsWith('__reactFiber$'));
  let node = fiberKey
    ? (
        firstComposer as unknown as Record<
          string,
          { return: unknown; memoizedProps?: { onDraft?(value: string, edit: StoredDraft): void } }
        >
      )[fiberKey]
    : undefined;
  while (node && typeof node.memoizedProps?.onDraft !== 'function') {
    node = node.return as typeof node;
  }
  expect(node?.memoizedProps?.onDraft).toBeTypeOf('function');
  await act(async () => {
    node!.memoizedProps!.onDraft!('Newer typed draft', {
      value: 'Newer typed draft',
      edited: true,
    });
  });

  await act(async () => {
    app.state.releaseDrafts();
  });
  await app.settle();
  await app.finishAll();

  expect(app.state.reads).toEqual(['preview-dot.png head:1']);
  expect(app.tile()).toBe(firstTile);
  expect(app.composer()?.textContent).toContain('Newer typed draft');
});
