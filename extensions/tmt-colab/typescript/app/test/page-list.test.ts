// @vitest-environment jsdom
import { act } from 'react';
import { expect, test, vi, onTestFinished } from 'vite-plus/test';
import { mountList as mount } from './page-component.js';

vi.mock('../src/design-system.js', () => ({}));

for (const query of [
  'project=design',
  'by=Stu',
  'q=123',
  'sort=1',
  'archived=1',
  'project=%5B%22design%22%2C7%5D&by=%7B%7D',
]) {
  test(`a hand-written list link (${query}) drops what it cannot read and shows the list`, async () => {
    const app = await mount('few', `/work/list?${query}`);
    expect(rowTitles(app)).toHaveLength(query.startsWith('project=%5B') ? 2 : 4);
    expect(app.textContent).not.toContain('Something went wrong');
  });
}

const rowTitles = (app: Element) =>
  Array.from(
    app.querySelectorAll('.page-list-table [data-page-id] .tmt-ui-list-title > a'),
    (a) => a.textContent,
  );

test('a deleted project drops its scope and restores the default list', async () => {
  const app = await mount('few', '/work/list?scope=gone');
  expect(app.querySelector('[aria-label="Remove project filter gone"]')).toBeNull();
  expect(rowTitles(app)).toHaveLength(4);
});
test('empty spaces have neither a waiting filter nor a clear action', async () => {
  const app = await mount('none');
  expect(app.querySelector('.page-list-empty')?.textContent).toContain('No pages yet');
  expect(app.querySelector('[data-needs-filter]')).toBeNull();
  expect(app.textContent).not.toContain('Clear filters');
});
test.each(['true', 'nope'])('a copied needs=%s link filters only a valid value', async (value) => {
  const app = await mount('few', '/work/list?needs=' + value);
  expect(rowTitles(app)).toEqual(
    value === 'true' ? ['Alpha plan'] : ['Alpha plan', 'Beta review', 'Gamma notes', 'Delta ops'],
  );
});

const all = ['Alpha plan', 'Beta review', 'Gamma notes', 'Delta ops', 'Epsilon draft'];
const stages = [
  ['stage=done', 'Done, 1', ['Delta ops']],
  ['stage=in-progress', 'In progress, 2', ['Alpha plan', 'Beta review']],
  ['stage=all', 'All, 5', all],
  ['stage=blocked', 'All, 5', all],
  ['stage=done&archived=true', 'Archived, 1', ['Archived spec']],
] as const;
for (const [query, tab, titles] of stages) {
  test(`copied list link ${query} opens ${tab}`, async () => {
    const app = await mount('stages', '/work/list?' + query);
    expect(app.querySelector('[role=tab][aria-selected=true]')?.getAttribute('aria-label')).toBe(
      tab,
    );
    expect(rowTitles(app)).toEqual(titles);
  });
}
test('the stage tab names the project with no matching pages', async () => {
  const app = await mount('stages', '/work/list?stage=done&scope=design');
  expect(app.querySelector('.page-list-empty')?.textContent).toBe('Nothing done in design.');
});

test('Work shows progress, waiting, blocked and recent work with owner and release', async () => {
  const app = await mount('work-home', '/?view=pages');

  expect(
    Array.from(app.querySelectorAll('[aria-label="Now"] li'), (item) => item.textContent),
  ).toEqual([
    '3Pages in progress',
    '1Pages waiting on you',
    '1Blocked pages',
    '18Pages done in 7 days',
  ]);
  expect(
    Array.from(app.querySelectorAll('button'))
      .find((button) => button.textContent?.startsWith('All'))
      ?.querySelector('span')?.textContent,
  ).toBe('8');
  expect(app.querySelector('[aria-label="Colab"]')?.textContent).toContain(
    '4 pages · 1 waiting on you',
  );
  expect(app.querySelector('.work-home-total')?.textContent).toContain('18 done');
  expect(app.textContent).not.toContain('Shipped inline work');
  const rows = Array.from(app.querySelectorAll('.tmt-ui-work-row'));
  expect(rows).toHaveLength(8);
  expect(
    rows.find((row) => row.textContent?.includes('OPS-33'))?.querySelector('.tmt-ui-work-next')
      ?.textContent,
  ).toBe('Waiting on a PR · Review PR #6461');
  expect(
    rows.find((row) => row.textContent?.includes('COLAB-140'))?.querySelector('.work-home-sections')
      ?.textContent,
  ).toBe('4/9');
  await act(async () =>
    app.querySelector<HTMLButtonElement>('button[aria-label="1 Blocked"]')!.click(),
  );
  const recent = app.querySelector('.work-home-recent li');
  for (const part of ['Fix the mockup that would not open', 'gui-3', 'alpha.453'])
    expect(recent?.textContent).toContain(part);
});

test('the row keeps waiting, time, icon and to-do facts out of secondary lines', async () => {
  const app = await mount('few');
  const rows = Array.from(app.querySelectorAll('.page-list-table [data-page-id]'));
  const row = (name: string) => rows.find((node) => node.textContent?.includes(name))!;
  const alpha = row('Alpha plan');
  const beta = row('Beta review');
  const gamma = row('Gamma notes');
  expect(app.querySelector('.page-list-table [data-page-id] .page-comments')).toBeNull();
  expect(alpha.querySelector('time')?.getAttribute('datetime')).toMatch(/T/);
  expect(app.querySelectorAll('.tmt-page-list-waiting')).toHaveLength(1);
  const waiting = alpha.querySelector('.tmt-page-list-waiting');
  expect(waiting?.getAttribute('aria-label')).toBe('1 waiting on you');
  expect(waiting?.textContent).toBe('1');
  expect(alpha.hasAttribute('data-needs-you')).toBe(false);
  expect(beta.querySelector('.tmt-page-list-waiting')).toBeNull();
  expect(beta.querySelector('[data-role=status]')?.textContent).toContain('—');
  expect(alpha.querySelector('[data-role=person]')).toBeNull();
  expect(alpha.querySelector('.page-list-icon')?.textContent).toBe('🚀');
  const todos = alpha.querySelector('.page-list-todos')!;
  expect(todos.textContent).toContain('3/5 to-dos');
  expect(todos.querySelectorAll('[role=img][aria-label="3 of 5 to-dos done"]')).toHaveLength(1);
  expect(beta.querySelector('.page-list-icon, .page-list-todos')).toBeNull();
  expect(beta.querySelector('[data-role=text]')?.textContent).toContain('—');
  expect(gamma.textContent).not.toContain('comment');
  expect(gamma.textContent).not.toContain('by ');
});

test('stage tabs count only their own pages in display order', async () => {
  const app = await mount('stages');
  expect(
    Array.from(app.querySelectorAll('[role=tablist][aria-label="Page views"] [role=tab]'), (tab) =>
      tab.getAttribute('aria-label'),
    ),
  ).toEqual([
    'All, 5',
    'Needs you, 0',
    'Discussion, 1',
    'In progress, 2',
    'Done, 1',
    'Archived, 1',
  ]);
});

test('the Team tree rolls up all projects and labels the two top-level teams', async () => {
  const app = await mount('team', '/?view=team');
  expect(app.querySelector('[role="group"][aria-label="Project"]')).toBeNull();
  const tree = app.querySelector('[data-team-tree]')!;
  const cards = tree.querySelector('[aria-label="Team"]')!;
  expect(cards.textContent).toContain('2 questions');
  expect(cards.textContent).toContain('56%');
  const rows = Array.from(tree.querySelectorAll('.team-work-row'));
  expect(rows.map((row) => row.querySelector('.team-work-name > a')?.textContent)).toEqual([
    'tmt-gui',
    'tmt-core',
  ]);
  expect(rows.map((row) => row.querySelector('.team-work-needs')?.textContent)).toEqual([
    'Needs you 2',
    '',
  ]);
});

test('the mounted list stores explicit pins as ordered project shortcuts', async () => {
  const { pageListSpace } = await import('./page-list-browser.js');
  const key = 'tmt-colab-shortcuts-v1:' + pageListSpace;
  const original = localStorage.getItem(key);
  localStorage.removeItem(key);
  onTestFinished(() => {
    if (original === null) localStorage.removeItem(key);
    else localStorage.setItem(key, original);
  });
  await mount('stages', '/work/list', ['ops', 'design']);
  const migrated = JSON.parse(localStorage.getItem(key)!);
  expect(migrated.migrated).toBe(true);
  expect(
    migrated.items.map((item: { name: string; search: unknown }) => [item.name, item.search]),
  ).toEqual([
    ['ops', { project: ['ops'] }],
    ['design', { project: ['design'] }],
  ]);
});
