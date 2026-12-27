import { describe, expect, it } from 'vite-plus/test';
import { applyOps } from '../src/block-apply.js';
import { replaceText } from '../src/block-marks.js';
import type { BlockRecord } from '../src/block-model.js';
import type { Mark } from '../src/blocks.js';
import { missingRuns } from '../src/earlier-content.js';
import { earlierText } from '../src/earlier-strings.js';
import { blockMenuActions } from '../src/use-block-editing.js';

const block = (words: string, marks: Mark[] = []): BlockRecord => ({
  id: 'a',
  type: 'paragraph',
  parent: 'root',
  pos: 'V',
  props: {},
  text: words,
  ...(marks.length && { marks }),
  deleted: false,
});

describe('earlier content', () => {
  it('shows what the text does not have now', () => {
    expect(missingRuns('One, two, three.', 'One, three.')).toEqual([
      { text: 'One, t', missing: false },
      { text: 'wo, t', missing: true },
      { text: 'hree.', missing: false },
    ]);
    expect(missingRuns('週五前先完成，週末試用，再開放。', '週五前先完成，再開放。')).toEqual([
      { text: '週五前先完成，', missing: false },
      { text: '週末試用，', missing: true },
      { text: '再開放。', missing: false },
    ]);
    expect(missingRuns('Same', 'Same and more')).toEqual([{ text: 'Same', missing: false }]);
    expect(missingRuns('', 'All new')).toEqual([]);
  });

  it('puts a text back with its marks, and takes that back', () => {
    const now = {
      text: 'A plain word',
      marks: [{ from: 2, to: 7, mark: 'italic' }] as Mark[],
    };
    const then = {
      text: 'A bold word here',
      marks: [
        { from: 2, to: 6, mark: 'bold' },
        { from: 7, to: 11, mark: 'link', value: 'https://example.com/' },
      ] as Mark[],
    };
    const page = [block(now.text, now.marks)];
    const back = applyOps(page, replaceText('a', now, then));
    expect(back).toEqual([block(then.text, then.marks)]);
    expect(applyOps(back, replaceText('a', then, now))).toEqual(page);
    expect(replaceText('a', now, now).some((op) => 'set' in op)).toBe(false);
    expect(applyOps(page, replaceText('a', now, { text: '' }))).toEqual([block('')]);
  });

  it('is in the menu of a text block, beside Turn into, where the page has it', () => {
    const menu = blockMenuActions({ type: 'todo', props: {} }, undefined, true, true, true);
    expect(menu.slice(-3)).toEqual(['turn-into', 'earlier-text', 'delete']);
    expect(blockMenuActions({ type: 'todo', props: {} })).not.toContain('earlier-text');
    expect(
      blockMenuActions({ type: 'image', props: {} }, undefined, true, true, true),
    ).not.toContain('earlier-text');
  });

  it('names the day', () => {
    const now = new Date(2026, 11, 20, 0, 30).getTime();
    const at = (...time: [number, number, number, number]) =>
      earlierText.time(new Date(2026, ...time).getTime(), now);
    expect(at(11, 20, 0, 5)).toBe('Today 00:05');
    expect(at(11, 19, 18, 10)).toBe('Yesterday 18:10');
    expect(at(11, 16, 9, 30)).toBe('Dec 16, 09:30');
    expect(earlierText.removedBy('Ann', 'Today 00:05')).toBe('removed by Ann · today 00:05');
    expect(earlierText.removedBy(undefined, 'Dec 16, 09:30')).toBe('removed Dec 16, 09:30');
  });
});
