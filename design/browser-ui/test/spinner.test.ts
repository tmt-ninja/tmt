import { staticCss } from './static-css.js';
import { expect, it } from 'vite-plus/test';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { browserUiClasses } from '../src/static';
import { BusyMark, busyFrames } from '../src/spinner';

const css = staticCss;
/** The declarations of the first rule whose selector list contains `selector`, outside any @media. */
const rule = (source: string, selector: string) =>
  new RegExp(`(?:^|\\n)([^{}@]*${selector.replace(/[.[\]'>]/g, '\\$&')}[^{}]*)\\{([^}]*)\\}`).exec(
    source,
  );

it('ships one round-ended browser arc with a 0.9 s linear rotation', () => {
  expect(browserUiClasses.busyMark).toBe('tmt-ui-busy-mark');
  const markup = renderToStaticMarkup(createElement(BusyMark));
  expect(markup).toContain('aria-hidden="true"');
  expect(markup).toContain('<svg viewBox="0 0 16 16">');
  expect(markup.match(/<path /g)).toHaveLength(1);
  expect(markup).toContain('class="tmt-ui-busy-dot" d="M8 2a6 6 0 1 1-6 6"');
  // No inline style: the mark works under a strict style policy, and the host's text is unchanged.
  expect(markup).not.toContain('style=');
  expect(markup.replace(/<[^>]+>/g, '')).toBe('');
  expect(rule(css, '.tmt-ui-busy-dot')![2]).toContain(
    'animation: tmt-ui-busy var(--tmt-ui-spin-duration) linear infinite;',
  );
  expect(rule(css, '.tmt-ui-busy-mark > svg')![2]).toContain('stroke-linecap: round;');
  expect(css).toContain('--tmt-ui-spin-duration: 0.9s;');
  expect(css).toMatch(/@keyframes tmt-ui-busy\s*\{\s*to\s*\{\s*transform: rotate\(1turn\);/);
});

it('keeps the braille snake as the text and TUI parity of the mark', () => {
  expect(busyFrames).toEqual(['⠙', '⠸', '⠴', '⠦', '⠇', '⠋']);
  // Each frame lights three neighbouring dots of the 2x3 cell (braille dots 1-6, no 7 or 8).
  for (const frame of busyFrames) {
    const dots = frame.codePointAt(0)! - 0x2800;
    expect(dots & 0xc0, frame).toBe(0);
    expect(dots.toString(2).replace(/0/g, ''), frame).toHaveLength(3);
  }
});

it('holds one still frame under reduced motion and keeps the mark visible', () => {
  const media = [...css.matchAll(/@media \(prefers-reduced-motion: reduce\)\s*\{([\s\S]*?)\n\}/g)]
    .map((match) => match[1]!)
    .find((body) => body.includes('.tmt-ui-busy-dot'))!;
  expect(media).toMatch(/animation:\s*none;/);
  expect(media).not.toMatch(/display:\s*none|visibility:\s*hidden/);
});
