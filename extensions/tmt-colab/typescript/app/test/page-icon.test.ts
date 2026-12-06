import { expect, it } from 'vite-plus/test';
import vectors from '../../../contracts/vectors/page-icon-v1.json';
import { validateProjection } from '../src/fold-protocol.js';
import { validPageIcon } from '../src/page-icon.js';

it('accepts one emoji as a page icon, as the serve does (#6997)', () => {
  for (const { name, icon, valid } of vectors.cases) expect(validPageIcon(icon), name).toBe(valid);
  // A lone surrogate, which a Rust string cannot hold, is no emoji either.
  expect(validPageIcon('\ud83d')).toBe(false);
});

it('folds a page whose icon is one emoji and refuses one that is not (#6997)', () => {
  expect(() => validateProjection({ source: '', title: 'Page', icon: '\u{1F680}' })).not.toThrow();
  expect(() => validateProjection({ source: '', title: 'Page', icon: 'rocket' })).toThrow();
  expect(() => validateProjection({ source: '', title: 'Page', icon: 7 })).toThrow();
});
