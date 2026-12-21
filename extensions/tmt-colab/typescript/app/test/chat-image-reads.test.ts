// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import type { AttachmentBinding } from '../src/attachment-service.js';
import { AttachmentReadError } from '../src/attachments.js';
import { ChatPanel } from '../src/chat-panel.js';
import type { ThreadBinding } from '../src/thread-store.js';
import type { ThreadView } from '../src/thread-records.js';
import { id } from './ask-fixtures.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
const png = Uint8Array.from(
  atob(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  ),
  (c) => c.charCodeAt(0),
);

/** Another device's Chat thread holding one message with one image. */
function chatWithImage(): ThreadView[] {
  const writer = id(2);
  const messageId = id(3);
  return [
    {
      threadId: writer,
      ref: { writer, id: writer },
      anchor: null,
      createdAt: '1',
      comments: [
        {
          ref: { writer, id: messageId },
          messageId,
          threadId: writer,
          revision: '1',
          at: '1',
          body: 'Look',
          attachments: [
            {
              attachmentId: id(10),
              epoch: id(1),
              filename: 'image.png',
              mediaType: 'image/png',
              plaintextBytes: String(png.length),
              source: { kind: 'message', writerId: writer, messageId, messageRevision: '1' },
            },
          ],
        },
      ],
    },
  ] as unknown as ThreadView[];
}

/** Chat with the image in view. Reads go through the binding one at a time, each waiting for
 * `finishAll`, so a test sees every read the page issued. */
async function mount() {
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(
        private report: (
          entries: Pick<IntersectionObserverEntry, 'isIntersecting' | 'intersectionRatio'>[],
        ) => void,
      ) {}
      observe() {
        queueMicrotask(() => this.report([{ isIntersecting: true, intersectionRatio: 1 }]));
      }
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  Object.defineProperty(document, 'fonts', {
    configurable: true,
    value: { status: 'loaded', ready: Promise.resolve() },
  });
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: false,
    media: query,
    addEventListener() {},
    removeEventListener() {},
  }));
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 10, 10));
  const state = { reads: 0, failing: 0, finish: () => {} };
  const attachments = {
    scope: () => 'head:1',
    async open() {
      state.reads++;
      await new Promise<void>((resolve) => (state.finish = resolve));
      if (state.failing-- > 0) throw new AttachmentReadError('unavailable');
      return png.slice();
    },
  } as unknown as AttachmentBinding;
  const discussion = { deviceId: id(4), attachments } as unknown as ThreadBinding;
  const threads = chatWithImage();
  const host = document.body.appendChild(document.createElement('main'));
  const root = createRoot(host);
  onTestFinished(async () => {
    await act(async () => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });
  const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
  /** Draws Chat as the page route does: once before device drafts load, once after with the
   * composer's kept draft. */
  const render = async (draftsReady: boolean) => {
    await act(async () =>
      root.render(
        createElement(ChatPanel, {
          key: `chat:${id(1)}`,
          draftsReady,
          initialEdit: draftsReady ? { value: 'Kept draft' } : undefined,
          threads,
          asks: [],
          discussion,
          title: 'Page',
          blocked: false,
          close: () => {},
        }),
      ),
    );
    await settle();
  };
  return {
    state,
    host,
    render,
    images: () => host.querySelectorAll('img[src^="data:image/png;base64,"]').length,
    async finishAll() {
      for (let left = 10; left > 0; left--) {
        state.finish();
        await settle();
      }
    },
  };
}

test('one image in view costs one read when device drafts load after Chat opens', async () => {
  const { state, host, render, images, finishAll } = await mount();
  await render(false);
  await render(true);
  await finishAll();
  expect(images()).toBe(1);
  expect(state.reads).toBe(1);
  // The composer alone mounted again, to take the draft that loaded.
  expect(host.querySelector('[contenteditable="true"]')?.textContent).toBe('Kept draft');
});

test('reads that keep failing are tried once more on their own, then offer Try again', async () => {
  const { state, host, render, images, finishAll } = await mount();
  state.failing = 10;
  await render(false);
  await render(true);
  await finishAll();
  expect(images()).toBe(0);
  expect(state.reads).toBe(2);
  expect(host.querySelectorAll('.attachment-tile-failure [role="alert"]')).toHaveLength(1);
  expect(host.querySelectorAll('.attachment-tile-failure button')).toHaveLength(1);
});
