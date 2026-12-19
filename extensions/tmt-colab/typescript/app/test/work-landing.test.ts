// @vitest-environment jsdom
import { expect, test, vi } from 'vite-plus/test';
import { mountList as mount } from './page-list-component.js';

vi.mock('../src/design-system.js', () => ({}));

test('Work lists each waiting question once, oldest first, outside In progress', async () => {
  const app = await mount('work-needs-you', '/colab/');
  const waiting = app.querySelector('[aria-label="Needs you"]')!;
  expect(Array.from(waiting.querySelectorAll('a'), (link) => link.textContent)).toEqual([
    'A Colab page is the work: close the open decisions before the next design review',
    'Batch reads for large design pages without losing the selected mockup or its scroll position',
    'Restore the compact mockup toolbar spacing at narrow viewport widths',
  ]);
  const rows = waiting.querySelectorAll('li');
  expect(rows[0].textContent).toContain(
    'tmt-gui-lead asks: Should we keep the current ordering of the page list details?',
  );
  expect(rows[0].textContent).toContain('1 h');
  expect(rows[1].textContent).toContain('10 min');
  expect(rows[2].querySelector('.tmt-ui-list-updated')).toBeNull();
  expect(rows[2].querySelector('.tmt-ui-list-description')?.textContent).toBe(
    'Which compact toolbar treatment should ship?',
  );
  expect(
    Array.from(waiting.querySelectorAll('.tmt-ui-chip-label'), (chip) => chip.textContent),
  ).toEqual(['2 questions']);
  const progress = app.querySelector('[aria-label="In progress"]')!;
  expect(progress.querySelectorAll('li')).toHaveLength(2);
  for (const link of progress.querySelectorAll('a'))
    expect(link.textContent).not.toMatch(/A Colab page|Batch reads|Restore the compact/);
});

test('quiet Work shows two recent pages without the empty, in-progress or pinned sections', async () => {
  const app = await mount('quiet', '/colab/');
  expect(app.querySelector('.work-landing-empty')).toBeNull();
  expect(app.querySelector('[aria-label="In progress"], [aria-label="Pinned"]')).toBeNull();
  const recent = app.querySelector('[aria-label="Recently updated"]')!;
  expect(recent.querySelectorAll('li')).toHaveLength(2);
  expect(Array.from(recent.querySelectorAll('a[href]'), (a) => a.textContent)).toContain(
    'Gamma notes',
  );
});
