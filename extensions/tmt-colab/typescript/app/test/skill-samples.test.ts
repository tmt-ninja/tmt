import { test, expect } from 'vite-plus/test';
import { references, templates } from './skill-samples.js';

test('the references carry their samples', () => {
  expect(references.length).toBeGreaterThanOrEqual(11);
});

test('the templates are the six documented starting pages', () => {
  expect(templates.map((t) => [t.capture, t.layout])).toEqual([
    ['board', 'full'],
    ['compare', 'column'],
    ['gallery', 'column'],
    ['report', 'column'],
    ['review', 'column'],
    ['starter', 'column'],
  ]);
  for (const { source } of templates) expect(source).not.toContain('{{');
});
