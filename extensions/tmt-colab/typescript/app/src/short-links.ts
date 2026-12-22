import { generatedId, requireValue } from '@tmt/colab-client';
/** Parent chrome supplies only the mount address. Display hints and reader fragments
 * are never Ask inputs. The admitted page ID determines the signed short link. */
export function askMountUrl({
  origin,
  pathname,
}: Pick<Location, 'origin' | 'pathname'> = location) {
  return origin + pathname;
}

/** Page prefixes are display-only aliases over the complete admitted catalog. */
export function validPagePrefix(prefix: string): boolean {
  return (
    prefix.length >= 8 &&
    prefix.length <= 36 &&
    [...prefix].every((c, i) => ([8, 13, 18, 23].includes(i) ? c === '-' : /^[0-9a-f]$/.test(c)))
  );
}
/** A page's work number (#7677) in its canonical upper case, such as `W-116`, by the owner's rule;
 * undefined when the value is not one. Letter case is not significant. */
export function workNumber(value: string): string | undefined {
  const upper = value.toUpperCase();
  return /^[A-Z]{1,6}-[1-9][0-9]{0,18}$/.test(upper) ? upper : undefined;
}
/** The page a short location names: a page-ID prefix, or a work number in canonical case. Only the
 * signed-in owner's catalog resolves either; the selector alone grants nothing. */
export function pageSelector(value: string): string | undefined {
  return validPagePrefix(value) ? value : workNumber(value);
}
/** A page's link handle: its work number when it has one, else its shortest unique ID prefix. */
export function pageHandle(page: string, pages: readonly string[], number?: string): string {
  return (number && workNumber(number)) || shortPageId(page, pages);
}
/** The short location of a page: `/p/<selector>` on its own origin, `/colab/p/<selector>` as a route
 * of the one TMT web app, where a click stays in the open document. */
export function shortLocation(selector: string, shell: boolean): string {
  requireValue(pageSelector(selector) === selector);
  return `${shell ? '/colab' : ''}/p/${selector}`;
}
/** The selector a short location names, as written: `/p/<selector>` anywhere, `/colab/p/<selector>`
 * only in the app. Callers canonicalize it with `pageSelector`. */
export function shortLocationPrefix(pathname: string, shell: boolean): string | undefined {
  const match = (shell ? /^(?:\/colab)?\/p\/([0-9A-Za-z-]+)$/ : /^\/p\/([0-9A-Za-z-]+)$/).exec(
    pathname,
  );
  return match?.[1];
}
/** Whether a location may carry a thread in its fragment (`#t=`): the short location, which stays
 * in the address bar on a page's own origin, and inside the app either form of a page's address: its
 * work number (`/colab/p/W-116`) or its ID route. */
export function carriesThreadFragment(pathname: string, shell: boolean): boolean {
  return shell
    ? /^\/colab\/(?:pages|short)\/[0-9a-f-]+$/.test(pathname) ||
        (pathname.startsWith('/colab/p/') &&
          workNumber(shortLocationPrefix(pathname, true) ?? '') !== undefined)
    : shortLocationPrefix(pathname, false) !== undefined;
}
export function shortPageId(page: string, pages: readonly string[]): string {
  generatedId(page);
  if (!pages.includes(page)) return page;
  for (let length = 8; length < page.length; length++) {
    const prefix = page.slice(0, length);
    if (pages.filter((id) => id.startsWith(prefix)).length === 1) return prefix;
  }
  return page;
}
export function shortPageUrl(origin: string, page: string, prefix: string): string {
  generatedId(page);
  requireValue(
    workNumber(prefix) === prefix || (validPagePrefix(prefix) && page.startsWith(prefix)),
  );
  const url = new URL(origin);
  requireValue(['http:', 'https:'].includes(url.protocol) && !url.username && !url.password);
  return new URL(`/p/${prefix}`, url.origin).href;
}
