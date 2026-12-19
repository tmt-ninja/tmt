// @vitest-environment jsdom
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, test, vi } from 'vite-plus/test';
import { QuestionRegistryView } from '../src/question-registry-view.js';
import { registryFixture } from './registry-fixture.js';
import { readerMetadata } from './reader-metadata-browser.js';
import answers from '../../../contracts/vectors/question-answers-v1.json';

vi.mock('../src/design-system.js', () => ({}));

function render(input: (typeof answers.cases)[number]) {
  const host = document.createElement('div');
  const view = {
    title: 'Metadata page',
    ...registryFixture(input as Parameters<typeof registryFixture>[0]),
    asks: [],
  };
  host.innerHTML = renderToStaticMarkup(createElement(QuestionRegistryView, { view }));
  return host;
}

for (const vector of answers.cases) {
  test('registry labels match the native answer state: ' + vector.name, () => {
    const labels = render(vector).querySelectorAll('.metadata-question-state');
    expect(Array.from(labels, (label) => label.textContent)).toEqual(
      vector.expected.map(({ state }) => state.slice(0, 1).toUpperCase() + state.slice(1)),
    );
  });
}

test('the renamed question shows its verified answer as Markdown', () => {
  const vector = structuredClone(
    answers.cases.find(
      (entry) => entry.name === 'an unassigned on-page answer is answered without Ask',
    )!,
  );
  vector.threads[0].comments[0].body =
    'Answer to “Original title”: **Keep** `name`.\nPage: Old page';
  const rows = Array.from(render(vector).querySelectorAll('.metadata-questions > li')).filter(
    (row) =>
      row.querySelector('.metadata-question-title strong')?.textContent ===
      'Renamed first question',
  );
  expect(rows).toHaveLength(1);
  const bodies = rows[0].querySelectorAll('.markdown-body');
  expect(bodies).toHaveLength(1);
  expect(bodies[0].querySelector('p > strong')?.textContent).toBe('Keep');
  expect(bodies[0].querySelector('p > code')?.textContent).toBe('name');
  expect(rows[0].querySelector('.metadata-question-state')?.textContent).toBe('Answered');
});

test('reader questions name the creator and mark the handled entry missing from source', () => {
  const host = document.createElement('div');
  host.innerHTML = renderToStaticMarkup(
    createElement(QuestionRegistryView, { view: readerMetadata() }),
  );
  expect(host.textContent).toContain('1 open · 0 answered · 1 handled');
  const rows = host.querySelectorAll('.metadata-questions > li');
  expect(rows).toHaveLength(2);
  expect(rows[0].textContent).toContain('Assigned to Current creator');
  expect(rows[0].textContent).not.toContain('Removed from page source');
  expect(rows[1].textContent).toContain('Removed from page source');
});
