import { describe, expect, it } from 'vite-plus/test';
import { LeftPages } from '../src/left-pages.js';

describe('what a page was left with', () => {
  it('comes back once, by the tab only', () => {
    const left = new LeftPages();
    left.open(['a', 'b']);
    left.note('a', { depth: 600 });
    left.note('a', { selection: { anchor: 'x', focus: 'y' } });

    left.opening('a', false);
    expect(left.back('a')).toBeUndefined();

    left.opening('a', true);
    expect(left.back('b')).toBeUndefined();
    expect(left.take('a', 'depth')).toBe(600);
    expect(left.take('a', 'depth')).toBeUndefined();
    expect(left.take('a', 'selection')).toEqual({ anchor: 'x', focus: 'y' });

    left.opening('a', true);
    expect(left.take('a', 'depth')).toBe(600);
  });

  it('leaves the keyboard to a person who went on elsewhere', () => {
    const left = new LeftPages();
    left.open(['a']);
    left.note('a', {
      depth: 600,
      selection: { anchor: 'x', focus: 'y' },
      caret: { id: 'x', at: 3 },
    });
    left.opening('a', true);
    left.elsewhere();
    expect(left.take('a', 'selection')).toBeUndefined();
    expect(left.take('a', 'caret')).toBeUndefined();
    expect(left.take('a', 'depth')).toBe(600);
    // Only this time.
    left.opening('a', true);
    expect(left.take('a', 'caret')).toEqual({ id: 'x', at: 3 });
  });

  it('is not given to a page that another one overtook', () => {
    const left = new LeftPages();
    left.open(['a', 'b']);
    left.note('a', { depth: 600 });
    left.opening('a', true);
    left.shown('b');
    expect(left.back('a')).toBeUndefined();
  });

  it('goes with the tab, also when the page is still leaving', () => {
    const left = new LeftPages();
    left.open(['a', 'b']);
    left.note('a', { depth: 600 });
    left.open(['b']);
    left.note('a', { frameHeight: 4000 });
    left.open(['a', 'b']);
    left.opening('a', true);
    expect(left.back('a')).toBeUndefined();
  });
});
