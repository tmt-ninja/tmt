// @vitest-environment jsdom
import { act, createElement, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import { MarkdownText } from '../src/components/markdown-text.js';
import { parseMarkdown } from '../src/markdown.js';
import { OutsideLinkContext, usePageLinks } from '../src/page-link-bar.js';
import { text } from '../src/strings.js';

const origin = 'https://colab.example';
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
// jsdom has no popover API; the bar's top-layer placement is the browser's and not under test here.
HTMLElement.prototype.showPopover ??= function () {};
HTMLElement.prototype.hidePopover ??= function () {};

/** A message body under a page that owns the link bar, as the page route provides it. */
function Page({ value }: { value: string }) {
  const links = usePageLinks({ base: () => `${origin}/`, space: 'the-space', inset: () => 0 });
  return createElement(
    OutsideLinkContext.Provider,
    { value: links.outside },
    createElement(MarkdownText, { value, origin }),
    links.bar,
  );
}

let root: ReturnType<typeof createRoot> | undefined;
afterEach(() => {
  act(() => root?.unmount());
  root = undefined;
  document.body.replaceChildren();
  vi.restoreAllMocks();
});
function mount(node: ReactNode) {
  const host = document.body.appendChild(document.createElement('div'));
  root = createRoot(host);
  act(() => root!.render(node));
  return host;
}

it('sends an outside link to the link bar, which shows its URL and opens nothing unconfirmed', () => {
  const opened = vi.spyOn(window, 'open').mockReturnValue(null);
  const host = mount(
    createElement(Page, { value: 'See [the docs](https://example.com/docs?a=1) now.' }),
  );
  // The words are a link-looking button with no href: nothing a click could follow on its own.
  const link = host.querySelector<HTMLButtonElement>('button.tmt-block-link')!;
  expect(link.textContent).toBe('the docs');
  expect(host.querySelector('a')).toBeNull();
  expect(host.textContent).not.toContain('(https://example.com/docs?a=1)');
  act(() => link.click());
  expect(opened).not.toHaveBeenCalled();
  const bar = host.querySelector<HTMLElement>(`[aria-label="${text.pageLink.external}"]`)!;
  expect(bar.textContent).toContain('https://example.com/docs?a=1');
  // Only a real person's Open confirms: a scripted click on it opens nothing either. A trusted
  // Open, which opens the tab, is the browser's (e2e/markdown-body.spec.ts).
  const confirm = [...bar.querySelectorAll('button')].find(
    (button) => button.textContent === text.pageLink.open,
  )!;
  act(() => confirm.click());
  expect(opened).not.toHaveBeenCalled();
});

it('keeps an outside link inert where no page owns a link bar', () => {
  const host = mount(
    createElement(MarkdownText, { value: '[the docs](https://example.com/docs)', origin }),
  );
  expect(host.querySelector('button, a')).toBeNull();
  expect(host.textContent).toBe('the docs (https://example.com/docs)');
  // A tree read with outside links (as a page with a bar reads it) draws inert without the bar.
  const tree = parseMarkdown('[the docs](https://example.com/docs)', origin, {
    outsideLinks: true,
  });
  const supplied = mount(createElement(MarkdownText, { value: '', tree, origin }));
  expect(supplied.querySelector('button, a')).toBeNull();
  expect(supplied.textContent).toBe('the docs (https://example.com/docs)');
});
