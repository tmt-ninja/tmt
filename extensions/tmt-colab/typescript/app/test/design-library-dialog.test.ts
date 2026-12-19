// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { DesignLibraryDialog } from '../src/design-library-dialog.js';
import { localTransport } from '../src/transport.js';
import { libraryProposals, lookupDesignLibrary } from './design-library-fixture.js';
import { setupPage } from './page-component.js';

// The compiler's CSS bundle is only needed after the owner approves a download.
vi.mock('../src/design-system.js', () => ({}));

function show(proposed = false) {
  setupPage();
  // jsdom lacks the native modal lifecycle. Playwright owns keyboard, top layer and visibility.
  const proto = HTMLDialogElement.prototype;
  const { showModal, close } = proto;
  proto.showModal = function () {
    this.open = true;
  };
  proto.close = function () {
    this.open = false;
  };
  const root = createRoot(document.getElementById('root')!);
  onTestFinished(() => {
    act(() => root.unmount());
    Object.assign(proto, { showModal, close });
  });
  act(() =>
    root.render(
      createElement(DesignLibraryDialog, {
        root: 'acme',
        transport: { ...localTransport('Design', []), lookupDesignLibrary },
        advanceDraft: !proposed,
        libraries: [],
        proposals: proposed ? libraryProposals : [],
        onAdded: vi.fn(),
        onDismiss: vi.fn(),
      }),
    ),
  );
  return document.querySelector('dialog')!;
}

function fill(input: HTMLInputElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
test('manual intake names the draft runtime change and preserves the alias on Back', () => {
  const dialog = show();
  expect(dialog.textContent).toContain(
    'Tailwind is built in: mockups use its classes and default palette without adding it here.',
  );
  fill(
    dialog.querySelector<HTMLInputElement>('input[id$="-package"]')!,
    '@radix-ui/react-checkbox@1.3.3',
  );
  fill(dialog.querySelector<HTMLInputElement>('input[id$="-alias"]')!, 'checkbox');
  const action = (label: string) =>
    Array.from(dialog.querySelectorAll('button')).find((b) => b.textContent === label)!;
  act(() => action('Continue').click());
  expect(dialog.textContent).toContain(
    'This draft will move to runtime 5. Published releases keep their runtime.',
  );
  expect(dialog.querySelector('[role=alert]')).toBeNull();
  act(() => action('Back').click());
  expect(dialog.querySelector<HTMLInputElement>('input[id$="-alias"]')?.value).toBe('checkbox');
});
test('proposal and confirmation show the proposer as plain text', () => {
  const dialog = show(true);
  const list = dialog.querySelector('.design-library-proposals')!;
  const rows = list.querySelectorAll('li');
  expect(rows).toHaveLength(2);
  expect(rows[0].textContent).toContain('@radix-ui/react-checkbox@1.3.3 as checkbox');
  expect(rows[0].textContent).toContain('proposed by <b>gui-1</b>');
  expect(list.querySelector('b')).toBeNull();
  act(() =>
    rows[0]
      .querySelector<HTMLButtonElement>('[aria-label="Add @radix-ui/react-checkbox@1.3.3"]')!
      .click(),
  );
  expect(dialog.textContent).toContain('Proposed by <b>gui-1</b>.');
  expect(dialog.querySelector('b')).toBeNull();
});
test('package suggestions show the registry description as text', async () => {
  const dialog = show();
  vi.useFakeTimers();
  fill(dialog.querySelector<HTMLInputElement>('input[id$="-package"]')!, 'mui');
  await act(async () => {
    await vi.advanceTimersByTimeAsync(250);
  });
  const list = dialog.querySelector('[role=listbox]')!;
  const options = list.querySelectorAll('[role=option]');
  expect(options).toHaveLength(2);
  expect(options[0].textContent).toContain('@mui/material');
  expect(options[0].textContent).toContain(
    '<i>React</i> components that implement Material Design.',
  );
  expect(list.querySelector('i')).toBeNull();
});
