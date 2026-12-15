import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import * as React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, test } from 'vite-plus/test';
import { registry, render, type Cell, type Grid } from '../src/runtime/terminal-frame.js';
import { TerminalFrame, TerminalGrid } from '../src/runtime/terminal-frame.js';

type Case = {
  name: string;
  input: { component: string; props_json: string; width: number; height: number };
  ok?: Omit<Grid, 'cells'> & { cells_rle: [number, Cell][] };
  error?: string;
};
const vector: { provenance: { rawSha256: string }; registry: string; cases: Case[] } = JSON.parse(
  readFileSync(new URL('../terminal-frame-assets/terminal-frame.json', import.meta.url), 'utf8'),
);
function expand(c: Case) {
  if (!c.ok) return c.error!;
  const { version, width, height, cells_rle, hits } = c.ok;
  const cells: Cell[] = [];
  for (const [count, cell] of cells_rle) {
    if (!Number.isSafeInteger(count) || count < 1 || cells.length + count > 32768)
      throw new Error('Invalid fixture run');
    cells.push(...Array<Cell>(count).fill(cell));
  }
  expect(cells).toHaveLength(width * height);
  return JSON.stringify({ version, width, height, cells, hits });
}

test('the fixture reconstructs the approved Rust wire bytes', () => {
  const cases = vector.cases.map((c) => ({
    name: c.name,
    input: c.input,
    error: c.error !== undefined,
    output: expand(c),
  }));
  const bytes = JSON.stringify({ registry: vector.registry, cases }) + '\n';
  expect(createHash('sha256').update(bytes).digest('hex')).toBe(vector.provenance.rawSha256);
  expect(registry()).toBe(vector.registry);
  expect(new Set(cases.filter((c) => !c.error).map((c) => c.input.component))).toEqual(
    new Set(JSON.parse(vector.registry).components),
  );
});
test.each(vector.cases)('Rust wire parity for $name', (c) => {
  const { component, props_json, width, height } = c.input;
  const draw = () => render(component, props_json, width, height);
  if (c.error !== undefined) {
    let thrown: unknown;
    try {
      draw();
    } catch (error) {
      thrown = error;
    }
    expect(thrown).toBe(c.error);
  } else expect(draw()).toBe(expand(c));
});

test('the JS boundary rejects invalid dimensions and oversized or malformed strings', () => {
  const mark = '{"state":"idle","label":"","emphasis":false}';
  for (const n of [-1, 0, 1.5, 2 ** 32 + 1, Number.NaN, Number.POSITIVE_INFINITY, '1']) {
    for (const [w, h] of [
      [n, 1],
      [1, n],
    ]) {
      expect(() => render('mark', mark, w as number, h as number)).toThrow('{"code":"dimensions"}');
    }
  }
  for (const props of [' '.repeat(65537), '界'.repeat(22000), '\ud800']) {
    expect(() => render('mark', props, 1, 1)).toThrow('{"code":"input_size"}');
  }
  expect(() => render('x'.repeat(65), '{}', 1, 1)).toThrow('{"code":"unknown_component"}');
});

test('the TypeScript renderer draws the native section vector and keeps cells in columns', () => {
  const testCase = vector.cases.find((entry) => entry.name === 'section')!;
  const { component, props_json, width, height } = testCase.input;
  const html = renderToStaticMarkup(
    React.createElement(TerminalFrame, {
      component,
      width,
      height,
      ...JSON.parse(props_json),
    }),
  );
  expect(html).toContain('repeat(40, 1ch)');
  const text = html.replace(/<[^>]+>/g, '');
  const expected = testCase
    .ok!.cells_rle.flatMap(([count, cell]) => Array(Number(count)).fill(cell.glyph))
    .join('');
  expect(text).toBe(expected);
  expect(html).not.toContain('Part unavailable');
});

test('unknown components visibly fail closed', () => {
  const html = renderToStaticMarkup(
    React.createElement(TerminalFrame, {
      component: 'unregistered',
      width: 40,
      height: 1,
    }),
  );
  expect(html).toContain('Part unavailable');
});

test('NO_COLOR selected totals row matches the native reverse selection fixture', () => {
  const fixture = vector.cases.find((entry) => entry.name === 'totals-matrix')!;
  const { component, props_json, width, height } = fixture.input;
  const html = renderToStaticMarkup(
    React.createElement(TerminalFrame, {
      component,
      width,
      height,
      look: 'NO_COLOR',
      ...JSON.parse(props_json),
    }),
  );
  expect(html).toMatch(/grid-row:2;color:#13141c;background-color:#d8d8d8/i);
  expect(html).toMatch(/grid-row:3;color:#d8d8d8;background-color:#13141c/i);
});

test('v2 heat cells follow the native neutral ramp and preserve glyphs without color', async () => {
  const glyphs = ['▁', '▂', '▃', '▄', '▆', '█'];
  const cells = glyphs.map((glyph, heat_level) => ({
    glyph,
    heat_level,
    fg: 'text',
    bg: null,
    underlay: null,
    bold: false,
    chip_surface: null,
    continuation: false,
  }));
  let version = 2;
  const draw = (look: 'tmt' | 'tmt-light' | 'terminal' | 'NO_COLOR') =>
    renderToStaticMarkup(
      React.createElement(TerminalGrid, {
        grid: { version, width: 6, height: 1, cells: cells as Cell[], hits: [] },
        width: 6,
        height: 1,
        look,
      }),
    );
  for (const [look, values] of [
    ['tmt', [56, 88, 120, 152, 184, 216]],
    ['tmt-light', [224, 183, 143, 103, 63, 23]],
  ] as const) {
    const html = draw(look);
    for (const value of values)
      expect(html).toContain(`background-color:rgb(${value}, ${value}, ${value})`);
    for (const glyph of glyphs) expect(html).not.toContain(glyph);
    expect(html).toContain('display:grid');
    expect(html).toContain('width:max-content');
  }
  const plain = draw('NO_COLOR');
  for (const glyph of glyphs) expect(plain).toContain(glyph);
  expect(plain).not.toContain('background-color:rgb(');
  const terminal = draw('terminal');
  expect(terminal).toContain('background-color:#000000');
  expect(terminal).toContain('background-color:#666666');
  expect(terminal).toContain('background-color:#e5e5e5');
  expect(terminal).toContain('background-color:#ffffff');
  version = 1;
  expect(draw('tmt')).toContain('Part unavailable');
});

test('the v2 renderer preserves activity glyphs without color', () => {
  const html = renderToStaticMarkup(
    React.createElement(TerminalFrame, {
      component: 'activity-cells',
      width: 8,
      height: 1,
      look: 'NO_COLOR',
      values: [null, '0', '1', '2', '3', '4', '5', '6'],
      selected: false,
    }),
  );
  for (const glyph of ['▁', '▂', '▃', '▄', '▆', '█']) expect(html).toContain(glyph);
  expect(html).not.toContain('Part unavailable');
});
