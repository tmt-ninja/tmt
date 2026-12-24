import favicon from '../generated/favicon.svg?raw';

/** All palettes use the selected favicon, which follows the browser's scheme (#9072). */
export function setPaletteBFavicon() {
  let link = document.querySelector<HTMLLinkElement>('link[rel=icon]');
  if (!link) {
    link = document.createElement('link');
    link.rel = 'icon';
    document.head.append(link);
  }
  link.href = `data:image/svg+xml,${encodeURIComponent(favicon)}`;
}
