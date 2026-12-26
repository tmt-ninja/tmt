// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vite-plus/test';
import {
  checkShellMenu,
  describedMenu,
  entryCounts,
  MAX_MENU_DEPTH,
  MAX_MENU_ROWS,
  mountShell,
  moduleMount,
  pagePath,
  rememberedShellAnswer,
  shellAddress,
  shellCount,
  shellRail,
  visibleCurrent,
  type ShellAnswer,
  type ShellMenu,
  type ShellMenuItem,
  type ShellModule,
} from '../src/shell.js';
import { moduleIcon } from '../src/shell-icons.js';
import { appHref, rememberedMenu } from '../src/shell-host.js';

const origin = 'http://127.0.0.1:50711';
const colab: ShellModule = {
  extension: 'colab',
  rail: { label: 'Work', icon: 'file-text', path: `${origin}/r/abc/x/colab/`, order: 100 },
  menu: [
    {
      id: 'pages',
      label: 'Pages',
      path: `${origin}/r/abc/x/colab/`,
      count: { value: 120, kind: 'plain' },
    },
  ],
  settings: [],
  needsYou: 2,
};
const remote: ShellModule = {
  extension: 'remote',
  rail: { label: 'Remote', icon: 'monitor-smartphone', path: `${origin}/remote/`, order: 200 },
  menu: [{ id: 'remote', label: 'Remote', path: `${origin}/remote/` }],
  settings: [{ id: 'settings', label: 'Remote settings', path: `${origin}/remote/settings` }],
  needsYou: 1,
};
const answer: ShellAnswer = { version: 1, modules: [colab, remote] };

it('orders Home, Colab, Design, Remote, Digest, then TMT settings at the bottom', () => {
  const rail = shellRail(answer, { origin, href: `${origin}/` });
  expect(rail.main.map((item) => [item.id, item.href, item.current])).toEqual([
    ['home', `${origin}/`, true],
    ['colab', `${origin}/r/abc/x/colab/`, false],
    ['design', `${origin}/page/design/`, false],
    ['remote', `${origin}/remote/`, false],
    ['digest', `${origin}/digest/`, false],
  ]);
  expect(
    shellRail(answer, { origin, href: `${origin}/digest/` })
      .main.filter((item) => item.current)
      .map((item) => item.id),
  ).toEqual(['digest']);
  expect(rail.main[0]!.count).toEqual({ text: '3', needsYou: true });
  // Design is a peer rail module (#5866); the product rail has no Search.
  expect(rail.main.find((item) => item.id === 'design')?.icon).toBe('palette');
  expect([...rail.main, ...rail.bottom].map((item) => item.id)).not.toContain('search');
  expect(rail.bottom.map((item) => [item.id, item.label, item.href])).toEqual([
    ['settings', 'TMT settings', `${origin}/settings/`],
  ]);
});

it('replaces Home with the described Work row only when the module claims Home', () => {
  const work = { ...colab, rail: { ...colab.rail, label: 'Work' }, homePage: colab.rail.path };
  const described: ShellAnswer = { version: 1, modules: [work, remote] };
  const atWork = shellRail(described, { origin, href: work.homePage });
  expect(atWork.homeOwner).toBe('colab');
  expect(atWork.main.map((item) => item.label)).toEqual(['Work', 'Design', 'Remote', 'Digest']);
  expect(atWork.main.filter((item) => item.current).map((item) => item.href)).toEqual([
    work.homePage,
  ]);
  for (const without of [undefined, { version: 1 as const, modules: [remote] }]) {
    const atHome = shellRail(without, { origin, href: `${origin}/` });
    expect(atHome.homeOwner).toBeUndefined();
    expect(atHome.main.map((item) => item.label)).toEqual([
      'Home',
      'Work',
      'Design',
      'Remote',
      'Digest',
    ]);
    expect(atHome.main.find((item) => item.id === 'colab')?.disabled).toBe(true);
  }
});

it('marks the longest matching module, or the host-named one, and settings on /settings', () => {
  const at = (path: string, host?: ShellModule) =>
    shellRail(answer, { origin, href: `${origin}${path}` }, host)
      .main.concat(shellRail(answer, { origin, href: `${origin}${path}` }, host).bottom)
      .filter((item) => item.current)
      .map((item) => item.id);
  expect(at('/remote/settings')).toEqual(['remote']);
  expect(at('/r/abc/x/colab/pages/p1')).toEqual(['colab']);
  expect(at('/page/', colab)).toEqual(['colab']);
  expect(at('/page/design/', colab)).toEqual(['design']);
  expect(at('/settings/')).toEqual(['settings']);
});

it('shows the same rail items on every route, with or without an answer, whatever the host', () => {
  const routes = ['/', '/page/', '/remote/', '/remote/settings', '/digest/', '/settings/'];
  const hosts = [undefined, colab, remote];
  const shape = (rail: ReturnType<typeof shellRail>) =>
    [...rail.main, ...rail.bottom].map((item) => [item.id, item.label, item.icon]);
  const expected = [
    ['home', 'Home', 'house'],
    ['colab', 'Work', 'file-text'],
    ['design', 'Design', 'palette'],
    ['remote', 'Remote', 'monitor-smartphone'],
    ['digest', 'Digest', 'chart-column'],
    ['settings', 'TMT settings', 'settings'],
  ];
  for (const known of [answer, undefined])
    for (const route of routes)
      for (const host of hosts)
        expect(shape(shellRail(known, { origin, href: `${origin}${route}` }, host))).toEqual(
          expected,
        );
});

it('dims Colab with the reason until the answer describes Colab', () => {
  const unpaired = shellRail(undefined, { origin, href: `${origin}/` }).main;
  expect(unpaired.filter((item) => item.disabled).map((item) => [item.id, item.note])).toEqual([
    ['colab', 'Pair this browser with Remote to open it'],
    ['design', 'Pair this browser with Remote to open it'],
  ]);
  expect(unpaired[0]!.count).toBeUndefined();
  const hosted = shellRail(undefined, { origin, href: `${origin}/page/` }, colab).main;
  expect(hosted.filter((item) => item.disabled)).toEqual([]);
  expect(hosted.find((item) => item.current)?.id).toBe('colab');
  const without = shellRail({ version: 1, modules: [remote] }, { origin, href: `${origin}/` });
  expect(without.main.find((item) => item.id === 'colab')?.note).toBe(
    'Not installed on this machine',
  );
  const unknown = { version: 1 as const, modules: [{ ...colab, needsYou: undefined }, remote] };
  expect(shellRail(unknown, { origin, href: `${origin}/` }).main[0]!.count).toBeUndefined();
});

it("keeps an extension's extra module beside its primary, by the longest path (#5819)", () => {
  const design: ShellModule = {
    extension: 'colab',
    module: 'design',
    rail: { label: 'Design', icon: 'palette', path: `${origin}/r/abc/design/`, order: 101 },
    menu: [],
    settings: [],
    needsYou: 5,
  };
  const extra: ShellModule = {
    extension: 'remote',
    module: 'lab',
    rail: { label: 'Lab', icon: 'box', path: `${origin}/remote/lab/`, order: 300 },
    menu: [],
    settings: [],
  };
  const both: ShellAnswer = { version: 1, modules: [colab, design, remote, extra] };
  const rail = shellRail(both, { origin, href: `${origin}/` });
  expect(rail.main.map((item) => [item.id, item.href])).toEqual([
    ['home', `${origin}/`],
    ['colab', `${origin}/r/abc/x/colab/`],
    ['design', `${origin}/r/abc/design/`],
    ['remote', `${origin}/remote/`],
    ['digest', `${origin}/digest/`],
    ['remote:lab', `${origin}/remote/lab/`],
  ]);
  // Attention comes from the primaries only: Colab 2 + Remote 1.
  expect(rail.main[0]!.count).toEqual({ text: '3', needsYou: true });
  expect(rail.main.find((item) => item.id === 'design')!.count).toBeUndefined();
  const current = (path: string, host?: ShellModule) =>
    shellRail(both, { origin, href: `${origin}${path}` }, host)
      .main.filter((item) => item.current)
      .map((item) => item.id);
  expect(current('/r/abc/design/ds/gui', colab)).toEqual(['design']);
  expect(current('/r/abc/x/colab/pages/p1', colab)).toEqual(['colab']);
  expect(current('/remote/lab/x', remote)).toEqual(['remote:lab']);
  expect(current('/remote/lab/x', colab)).toEqual(['colab']);
});

it('keeps a busy Colab available without fabricating menu or rail counts', () => {
  const busy: ShellModule = {
    extension: colab.extension,
    rail: colab.rail,
    menu: [{ id: 'pages', label: 'Pages', path: colab.rail.path }],
    settings: [],
  };
  const place = { origin, href: colab.rail.path };
  const rail = shellRail({ version: 1, modules: [busy, remote] }, place);
  const item = rail.main.find((item) => item.id === 'colab')!;
  expect(item.disabled).toBeUndefined();
  expect(item.current).toBe(true);
  expect(item.count).toBeUndefined();
  expect(rail.main.find((item) => item.id === 'home')!.count).toBeUndefined();
  const pages = describedMenu(busy, place).groups[0]!.items[0]!;
  expect(pages.label).toBe('Pages');
  expect(pages.href).toBe(colab.rail.path);
  expect(pages.count).toBeUndefined();
  expect(pages.total).toBeUndefined();
});

it('caps counts at 99+ and falls back to the box icon', () => {
  expect(shellCount(100)).toEqual({ text: '99+', needsYou: true });
  expect(shellCount(5, 'plain')).toEqual({ text: '5', needsYou: false });
  expect(moduleIcon('network')).toBe('box');
  expect(moduleIcon('users')).toBe('users');
  expect(moduleIcon('pencil')).toBe('box');
  expect(moduleIcon('plus')).toBe('box');
  expect(moduleIcon('grip-vertical')).toBe('box');
  expect(moduleIcon('trash-2')).toBe('box');
});

it('hides a plain total at zero and a needs-you count at zero, and keeps both above it', () => {
  expect(entryCounts({ total: 0, count: shellCount(0) })).toEqual([]);
  expect(entryCounts({ total: 6 })).toEqual([{ text: '6', needsYou: false }]);
  expect(entryCounts({ total: 6, count: shellCount(1) })).toEqual([
    { text: '6', needsYou: false },
    { text: '1', needsYou: true },
  ]);
  const empty: ShellModule = {
    ...colab,
    menu: [
      { id: 'a', label: 'All', path: colab.rail.path, count: { value: 0, kind: 'needs-you' } },
      { id: 'b', label: 'Mine', path: colab.rail.path, count: { value: 2, kind: 'needs-you' } },
    ],
  };
  const items = describedMenu(empty, { origin, href: colab.rail.path }).groups.flatMap(
    (group) => group.items,
  );
  expect(items.map((item) => item.count?.text)).toEqual([undefined, '2']);
});

it('turns a described module into its menu with settings last and the current entry marked', () => {
  const menu = describedMenu(remote, { origin, href: `${origin}/remote/settings` });
  expect(menu.title).toBe('Remote');
  expect(menu.groups.map((group) => group.items.map((item) => [item.label, item.current]))).toEqual(
    [[['Remote', false]], [['Remote settings', true]]],
  );
  expect(describedMenu(colab, { origin, href: `${origin}/` }).groups[0]!.items[0]!.count).toEqual({
    text: '99+',
    needsYou: false,
  });
});

afterEach(() => vi.unstubAllGlobals());

it('reads one module mount shape for the mount and for pages under it', async () => {
  const prefix = '/r/abcdefghijklmnop';
  expect(moduleMount(`${prefix}/x/colab/`)).toBe('colab');
  for (const path of [`${prefix}/x/colab/p/a`, `${prefix}/x/colab`, '/r/abc/x/colab/', '/page/'])
    expect(moduleMount(path), path).toBeUndefined();
  // A page under a mount reads the shell at that mount's prefix, without asking the door.
  const fetch = vi.fn();
  vi.stubGlobal('fetch', fetch);
  vi.stubGlobal('location', { origin, pathname: `${prefix}/x/colab/p/abcd` });
  await expect(shellAddress()).resolves.toBe(`${origin}${prefix}`);
  // A path that only looks like a mount (a short prefix) asks the door instead.
  vi.stubGlobal('location', { origin, pathname: '/r/abc/x/colab/' });
  fetch.mockResolvedValue({ status: 404 });
  await expect(shellAddress()).resolves.toBeUndefined();
  expect(fetch).toHaveBeenCalledOnce();
});

it('selects one visible row: a current child while its parent is open, else the parent', () => {
  const tree = (current: string, expanded: boolean): ShellMenu => {
    const entry = (id: string, extra: Partial<ShellMenuItem> = {}): ShellMenuItem => ({
      id,
      label: id,
      href: `/page/projects/${id}`,
      current: id === current,
      ...extra,
    });
    return {
      title: 'Colab',
      groups: [
        {
          items: [
            entry('squad', { expanded, children: [entry('lead'), entry('member')] }),
            entry('other'),
          ],
        },
      ],
      settings: entry('settings'),
    };
  };
  for (const expanded of [true, false]) {
    expect(visibleCurrent(tree('squad', expanded))?.id).toBe('squad');
    expect(visibleCurrent(tree('member', expanded))?.id).toBe(expanded ? 'member' : 'squad');
    expect(visibleCurrent(tree('other', expanded))?.id).toBe('other');
    expect(visibleCurrent(tree('settings', expanded))?.id).toBe('settings');
  }
  const menu = tree('member', true);
  // Both a parent and its child marked current: the deeper row wins.
  menu.groups[0]!.items[0]!.current = true;
  expect(visibleCurrent(menu)?.id).toBe('member');
  expect(visibleCurrent(tree('none', true))).toBeUndefined();
  expect(visibleCurrent(undefined)).toBeUndefined();
});

/** A three-level menu (#7522): teams > core > pm > its agent, gui beside core. */
function deepMenu(current: string, open: readonly string[]): ShellMenu {
  const entry = (id: string, children?: ShellMenuItem[]): ShellMenuItem => ({
    id,
    label: id,
    href: `/page/${id}`,
    current: id === current,
    ...(children ? { children, expanded: open.includes(id), toggle: () => {} } : {}),
  });
  return {
    title: 'Colab',
    groups: [
      {
        items: [
          entry('teams', [
            entry('tmt-core', [entry('tmt-core-pm', [entry('pm-1')])]),
            entry('tmt-gui', [entry('gui-4'), entry('gui-6')]),
          ]),
        ],
      },
    ],
  };
}

it('selects the nearest folded parent of a current row at any depth (#7522)', () => {
  const all = ['teams', 'tmt-core', 'tmt-core-pm', 'tmt-gui'];
  expect(visibleCurrent(deepMenu('pm-1', all))?.id).toBe('pm-1');
  expect(visibleCurrent(deepMenu('pm-1', ['teams', 'tmt-core']))?.id).toBe('tmt-core-pm');
  expect(visibleCurrent(deepMenu('pm-1', ['teams']))?.id).toBe('tmt-core');
  expect(visibleCurrent(deepMenu('pm-1', []))?.id).toBe('teams');
  expect(visibleCurrent(deepMenu('gui-6', all))?.id).toBe('gui-6');
});

it('refuses a menu it cannot draw whole: depth, rows, a cycle or a repeated id path (#7522)', () => {
  expect(() => checkShellMenu(deepMenu('none', []))).not.toThrow();
  const row = (id: string, children?: ShellMenuItem[]): ShellMenuItem => ({
    id,
    label: id,
    href: `/${id}`,
    current: false,
    ...(children ? { children } : {}),
  });
  const menu = (items: ShellMenuItem[]): ShellMenu => ({ title: 'Colab', groups: [{ items }] });
  // MAX_MENU_DEPTH levels of children draw; one more is refused.
  const chain = (depth: number): ShellMenuItem =>
    depth ? row(`level-${depth}`, [chain(depth - 1)]) : row('leaf');
  expect(() => checkShellMenu(menu([chain(MAX_MENU_DEPTH)]))).not.toThrow();
  expect(() => checkShellMenu(menu([chain(MAX_MENU_DEPTH + 1)]))).toThrow(
    `nests deeper than ${MAX_MENU_DEPTH} levels`,
  );
  // Rows count across levels, groups and the settings row.
  const many = (count: number) => Array.from({ length: count }, (_, index) => row(`r${index}`));
  expect(() => checkShellMenu(menu([row('parent', many(MAX_MENU_ROWS - 1))]))).not.toThrow();
  expect(() =>
    checkShellMenu({ ...menu([row('parent', many(MAX_MENU_ROWS - 1))]), settings: row('s') }),
  ).toThrow(`more than ${MAX_MENU_ROWS} rows`);
  // A row inside itself.
  const loop = row('loop', []);
  (loop.children as ShellMenuItem[]).push(loop);
  expect(() => checkShellMenu(menu([loop]))).toThrow('group 0/loop/loop contains itself');
  // One id twice under one parent is refused; the same id under two parents is two paths.
  expect(() => checkShellMenu(menu([row('a', [row('x'), row('x')])]))).toThrow(
    'two rows at group 0/a/x',
  );
  expect(() => checkShellMenu(menu([row('a', [row('x')]), row('b', [row('x')])]))).not.toThrow();
  expect(() => checkShellMenu(menu([row('a'), row('a')]))).toThrow('two rows at group 0/a');
});

it('draws open branches at any depth and filters a branch once it is long (#7522)', () => {
  const root = document.createElement('div');
  const content = document.createElement('div');
  content.className = 'tmt-ui-shell-content';
  const bar = document.createElement('div');
  bar.className = 'tmt-ui-shell-bar';
  content.append(bar);
  root.append(content);
  // In the document, so focus is real.
  document.body.append(root);
  const rail = {
    main: [
      { id: 'colab', label: 'Colab', icon: 'file-text' as const, href: '/colab', current: true },
    ],
    bottom: [],
  };
  const all = ['teams', 'tmt-core', 'tmt-core-pm', 'tmt-gui'];
  const shell = mountShell(root, { rail, menu: deepMenu('pm-1', all) });
  try {
    const labels = () =>
      [...root.querySelectorAll<HTMLAnchorElement>('a.tmt-ui-rail-sub-item')].map((link) => {
        let depth = 0;
        let at = link.closest('ul');
        while (at?.classList.contains('tmt-ui-rail-sub-children')) {
          depth += 1;
          at = at.parentElement!.closest('ul');
        }
        return `${'>'.repeat(depth)}${link.dataset.id}`;
      });
    expect(labels()).toEqual([
      'teams',
      '>tmt-core',
      '>>tmt-core-pm',
      '>>>pm-1',
      '>tmt-gui',
      '>>gui-4',
      '>>gui-6',
    ]);
    expect(root.querySelector('a[data-id="pm-1"]')?.getAttribute('aria-current')).toBe('page');
    // A folded middle branch hides what is under it and selects itself.
    shell.update({ rail, menu: deepMenu('pm-1', ['teams', 'tmt-core']) });
    expect(labels()).toEqual(['teams', '>tmt-core', '>>tmt-core-pm', '>tmt-gui']);
    expect(root.querySelector('a[data-id="tmt-core-pm"]')?.getAttribute('aria-current')).toBe(
      'page',
    );
    // No field until the branch has `from` rows below it.
    const filtered = (from: number) => {
      const menu = deepMenu('pm-1', ['teams']);
      menu.groups[0]!.items[0]!.filter = { label: 'Filter teams and agents', from };
      return menu;
    };
    shell.update({ rail, menu: filtered(7) });
    expect(root.querySelector('.tmt-ui-rail-filter')).toBeNull();
    shell.update({ rail, menu: filtered(6) });
    const input = root.querySelector<HTMLInputElement>('.tmt-ui-rail-filter-input')!;
    expect(input.getAttribute('aria-label')).toBe('Filter teams and agents');
    // A match keeps every parent above it, open, whatever their own state; typing keeps the field.
    input.focus();
    input.value = 'PM-';
    input.dispatchEvent(new Event('input'));
    expect(document.activeElement).toBe(input);
    expect(labels()).toEqual(['teams', '>tmt-core', '>>tmt-core-pm', '>>>pm-1']);
    expect(root.querySelector('.tmt-ui-rail-filter-count')?.textContent).toBe('3 of 6');
    // The query outlives a new view; Escape clears it before it closes the menu.
    shell.update({ rail, menu: { ...filtered(6), title: 'Colab work' } });
    expect(root.querySelector<HTMLInputElement>('.tmt-ui-rail-filter-input')!.value).toBe('PM-');
    expect(labels()).toEqual(['teams', '>tmt-core', '>>tmt-core-pm', '>>>pm-1']);
    const again = root.querySelector<HTMLInputElement>('.tmt-ui-rail-filter-input')!;
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true });
    again.dispatchEvent(escape);
    expect(again.value).toBe('');
    expect(labels()).toEqual(['teams', '>tmt-core', '>tmt-gui']);
    expect(root.querySelector('.tmt-ui-rail-filter-count')?.textContent).toBe('');
  } finally {
    shell.dispose();
    root.remove();
  }
});

it('gives Cmd/Ctrl-click on a row to its host, at any depth, and leaves the menu open (#7522)', () => {
  const root = document.createElement('div');
  root.innerHTML = '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div></div>';
  document.body.append(root);
  const rail = {
    main: [
      { id: 'colab', label: 'Colab', icon: 'file-text' as const, href: '/colab', current: true },
    ],
    bottom: [],
  };
  const all = ['teams', 'tmt-core', 'tmt-core-pm', 'tmt-gui'];
  const opened: string[] = [];
  /** The deep menu, whose rows but the top one open tabs under `view`'s name. */
  const menu = (view: string): ShellMenu => {
    const tabs = (item: ShellMenuItem): ShellMenuItem => ({
      ...item,
      ...(item.id === 'teams' ? {} : { openInTab: () => opened.push(`${view}:${item.id}`) }),
      ...(item.id === 'gui-6' ? { disabled: true } : {}),
      ...(item.children ? { children: item.children.map(tabs) } : {}),
    });
    const base = deepMenu('pm-1', all);
    return {
      ...base,
      groups: [{ items: base.groups[0]!.items.map(tabs) }],
      settings: tabs({ id: 'settings', label: 'Settings', href: '/s', current: false }),
    };
  };
  const select = vi.fn(() => true);
  const shell = mountShell(root, { rail, menu: menu('first') }, select);
  // What the shell leaves alone reaches here unprevented; jsdom has no browser tab to open.
  let native = false;
  const watch = (event: MouseEvent) => {
    native = !event.defaultPrevented;
    event.preventDefault();
  };
  document.addEventListener('click', watch);
  const click = (id: string, init: MouseEventInit) => {
    root
      .querySelector(`a[data-id="${id}"]`)!
      .dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...init }));
    return native ? 'browser' : 'shell';
  };
  const open = root.querySelector<HTMLElement>('.tmt-ui-shell-open')!;
  try {
    open.click();
    expect(open.getAttribute('aria-expanded')).toBe('true');
    expect(click('pm-1', { metaKey: true })).toBe('shell');
    expect(click('tmt-gui', { ctrlKey: true })).toBe('shell');
    expect(click('settings', { metaKey: true })).toBe('shell');
    expect(opened).toEqual(['first:pm-1', 'first:tmt-gui', 'first:settings']);
    // The person stays where they are, with the menu still open for the next one.
    expect(open.getAttribute('aria-expanded')).toBe('true');

    // An update keeps the drawn row; its click runs the new command.
    const row = root.querySelector('a[data-id="gui-4"]');
    shell.update({ rail, menu: menu('second') });
    expect(root.querySelector('a[data-id="gui-4"]')).toBe(row);
    click('gui-4', { metaKey: true });
    expect(opened.splice(0).at(-1)).toBe('second:gui-4');

    // A row without the command, a module and the other modifiers stay the browser's.
    expect(click('teams', { metaKey: true })).toBe('browser');
    expect(click('colab', { metaKey: true })).toBe('browser');
    expect(click('gui-4', { metaKey: true, shiftKey: true })).toBe('browser');
    expect(click('gui-4', { altKey: true })).toBe('browser');
    expect(click('gui-4', { button: 1 })).toBe('browser');
    // A disabled row does nothing.
    expect(click('gui-6', { metaKey: true })).toBe('shell');
    expect(opened).toEqual([]);
    expect(select).not.toHaveBeenCalled();
    click('gui-4', {});
    expect(select).toHaveBeenCalledOnce();
  } finally {
    document.removeEventListener('click', watch);
    shell.dispose();
    root.remove();
  }
});

it('draws a remembered menu geometry only when every part of it is well formed (#6750, #6757)', () => {
  const row = (height: number, depth = 0) => ({ height, depth });
  const shape = {
    groups: [
      { head: null, rows: [row(2176), row(2304), row(2240, 1), row(1984, 1)] },
      // Any depth up to MAX_MENU_DEPTH, a child after the row it belongs to (#7522).
      { head: 1792, rows: [row(2176), row(2240, 1), row(2240, 2), row(1984, 3), row(1984, 1)] },
      { head: 1792, rows: [] },
    ],
    settings: 2304,
  };
  const menu = rememberedMenu({ colab: shape }, 'colab')!;
  // Blank: the geometry alone, no rows of the module's own.
  expect(menu).toEqual({ title: '', groups: [], placeholder: shape });
  for (const stored of [
    null,
    [],
    'colab',
    { colab: null },
    { colab: { groups: [null], settings: null } },
    { colab: { groups: ['x'], settings: null } },
    { colab: { groups: [{ head: null, rows: 'list' }], settings: null } },
    // v1's glyph-and-flag shapes are no geometry.
    {
      colab: {
        groups: [{ label: false, action: false, add: false, alert: false, icon: null, rows: [] }],
        settings: false,
      },
    },
    { colab: { groups: [{ head: null, rows: ['list'] }], settings: null } },
    { colab: { groups: [{ head: null, rows: [{ icon: 'list', child: false }] }], settings: null } },
    // A height that is not a whole layout unit, negative, past 1000px or text; a depth that skips a
    // level, is not whole or is past MAX_MENU_DEPTH; a child first; another key; a missing part.
    { colab: { groups: [{ head: null, rows: [row(21.5)] }], settings: null } },
    { colab: { groups: [{ head: null, rows: [row(-64)] }], settings: null } },
    { colab: { groups: [{ head: null, rows: [row(64_001)] }], settings: null } },
    { colab: { groups: [{ head: null, rows: [{ height: '34px', depth: 0 }] }], settings: null } },
    { colab: { groups: [{ head: null, rows: [{ height: 64, depth: 2 }] }], settings: null } },
    { colab: { groups: [{ head: null, rows: [row(64), row(64, 2)] }], settings: null } },
    { colab: { groups: [{ head: null, rows: [row(64), row(64, 0.5)] }], settings: null } },
    {
      colab: {
        groups: [
          {
            head: null,
            rows: Array.from({ length: MAX_MENU_DEPTH + 2 }, (_, depth) => row(64, depth)),
          },
        ],
        settings: null,
      },
    },
    { colab: { groups: [{ head: null, rows: [row(64, 1)] }], settings: null } },
    {
      colab: {
        groups: [{ head: null, rows: [{ height: 64, depth: 0, label: 'Sealed title' }] }],
        settings: null,
      },
    },
    { colab: { groups: [{ head: null }], settings: null } },
    { colab: { groups: [{ head: 'Shortcuts', rows: [] }], settings: null } },
    { colab: { groups: [], settings: false } },
    { colab: { groups: [] } },
    { colab: { ...shape, title: 'Colab' } },
    { colab: { groups: Array.from({ length: 17 }, () => shape.groups[1]), settings: null } },
    {
      colab: {
        groups: [{ head: null, rows: Array.from({ length: 65 }, () => row(64)) }],
        settings: null,
      },
    },
    { other: shape },
  ])
    expect(rememberedMenu(stored, 'colab')).toBeUndefined();
});

it('offers a browser on another machine only what its entry serves', () => {
  const away = 'https://desk.tail-example.ts.net';
  const rail = shellRail(answer, { origin: away, href: `${away}/page/` });
  expect(rail.elsewhere).toBe(true);
  expect(rail.bottom).toEqual([]);
  const ids = rail.main.map((item) => item.id);
  expect(ids).toEqual(expect.arrayContaining(['colab', 'design']));
  for (const id of ['home', 'remote', 'digest']) expect(ids).not.toContain(id);
  expect(shellRail(answer, { origin, href: `${origin}/` }).elsewhere).toBeUndefined();
});

it('passes machineName from the shell answer onto the rail model for the pill menu header', () => {
  expect(
    shellRail({ ...answer, machineName: 'ben-macbook' }, { origin, href: `${origin}/` })
      .machineName,
  ).toBe('ben-macbook');
  expect(shellRail(answer, { origin, href: `${origin}/` }).machineName).toBeUndefined();
  expect(shellRail(undefined, { origin, href: `${origin}/` }).machineName).toBeUndefined();
});

it('keeps one mark in the pill: the page only says whether its agent works (#9242)', () => {
  const root = document.createElement('div');
  root.innerHTML = '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div></div>';
  const shell = mountShell(root, { rail: { main: [], bottom: [], paired: true } });
  shell.setCommonControls({
    openSearch() {},
    remote: { kind: 'confirmed', liveSessions: 1, href: '/settings' },
  });
  const pill = root.querySelector<HTMLElement>('.tmt-ui-shell-open')!;
  const mark = pill.querySelector<HTMLElement>('.tmt-ui-shell-open-state')!;
  const parts = [...pill.childNodes];
  const state = () => [mark.hasAttribute('data-working'), mark.title, mark.textContent];
  const bar = shell.setTopBar();
  expect(state()).toEqual([false, '', '']);
  bar.setPillAgent!({ name: 'gui', state: 'working' });
  expect(state()).toEqual([true, 'gui is working', ' · gui is working']);
  // The next page does not know yet: the mark waits, the words of the page before do not.
  bar.awaitPillAgent!();
  expect(state()).toEqual([true, '', '']);
  bar.setPillAgent!({ name: 'core', state: 'ended' });
  expect(state()).toEqual([false, 'core is offline', ' · core is offline']);
  // Colab 0.1.0-alpha.776 to .778 say it this way (#9299).
  bar.setPillAgent!('reading' as never);
  expect(state()).toEqual([false, '', '']);
  bar.setPillAgent!({ name: 'gui', state: 'working' });
  bar.setPillAgent!();
  expect(state()).toEqual([false, '', '']);
  expect([...pill.childNodes]).toEqual(parts);
  // A phone whose machine does not answer sees that, not the last work it heard of.
  bar.setPillAgent!({ name: 'gui', state: 'working' });
  const phone = { main: [], bottom: [], paired: true, elsewhere: true };
  shell.update({ rail: { ...phone, waiting: true } });
  expect(mark.hasAttribute('data-working')).toBe(false);
  shell.update({ rail: phone });
  expect(mark.hasAttribute('data-working')).toBe(true);
  // A module that takes its bar away leaves no agent behind.
  shell.setCommonControls(undefined);
  expect(state()).toEqual([false, '', '']);
  expect([...pill.childNodes]).toEqual(parts);
  shell.dispose();
});

it('publishes physical shell and pill geometry while it resizes and clears it on disposal', () => {
  const observers = new Map<Element, { resize: () => void; disconnect: () => void }>();
  vi.stubGlobal(
    'ResizeObserver',
    class {
      readonly disconnect = vi.fn();
      constructor(readonly resize: () => void) {}
      observe(target: Element) {
        observers.set(target, this);
      }
    },
  );
  const root = document.createElement('div');
  const content = document.createElement('div');
  content.className = 'tmt-ui-shell-content';
  const bar = document.createElement('div');
  bar.className = 'tmt-ui-shell-bar';
  content.append(bar);
  root.append(content);
  let height = 0;
  Object.defineProperty(bar, 'offsetHeight', { get: () => height });
  const barHeight = '--tmt-ui-shell-bar-height';
  const topBarHeight = '--tmt-ui-shell-topbar-height';
  const pillTop = '--tmt-ui-shell-pill-top';
  const pillEnd = '--tmt-ui-shell-pill-inline-end';
  const shell = mountShell(root, { rail: { main: [], bottom: [] } });
  const open = root.querySelector<HTMLElement>('.tmt-ui-shell-open')!;
  bar.getBoundingClientRect = () => new DOMRect(28, 40, 390, height);
  open.getBoundingClientRect = () => new DOMRect(44, 52, 112, 32);
  const observer = observers.get(bar)!;
  try {
    expect(root.style.getPropertyValue(barHeight)).toBe('');
    height = 56;
    observer.resize();
    expect(root.style.getPropertyValue(barHeight)).toBe('56px');
    expect(root.style.getPropertyValue(topBarHeight)).toBe('56px');
    expect(root.style.getPropertyValue(pillTop)).toBe('12px');
    expect(root.style.getPropertyValue(pillEnd)).toBe('128px');
    height = 80;
    open.getBoundingClientRect = () => new DOMRect(44, 64, 144, 32);
    observers.get(open)!.resize();
    expect(root.style.getPropertyValue(barHeight)).toBe('80px');
    expect(root.style.getPropertyValue(topBarHeight)).toBe('80px');
    // A module's notices row grows the bar, never its top row (#7544).
    const notices = document.createElement('div');
    notices.className = 'tmt-ui-shell-notices';
    Object.defineProperty(notices, 'offsetHeight', { get: () => 44 });
    bar.append(notices);
    height = 124;
    observer.resize();
    expect(root.style.getPropertyValue(barHeight)).toBe('124px');
    expect(root.style.getPropertyValue(topBarHeight)).toBe('80px');
    expect(root.style.getPropertyValue(pillTop)).toBe('24px');
    expect(root.style.getPropertyValue(pillEnd)).toBe('160px');
  } finally {
    shell.dispose();
    vi.unstubAllGlobals();
  }
  expect(observer.disconnect).toHaveBeenCalledOnce();
  for (const property of [barHeight, topBarHeight, pillTop, pillEnd])
    expect(root.style.getPropertyValue(property)).toBe('');
});

it('shows on another machine that the pairing waits, and gives the machine name less room', () => {
  const root = document.createElement('div');
  root.innerHTML = '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div></div>';
  document.body.append(root);
  const away = { origin: 'https://desk.tail-example.ts.net', href: '/page/' };
  const rail = shellRail({ ...answer, machineName: 'desk' }, away);
  const shell = mountShell(root, { rail });
  const open = root.querySelector<HTMLElement>('.tmt-ui-shell-open')!;
  const dot = open.querySelector<HTMLElement>('.tmt-ui-shell-open-dot')!;
  const name = open.querySelector<HTMLElement>('.tmt-ui-shell-brand-machine')!;
  expect([dot.style.background, name.style.maxWidth]).toEqual(['', '8ch']);
  shell.update({ rail: { ...rail, waiting: true } });
  expect(dot.style.background).toBe('var(--tmt-ui-color-waiting)');
  expect(open.getAttribute('aria-description')).toBe('Paired, reconnecting');
  expect(name.style.maxWidth).not.toBe('8ch');
  shell.update({ rail });
  expect([dot.style.background, name.style.maxWidth]).toEqual(['', '8ch']);
  const own = shellRail({ ...answer, machineName: 'desk' }, { origin, href: `${origin}/` });
  shell.update({ rail: { ...own, waiting: true } });
  expect(dot.style.background).toBe('');
  shell.dispose();
  root.remove();
});

it('keeps the room of the machine name, not the name, until another machine answers', () => {
  const root = document.createElement('div');
  root.innerHTML = '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div></div>';
  document.body.append(root);
  const measured = vi
    .spyOn(HTMLElement.prototype, 'getBoundingClientRect')
    .mockReturnValue(new DOMRect(0, 0, 44, 12));
  const away = { origin: 'https://desk.tail-example.ts.net', href: '/page/' };
  const named = shellRail({ ...answer, machineName: 'desk' }, away);
  mountShell(root, { rail: named }).dispose();
  measured.mockRestore();
  // A new document knows no answer yet.
  root.innerHTML = '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div></div>';
  const neutral = shellRail(undefined, away);
  const shell = mountShell(root, { rail: neutral });
  const name = root.querySelector<HTMLElement>('.tmt-ui-shell-brand-machine')!;
  expect([name.hidden, name.style.width, name.textContent]).toEqual([false, '44px', '']);
  shell.update({ rail: named });
  expect([name.style.width, name.textContent]).toEqual(['', '· desk']);
  shell.update({ rail: { ...neutral, ended: true } });
  expect(name.hidden).toBe(true);
  shell.dispose();
  root.remove();
  sessionStorage.clear();
});

it('remembers the last answer on its own machine only', () => {
  sessionStorage.setItem('tmt-shell-answer-v1', JSON.stringify(answer));
  expect(rememberedShellAnswer()).toEqual(answer);
  vi.stubGlobal('location', { ...location, protocol: 'https:' });
  expect(rememberedShellAnswer()).toBeUndefined();
  vi.unstubAllGlobals();
  sessionStorage.clear();
});

it('maps private page mounts to one selector without losing the query or fragment', () => {
  const routes = [
    {
      id: 'colab',
      rail: 'colab',
      paths: ['/page', '/page/'],
      load: async () => {
        throw new Error('unexpected load');
      },
    },
  ];
  const mount = 'https://example.test/r/abcdefghijklmnop/x/colab/';
  for (const prefix of ['p/', 'pages/', 'short/']) {
    expect(appHref(routes, mount + prefix + '12345678?read=abc#t=xyz')).toBe(
      'https://example.test/page/12345678?read=abc#t=xyz',
    );
  }
  expect(appHref(routes, mount + 'settings')).toBe('https://example.test/page/settings');
  expect(pagePath('W-116')).toBe('/page/W-116');
  expect(pagePath('T-8F4A10')).toBe('/page/T-8F4A10');
  expect(pagePath('a/b')).toBe('/page/a%2Fb');
});

it('uses the entry the door served during a rolling upgrade', async () => {
  const previous = location.href;
  try {
    history.replaceState(null, '', '/colab/p/W-116');
    vi.resetModules();
    const shell = await import('../src/shell.js');
    expect(shell.pageHome).toBe('/colab/');
    expect(shell.pagePath('W-116')).toBe('/colab/p/W-116');
    const routes = [
      {
        id: 'colab',
        rail: 'colab',
        paths: ['/colab', shell.pageHome],
        load: async () => {
          throw new Error('unexpected load');
        },
      },
    ];
    const mount = 'https://example.test/r/abcdefghijklmnop/x/colab/';
    for (const prefix of ['p/', 'pages/', 'short/'])
      expect(appHref(routes, mount + prefix + '12345678')).toBe(
        'https://example.test/colab/' + prefix + '12345678',
      );
  } finally {
    history.replaceState(null, '', previous);
    vi.resetModules();
  }
});
