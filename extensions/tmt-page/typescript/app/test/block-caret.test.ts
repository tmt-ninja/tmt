import { describe, expect, it } from 'vite-plus/test';
import { wayOut } from '../src/block-caret.js';

describe('wayOut', () => {
  it('leaves a text at its start and end only', () => {
    expect(wayOut('ab', 0, 'left')).toBe('left');
    expect(wayOut('ab', 2, 'right')).toBe('right');
    expect(wayOut('ab', 0, 'right')).toBeUndefined();
    expect(wayOut('ab', 1, 'left')).toBeUndefined();
    expect(wayOut('', 0, 'left')).toBe('left');
    expect(wayOut('', 0, 'right')).toBe('right');
  });
  it('mirrors the sides of a text written from right to left', () => {
    expect(wayOut('שלום', 0, 'right')).toBe('left');
    expect(wayOut('שלום', 0, 'left')).toBeUndefined();
    expect(wayOut('שלום', 4, 'left')).toBe('right');
    expect(wayOut('שלום', 4, 'right')).toBeUndefined();
  });
  it('asks the letters next to each end of a mixed text', () => {
    expect(wayOut('abc שלום!', 0, 'left')).toBe('left');
    expect(wayOut('abc שלום!', 9, 'left')).toBe('right');
  });
});
