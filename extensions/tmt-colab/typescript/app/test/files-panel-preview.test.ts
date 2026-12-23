// @vitest-environment jsdom
// Files preview across the read's own settle (#8156).
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import type { attachment } from '@tmt/colab-client';
import type { AttachmentBinding } from '../src/attachment-service.js';
import { FilesSurface } from '../src/files-panel.js';
import { id } from './ask-fixtures.js';
import { setupDialog, setupPage } from './page-component.js';

const png = Uint8Array.from(
  atob(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  ),
  (c) => c.charCodeAt(0),
);
const picture = {
  attachmentId: id(10),
  epoch: id(1),
  filename: 'dot.png',
  mediaType: 'image/png',
  plaintextBytes: String(png.length),
} as unknown as attachment.AttachmentDescriptor;

test('a Files preview whose read first reopens the connection still shows the picture', async () => {
  setupPage();
  setupDialog();
  let scope = 'head:1';
  const reads: string[] = [];
  const binding = {
    scope: () => scope,
    // The cut another device made is seen only now, and reopening moves the scope.
    async settle() {
      scope = 'head:2';
    },
    async open() {
      reads.push(scope);
      return png.slice();
    },
  } as unknown as AttachmentBinding;
  const root = createRoot(document.getElementById('root')!);
  onTestFinished(() => act(() => root.unmount()));
  const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
  const surface = () =>
    createElement(FilesSurface, {
      open: true,
      onDismiss() {},
      notice: null,
      descriptors: [picture],
      binding,
    });
  await act(async () => root.render(surface()));
  const button = [...document.querySelectorAll('button')].find((b) =>
    /preview/i.test(b.getAttribute('aria-label') ?? b.textContent ?? ''),
  )!;
  // The handler takes only a person's click, which a test cannot dispatch.
  const props = Object.entries(button).find(([key]) => key.startsWith('__reactProps'))![1] as {
    onClick(event: object): void;
  };
  await act(async () =>
    props.onClick({
      isTrusted: true,
      currentTarget: button,
      preventDefault() {},
      stopPropagation() {},
    }),
  );
  await vi.waitFor(async () => {
    await settle();
    expect(reads).toEqual(['head:2']);
  });
  await settle();
  const image = document.querySelector('.tmt-block-image-viewer img');
  expect(image?.getAttribute('src')).toMatch(/^data:image\/png;base64,/);

  // A move after the picture was read still ends it, as before.
  scope = 'head:3';
  await act(async () => root.render(surface()));
  expect(document.querySelector('.tmt-block-image-viewer img')).toBeNull();
});
