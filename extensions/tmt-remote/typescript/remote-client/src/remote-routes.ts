/** Public Remote views. Router, tabs and module menu consume this one declaration. */

export type RemoteView = 'remotes' | 'overview' | 'members' | 'my-devices' | 'settings';
export interface RemoteItem {
  readonly id: RemoteView;
  readonly path: string;
  readonly label: string;
  readonly title: string;
  readonly page: 'landing' | 'settings';
}
export const REMOTE_ITEMS: readonly RemoteItem[] = [
  { id: 'remotes', path: '/remote/', label: 'My Remotes', title: 'My Remotes', page: 'settings' },
  {
    id: 'overview',
    path: '/remote/overview',
    label: 'Overview',
    title: 'Overview',
    page: 'landing',
  },
  { id: 'members', path: '/remote/members', label: 'People', title: 'People', page: 'settings' },
  {
    id: 'my-devices',
    path: '/remote/my-devices',
    label: 'My devices',
    title: 'My devices',
    page: 'settings',
  },
  {
    id: 'settings',
    path: '/remote/settings',
    label: 'Settings',
    title: 'Settings',
    page: 'settings',
  },
];
export const REMOTE_PATHS: readonly string[] = [
  '/remote',
  ...REMOTE_ITEMS.filter((item) => item.id !== 'remotes').map((item) => item.path),
  // The shared shell uses the last registered path as this module's rail/default entry.
  remotePath('remotes'),
];
export function remotePath(id: RemoteView): string {
  return REMOTE_ITEMS.find((item) => item.id === id)!.path;
}
/** Removed pre-launch paths have no alias or redirect. */
export function remoteItem(pathname: string): RemoteItem | undefined {
  return REMOTE_ITEMS.find(
    (item) => item.path === pathname || (pathname === '/remote' && item.id === 'remotes'),
  );
}
