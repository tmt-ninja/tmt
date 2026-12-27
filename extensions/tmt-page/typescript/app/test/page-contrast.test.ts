import { test, expect } from 'vite-plus/test';
import { over, tokens } from '../e2e/tokens.js';

/** WCAG contrast ratio of two #rrggbb colours. */
const contrast = (first: string, second: string) => {
  const luminance = (hex: string) => {
    const [red, green, blue] = [1, 3, 5].map((at) => {
      const value = parseInt(hex.slice(at, at + 2), 16) / 255;
      return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
    }) as [number, number, number];
    return 0.2126 * red + 0.7152 * green + 0.0722 * blue;
  };
  const [light, dark] = [luminance(first), luminance(second)].sort((a, b) => b - a) as [
    number,
    number,
  ];
  return (light + 0.05) / (dark + 0.05);
};

test('waiting and answered colours meet contrast on the sheet', () => {
  for (const scheme of ['light', 'dark'] as const)
    for (const role of ['waiting', 'working'] as const)
      expect(
        contrast(tokens.browser.color[role][scheme], tokens.browser.surface.sheet[scheme]),
        `${role} ${scheme}`,
      ).toBeGreaterThanOrEqual(4.5);
});

test('the tints step from rest through hover to selected and keep page text readable', () => {
  for (const theme of ['light', 'dark'] as const) {
    const accent = tokens.browser.color['annotation-rule-selected'][theme];
    const page = tokens.browser.surface.sheet[theme];
    const rest = over(accent, 0.14, page);
    const hover = over(accent, 0.2, page);
    const selected = over(accent, 0.28, page);
    // The rule carries the rest of the difference (a solid 2 px under the open thread's).
    expect(contrast(rest, selected), `${theme} rest to selected`).toBeGreaterThanOrEqual(1.15);
    expect(contrast(rest, hover), `${theme} rest to hover`).toBeGreaterThan(1.0);
    // Page text at the palette's text colour and at the common near-black / near-white stays at 4.5:1
    // (AA) even on the deepest tint, checked on the composited fill.
    for (const text of [
      tokens.browser.color.text[theme],
      theme === 'light' ? '#343434' : '#dddddd',
    ])
      expect(contrast(text, selected), `${theme} ${text} on selected`).toBeGreaterThanOrEqual(4.5);
  }
});
