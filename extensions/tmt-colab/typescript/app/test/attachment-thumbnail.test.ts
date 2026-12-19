// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import type { AttachmentBinding } from '../src/attachment-service.js';
import { AttachmentReadError } from '../src/attachments.js';
import { MessageAttachments } from '../src/message-attachments.js';
import type { CommentView } from '../src/thread-records.js';
import { id } from './ask-fixtures.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
const png = Uint8Array.from(
  atob(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  ),
  (c) => c.charCodeAt(0),
);
/** One message per test: a tile that leaves the page hands its image to the same message. */
const message = (messageId: string, count: number) =>
  ({
    ref: { writer: id(2), id: messageId },
    messageId,
    revision: '1',
    attachments: [10, 11].slice(0, count).map((n) => ({
      attachmentId: id(n),
      epoch: id(1),
      filename: `image-${n}.png`,
      mediaType: 'image/png',
      plaintextBytes: String(png.length),
      source: { kind: 'message', writerId: id(2), messageId, messageRevision: '1' },
    })),
  }) as unknown as CommentView;

/** Image tiles, in view at once or on `reveal`. Reads run one at a time and wait for `finishAll`. */
async function mount(messageId: string, { images: count = 2, inView = true } = {}) {
  const comment = message(messageId, count);
  const observed = new Set<() => void>();
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private report: (entries: { isIntersecting: boolean }[]) => void) {}
      // A browser reports only when the answer changes.
      private show = () => this.report([{ isIntersecting: true }]);
      observe() {
        observed.add(this.show);
        if (inView) queueMicrotask(this.show);
      }
      disconnect() {
        observed.delete(this.show);
      }
    },
  );
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 10, 10));
  const state = {
    scope: 'head:1',
    reads: [] as string[],
    denied: false,
    failing: 0,
    finish: () => {},
  };
  const binding = {
    scope: () => state.scope,
    async open(_reference: unknown, descriptor: { filename: string }) {
      state.reads.push(`${descriptor.filename} ${state.scope}`);
      await new Promise<void>((resolve) => (state.finish = resolve));
      if (state.denied) throw new AttachmentReadError('denied');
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
  return {
    state,
    host,
    async reveal() {
      inView = true;
      observed.forEach((show) => show());
      await settle();
    },
    images: () => host.querySelectorAll('img[src^="data:image/png;base64,"]').length,
    async finishAll() {
      for (let left = 10; left > 0; left--) {
        state.finish();
        await settle();
      }
    },
  };
}

test('every tile in view is read and shown', async () => {
  const { state, images, finishAll } = await mount(id(3));
  await finishAll();
  expect(images()).toBe(2);
  expect(state.reads).toEqual(['image-10.png head:1', 'image-11.png head:1']);
});

// The page reconnects under a newer membership log, and nothing else draws the message again (#8156).
// A read for the old scope is dropped, and its tile must not stay on "Opening".
test('a tile is read again when the read scope moves during its read', async () => {
  const { state, images, finishAll } = await mount(id(4), { images: 1 });
  state.scope = 'head:2';
  await finishAll();
  expect(images()).toBe(1);
  expect(state.reads).toEqual(['image-10.png head:1', 'image-10.png head:2']);
});

test('a tile scrolled into view after the read scope moved is read for the new one', async () => {
  const { state, images, finishAll, reveal } = await mount(id(6), { images: 1, inView: false });
  state.scope = 'head:2';
  await reveal();
  await finishAll();
  expect(images()).toBe(1);
  expect(state.reads).toEqual(['image-10.png head:2']);
});

test('a read that fails after the scope moved says so and offers Retry', async () => {
  const { state, host, images, finishAll } = await mount(id(5));
  state.scope = 'head:2';
  state.denied = true;
  await finishAll();
  expect(images()).toBe(0);
  expect(host.querySelectorAll('[role="alert"]')).toHaveLength(2);
  expect(host.querySelectorAll('.attachment-tile-failure button')).toHaveLength(2);
});

// A reload can ask while the machine is still opening its session, and the check gives up (#8077).
test('a read that could not be checked in time is tried once more, and only once', async () => {
  const { state, host, images, finishAll } = await mount(id(7), { images: 1 });
  state.failing = 1;
  await finishAll();
  expect(images()).toBe(1);
  expect(state.reads).toHaveLength(2);

  const again = await mount(id(8), { images: 1 });
  again.state.failing = 5;
  await again.finishAll();
  expect(again.state.reads).toHaveLength(2);
  expect(again.images()).toBe(0);
  expect(host.querySelectorAll('[role="alert"]')).toHaveLength(0);
  expect(again.host.querySelectorAll('[role="alert"]')).toHaveLength(1);
});
