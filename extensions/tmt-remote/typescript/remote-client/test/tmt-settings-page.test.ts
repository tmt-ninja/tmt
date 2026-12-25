import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test';
import type { ShellAnswer, ShellMenu } from '@tmt/browser-ui/shell';
import { moduleLinks, tmtSettingsPage } from '../src/tmt-settings-page.js';
import type { RemoteShell } from '../src/remote-shell.js';
import {
  mockSettingsSource,
  type CoreSetting,
  type CoreSettingGroup,
  type TmtSettings,
} from '../src/settings-source.js';

// A minimal DOM: only what the page builds and reads, enough to click, key and read text.
class Node {
  children: Node[] = [];
  dataset: Record<string, string> = {};
  style: Record<string, string> = {};
  attributes = new Map<string, string>();
  listeners = new Map<string, ((event: unknown) => void)[]>();
  className = '';
  hidden = false;
  href = '';
  title = '';
  type = '';
  tabIndex = 0;
  focused = false;
  private own = '';
  constructor(readonly tag: string) {}
  get textContent(): string {
    return this.own + this.children.map((child) => child.textContent).join('');
  }
  set textContent(value: string) {
    this.own = value;
    this.children = [];
  }
  get firstElementChild(): Node | undefined {
    return this.children[0];
  }
  append(...nodes: (Node | string)[]) {
    this.children.push(
      ...nodes.map((node) => {
        if (typeof node !== 'string') return node;
        const text = new Node('#text');
        text.textContent = node;
        return text;
      }),
    );
  }
  prepend(...nodes: Node[]) {
    this.children.unshift(...nodes);
  }
  replaceChildren(...nodes: (Node | string)[]) {
    this.own = '';
    this.children = [];
    this.append(...nodes);
  }
  removeChild(node: Node) {
    const index = this.children.indexOf(node);
    if (index < 0) throw new Error('Not a child');
    this.children.splice(index, 1);
    return node;
  }
  setAttribute(name: string, value: string) {
    this.attributes.set(name, value);
  }
  getAttribute(name: string) {
    return this.attributes.get(name) ?? null;
  }
  removeAttribute(name: string) {
    this.attributes.delete(name);
  }
  addEventListener(type: string, listener: (event: unknown) => void) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener]);
  }
  focus() {
    this.focused = true;
  }
  fire(type: string, event: object = {}) {
    for (const listener of this.listeners.get(type) ?? []) listener(event);
  }
  all(match: (node: Node) => boolean): Node[] {
    return [this, ...this.children.flatMap((child) => child.all(match))].filter(match);
  }
}

const ids = new Map<string, Node>();
let root: Node;
let hash = '';
let hashchange: (() => void) | undefined;
let removed = 0;
let stored = new Map<string, string>();
let menus: ShellMenu[] = [];
let titles: string[][] = [];
let described: ((answer: ShellAnswer | undefined) => void) | undefined;

let themeChanged: (() => void) | undefined;
let route: AbortController;
const shell = () =>
  ({
    setTitle: (
      title: string,
      ancestors: readonly string[] = [],
      documentTitle?: string,
      _chips?: readonly string[],
      hiddenTitle?: string,
    ) => titles.push([...ancestors, title, documentTitle ?? title, hiddenTitle ?? title]),
    setMenu: (menu: ShellMenu) => void menus.push(menu),
    describe: () => {},
    described: (listener: (answer: ShellAnswer | undefined) => void) => {
      described = listener;
    },
    signal: route.signal,
  }) as unknown as RemoteShell;

beforeEach(() => {
  route = new AbortController();
  ids.clear();
  menus = [];
  titles = [];
  described = undefined;
  hash = '';
  removed = 0;
  stored = new Map();
  hashchange = undefined;
  root = new Node('html');
  themeChanged = undefined;
  vi.stubGlobal(
    'MutationObserver',
    class {
      constructor(private notify: () => void) {}
      observe(target: Node, options: MutationObserverInit) {
        expect(target).toBe(root);
        expect(options.attributeFilter).toEqual(['data-theme']);
        themeChanged = this.notify;
      }
      disconnect() {
        themeChanged = undefined;
      }
    },
  );
  for (const id of ['tmt-settings-section', 'tmt-settings-note', 'tmt-settings-page'])
    ids.set(id, new Node('div'));
  vi.stubGlobal('document', {
    createElement: (tag: string) => new Node(tag),
    createElementNS: (_space: string, tag: string) => new Node(tag),
    getElementById: (id: string) => ids.get(id) ?? null,
    querySelector: () => null,
    documentElement: root,
  });
  vi.stubGlobal('location', {
    pathname: '/settings',
    get hash() {
      return hash;
    },
  });
  vi.stubGlobal('window', {
    addEventListener: (_type: string, listener: () => void, options?: { signal?: AbortSignal }) => {
      hashchange = listener;
      options?.signal?.addEventListener('abort', () => (removed += 1));
    },
  });
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => void stored.set(key, value),
    removeItem: (key: string) => void stored.delete(key),
  });
});
afterEach(() => vi.unstubAllGlobals());

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));
const section = () => ids.get('tmt-settings-section')!;
const note = () => ids.get('tmt-settings-note')!;
const rowTitles = () =>
  section()
    .all((node) =>
      node.className
        .split(' ')
        .some((name) => ['tmt-ui-list-label', 'tmt-settings-identity-name'].includes(name)),
    )
    .map((node) => node.textContent);

const setting = (over: Partial<CoreSetting> = {}): CoreSetting => ({
  key: 'exchange.retentionDays',
  title: 'Keep messages',
  summary: 'Finished messages older than this are deleted.',
  applies: 'At the next cleanup.',
  kind: 'number',
  default: 90,
  defaultLabel: '90 days',
  value: 90,
  valueLabel: '90 days',
  changed: false,
  command: 'tmt config set exchange.retentionDays 90 --global',
  ...over,
});
const group = (id: string, settings: CoreSetting[], advanced = false): CoreSettingGroup => ({
  id,
  title: `Group ${id}`,
  advanced,
  settings,
});

const sample: TmtSettings = {
  sample: false,
  general: {
    rows: [group('messages', [setting()])],
  },
  identities: {
    rows: [
      { name: 'zed', lifetime: 'saved', online: false },
      { name: 'beta', lifetime: 'temporary', online: true, provider: 'codex' },
      { name: 'alpha', lifetime: 'saved', online: true, provider: 'claude' },
    ],
  },
  modules: {
    rows: [
      { name: 'colab', installed: true, version: '0.1.0', channel: 'alpha' },
      { name: 'office', installed: false },
    ],
  },
  drivers: { rows: [{ name: 'herdr', version: '0.2.0', state: 'binary changed' }] },
  hooks: { rows: [{ provider: 'claude', usage: false }] },
};

const colabAnswer: ShellAnswer = {
  version: 1,
  modules: [
    {
      extension: 'colab',
      rail: { label: 'Colab', icon: 'colab', path: '/colab/', order: 1 },
      menu: [],
      settings: [{ id: 'settings', label: 'Colab settings', path: '/colab/settings' }],
    },
  ],
};
const records = () => section().all((node) => node.className === 'tmt-settings-record');
const recordText = (record: Node) => record.all((node) => node.tag === 'strong')[0]!.textContent;

it('maps each described module to its rail label and first settings page', () => {
  expect(moduleLinks(colabAnswer).get('colab')).toEqual({
    label: 'Colab',
    href: '/colab/settings',
  });
  expect(moduleLinks(undefined).size).toBe(0);
});

it('lists modules as records and links an installed one to the page the shell describes', async () => {
  hash = '#modules';
  tmtSettingsPage(shell(), { read: async () => sample });
  await settle();
  expect(section().all((node) => node.tag === 'h1')).toEqual([]);
  expect(titles.at(-1)).toEqual(['', 'TMT settings', 'Modules']);
  expect(menus.at(-1)?.groups[0]?.items.find((item) => item.current)?.label).toBe('Modules');
  expect(records().map(recordText)).toEqual(['Colab', 'Office']);
  const [colab, office] = records();
  // Product copy for a module the product ships; another name has none.
  expect(colab!.textContent).toContain('Shared pages and agent collaboration.');
  expect(colab!.textContent).toContain('Installed');
  expect(colab!.textContent).toContain('alpha · 0.1.0');
  expect(office!.textContent).toContain('Not installed');
  expect(office!.textContent).not.toContain('Installed');
  const chip = (record: Node) => record.all((node) => node.className === 'tmt-ui-chip')[0]!;
  const mark = (record: Node) =>
    chip(record).all((node) => node.className === 'tmt-ui-state-mark')[0]!;
  expect([chip(colab!).dataset.tone, mark(colab!).dataset.shape]).toEqual(['working', 'dot']);
  expect([chip(office!).dataset.tone, mark(office!).dataset.shape]).toEqual(['muted', 'ring']);
  const css = readFileSync(new URL('../../../assets/tmt-settings.css', import.meta.url), 'utf8');
  // The neutral pill sets secondary ink. The installed dot overrides that inherited colour.
  expect(css).toMatch(
    /#tmt-settings-modules-title\)\s+\.tmt-settings-record-facts\s*>\s*\.tmt-ui-chip\[data-tone='working'\]\s*>\s*\.tmt-ui-state-mark\s*\{\s*color:\s*var\(--tmt-ui-color-working\);/,
  );
  // Until the shell describes the module there is no action, and never a guessed link.
  const recordLinks = () => records().flatMap((record) => record.all((node) => node.tag === 'a'));
  expect(recordLinks()).toEqual([]);
  described!(colabAnswer);
  const links = recordLinks();
  expect(links.map((link) => [link.textContent, link.href])).toEqual([
    ['Settings', '/colab/settings'],
  ]);
  // An uninstalled module has no action even when the shell describes it.
  expect(records()[1]!.all((node) => node.tag === 'a')).toEqual([]);
});

it('shows a version that names its channel once', async () => {
  hash = '#modules';
  const read: TmtSettings = {
    ...sample,
    modules: {
      rows: [{ name: 'ops', installed: true, version: '0.1.0-alpha.158', channel: 'alpha' }],
    },
  };
  tmtSettingsPage(shell(), { read: async () => read });
  await settle();
  expect(records()[0]!.textContent).toContain('0.1.0-alpha.158');
  expect(records()[0]!.textContent).not.toContain('alpha · ');
});

it('shows only the notice and the command when the browser has no module read', async () => {
  hash = '#modules';
  const none: TmtSettings = {
    ...sample,
    modules: { rows: [], unavailable: 'TMT settings is not in the browser yet.' },
  };
  tmtSettingsPage(shell(), { read: async () => none });
  await settle();
  expect(records()).toEqual([]);
  expect(section().textContent).toContain('Module inventory is not available to this browser yet.');
  const copy = section().all(
    (node) => node.attributes.get('aria-label') === 'Copy tmt extension ls',
  );
  expect(copy).toHaveLength(1);
  // No value is shown that the source did not read.
  expect(section().textContent).not.toContain('0.1.0');
});

it('keeps described settings separate from unavailable inventory, even on a late answer', async () => {
  hash = '#modules';
  tmtSettingsPage(shell());
  await settle();
  const shortcuts = () =>
    section().all((node) => node.tag === 'a' && node.href === '/colab/settings');
  expect(shortcuts()).toEqual([]);
  described!(colabAnswer);
  expect(shortcuts().map((node) => node.textContent)).toEqual(['Colab settings']);
  expect(records()).toEqual([]);
  expect(section().textContent).not.toMatch(/Installed|alpha|0\.1\.0/);
  described!(undefined);
  expect(shortcuts()).toEqual([]);
});

for (const inventory of ['unavailable', 'sample'])
  it(`keeps the ${inventory} module Copy control and its feedback through a late shell answer`, async () => {
    hash = '#modules';
    const writeText = vi.fn(async () => {});
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    tmtSettingsPage(shell(), inventory === 'sample' ? mockSettingsSource : undefined);
    await settle();
    const copy = () =>
      section().all((node) => node.attributes.get('aria-label') === 'Copy tmt extension ls')[0]!;
    const original = copy();
    original.focus();
    original.fire('click');
    described!(colabAnswer);
    await settle();
    expect(writeText).toHaveBeenCalledExactlyOnceWith('tmt extension ls');
    expect(copy()).toBe(original);
    expect(section().textContent).toContain('Copied.');
    expect(section().all((node) => node.href === '/colab/settings')).toHaveLength(1);
    described!(undefined);
    expect(copy()).toBe(original);
    expect(section().textContent).toContain('Copied.');
    expect(section().all((node) => node.href === '/colab/settings')).toHaveLength(0);
  });

it('labels sample module records as sample data, and a real read as read only', async () => {
  hash = '#modules';
  tmtSettingsPage(shell(), { read: async () => ({ ...sample, sample: true }) });
  await settle();
  expect(section().textContent).toContain('Sample installed modules');
  expect(section().textContent).toContain('These sample records are not this machine.');
  expect(note().hidden).toBe(true);
  tmtSettingsPage(shell(), { read: async () => sample });
  await settle();
  expect(section().textContent).toContain('Installed modules');
  expect(section().textContent).toContain('Read-only module records');
});

const commandCopies = () =>
  section()
    .all((node) => node.attributes.get('aria-label')?.startsWith('Copy ') ?? false)
    .map((node) => node.attributes.get('aria-label'));

it('lists drivers and hooks as records, naming a driver that no longer runs as approved', async () => {
  hash = '#drivers';
  const read: TmtSettings = {
    ...sample,
    drivers: {
      rows: [
        { name: 'herdr', version: '0.2.0', state: 'binary changed' },
        { name: 'custom', version: '1.0.0', state: 'ok' },
      ],
    },
    hooks: {
      rows: [
        { provider: 'claude', usage: false },
        { provider: 'codex', usage: true },
        { provider: 'other', usage: true },
      ],
    },
  };
  tmtSettingsPage(shell(), { read: async () => read });
  await settle();
  expect(section().all((node) => node.tag === 'h1')).toEqual([]);
  expect(titles.at(-1)).toEqual(['', 'TMT settings', 'Drivers & hooks']);
  expect(menus.at(-1)?.groups[0]?.items.find((item) => item.current)?.label).toBe(
    'Drivers & hooks',
  );
  expect(records().map(recordText)).toEqual(['Herdr', 'Custom', 'Claude', 'Codex', 'Other']);
  const [herdr, custom, claude, codex, other] = records();
  // The reason replaces Approved, beside the version, and the product's line is for its own driver.
  expect(herdr!.textContent).toContain('Host driver for agent windows.');
  expect(herdr!.textContent).toContain('binary changed');
  expect(herdr!.textContent).toContain('0.2.0');
  expect(herdr!.textContent).not.toContain('Approved');
  expect(custom!.textContent).toContain('Approved');
  expect(custom!.textContent).not.toContain('Host driver for agent windows.');
  expect(claude!.textContent).toContain('Usage collection records agent usage for Digest.');
  expect(claude!.textContent).toContain('Collection off');
  expect(claude!.textContent).toContain('Set up');
  expect(codex!.textContent).toContain('Collection on');
  expect(other!.textContent).not.toContain('Usage collection');
  expect(commandCopies()).toEqual(['Copy tmt driver ls', 'Copy tmt setup --status']);
});

it('shows only the notice, the commands and the roles when the browser has no driver read', async () => {
  hash = '#drivers';
  const none: TmtSettings = {
    ...sample,
    drivers: { rows: [], unavailable: 'TMT settings is not in the browser yet.' },
    hooks: { rows: [], unavailable: 'TMT settings is not in the browser yet.' },
  };
  tmtSettingsPage(shell(), { read: async () => none });
  await settle();
  expect(records()).toEqual([]);
  expect(section().textContent).toContain(
    'Driver and hook records are not available to this browser yet.',
  );
  expect(section().textContent).toContain('Different connections. Clear roles.');
  expect(commandCopies()).toEqual(['Copy tmt driver ls', 'Copy tmt setup --status']);
  // No value is shown that the source did not read.
  expect(section().textContent).not.toContain('Approved');
  expect(section().textContent).not.toContain('0.2.0');
  expect(note().hidden).toBe(true);
});

it('labels sample driver records as sample data, and a real read as read only', async () => {
  hash = '#drivers';
  tmtSettingsPage(shell(), { read: async () => ({ ...sample, sample: true }) });
  await settle();
  expect(section().textContent).toContain('These sample records are not this machine.');
  expect(note().hidden).toBe(true);
  tmtSettingsPage(shell(), { read: async () => sample });
  await settle();
  expect(section().textContent).toContain('Read-only driver and hook records');
});

it('keeps the active theme in sync with the shell without replacing the focused choice', async () => {
  tmtSettingsPage(shell());
  await settle();
  const choices = () => section().all((node) => node.attributes.get('role') === 'tab');
  const dark = choices()[2]!;
  dark.focus();
  stored.set('tmt-ui-theme', 'dark');
  root.setAttribute('data-theme', 'dark');
  themeChanged?.();
  expect(choices()[2]).toBe(dark);
  expect(dark.focused).toBe(true);
  expect(dark.attributes.get('aria-selected')).toBe('true');
  expect(dark.tabIndex).toBe(0);
  expect(choices()[0]!.tabIndex).toBe(-1);
  hash = '#modules';
  hashchange!();
  root.removeAttribute('data-theme');
  stored.delete('tmt-ui-theme');
  themeChanged?.();
  hash = '#general';
  hashchange!();
  expect(choices()[2]).toBe(dark);
  expect(choices()[0]!.attributes.get('aria-selected')).toBe('true');
  expect(themeChanged).toBeDefined();
  route.abort();
  expect(themeChanged).toBeUndefined();
});

it('leaves browser shortcuts and composing keys alone on the theme choices', async () => {
  tmtSettingsPage(shell());
  await settle();
  const tabs = section().all((node) => node.attributes.get('role') === 'tab');
  tabs[1]!.fire('click');
  const preventDefault = vi.fn();
  for (const event of [
    { key: 'ArrowLeft', altKey: true },
    { key: 'ArrowRight', metaKey: true },
    { key: 'Home', ctrlKey: true },
    { key: 'End', shiftKey: true },
    { key: 'ArrowRight', isComposing: true },
  ]) {
    tabs[1]!.fire('keydown', { ...event, preventDefault });
    expect(stored.get('tmt-ui-theme')).toBe('light');
    expect(root.attributes.get('data-theme')).toBe('light');
    expect(tabs[1]!.attributes.get('aria-selected')).toBe('true');
  }
  expect(preventDefault).not.toHaveBeenCalled();
});

it('explains an applied theme that the browser could not remember', async () => {
  tmtSettingsPage(shell());
  await settle();
  const tabs = section().all((node) => node.attributes.get('role') === 'tab');
  vi.spyOn(localStorage, 'setItem').mockImplementationOnce(() => {
    throw new Error('blocked');
  });
  tabs[2]!.fire('click');
  expect(root.attributes.get('data-theme')).toBe('dark');
  expect(stored.has('tmt-ui-theme')).toBe(false);
  expect(section().textContent).toContain('could not save');
  expect(section().textContent).not.toContain('Saved in this browser');
  tabs[1]!.fire('click');
  expect(stored.get('tmt-ui-theme')).toBe('light');
  expect(section().textContent).not.toContain('could not save');
});

it('renders General with the theme choice, stores a pick and applies it to the root', async () => {
  tmtSettingsPage(shell(), { read: async () => sample });
  await settle();
  expect(section().all((node) => node.tag === 'h1')).toEqual([]);
  expect(titles.at(-1)).toEqual(['', 'TMT settings', 'General']);
  expect(menus.at(-1)?.groups[0]?.items.find((item) => item.current)?.label).toBe('General');
  const tabs = section().all((node) => node.attributes.get('role') === 'tab');
  expect(tabs.map((tab) => tab.textContent)).toEqual(['System', 'Light', 'Dark']);
  // `data-theme` scopes the design tokens, so a tab must not carry one.
  expect(tabs.every((tab) => !('theme' in tab.dataset))).toBe(true);
  expect(tabs.map((tab) => tab.attributes.get('aria-selected'))).toEqual([
    'true',
    'false',
    'false',
  ]);
  tabs[2]!.fire('click');
  expect(stored.get('tmt-ui-theme')).toBe('dark');
  expect(root.attributes.get('data-theme')).toBe('dark');
  expect(tabs.map((tab) => tab.attributes.get('aria-selected'))).toEqual([
    'false',
    'false',
    'true',
  ]);
  // Arrow keys move the choice and its focus.
  const prevent = vi.fn();
  tabs[2]!.fire('keydown', { key: 'ArrowRight', preventDefault: prevent });
  expect(prevent).toHaveBeenCalled();
  expect(root.attributes.has('data-theme')).toBe(false);
  expect(stored.has('tmt-ui-theme')).toBe(false);
  expect(tabs[0]!.focused).toBe(true);
  tabs[0]!.fire('keydown', { key: 'End', preventDefault: prevent });
  expect(stored.get('tmt-ui-theme')).toBe('dark');
  tabs[2]!.fire('keydown', { key: 'Home', preventDefault: prevent });
  expect(stored.has('tmt-ui-theme')).toBe(false);
  expect(section().textContent).toContain('Keep messages');
  expect(note().hidden).toBe(true);
});

it('offers the four sections as the module menu and follows the hash', async () => {
  tmtSettingsPage(shell(), { read: async () => sample });
  await settle();
  expect(menus.at(-1)!.groups[0]!.items.map((item) => [item.label, item.current])).toEqual([
    ['General', true],
    ['Identities', false],
    ['Modules', false],
    ['Drivers & hooks', false],
  ]);
  const navigation = () => section().all((node) => node.tag === 'nav')[0]!;
  const links = () =>
    navigation()
      .all((node) => node.tag === 'a')
      .map((node) => [node.textContent, node.href, node.attributes.get('aria-current')]);
  expect(navigation().attributes.get('aria-label')).toBe('TMT settings');
  expect(links()).toEqual([
    ['General', '/settings#general', 'page'],
    ['Identities', '/settings#identities', undefined],
    ['Modules', '/settings#modules', undefined],
    ['Drivers & hooks', '/settings#drivers', undefined],
  ]);
  hash = '#identities';
  hashchange!();
  expect(links().filter(([, , current]) => current)).toEqual([
    ['Identities', '/settings#identities', 'page'],
  ]);
  expect(section().all((node) => node.tag === 'h1')).toEqual([]);
  expect(titles.at(-1)).toEqual(['', 'TMT settings', 'Identities']);
  expect(menus.at(-1)?.groups[0]?.items.find((item) => item.current)?.label).toBe('Identities');
  expect(rowTitles()).toEqual(['alpha', 'beta', 'zed']);
  // The composed shell answers later: the module rows then link.
  hash = '#modules';
  described!({
    version: 1,
    modules: [
      {
        extension: 'colab',
        rail: { label: 'Colab', icon: 'colab', path: '/colab/', order: 1 },
        menu: [],
        settings: [{ id: 's', label: 'Settings', path: '/colab/settings' }],
      },
    ],
  });
  expect(links().filter(([, , current]) => current)).toEqual([
    ['Modules', '/settings#modules', 'page'],
  ]);
  const moduleLinks = records().flatMap((record) => record.all((node) => node.tag === 'a'));
  expect(moduleLinks.map((link) => [link.textContent, link.href])).toEqual([
    ['Settings', '/colab/settings'],
  ]);
});

it('says why a section is empty, and marks sample data', async () => {
  const empty: TmtSettings = {
    ...sample,
    identities: { rows: [], unavailable: 'Identities could not be read.' },
  };
  tmtSettingsPage(shell(), { read: async () => empty });
  await settle();
  hash = '#identities';
  hashchange!();
  expect(section().textContent).toContain('Identities could not be read.');
  const mock = await mockSettingsSource.read(route.signal);
  expect(mock.sample).toBe(true);
  tmtSettingsPage(shell(), mockSettingsSource);
  await settle();
  expect(note().hidden).toBe(true);
  expect(section().textContent).toContain('Sample identities');
  expect(section().textContent).toContain('These sample records are not this machine.');
});

it('keeps the same section links while data arrives and keyboard users change sections', async () => {
  let release!: (settings: TmtSettings) => void;
  tmtSettingsPage(shell(), { read: () => new Promise((resolve) => (release = resolve)) });
  const tab = () => section().all((node) => node.href === '/settings#modules')[0]!;
  const original = tab();
  expect(original).toBeTruthy();
  original.focus();
  release(sample);
  await settle();
  expect(tab()).toBe(original);
  hash = '#modules';
  hashchange!();
  expect(tab()).toBe(original);
  expect(original.attributes.get('aria-current')).toBe('page');
  described!(colabAnswer);
  expect(tab()).toBe(original);
  expect(records().map(recordText)).toEqual(['Colab', 'Office']);
});

it('reports a failed read and stops painting once cleaned up', async () => {
  let release!: (settings: TmtSettings) => void;
  tmtSettingsPage(shell(), { read: () => new Promise((resolve) => (release = resolve)) });
  const waiting = [...section().children];
  // The section strip sits in the page's head row, the shell's pill row (#7305).
  expect(waiting.map((child) => child.className)).toEqual([
    'tmt-settings-head',
    'tmt-page-loading',
  ]);
  expect(waiting[0]!.children.map((child) => child.className)).toEqual([
    'tmt-ui-tab-list tmt-settings-sections',
  ]);
  expect(section().all((node) => node.tag === 'h1')).toEqual([]);
  expect(titles.at(-1)).toEqual(['', 'TMT settings', 'General']);
  expect(menus.at(-1)?.groups[0]?.items.find((item) => item.current)?.label).toBe('General');
  // Leaving the route ends the page on its signal.
  route.abort();
  expect(removed).toBe(1);
  release(sample);
  await settle();
  // The title stays with the shell and the late read cannot replace the waiting node.
  expect(section().children).toHaveLength(waiting.length);
  for (const [index, node] of waiting.entries()) expect(section().children[index]).toBe(node);
  route = new AbortController();
  tmtSettingsPage(shell(), { read: () => Promise.reject(new Error('no read')) });
  await settle();
  expect(section().textContent).toContain('Settings could not be read.');
  expect(section().all((node) => node.className === 'tmt-page-loading')).toEqual([]);
  expect(rowTitles()).toEqual([]);
  const choices = section().all((node) => node.attributes.get('role') === 'tab');
  choices[2]!.fire('click');
  described!(colabAnswer);
  expect(stored.get('tmt-ui-theme')).toBe('dark');
  expect(section().all((node) => node.attributes.get('role') === 'tab')[2]).toBe(choices[2]);
  // A failed read leaves local choices and navigation intact.
  expect(section().all((node) => node.tag === 'h1')).toEqual([]);
  expect(titles.at(-1)).toEqual(['', 'TMT settings', 'General']);
  expect(menus.at(-1)?.groups[0]?.items.find((item) => item.current)?.label).toBe('General');
});

it('leaves a page without its markup alone', () => {
  ids.clear();
  tmtSettingsPage(shell(), { read: async () => sample });
  expect(menus).toEqual([]);
});

it('General lists the catalog in its order and words, with the detail of each setting', async () => {
  const groups = [
    group('names', [
      setting({ key: 'ui.paneBadge', title: 'Agent names', kind: 'switch', valueLabel: 'On' }),
    ]),
    group('messages', [setting({ value: 30, valueLabel: '30 days', changed: true })]),
    group(
      'advanced',
      [
        setting({
          key: 'timeout',
          title: 'Wait for a reply',
          command: undefined,
          filePath: 'defaults.timeout',
          reason: 'It can only be changed in the settings file.',
        }),
      ],
      true,
    ),
  ];
  tmtSettingsPage(shell(), { read: async () => ({ ...sample, general: { rows: groups } }) });
  await settle();
  const text = section().textContent;
  const places = ['Appearance', 'Group names', 'Group messages', 'Group advanced'].map((title) =>
    text.indexOf(title),
  );
  expect(places.every((place, index) => place > (places[index - 1] ?? -1))).toBe(true);
  expect(text).toContain('30 daysDefault: 90 days');
  expect(text).toContain('Default: 90 days · Takes effect: at the next cleanup.');
  expect(text).toContain('It can only be changed in the settings file.');
  expect(text).toContain('Change defaults.timeout in the file that tmt config show names.');
  expect(
    section().all(
      (node) => node.href === '/settings#modules' && node.textContent === 'Browse modules →',
    ),
  ).toHaveLength(1);
});

for (const [name, access, text, switches] of [
  [
    'the chosen browser',
    { writable: ['ui.paneBadge'], readOnlyReason: null },
    'A change is saved at once.',
    1,
  ],
  [
    'another browser',
    { writable: [], readOnlyReason: 'local_cli_required' },
    'Only the browser that you chose as owner browser can change these.',
    0,
  ],
] as const)
  it(`General opens for ${name} without a signed call`, async () => {
    const badge = setting({
      key: 'ui.paneBadge',
      title: 'Agent names on panes',
      kind: 'switch',
      choices: [
        { value: 'on', label: 'On' },
        { value: 'off', label: 'Off' },
      ],
      default: 'on',
      value: 'on',
      valueLabel: 'On',
    });
    const session = vi.fn(() => Promise.reject(new Error('no Session is needed')));
    tmtSettingsPage({ ...shell(), session } as RemoteShell, {
      read: async () => ({ ...sample, general: { rows: [group('panes', [badge])], access } }),
    });
    await settle();
    expect(section().textContent).toContain(text);
    expect(section().all((node) => node.getAttribute('role') === 'switch')).toHaveLength(switches);
    expect(session).not.toHaveBeenCalled();
  });

for (const [reason, copies] of [
  ['Run `tmt upgrade` in a terminal.', ['Copy tmt upgrade']],
  ['Your machine did not answer. Reload the page to try again.', []],
] as const)
  it(`General without the catalog offers the command that its reason names: ${copies.length}`, async () => {
    tmtSettingsPage(shell(), {
      read: async () => ({ ...sample, general: { rows: [], unavailable: reason } }),
    });
    await settle();
    expect(section().textContent).toContain('Appearance');
    expect(section().textContent).toContain(reason.replaceAll('`', ''));
    expect(
      section()
        .all((node) => (node.getAttribute('aria-label') ?? '').startsWith('Copy '))
        .map((node) => node.getAttribute('aria-label')),
    ).toEqual(copies);
  });

for (const denied of [false, true])
  it(`General command Copy reports ${denied ? 'denial' : 'success'} without executing it`, async () => {
    const writeText = vi.fn(() =>
      denied ? Promise.reject(new Error('denied')) : Promise.resolve(),
    );
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    tmtSettingsPage(shell(), { read: async () => sample });
    await settle();
    const copy = section().all(
      (node) =>
        node.attributes.get('aria-label') ===
        'Copy tmt config set exchange.retentionDays 90 --global',
    )[0]!;
    copy.fire('click');
    await settle();
    expect(writeText).toHaveBeenCalledExactlyOnceWith(
      'tmt config set exchange.retentionDays 90 --global',
    );
    expect(section().textContent).toContain(
      denied ? 'Copy failed. Select the command and copy it manually.' : 'Copied.',
    );
  });

it('renders Identities with the approved inventory and local selected detail', async () => {
  hash = '#identities';
  const read = vi.fn(async () => sample);
  tmtSettingsPage(shell(), { read });
  await settle();
  expect(titles.at(-1)).toEqual(['', 'TMT settings', 'Identities']);
  expect(menus.at(-1)?.groups[0]?.items.find((item) => item.current)?.label).toBe('Identities');
  expect(section().textContent).toContain('Lifetime');
  expect(section().textContent).toContain('Presence');
  const names = section().all((node) =>
    node.className.split(' ').includes('tmt-settings-identity-name'),
  );
  expect(names.map((node) => node.textContent)).toEqual(['alpha', 'beta', 'zed']);
  expect(names[0]!.attributes.get('aria-current')).toBe('true');
  names[1]!.fire('click');
  expect(names[1]!.attributes.get('aria-current')).toBe('true');
  expect(names[0]!.attributes.get('aria-current')).toBe('false');
  expect(read).toHaveBeenCalledTimes(1);
});

it('keeps Identities unavailable and empty states distinct without invented records', async () => {
  hash = '#identities';
  tmtSettingsPage(shell());
  await settle();
  expect(section().textContent).toContain('Web data connection pending');
  expect(section().textContent).toContain('Identity inventory unavailable');
  expect(section().all((node) => node.tag === 'tbody')).toHaveLength(0);
  expect(
    section()
      .all((node) => node.tag === 'code')
      .map((node) => node.textContent),
  ).toEqual(['tmt ls']);
  expect(note().hidden).toBe(true);
  route.abort();
  route = new AbortController();
  tmtSettingsPage(shell(), { read: async () => ({ ...sample, identities: { rows: [] } }) });
  await settle();
  expect(section().textContent).toContain('No identities yet.');
  expect(section().textContent).not.toContain('Web data connection pending');
});

it('uses product provider labels, a truthful missing value and one source read for local selection', async () => {
  hash = '#identities';
  const read = vi.fn(async () => sample);
  tmtSettingsPage(shell(), { read });
  await settle();
  expect(section().textContent).toContain('Codex');
  expect(section().textContent).toContain('Claude');
  expect(section().textContent).toContain('Not reported');
  expect(section().textContent).not.toContain('codex');
  expect(section().textContent).not.toContain('claude');
  const names = section().all((node) =>
    node.className.split(' ').includes('tmt-settings-identity-name'),
  );
  names[1]!.fire('click');
  const selected = section().all((node) => node.tag === 'tr' && 'selected' in node.dataset);
  expect(selected).toHaveLength(1);
  expect(selected[0]!.textContent).toContain('beta');
  const detail = section().all((node) => node.tag === 'aside')[0]!;
  expect(detail.textContent).toContain('Temporary');
  expect(detail.textContent).toContain('Codex');
  expect(detail.textContent).toContain('Active');
  names[2]!.fire('click');
  expect(detail.textContent).toContain('Saved');
  expect(detail.textContent).toContain('Offline');
  expect(detail.textContent).toContain('Not reported');
  expect(read).toHaveBeenCalledTimes(1);
});

it('renders remaining sample command references as code when changing sections', async () => {
  tmtSettingsPage(shell(), mockSettingsSource);
  await settle();
  expect(note().hidden).toBe(false);
  expect(note().textContent).not.toContain('`');
  expect(
    note()
      .all((node) => node.tag === 'code')
      .map((node) => node.textContent),
  ).toEqual(['tmt config ls', 'tmt ls', 'tmt extension ls', 'tmt driver ls']);
  hash = '#identities';
  hashchange!();
  expect(note().hidden).toBe(true);
  expect(note().textContent).toBe('');
});

it('keeps a supplied warning beside retained identity rows', async () => {
  hash = '#identities';
  tmtSettingsPage(shell(), {
    read: async () => ({
      ...sample,
      identities: { ...sample.identities, unavailable: 'Some identity records were refused.' },
    }),
  });
  await settle();
  expect(section().textContent).toContain('Some identity records were refused.');
  expect(rowTitles()).toEqual(['alpha', 'beta', 'zed']);
});
