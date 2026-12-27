// @vitest-environment jsdom
import { beforeEach, expect, test } from 'vite-plus/test';
import { machineCover } from '../src/machine-cover.js';

beforeEach(() => {
  document.body.innerHTML = `
    <div class="tmt-ui-shell">
      <button class="tmt-ui-shell-open">Work</button>
      <div class="tmt-ui-shell-content">
        <div class="tmt-ui-shell-bar"></div>
        <main><textarea>Some text</textarea><p tabindex="0">A paragraph</p></main>
      </div>
    </div>
    <aside inert></aside>
    <div id="panel"></div>`;
});
const inert = (selector: string) => document.querySelector(selector)!.hasAttribute('inert');

test('every tab follows the pairing, with the pill at hand', () => {
  const cover = machineCover();
  cover(true);
  cover(true);
  expect(document.documentElement.hasAttribute('data-machine-asked')).toBe(true);
  expect([inert('main'), inert('#panel'), inert('.tmt-ui-shell-open')]).toEqual([
    true,
    true,
    false,
  ]);
  cover(false);
  expect(document.documentElement.hasAttribute('data-machine-asked')).toBe(false);
  // What was inert for its own reason stays so.
  expect([inert('main'), inert('#panel'), inert('aside')]).toEqual([false, false, true]);
});

test('every tab follows the pairing, and the caret is back in its place', () => {
  const cover = machineCover();
  const paragraph = document.querySelector('p')!;
  paragraph.focus();
  document.getSelection()!.setBaseAndExtent(paragraph.firstChild!, 2, paragraph.firstChild!, 5);
  cover(true);
  // A browser takes the focus from an inert part.
  paragraph.blur();
  document.getSelection()!.removeAllRanges();
  cover(false);
  expect(document.activeElement).toBe(paragraph);
  expect(String(document.getSelection())).toBe('par');

  cover(true);
  document.querySelector('button')!.focus();
  cover(false);
  expect(document.activeElement).toBe(document.querySelector('button'));
});
