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
  const observed = new Set<(ratio: number) => void>();
  let observations = 0;
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(
        private report: (
          entries: Pick<IntersectionObserverEntry, 'isIntersecting' | 'intersectionRatio'>[],
        ) => void,
        private options?: IntersectionObserverInit,
      ) {}
      // Touching the edge and moving inside both intersect. Only a threshold crossing reports again.
      private ratio?: number;
      private show = (ratio: number) => {
        const previous = this.ratio;
        this.ratio = ratio;
        if (
          previous !== undefined &&
          ![this.options?.threshold ?? 0].flat().some((t) => previous < t && t <= ratio)
        )
          return;
        this.report([{ isIntersecting: true, intersectionRatio: ratio }]);
      };
      observe() {
        observed.add(this.show);
        observations++;
        // A target that is observed anew always reports once, in the next frame.
        this.ratio = undefined;
        if (inView) setTimeout(() => observed.has(this.show) && this.show(1), 0);
      }
      unobserve() {
        observed.delete(this.show);
      }
      disconnect() {
        observed.delete(this.show);
      }
    },
  );
  const bounds = vi
    .spyOn(Element.prototype, 'getBoundingClientRect')
    .mockReturnValue(new DOMRect(0, 0, 10, 10));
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
    async reveal(ratio = 1) {
      inView = ratio > 0;
      bounds.mockReturnValue(new DOMRect(0, innerHeight - 10 * ratio, 10, 10));
      observed.forEach((show) => show(ratio));
      await settle();
    },
    /** Moves the tiles without a report, as within one frame: the observer looks once per frame. */
    place(inside: boolean) {
      bounds.mockReturnValue(new DOMRect(0, inside ? 0 : innerHeight + 10, 10, 10));
    },
    observations: () => observations,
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

test('a tile touching the viewport reads exactly once when part of it comes into view', async () => {
  const { state, images, finishAll, reveal } = await mount(id(9), { images: 1, inView: false });
  await reveal(0);
  expect(state.reads).toEqual([]);
  await reveal(0.1);
  await finishAll();
  expect(state.reads).toEqual(['image-10.png head:1']);
  expect(images()).toBe(1);
});

// Chat follows its end one frame after its content grew. A read whose turn comes in between finds
// its tile below the view, and the observer, which looks after that scroll, reports no change.
test('a tile out of view only when its turn comes is read once it is back', async () => {
  const { state, images, finishAll, place } = await mount(id(12));
  expect(state.reads).toEqual(['image-10.png head:1']);
  state.denied = true;
  await act(async () => {
    place(false);
    state.finish();
    // The refused read ends and the next tile's turn comes before any timer or frame.
    for (let turn = 0; turn < 100; turn++) await Promise.resolve();
    place(true);
  });
  state.denied = false;
  await finishAll();
  expect(state.reads).toEqual(['image-10.png head:1', 'image-11.png head:1']);
  expect(images()).toBe(1);
});

// The observer knows only geometry. It calls a tile in view that the read's own check refuses.
test('a tile that stays hidden is not asked about again and again', async () => {
  const hidden = await mount(id(14), { images: 1, inView: false });
  hidden.host.style.visibility = 'hidden';
  const start = hidden.observations();
  await hidden.reveal();
  await hidden.finishAll();
  expect(hidden.state.reads).toEqual([]);
  expect(hidden.observations()).toBe(start);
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
