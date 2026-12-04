import { afterEach, expect, it, vi } from 'vite-plus/test';
import { remoteMenu } from '../src/remote-menu.js';
import { registryView } from '../src/remote-registry.js';
import type { ShellMenu } from '@tmt/browser-ui/shell';
import type { RemoteShell } from '../src/remote-shell.js';

afterEach(() => vi.unstubAllGlobals());

it('requests the live description only for the explicit connected projection with an address', () => {
  const pageUrl = 'https://door.test/remote/';
  const address = 'https://door.test/r/abcdefghijklmnop';
  vi.stubGlobal('location', new URL(pageUrl));
  vi.stubGlobal('window', { addEventListener() {} });
  vi.stubGlobal('document', { addEventListener() {} });
  const described: (string | undefined)[] = [];
  const shell: RemoteShell = {
    setMenu() {},
    navigate() {},
    setTitle() {},
    described() {},
    describe: (address) => described.push(address),
    signal: new AbortController().signal,
  };
  const observe = remoteMenu({ refresh: async () => {}, recover() {} }, shell);
  for (const state of ['Checking', 'Unconfirmed', 'Different machine', 'Not paired'])
    observe(registryView({ version: 1, entries: [] }, { pageUrl, state, address }));
  observe(registryView({ version: 1, entries: [] }, { pageUrl, state: 'Connected' }));
  expect(described).toEqual([]);
  observe(registryView({ version: 1, entries: [] }, { pageUrl, state: 'Connected', address }));
  expect(described).toEqual([address]);
});

function menuAt(pathname: string) {
  vi.stubGlobal('location', new URL(`https://door.test${pathname}`));
  vi.stubGlobal('window', { addEventListener() {} });
  vi.stubGlobal('document', { addEventListener() {} });
  const menus: ShellMenu[] = [];
  const recover = vi.fn();
  const refresh = vi.fn(async () => {});
  const shell: RemoteShell = {
    setMenu: (menu) => {
      if (menu) menus.push(menu);
    },
    navigate() {},
    setTitle() {},
    described() {},
    describe() {},
    signal: new AbortController().signal,
  };
  return { observe: remoteMenu({ refresh, recover }, shell), menus, recover, refresh };
}

const sectionIds = [
  'remotes',
  'create',
  'join',
  'overview',
  'members',
  'invites',
  'my-devices',
  'service',
  'settings',
];

it('shows the Remote sections first and marks the exact path current', () => {
  for (const id of sectionIds) {
    const { menus } = menuAt(id === 'remotes' ? '/remote/' : `/remote/${id}`);
    const menu = menus.at(-1)!;
    const group = menu.groups[0]!;
    expect(group.leading).toBe(true);
    expect(group.label).toBe('This Remote');
    expect(group.items.map((item) => item.id)).toEqual(sectionIds);
    expect(group.items.filter((item) => item.current).map((item) => item.id)).toEqual([id]);
    expect(group.items.find((item) => item.id === 'invites')).toMatchObject({
      label: 'Invites',
      locked: true,
      note: 'Access is not confirmed. Check again before making changes.',
      href: 'https://door.test/remote/invites',
    });
    expect(menu.settings).toBeUndefined();
    expect(group.add).toBeUndefined();
  }
});

it('uses only the registry total and keeps recovery as an existing group command, never a row', () => {
  const { observe, menus, recover, refresh } = menuAt('/remote/members');
  expect(menus.at(-1)!.groups[0]!.items[0]!.total).toBeUndefined();
  const catalog = {
    version: 1 as const,
    entries: [{ name: 'Other', kind: 'local' as const, url: 'https://other.test/', project: null }],
  };
  const view = (state: string) =>
    registryView(catalog, { pageUrl: 'https://door.test/remote/', state });
  for (const state of ['Not paired', 'Unconfirmed', 'Connected']) {
    observe(view(state));
    const menu = menus.at(-1)!;
    expect(menu.groups[0]!.items.map((item) => item.id)).toEqual(sectionIds);
    expect(menu.groups[0]!.items[0]!.total).toBe(2);
    expect(
      menu.groups[0]!.items.slice(1).every(
        (item) => item.total === undefined && item.count === undefined,
      ),
    ).toBe(true);
    const action = menu.groups[0]!.action;
    if (state === 'Connected') expect(action).toBeUndefined();
    else {
      expect(action!.label).toBe(state === 'Not paired' ? 'Pair again' : 'Retry');
      action!.onActivate();
    }
  }
  expect(recover.mock.calls).toEqual([['Pair again'], ['Retry']]);
  expect(refresh).not.toHaveBeenCalled();
});

it('preserves the admitted People count and owner-only route labels', () => {
  const { observe, menus } = menuAt('/remote/members');
  observe(
    registryView(
      { version: 1, entries: [] },
      {
        pageUrl: 'https://door.test/remote/members',
        state: 'Connected',
        role: 'owner',
      },
    ),
    1,
  );
  expect(menus.at(-1)!.groups[0]!.items.find((item) => item.id === 'members')).toMatchObject({
    current: true,
    total: 1,
    totalLabel: '1 person',
  });
  expect(menus.at(-1)!.groups[0]!.items.find((item) => item.id === 'invites')).toMatchObject({
    label: 'Invites',
    note: undefined,
  });
});
