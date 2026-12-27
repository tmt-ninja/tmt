// @vitest-environment jsdom
import { createRoot } from 'react-dom/client';
import { QuickSwitcherHost } from '../src/quick-switcher-dialog.js';
import { switcherPages } from './quick-switcher-browser.js';
import { localTransport } from '../src/transport.js';
import { act, createElement } from 'react';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { setupPage, setupDialog } from './page-component.js';
import { mount, dispose, openDirect, setRemote, removeDigestItem } from './search-entry-browser.js';

vi.mock('../src/design-system.js', () => ({}));

function setupSearch() {
  setupPage();
  setupDialog();
  const scroll = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = vi.fn();
  onTestFinished(() => {
    Element.prototype.scrollIntoView = scroll;
  });
}
async function open(placeholder?: string) {
  setupSearch();
  onTestFinished(() => act(dispose));
  await act(async () => {
    mount('ready', placeholder);
  });
  await act(async () => openDirect());
  return document.querySelector('dialog')!;
}
const remote = [
  {
    key: 'devices',
    label: 'Devices',
    detail: 'Remote',
    icon: 'monitor-smartphone',
    href: '/remote/my-devices',
  },
];
test('off-route search lists admitted groups and options in order with distinct navigation glyphs', async () => {
  const dialog = await open();
  expect(document.querySelector('.tmt-ui-header')).toBeNull();
  expect(dialog.querySelectorAll('[role="group"]')).toHaveLength(3);
  const options = Array.from(dialog.querySelectorAll('.tmt-listbox-results-list [role="option"]'));
  expect(options.map((node) => node.querySelector('.quick-switcher-title')?.textContent)).toEqual([
    'Home',
    'Colab pages',
    'Digest activity',
    'Digest',
    'Beta review',
    'Alpha brief',
    'Design notes',
    'Activity window',
  ]);
  expect(
    new Set(options.slice(0, 4).map((node) => node.querySelector('svg')!.getAttribute('class')))
      .size,
  ).toBe(4);
  expect(dialog.querySelector('.quick-switcher-scope')?.textContent).toBe('Work:');
  const field = dialog.querySelector('[role="combobox"]')!;
  expect(field.getAttribute('data-placeholder')).toBe('Search navigation, pages or digest…');
  await act(async () => removeDigestItem('activity-window'));
  expect(dialog.textContent).not.toContain('Activity window');
  await act(async () => setRemote(remote));
  expect(field.getAttribute('data-placeholder')).toBe(
    'Search navigation, pages, digest or remote…',
  );
});
test('a host placeholder survives a newly admitted Remote snapshot', async () => {
  const dialog = await open('Search TMT…');
  const placeholder = () =>
    dialog.querySelector('[role="combobox"]')?.getAttribute('data-placeholder');
  expect(placeholder()).toBe('Search TMT…');
  await act(async () => setRemote(remote));
  expect(dialog.textContent).toContain('Devices');
  expect(placeholder()).toBe('Search TMT…');
});

test('page search names the navigation keys and shows one glyph per active page', async () => {
  setupSearch();
  const root = createRoot(document.getElementById('root')!);
  onTestFinished(() => act(() => root.unmount()));
  const opener = document.body.appendChild(document.createElement('button'));
  let open!: (button: HTMLButtonElement) => boolean;
  const transport = {
    ...localTransport('Fixture device', []),
    async spaceHome() {
      return { title: 'Studio pages', pages: switcherPages() };
    },
  };
  await act(async () =>
    root.render(
      createElement(QuickSwitcherHost, {
        transport,
        routeKey: 'home',
        allowed: true,
        navigate: vi.fn(),
        pageHref: (id) => '/pages/' + id,
        onReady: (activate) => {
          open = activate;
        },
      }),
    ),
  );
  await act(async () => {
    expect(open(opener)).toBe(true);
  });
  const dialog = document.querySelector('dialog')!;
  expect(dialog.querySelectorAll('.quick-switcher-file')).toHaveLength(3);
  expect(dialog.querySelector('.quick-switcher-shortcuts')?.textContent).toMatch(
    /Navigate.*Open.*Close/,
  );
});
