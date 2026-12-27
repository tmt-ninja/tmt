/** A built-in component docs page's component, by its docs path (#6716): `components/button` is the
 * `button` component and `browser/avatar` is `browser-avatar`. The tag has no system prefix. The
 * Design overview's cards and the docs runtime's component pages both read it. */
export function docsPageTag(path: string): string {
  const [section, slug] = path.split('/');
  return section === 'browser' ? `browser-${slug}` : (slug ?? '');
}
