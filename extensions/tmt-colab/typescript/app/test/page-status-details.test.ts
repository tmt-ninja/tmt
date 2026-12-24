// @vitest-environment jsdom
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, test, vi } from 'vite-plus/test';
import { PageStatusDetails } from '../src/page-status-details.js';

vi.mock('../src/design-system.js', () => ({}));

for (const [state, reason] of [
  ['working', 'The page owner is working.'],
  ['possibly-stalled', 'The page owner has not shown recent activity.'],
] as const) {
  test('status details explain ' + state, () => {
    const host = document.createElement('div');
    host.innerHTML = renderToStaticMarkup(
      createElement(PageStatusDetails, {
        facts: {
          known: true,
          pulls: [],
          asOfMs: 10000000,
          state,
          activity: {
            state: 'working',
            lastActivityMs: state === 'possibly-stalled' ? 1000000 : 9880000,
            observedAtMs: 10000000,
          },
          lastActivityAtMs: 9880000,
        },
      }),
    );
    expect(host.querySelector('.page-status-headline')?.textContent).toContain(reason);
  });
}

test('a status not read yet is being checked, never unknown (#9155)', () => {
  const host = document.createElement('div');
  host.innerHTML = renderToStaticMarkup(createElement(PageStatusDetails, {}));
  expect(host.querySelector('.page-status-headline')?.textContent).toBe('Checking status');
});
