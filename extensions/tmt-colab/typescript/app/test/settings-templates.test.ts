// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { setupDialog, setupPage } from './page-component.js';
import { mountList } from './page-list-component.js';
import { buildWatch } from '../src/app-build.js';
import { GeneralSettings } from '../src/colab-settings.js';

vi.mock('../src/design-system.js', () => ({}));

function generalHost() {
  setupPage();
  const host = document.getElementById('root')!;
  const root = createRoot(host);
  onTestFinished(() => act(() => root.unmount()));
  return { host, root };
}

const values = (panel: Element) =>
  Array.from(panel.querySelectorAll('.colab-settings-value'), (node) => node.textContent);

test('the Settings route offers CLI guidance without claiming a current value', async () => {
  const app = await mountList('shells', '/settings');
  expect(app.querySelectorAll('h1')).toHaveLength(1);
  expect(app.querySelector('.tmt-ui-topbar-title-current')).toBeNull();
  const panel = app.querySelector('[aria-labelledby="colab-settings-values"]')!;
  expect(panel.querySelector('h2')?.textContent).toBe('Machine settings');
  expect(panel.textContent).toContain('CLI managed');
  expect(app.querySelector('[role="note"]')?.textContent).toContain('tmt colab settings');
  expect(panel.textContent).not.toMatch(/Reference defaults|180 days/);
  expect(values(panel)).toEqual([]);
  expect(Array.from(panel.querySelectorAll('dt'), (node) => node.textContent)).toEqual([
    'Open in browser',
    'Page expiry',
    'Agent pages',
    'Page store',
  ]);
  const commands = app.querySelector('.colab-settings-commands')!;
  expect(commands.textContent).toContain('tmt colab settings page-store');
  expect(commands.textContent).toContain('on');
  expect(commands.textContent).toContain('off');
  expect(panel.querySelector('input, select, button')).toBeNull();
});

test('the serve-release stop signal adds only the reported stop and hands off for details', async () => {
  const stop = vi.spyOn(buildWatch, 'pageStoreStopped').mockReturnValue(true);
  onTestFinished(() => {
    stop.mockRestore();
  });
  const app = await mountList('few', '/settings');
  const panel = app.querySelector('[aria-labelledby="colab-settings-values"]')!;
  expect(values(panel)).toEqual(['Stopped']);
  expect(panel.textContent).toContain(
    'Stopped taking new pages. Run tmt colab settings to see why.',
  );
});

test('an injected source shows the current settings instead of reference values', async () => {
  const { host, root } = generalHost();
  await act(async () =>
    root.render(
      createElement(GeneralSettings, {
        source: {
          async read() {
            return { open: false, pageExpiryDays: null };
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

test('a space without saved templates explains the empty filter and keeps the built-ins reachable', async () => {
  const app = await mountList('none', '/templates');
  const filters = app.querySelector('[role="radiogroup"]')!;
  const cards = () => app.querySelectorAll('.templates-grid article');
  expect(cards()).toHaveLength(6);
  const space = filters.querySelector<HTMLInputElement>('input[value="space"]')!;
  const builtIn = filters.querySelector<HTMLInputElement>('input[value="builtIn"]')!;
  expect(space).toBeTruthy();
  space.focus();
  await act(async () => space.click());
  expect(space.checked).toBe(true);
  expect(document.activeElement).toBe(space);
  expect(cards()).toHaveLength(0);
  const message = app.querySelector('.templates-page [role="status"]')!;
  expect(message.textContent).toContain('No templates saved in this space');
  expect(message.textContent).toContain('TMT');
  expect(app.querySelector('.templates-page [role="alert"]')).toBeNull();
  await act(async () => builtIn.click());
  expect(builtIn.checked).toBe(true);
  expect(message.isConnected).toBe(false);
  expect(cards()).toHaveLength(6);
  expect(cards()[0].textContent).toContain('Default');
  expect(window.__templateDefaults).toEqual([]);
  expect(window.__newPages).toEqual([]);
});

test('a direct catalog visit without owner access gives the same handoff as settings', async () => {
  const app = await mountList('unmanaged', '/templates');
  const catalog = app.querySelector('.templates-page')!;
  expect(catalog.querySelector('[role="note"]')?.textContent).toContain(
    'machine hosting this space',
  );
  expect(catalog.querySelector('button, input, [role="alert"], [role="status"]')).toBeNull();
  expect(window.__templateDefaults).toEqual([]);
});

test('the settings route restores Templates and uses one history entry for tab changes', async () => {
  const app = await mountList('few', '/settings?tab=templates');
  const tab = (id: string) => app.querySelector<HTMLButtonElement>(`#colab-settings-tab-${id}`)!;
  expect(tab('templates').getAttribute('aria-selected')).toBe('true');
  expect(app.querySelector('input[aria-label="Default: starter"]')).toBeTruthy();
  const length = window.history.length;
  await act(async () => tab('general').click());
  expect(tab('general').getAttribute('aria-selected')).toBe('true');
  expect(window.location.hash).toBe('#/settings');
  await act(async () => tab('templates').click());
  expect(window.location.hash).toBe('#/settings?tab=templates');
  expect(window.history.length).toBe(length);
  expect(window.__templateDefaults).toEqual([]);
});

test('Preview keeps the selected built-in template without changing the default', async () => {
  setupDialog();
  const app = await mountList('few', '/settings');
  await act(async () =>
    app.querySelector<HTMLButtonElement>('#colab-settings-tab-templates')!.click(),
  );
  const preview = app.querySelector<HTMLButtonElement>('button[aria-label="Preview report"]')!;
  expect(preview).toBeTruthy();
  await act(async () => preview.click());
  const dialog = document.querySelector('dialog');
  expect(dialog).toBeTruthy();
  expect(dialog!.querySelector('[role="option"][aria-selected="true"]')?.textContent).toContain(
    'report',
  );
  expect(app.querySelector<HTMLInputElement>('input[aria-label="Default: starter"]')?.checked).toBe(
    true,
  );
  expect(window.__templateDefaults).toEqual([]);
});

test('a failed settings read can recover without presenting defaults as current', async () => {
  const { host, root } = generalHost();
  const read = vi.fn().mockRejectedValueOnce(new Error('unavailable')).mockResolvedValueOnce({
    open: true,
    pageExpiryDays: 1,
    agentPages: false,
  });
  await act(async () => root.render(createElement(GeneralSettings, { source: { read } })));
  const alert = host.querySelector('[role="alert"]')!;
  expect(alert.textContent).toContain('Could not read Work settings');
  expect(values(host)).toEqual([]);
  const retry = alert.querySelector('button')!;
  retry.focus();
  await act(async () => retry.click());
  expect(document.activeElement).toBe(host.querySelector('#colab-settings-values'));
  expect(host.textContent).toContain('Current settings');
  expect(values(host)).toEqual(['On', '1 day', 'Off']);
  expect(host.textContent).not.toContain('Reference defaults');
  expect(read).toHaveBeenCalledTimes(2);
});

test('another failed retry keeps the action reachable and a late read respects moved focus', async () => {
  const { host, root } = generalHost();
  const later = Promise.withResolvers<{ open: boolean; pageExpiryDays: null }>();
  const read = vi
    .fn()
    .mockRejectedValueOnce(new Error('offline'))
    .mockRejectedValueOnce(new Error('offline'))
    .mockReturnValueOnce(later.promise);
  await act(async () => root.render(createElement(GeneralSettings, { source: { read } })));
  const retry = () => host.querySelector<HTMLButtonElement>('[role="alert"] button')!;
  retry().focus();
  await act(async () => retry().click());
  expect(document.activeElement).toBe(retry());
  await act(async () => retry().click());
  const elsewhere = document.createElement('button');
  document.body.append(elsewhere);
  onTestFinished(() => elsewhere.remove());
  elsewhere.focus();
  await act(async () => later.resolve({ open: false, pageExpiryDays: null }));
  expect(values(host)).toEqual(['Off', 'Never']);
  expect(document.activeElement).toBe(elsewhere);
});

test('a retry returning a terminal handoff lands on Copy without claiming a value', async () => {
  const { host, root } = generalHost();
  const read = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({
    unavailable: 'View in terminal',
    command: 'tmt colab settings',
  });
  await act(async () => root.render(createElement(GeneralSettings, { source: { read } })));
  const retry = host.querySelector<HTMLButtonElement>('[role="alert"] button')!;
  retry.focus();
  await act(async () => retry.click());
  expect(document.activeElement).toBe(host.querySelector('.colab-settings-handoff button'));
  expect(values(host)).toEqual([]);
});

test('the page store uses reported dates and reasons without exposing file or page identifiers', async () => {
  const { host, root } = generalHost();
  const sinceMs = new Date(2026, 11, 20, 12).getTime();
  const render = async (state: 'on' | 'off' | 'closed' | 'stopped', atMs = sinceMs) => {
    const pageStore = {
      state,
      sinceMs,
      keyFile: 'private-path',
      problem: 'private-diagnostic',
      stopped: { atMs, differs: ['private-id'], waiting: ['private-id'] },
    };
    const read = async () => ({ open: true, pageExpiryDays: null, pageStore });
    await act(async () => root.render(createElement(GeneralSettings, { source: { read } })));
    expect(host.textContent).not.toContain('private-');
    return values(host).at(-1);
  };
  expect(await render('on')).toBe('On since Dec 20, 2026');
  expect(await render('stopped')).toBe('Stopped');
  expect(host.textContent).toContain('1 page did not match or could not be read');
  expect(host.textContent).toContain('Text on 1 page could not be written back yet.');
  expect(await render('stopped', sinceMs - 1)).toBe('On after restart');
  expect(await render('closed')).toBe('Closed');
  expect(host.textContent).toContain('could not open the page store');
  expect(await render('off')).toBe('Off');
  expect(host.textContent).not.toContain('1 page did not match or could not be read');
});

test('choosing a saved template preserves the row order and keyboard focus', async () => {
  const app = await mountList('few', '/settings');
  await act(async () =>
    app.querySelector<HTMLButtonElement>('#colab-settings-tab-templates')!.click(),
  );
  const help = app.querySelector('.template-settings-help')!;
  expect(help.textContent).toContain('after Blank page');
  expect(help.textContent).toContain('machine hosting Work');
  const choices = () =>
    Array.from(app.querySelectorAll<HTMLInputElement>('.template-settings-choice input'));
  const original = choices();
  const saved = original.at(-1)!;
  expect(saved.getAttribute('aria-label')).toBe('Default: weekly-review');
  saved.focus();
  await act(async () => saved.click());
  expect(saved.checked).toBe(true);
  expect(choices().map((node) => node.getAttribute('aria-label'))).toEqual(
    original.map((node) => node.getAttribute('aria-label')),
  );
  expect(document.activeElement).toBe(saved);
  expect(window.__templateDefaults).toEqual(['d0000002-1111-4111-8111-000000000001']);
});

test('a missing default can be cleared even though the fallback is already checked', async () => {
  const app = await mountList('few', '/settings');
  window.__missingDefault = 'old-template';
  await act(async () =>
    app.querySelector<HTMLButtonElement>('#colab-settings-tab-templates')!.click(),
  );
  const warning = app.querySelector('.template-settings-gone')!;
  expect(warning.textContent).toContain('old-template');
  const starter = app.querySelector<HTMLInputElement>('input[aria-label="Default: starter"]')!;
  expect(starter.checked).toBe(true);
  expect(window.__templateDefaults).toEqual([]);
  const restore = warning.querySelector('button')!;
  expect(restore).toBeTruthy();
  restore.focus();
  await act(async () => restore.click());
  expect(window.__templateDefaults).toEqual([null]);
  expect(app.querySelector('.template-settings-gone')).toBeNull();
  expect(document.activeElement).toBe(starter);
  expect(starter.checked).toBe(true);
});

test('switching tabs during a save preserves one pending choice and its result', async () => {
  const app = await mountList('few', '/settings');
  const select = (id: string) =>
    act(async () => app.querySelector<HTMLButtonElement>(`#colab-settings-tab-${id}`)!.click());
  const report = () => app.querySelector<HTMLInputElement>('input[aria-label="Default: report"]')!;
  await select('templates');
  let release!: () => void;
  window.__holdTemplateWrite = new Promise<void>((resolve) => {
    release = resolve;
  });
  try {
    await act(async () => report().click());
    await select('general');
    await select('templates');
    expect(report().getAttribute('aria-disabled')).toBe('true');
    const starter = app.querySelector<HTMLInputElement>('input[aria-label="Default: starter"]')!;
    await act(async () => report().click());
    expect(starter.checked).toBe(true);
    expect(report().checked).toBe(false);
    expect(window.__templateDefaults).toEqual(['report']);
  } finally {
    await act(async () => release());
  }
  expect(report().checked).toBe(true);
  expect(report().hasAttribute('aria-disabled')).toBe(false);
});

test('refresh after a lost default reply reads the saved choice without resubmitting', async () => {
  const app = await mountList('few', '/settings');
  await act(async () =>
    app.querySelector<HTMLButtonElement>('#colab-settings-tab-templates')!.click(),
  );
  const radio = (name: string) =>
    app.querySelector<HTMLInputElement>(`input[aria-label="Default: ${name}"]`)!;
  window.__loseTemplateReply = true;
  await act(async () => radio('report').click());
  const alert = app.querySelector('.template-settings [role="alert"]')!;
  expect(alert.textContent).toContain('Could not confirm');
  expect(radio('starter').checked).toBe(true);
  expect(app.querySelector('.template-toast-message')).toBeNull();
  const refresh = alert.querySelector('button')!;
  refresh.focus();
  await act(async () => refresh.click());
  expect(radio('report').checked).toBe(true);
  expect(document.activeElement).toBe(radio('report'));
  expect(radio('starter').checked).toBe(false);
  expect(app.querySelector('.template-settings [role="alert"]')).toBeNull();
  expect(window.__templateDefaults).toEqual(['report']);
});

test('a second save with a lost reply cannot revive the first confirmation on refresh', async () => {
  const app = await mountList('few', '/settings?tab=templates');
  const radio = (name: string) =>
    app.querySelector<HTMLInputElement>(`input[aria-label="Default: ${name}"]`)!;
  await act(async () => radio('report').click());
  expect(app.querySelector('.template-toast-message')?.textContent).toContain('report');
  window.__loseTemplateReply = true;
  await act(async () => radio('board').click());
  const refresh = app.querySelector<HTMLButtonElement>('.template-settings-error button')!;
  await act(async () => refresh.click());
  expect(radio('board').checked).toBe(true);
  expect(app.querySelector('.template-toast-message')).toBeNull();
  expect(window.__templateDefaults).toEqual(['report', 'board']);
});

test('a failed owner read retries from the keyboard without a default write', async () => {
  const app = await mountList('few', '/settings');
  let refuse!: () => void;
  window.__holdTemplateRead = new Promise<void>((_, reject) => {
    refuse = () => reject(new Error('Unavailable'));
  });
  await act(async () =>
    app.querySelector<HTMLButtonElement>('#colab-settings-tab-templates')!.click(),
  );
  const panel = app.querySelector('#colab-settings-templates')!;
  expect(panel.textContent).toContain('Reading templates');
  expect(panel.querySelector('input')).toBeNull();
  window.__holdTemplateRead = undefined;
  await act(async () => refuse());
  const retry = panel.querySelector<HTMLButtonElement>('[role="alert"] button')!;
  expect(retry.textContent).toContain('Retry');
  retry.focus();
  await act(async () => retry.click());
  expect(document.activeElement).toBe(panel.querySelector('input:checked'));
  expect(panel.querySelector('input:checked')?.getAttribute('aria-label')).toBe('Default: starter');
  expect(window.__templateDefaults).toEqual([]);
});

test('a late refresh does not pull focus away from another tab', async () => {
  const app = await mountList('few', '/settings?tab=templates');
  window.__loseTemplateReply = true;
  await act(async () =>
    app.querySelector<HTMLInputElement>('input[aria-label="Default: report"]')!.click(),
  );
  const refresh = app.querySelector<HTMLButtonElement>('.template-settings-error button')!;
  let release!: () => void;
  window.__holdTemplateRead = new Promise<void>((resolve) => {
    release = resolve;
  });
  const general = app.querySelector<HTMLButtonElement>('#colab-settings-tab-general')!;
  try {
    refresh.focus();
    await act(async () => refresh.click());
    general.focus();
    await act(async () => general.click());
  } finally {
    await act(async () => release());
  }
  expect(document.activeElement).toBe(general);
  expect(app.querySelector<HTMLInputElement>('input[aria-label="Default: report"]')!.checked).toBe(
    true,
  );
  expect(window.__templateDefaults).toEqual(['report']);
});

test('a browser without an owner never offers a default write or a futile retry', async () => {
  const app = await mountList('unmanaged', '/settings');
  await act(async () =>
    app.querySelector<HTMLButtonElement>('#colab-settings-tab-templates')!.click(),
  );
  const panel = app.querySelector('#colab-settings-templates')!;
  expect(panel.textContent).toContain('machine hosting this space');
  expect(panel.querySelector('button, input')).toBeNull();
});
