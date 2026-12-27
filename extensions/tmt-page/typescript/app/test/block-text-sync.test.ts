import { textMerge } from '@tmt/colab-client';
import { describe, expect, it } from 'vite-plus/test';
import vectors from '../../../contracts/vectors/block-text-merge-v1.json';
import { BlockTextSync, caretThrough, textRedraw } from '../src/block-text-sync.js';
import { typedChange } from '../src/page-change.js';
import type { OrderedTexts, TextWatcher } from '../src/page-channel.js';

describe('the editor uses the one text merge', () => {
  it('runs the shared vectors through the merge it imports', () => {
    for (const vector of vectors.merges)
      expect(textMerge.merge(vector.base, vector.remote, vector.local), vector.name).toEqual({
        text: vector.merged,
        dropped: vector.dropped,
      });
    for (const vector of vectors.mergesBoth)
      expect(
        textMerge.merge(vector.base, vector.remote, vector.local, 'both'),
        vector.name,
      ).toEqual({ text: vector.merged, dropped: vector.dropped });
  });
});

describe("this tab's own undo and redo are on their way (#9445)", () => {
  it('an editor that opens on their text follows the page once it has both', () => {
    const page = { text: 'One Two', watcher: undefined as TextWatcher | undefined };
    let onWay = true;
    const sync = new BlockTextSync(
      'p',
      'One Two',
      undefined,
      {
        text: () => page.text,
        watch: (_id, watcher) => void (page.watcher = watcher),
        watches: (watcher) => page.watcher === watcher,
      },
      () => onWay,
    );
    expect(sync.ordered).toBe(false);
    sync.typed('One Two T');
    // The undo, and then the redo.
    for (const text of ['One', 'One Two']) {
      page.watcher?.moved(typedChange(page.text, text), true);
      page.text = text;
    }
    onWay = false;
    expect(sync.remote('One Two', 9).text).toBe('One Two T');
    expect(sync.ordered).toBe(true);
    expect(sync.flush()).toMatchObject({ base: 'One Two', set: 'One Two T' });
  });
});

describe('the caret the person sees goes on when others write (#9285)', () => {
  const open = (text: string) => {
    const page = { text, watcher: undefined as TextWatcher | undefined };
    const texts: OrderedTexts = {
      text: () => page.text,
      watch: (_id, watcher) => void (page.watcher = watcher),
      watches: (watcher) => page.watcher === watcher,
    };
    const sync = new BlockTextSync('p', text, undefined, texts);
    const others = (next: string) => {
      page.watcher!.moved(typedChange(page.text, next), true);
      page.text = next;
    };
    return { sync, others };
  };
  it('from where it stands, not from the last letter', () => {
    const { sync, others } = open('The last words');
    others('These last words');
    // The page's own note is at the end, where the last letter was typed.
    const told = sync.remote('These last words', 14);
    expect(sync.draw(told.caret, { text: 'The last words', caret: 6 })).toMatchObject({
      text: 'These last words',
      caret: 8,
    });
    // It moved again between the page's word of a change and the drawing of it.
    others('All these last words');
    const again = sync.remote('All these last words', 16);
    expect(sync.draw(again.caret, { text: 'These last words', caret: 6 })?.caret).toBe(10);
  });
  it("but the page's own text places it", () => {
    const { sync, others } = open('**a*');
    sync.put('a');
    others('b **a*');
    const { caret } = sync.remote('b **a*', 1);
    const placed = sync.draw(caret, { text: '**a*', caret: 0 })!;
    expect(placed.caret).toBe([...placed.text].length);
    // And only that once.
    others('c b a');
    expect(sync.draw(caret, { text: placed.text, caret: 0 })?.caret).not.toBe(caret);
  });
});

describe('several changes on their way (#9308)', () => {
  /** Types each text and sends it, without an answer in between. */
  const sending = (...texts: string[]) => {
    const sync = new BlockTextSync('p', 'one');
    const ops = texts.map((text) => {
      sync.typed(text);
      return sync.flush()!;
    });
    return { sync, ops };
  };

  it('makes each from the text that the one before it leaves', () => {
    const { sync, ops } = sending('one two', 'one two three');
    expect(ops).toMatchObject([
      { base: 'one', set: 'one two' },
      { base: 'one two', set: 'one two three' },
    ]);
    sync.settled(true, 0, 1);
    expect(sync.sending).toBe(true);
    sync.settled(true, 0, 2);
    expect(sync.sending).toBe(false);
    expect(sync.pending).toBe(false);
  });
  it('gives what a refused one changed to the next, which then starts from the page', () => {
    const { sync, ops } = sending('one two', 'one two three');
    sync.typed('one two three four');
    expect(sync.settled(false, 18)).toMatchObject({ text: 'one two three four', caret: 18 });
    expect(BlockTextSync.turn(ops[1]!)).toMatchObject({ base: 'one', set: 'one two three' });
    sync.settled(true, 18, 1);
    expect(sync.flush()).toMatchObject({ base: 'one two three', set: 'one two three four' });
  });
  it('keeps everything typed, in order, when all of them are refused', () => {
    const { sync } = sending('one two', 'one two three', 'one two three four');
    for (let n = 0; n < 3; n++) sync.settled(false, 0);
    expect(sync.text).toBe('one two three four');
    expect(sync.flush()).toMatchObject({ base: 'one', set: 'one two three four' });
  });
  it("shows another person's text once the last one settled", () => {
    const { sync } = sending('one two', 'one two three');
    sync.remote('Now one two', 13, 2);
    expect(sync.settled(true, 13, 1).text).toBe('one two three');
    sync.remote('Now one two three', 13, 4);
    expect(sync.settled(true, 13, 3)).toMatchObject({ text: 'Now one two three', caret: 17 });
    expect(sync.pending).toBe(false);
  });
});

describe('a focused block while the page changes', () => {
  it('keeps a late key through both the held view and the settling batch (#7710)', () => {
    const base = 'Ship the stack.X';
    const typed = base + 'Y';
    const held = textRedraw(new Set([base, typed]), typed, base, base);
    expect(held.shown).toBe(typed);
    const settled = textRedraw(held.texts, held.shown, base, base);
    expect(settled.shown).toBe(typed);
    const merged = textRedraw(settled.texts, settled.shown, typed, 'SHIP the stack.XY');
    expect(merged.shown).toBe('SHIP the stack.XY');
  });
  it('keeps Y on every redraw when the agent edit arrives with only X (#7714)', () => {
    const sync = new BlockTextSync('p', 'Ship the stack.');
    const sent = 'Ship the stack.X';
    sync.typed(sent);
    expect(sync.flush()).toMatchObject({ set: sent });

    // The agent edits the prefix, then the page shows our X and the batch settles.
    // All three redraws are prepared before the editor takes Y and draws any of them.
    const agent = sync.remote('SHIP the stack.', sent.length);
    const committed = sync.remote('SHIP the stack.X', sent.length);
    const settled = sync.settled(true, sent.length);
    const typed = sent + 'Y';
    const first = textRedraw(new Set([sent, typed]), typed, agent.from, agent.text);
    const second = textRedraw(first.texts, first.shown, committed.from, committed.text);
    const last = textRedraw(second.texts, second.shown, settled.from, settled.text);
    expect([first.shown, second.shown, last.shown]).toEqual([typed, typed, 'SHIP the stack.XY']);

    // The merged editor text goes back as typing against the committed revision.
    sync.typed(last.shown);
    expect(sync.flush()).toEqual({
      op: 'text',
      id: 'p',
      base: 'SHIP the stack.X',
      set: 'SHIP the stack.XY',
      overlap: 'both',
    });
  });
  it('sends typing up to an earlier moment, and what came after it next (#9191)', () => {
    const sync = new BlockTextSync('p', 'One');
    sync.typed('One two');
    const then = sync.text;
    sync.typed('One two three');
    expect(sync.flush(then)).toMatchObject({ base: 'One', set: 'One two' });
    expect(sync.text).toBe('One two three');
    sync.settled(true, 0);
    expect(sync.flush()).toMatchObject({ base: 'One two', set: 'One two three' });
  });
  it('sends typing as one whole-text op with the text it started from', () => {
    const sync = new BlockTextSync('b', 'Ship the stack');
    sync.typed('Ship the stack today');
    expect(sync.flush()).toEqual({
      op: 'text',
      id: 'b',
      set: 'Ship the stack today',
      base: 'Ship the stack',
      overlap: 'both',
    });
    // One op at a time; nothing new is nothing to send.
    expect(sync.flush()).toBeUndefined();
    expect(new BlockTextSync('c', 'x').flush()).toBeUndefined();
  });
  it("counts only the person's typing as a change, sent or not (#6725)", () => {
    const sync = new BlockTextSync('b', 'Ship the stack');
    // Opening the editor, the caret moving and the page's own text change nothing.
    sync.typed('Ship the stack');
    sync.remote('Ship the whole stack', 0);
    expect(sync.changed).toBe(false);
    sync.typed('Ship the whole stack today');
    sync.flush();
    sync.settled(true, 0);
    expect(sync.pending).toBe(false);
    expect(sync.changed).toBe(true);
  });
  it('keeps unsent typing when an agent changes another part, and moves the caret with it', () => {
    const sync = new BlockTextSync('b', 'one two three');
    sync.typed('one two three four');
    // An agent changed "one" to "ONE" before the typing was sent; the caret is at the end.
    const shown = sync.remote('ONE two three', 18);
    expect(shown).toEqual({
      text: 'ONE two three four',
      caret: 18,
      dropped: false,
      from: 'one two three four',
    });
    expect(sync.flush()).toEqual({
      op: 'text',
      id: 'b',
      set: 'ONE two three four',
      base: 'ONE two three',
      overlap: 'both',
    });
  });
  it('never takes its own sent edit, seen before the save settles, for a conflict', () => {
    const sync = new BlockTextSync('b', 'hello');
    sync.typed('hello world');
    sync.flush();
    // The page shows the sent edit and an agent's change, while the person keeps typing there.
    expect(sync.remote('Hello world', 11)).toEqual({
      text: 'hello world',
      caret: 11,
      dropped: false,
      from: 'hello world',
    });
    sync.typed('hello world, again');
    const settled = sync.settled(true, 18);
    expect(settled).toEqual({
      text: 'Hello world, again',
      caret: 18,
      dropped: false,
      from: 'hello world, again',
    });
    expect(sync.flush()).toEqual({
      op: 'text',
      id: 'b',
      set: 'Hello world, again',
      base: 'Hello world',
      overlap: 'both',
    });
  });
  it('keeps a refused edit local and sends it again from the old base', () => {
    const sync = new BlockTextSync('b', 'draft');
    sync.typed('draft one');
    sync.flush();
    expect(sync.settled(false, 9)).toEqual({
      text: 'draft one',
      caret: 9,
      dropped: false,
      from: 'draft one',
    });
    expect(sync.flush()).toEqual({
      op: 'text',
      id: 'b',
      set: 'draft one',
      base: 'draft',
      overlap: 'both',
    });
  });
  it("keeps both writers' text where typing overlapped another change at the same place", () => {
    const sync = new BlockTextSync('b', 'the cat sat');
    sync.typed('the dog sat');
    const shown = sync.remote('the bird sat', 7);
    // The same merge as the serve applies to the browser's ops: the page's text, then the typing.
    expect(shown.text).toBe(
      textMerge.merge('the cat sat', 'the bird sat', 'the dog sat', 'both').text,
    );
    expect(shown.text).toContain('bird');
    expect(shown.text).toContain('dog');
  });
  it('drops a view held from before the commit when the op settles', () => {
    const sync = new BlockTextSync('b', 'Ship');
    sync.typed('Ship it');
    sync.flush();
    // While the op is out, a view made before the commit (order 4) still shows the old text.
    expect(sync.remote('Ship', 7, 4).text).toBe('Ship it');
    // The commit shows from order 5 on: the held view predates it and is not merged as a revert.
    expect(sync.settled(true, 7, 5)).toEqual({
      text: 'Ship it',
      caret: 7,
      dropped: false,
      from: 'Ship it',
    });
    expect(sync.pending).toBe(false);
  });
  it('drops any number of views older than the commit that arrive after it settled', () => {
    const sync = new BlockTextSync('b', 'Ship');
    sync.typed('Ship it');
    sync.flush();
    sync.settled(true, 7, 9);
    // Two late views from before the commit: neither moves the text or the caret.
    expect(sync.remote('Ship', 7, 7)).toEqual({
      text: 'Ship it',
      caret: 7,
      dropped: false,
      from: 'Ship it',
    });
    expect(sync.remote('Sh', 7, 8)).toEqual({
      text: 'Ship it',
      caret: 7,
      dropped: false,
      from: 'Ship it',
    });
    expect(sync.pending).toBe(false);
    // A view from the commit on merges as usual.
    expect(sync.remote('Ship it now', 7, 10).text).toBe('Ship it now');
  });
  it('merges a view held from after the commit when the op settles', () => {
    const sync = new BlockTextSync('b', 'Ship');
    sync.typed('Ship it');
    sync.flush();
    // The page showed the commit and then an agent's change (order 6) while the op was out.
    sync.remote('Merge it', 7, 6);
    expect(sync.settled(true, 8, 5).text).toBe('Merge it');
  });
  it('shows the page text at once when nothing is typed', () => {
    const sync = new BlockTextSync('b', 'a');
    // Text inserted at the caret goes before it, as the merge keeps the page's insertion first at
    // one point (vector "insertions at one point keep the page's first").
    expect(sync.remote('ab', 1)).toEqual({ text: 'ab', caret: 2, dropped: false, from: 'a' });
    expect(sync.pending).toBe(false);
  });
});

describe('the caret through a change', () => {
  it('stays before an insertion after it, moves past one before it, and counts scalar values', () => {
    expect(caretThrough('abc', 'abXc', 1)).toBe(1);
    expect(caretThrough('abc', 'Xabc', 1)).toBe(2);
    // An astral character is one scalar value, not two UTF-16 units.
    expect(caretThrough('a😀b', '😀a😀b', 2)).toBe(3);
    // Where the change replaced the caret's place, it stays within the new text.
    expect(caretThrough('abcdef', 'ab', 5)).toBe(2);
  });
});

describe('a focused table cell (#6005)', () => {
  it('sends its typing as set-cell with its merge base, then merges the page as a block does', () => {
    const cell = new BlockTextSync('r1', 'open', { table: 't', column: 'b' });
    cell.typed('opened');
    expect(cell.flush()).toEqual({
      op: 'table',
      id: 't',
      action: 'set-cell',
      row: 'r1',
      column: 'b',
      text: 'opened',
      base: 'open',
      overlap: 'both',
      autolink: true,
      markdown: true,
    });
    // What is typed while that op is on its way starts from it.
    cell.typed('opened!');
    expect(cell.flush()).toMatchObject({ text: 'opened!', base: 'opened' });
    cell.settled(true, 7);
    expect(cell.sending).toBe(true);
    cell.settled(true, 7);
    expect(cell.pending).toBe(false);
  });
});
