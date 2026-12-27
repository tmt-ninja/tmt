import { describe, expect, it } from 'vite-plus/test';
import { applyOps } from '../src/block-apply.js';
import { BlockHistory } from '../src/block-history.js';
import { typedMarks } from '../src/block-marks.js';
import { type BlockOp, type BlockRecord, PAGE_PARENT, ROW_TYPE } from '../src/block-model.js';
import { BlockTree } from '../src/block-tree.js';
import type { Mark } from '../src/blocks.js';

const paragraph = (text: string, marks: Mark[] = []): BlockRecord => ({
  id: 'p',
  type: 'paragraph',
  parent: PAGE_PARENT,
  pos: 'V',
  deleted: false,
  props: {},
  text,
  marks,
});
const on = (text: string, part: string, mark: Mark['mark'], value?: string): Mark => {
  const from = Array.from(text.slice(0, text.indexOf(part))).length;
  return { mark, from, to: from + Array.from(part).length, ...(value !== undefined && { value }) };
};
/** What carries each mark, in words. */
const drawn = (page: BlockRecord[]) => {
  const { text = '', marks = [] } = page[0]!;
  const chars = Array.from(text);
  return {
    text,
    marks: marks.map((run) => `${run.mark}: ${chars.slice(run.from, run.to).join('')}`).sort(),
  };
};

/** One tab: what it typed, as the editor sends and records it, on the page both tabs share. */
class Page {
  blocks: BlockRecord[];
  readonly history = new BlockHistory();
  constructor(...blocks: BlockRecord[]) {
    this.blocks = blocks;
  }
  type(set: string) {
    const before = this.blocks[0]!;
    const op = { op: 'text', id: 'p', set, base: before.text! } as const;
    this.history.typing(before, op, true);
    this.other(set);
  }
  do(...ops: BlockOp[]) {
    this.history.record(new BlockTree(this.blocks), ops);
    this.blocks = applyOps(this.blocks, ops);
  }
  /** The other person's typing in the same paragraph: this tab records nothing. */
  other(set: string) {
    const { text, marks } = this.blocks[0]!;
    this.blocks = applyOps(this.blocks, [
      { op: 'text', id: 'p', set, base: text!, overlap: 'both' },
      ...typedMarks('p', text!, set, marks),
    ]);
  }
  format(part: string, mark: Mark['mark'], value: unknown): BlockOp {
    const { from, to } = on(this.blocks[0]!.text!, part, mark);
    return { op: 'text', id: 'p', format: { from, to, mark, value } } as BlockOp;
  }
  undo() {
    this.blocks = applyOps(this.blocks, this.history.undo(new BlockTree(this.blocks))!);
    return drawn(this.blocks);
  }
  redo() {
    this.blocks = applyOps(this.blocks, this.history.redo(new BlockTree(this.blocks))!);
    return drawn(this.blocks);
  }
}
const LINE = 'See https://example.org now';
const linked = () =>
  paragraph(LINE, [on(LINE, 'https://example.org', 'link', 'https://example.org')]);

describe('undo beside another person’s typing in one paragraph (#9050)', () => {
  it('keeps a link on its own words', () => {
    const page = new Page(linked());
    page.type('Seeing https://example.org now');
    page.other('Hello Seeing https://example.org now');
    expect(page.undo()).toEqual({
      text: 'Hello See https://example.org now',
      marks: ['link: https://example.org'],
    });
    expect(page.redo()).toEqual({
      text: 'Hello Seeing https://example.org now',
      marks: ['link: https://example.org'],
    });
  });
  it('gives deleted words back with their marks, and leaves the other words plain', () => {
    const page = new Page(paragraph('one big three', [on('one big three', 'big', 'bold')]));
    page.type('one three');
    page.other('zero one three four');
    expect(page.undo()).toEqual({ text: 'zero one big three four', marks: ['bold: big'] });
    expect(page.redo()).toEqual({ text: 'zero one three four', marks: [] });
  });
  it('puts the marks of typed words back on those words in redo', () => {
    const page = new Page(paragraph('a bold end', [on('a bold end', 'bold', 'bold')]));
    page.type('a bolder end');
    page.other('Now a bolder end');
    expect(page.undo()).toEqual({ text: 'Now a bold end', marks: ['bold: bold'] });
    expect(page.redo()).toEqual({ text: 'Now a bolder end', marks: ['bold: bolder'] });
  });
  it('takes a mark off, and puts it back, on the words it was set on', () => {
    const page = new Page(paragraph('one two three'));
    page.do(page.format('two', 'bold', true));
    page.other('zero one two three');
    expect(page.undo()).toEqual({ text: 'zero one two three', marks: [] });
    page.other('and zero one two three');
    expect(page.redo()).toEqual({ text: 'and zero one two three', marks: ['bold: two'] });
  });
  it('leaves a mark the other person changed on words this person did not touch', () => {
    const page = new Page(paragraph('one two three', [on('one two three', 'three', 'bold')]));
    page.type('One two three');
    page.blocks = applyOps(page.blocks, [
      page.format('three', 'bold', false),
      page.format('two', 'italic', true),
    ]);
    expect(page.undo()).toEqual({ text: 'one two three', marks: ['italic: two'] });
  });
  it('counts letters, not code units, after an emoji', () => {
    const page = new Page(linked());
    page.type('Seeing https://example.org now');
    page.other('👋🏽 Seeing https://example.org now');
    expect(page.undo()).toEqual({
      text: '👋🏽 See https://example.org now',
      marks: ['link: https://example.org'],
    });
  });
  it('takes back the person’s own words around what the other typed inside them', () => {
    const page = new Page(paragraph('Start.'));
    page.type('Start. My new words.');
    page.other('Start. My OTHER new words.');
    expect(page.undo()).toEqual({ text: 'Start.OTHER ', marks: [] });
    // The person's words come back beside the other's, which stay.
    expect(page.redo().text.replace('OTHER ', '')).toBe('Start. My new words.');
  });
  it('does the same in a table cell', () => {
    const table: BlockRecord[] = [
      {
        id: 't',
        type: 'table',
        parent: PAGE_PARENT,
        pos: 'V',
        deleted: false,
        props: { columns: [{ id: 'c', name: 'C' }] },
      },
      {
        id: 'r',
        type: ROW_TYPE,
        parent: 't',
        pos: 'V',
        deleted: false,
        props: {},
        cells: { c: 'Start.' },
      },
    ];
    const page = new Page(...table);
    const cell = (text: string, base: string): BlockOp =>
      ({
        op: 'table',
        id: 't',
        action: 'set-cell',
        row: 'r',
        column: 'c',
        text,
        base,
        overlap: 'both',
      }) as const;
    page.do(cell('Start. My words.', 'Start.'));
    page.blocks = applyOps(page.blocks, [cell('Start. My OTHER words.', 'Start. My words.')]);
    page.undo();
    expect(page.blocks.find(({ id }) => id === 'r')!.cells).toEqual({ c: 'Start.OTHER ' });
  });
  it('takes only this person’s letters and moves no mark, whatever the other typed', () => {
    let seed = 7;
    const random = (n: number) => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) >> 8) % n;
    // Every letter names its writer: digits were there, small letters are this person's.
    const edit = (text: string, letters: string) => {
      const chars = [...text];
      chars.splice(random(chars.length + 1), random(4), ...letters.slice(0, random(6)));
      return chars.join('');
    };
    const start = '0123456789';
    const bold = on(start, '234', 'bold');
    const link = on(start, '678', 'link', 'https://example.org');
    for (let round = 0; round < 3000; round++) {
      const page = new Page(paragraph(start, [bold, link]));
      const mine = edit(start, 'abcde');
      const both = edit(mine, 'ABCDE');
      page.type(mine);
      page.blocks = applyOps(page.blocks, [
        { op: 'text', id: 'p', set: both, base: mine, overlap: 'both' },
      ]);
      const { text } = page.undo();
      expect(text).not.toMatch(/[a-e]/);
      expect(text.replace(/[^A-E]/g, '')).toBe(both.replace(/[^A-E]/g, ''));
      for (const mark of [bold, link]) {
        const marked = page.blocks[0]!.marks!.filter((run) => run.mark === mark.mark);
        expect(
          marked.map((run) => text.slice(run.from, run.to)).join(''),
          `${mine} | ${both} | ${text}`,
        ).toBe(text.replace(mark.mark === 'bold' ? /[^234]/g : /[^678]/g, ''));
      }
    }
  });
});
