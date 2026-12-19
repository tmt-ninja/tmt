// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { setupPage } from './page-component.js';
import { mountList } from './page-list-component.js';
import { ColabSettings } from '../src/colab-settings.js';

vi.mock('../src/design-system.js', () => ({}));

const values = (panel: Element) =>
  Array.from(panel.querySelectorAll('dd'), (node) => node.textContent);

test('the Settings route presents CLI defaults as read-only examples', async () => {
  const app = await mountList('shells', '/settings');
  expect(app.querySelectorAll('h1')).toHaveLength(1);
  expect(app.querySelector('.tmt-ui-topbar-title-current')).toBeNull();
  const panel = app.querySelector('[aria-labelledby="colab-settings-values"]')!;
  expect(panel.querySelector('h2')?.textContent).toBe('Reference defaults');
  expect(panel.textContent).toContain('CLI managed');
  expect(panel.textContent).toContain(
    'An illustration of the current schema, not your live settings.',
  );
  expect(values(panel)).toEqual(['On', '180 days']);
  expect(panel.querySelector('input, select, button')).toBeNull();
});

test('an injected source shows the current settings instead of reference values', async () => {
  setupPage();
  const host = document.getElementById('root')!;
  const root = createRoot(host);
  onTestFinished(() => act(() => root.unmount()));
  await act(async () =>
    root.render(
      createElement(ColabSettings, {
        source: {
          async read() {
            return { open: false, pageExpiryDays: null, sample: false };
          },
        },
      }),
    ),
  );
  const panel = host.querySelector('section[aria-labelledby="colab-settings-values"]')!;
  expect(panel.querySelector('h2#colab-settings-values')?.textContent).toBe('Current settings');
  expect(values(host)).toEqual(['Off', 'Never']);
  expect(Array.from(host.querySelectorAll('*'), (node) => node.textContent?.trim())).not.toContain(
    'Reference defaults',
  );
});

test('Templates lists the default first and attributes the space templates', async () => {
  const app = await mountList('few', '/templates');
  const cards = app.querySelectorAll('.templates-grid article');
  expect(cards).toHaveLength(8);
  expect(cards[0].textContent).toContain('Default');
  expect(cards[7].textContent).toContain('by ben');
});
