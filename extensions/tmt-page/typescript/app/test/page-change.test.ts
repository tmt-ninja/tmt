import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import {
  applyChange,
  applyText,
  compose,
  over,
  rebase,
  typedChange,
  type AppliedChange,
  type Delta,
  type PageContent,
  type PageOp,
} from '../src/page-change.js';

const vectors = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/page-change-v1.json', import.meta.url), 'utf8'),
) as {
  over: {
    name: string;
    text: string;
    a: Delta;
    b: Delta;
    aFirst: boolean;
    aOverB: Delta;
    bOverA: Delta;
    result: string;
  }[];
  pages: {
    name: string;
    page: PageContent;
    changes: {
      writer: string;
      change: { number: number; base: number; follows?: boolean; ops: PageOp[] };
      applied?: AppliedChange;
    }[];
    result: PageContent;
  }[];
};

describe('the shared rules of ordered changes', () => {
  it.each(vectors.over)('$name', (c) => {
    expect(over(c.a, c.b, c.aFirst)).toEqual(c.aOverB);
    expect(over(c.b, c.a, !c.aFirst)).toEqual(c.bOverA);
    expect(applyText(applyText(c.text, c.a), c.bOverA)).toBe(c.result);
    expect(applyText(applyText(c.text, c.b), c.aOverB)).toBe(c.result);
  });

  it.each(vectors.pages)('$name', (c) => {
    let page = c.page;
    const stored: AppliedChange[] = [];
    for (const { writer, change, applied } of c.changes) {
      if (!applied) continue;
      // A tab's own operations, moved over what came before, are what the owner made of them.
      let ops: readonly PageOp[] = change.ops;
      for (const theirs of stored.filter(({ revision }) => revision > change.base))
        for (const op of theirs.ops) ({ ops } = rebase(ops, op, writer < (theirs.writer ?? '')));
      const texts = ops.filter(({ text, format }) =>
        text ? text.length : format && format.from < format.to,
      );
      const made = applied.ops.filter(({ text, format, hidden }) => (text || format) && !hidden);
      // Following a split comes with the tab's own splits (#9263). A tab without it says no `follows`.
      if (made.length === applied.ops.length && !change.follows) expect(texts).toEqual(made);
      stored.push(applied);
      page = applyChange(page, applied);
    }
    expect(page).toEqual(c.result);
  });
});

describe('a tab that types while others do', () => {
  const letters = 'ab😀中';
  const random = (seed: number) => () => {
    seed = (seed * 1103515245 + 12345) % 2147483648;
    return seed / 2147483648;
  };
  const edit = (next: () => number, text: string): Delta => {
    const from = [...text];
    const at = Math.floor(next() * (from.length + 1));
    const gone = Math.floor(next() * Math.min(3, from.length - at + 1));
    const put = next() < 0.8 ? [...letters][Math.floor(next() * 4)]! : '';
    return typedChange(text, [...from.slice(0, at), put, ...from.slice(at + gone)].join(''));
  };

  it('keeps the letters between two places that changed, so none comes twice (#8592)', () => {
    const page = 'one two';
    // Each tab typed at two places; the letters between them stayed.
    const mine = typedChange(page, '1one two2');
    const theirs = typedChange(page, 'oXne twYo');
    expect(mine).toEqual([{ i: '1' }, { k: 7 }, { i: '2' }]);
    const first = applyText(applyText(page, mine), over(theirs, mine, false));
    const second = applyText(applyText(page, theirs), over(mine, theirs, true));
    expect([first, second]).toEqual(['1oXne twYo2', '1oXne twYo2']);
  });

  it('ends with the same text in every order, and composes exactly', () => {
    const next = random(7);
    for (let run = 0; run < 3_000; run++) {
      const text = [...'some text 中文'].slice(0, Math.floor(next() * 13)).join('');
      const a = edit(next, text);
      const b = edit(next, text);
      const first = next() < 0.5;
      const after = applyText(applyText(text, a), over(b, a, !first));
      expect(applyText(applyText(text, b), over(a, b, first))).toBe(after);
      const then = edit(next, applyText(text, a));
      expect(applyText(text, compose(a, then))).toBe(applyText(applyText(text, a), then));
    }
  });
});
