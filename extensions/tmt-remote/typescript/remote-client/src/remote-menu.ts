/** Fixed Remote rail children, projected from page-owned registry evidence.
 * Routes remain in `remote-routes.ts`; the shared rail owns presentation and selection. */
import type { ShellMenuItem } from '@tmt/browser-ui/shell';
import type { RemoteRegistryView } from './remote-registry.js';
import { remoteShell, type RemoteShell } from './remote-shell.js';
import {
  REMOTE_ITEMS,
  remoteItem,
  remotePath,
  remoteTabAccess,
  type RemoteView,
} from './remote-routes.js';

interface Actions {
  /** Re-read the registry (another tab may have changed it); the page repaints the menu. */
  refresh(): Promise<void>;
  recover(action: string): void;
}
export function remoteMenu(actions: Actions, shell: RemoteShell | undefined = remoteShell()) {
  if (!shell) return () => {};
  const href = (view: RemoteView) => new URL(remotePath(view), location.href).href;
  let projection: RemoteRegistryView | undefined;
  let people: number | undefined;
  function paint() {
    const view = projection?.current.connection;
    const showing = remoteItem(location.pathname)?.id;
    const recovery = view?.action;
    const items: ShellMenuItem[] = REMOTE_ITEMS.map((route) => {
      const access = remoteTabAccess(route, projection?.current.role);
      return {
        id: route.id,
        label: route.label,
        href: href(route.id),
        current: route.id === showing,
        total:
          route.id === 'remotes'
            ? projection?.rows.length
            : route.id === 'members'
              ? people
              : undefined,
        totalLabel:
          route.id === 'members' && people
            ? `${people} ${people === 1 ? 'person' : 'people'}`
            : undefined,
        locked: access.locked || undefined,
        note: access.locked ? access.reason : undefined,
      };
    });
    shell!.setMenu({
      title: 'Remote',
      groups: [
        {
          leading: true,
          label: 'This Remote',
          items,
          action: recovery
            ? { icon: 'link', label: recovery, onActivate: () => actions.recover(recovery) }
            : undefined,
        },
      ],
    });
  }

  paint();
  // Back, forward, the rail and a click on a row all end in the path changing under the same
  // mounted route; the shell announces it, and the menu follows it.
  window.addEventListener('popstate', paint, { signal: shell.signal });
  // The registry and the blocked reason change outside this menu: refresh when the pointer or
  // keyboard reaches it, as the old switcher did on opening.
  // The shell renders the menu element and may replace it, so the page listens on the document
  // until its route unmounts.
  const refresh = () => {
    paint();
    void actions.refresh();
  };
  const entered = (event: PointerEvent | FocusEvent) => {
    const menu = (event.target as Element | null)?.closest?.(
      '.tmt-ui-module-menu, .tmt-ui-rail-sub',
    );
    if (menu && !menu.contains(event.relatedTarget as Node | null)) refresh();
  };
  document.addEventListener('pointerover', entered, { signal: shell.signal });
  document.addEventListener('focusin', entered, { signal: shell.signal });
  return (next: RemoteRegistryView, memberCount?: number) => {
    projection = next;
    people = memberCount;
    if (next.current.connection.word === 'connected' && next.address) shell.describe(next.address);
    paint();
  };
}
