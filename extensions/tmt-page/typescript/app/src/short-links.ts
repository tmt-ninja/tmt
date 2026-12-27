import { pageHome, pagePath } from '@tmt/browser-ui/shell';
import { generatedId, requireValue } from '@tmt/colab-client';
/** Parent chrome supplies only the mount address. Display hints and reader fragments
 * are never Ask inputs. The admitted page ID determines the signed short link. */
export function askMountUrl({
  origin,
  pathname,
}: Pick<Location, 'origin' | 'pathname'> = location) {
  return origin + pathname;
}

/** Page prefixes are display-only aliases over every page the space has had. */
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
/** What an address names a topic by (#9479): its code, or more of its ID, in its canonical upper case,
 * such as `T-8F4A`; undefined when the value is not one. A work number of a project `T` can read the
 * same, so whoever opens an address asks for a page too. */
export function topicSelector(value: string): string | undefined {
  const upper = value.toUpperCase();
  return /^T-[0-9A-F]{4,32}$/.test(upper) ? upper : undefined;
}
/** What an address may name, in its canonical form: a page or a topic. */
export const addressName = (value: string) => pageSelector(value) ?? topicSelector(value);
/** The code that names one topic for certain: with all of its ID. */
export const longTopicCode = (id: string) => `T-${id.replaceAll('-', '').toUpperCase()}`;
/** What a listed page is called in an address. */
export interface ListedPage {
  readonly pageId: string;
  /** The characters of the ID that name this page and no other one the space has had, deleted ones
   * included; absent when the usual 8 do. The owner works it out (contract: Page limit). */
  readonly shortLength?: number;
  readonly workNumber?: string;
  /** The name of an archived topic, whose page this is (#9479). Its number names it too, but its
   * address stays that of the topic. */
  readonly topicCode?: string;
}
/** An archived topic's name in an address: its code, or as much of its ID as a new code has, since an
 * old and shorter code can name two topics of the space. */
export const archivedTopicName = (id: string, code: string) =>
  code.length < 8 ? longTopicCode(id).slice(0, 8) : code;
/** A home list's pages as addresses name them. */
export function listedPages(home: {
  readonly pages: readonly (Omit<ListedPage, 'pageId'> & { readonly id: string })[];
}): readonly ListedPage[] {
  return home.pages.map(({ id, shortLength, workNumber }) => ({
    pageId: id,
    shortLength,
    workNumber,
  }));
}
/** The shortest prefix of a page's ID that names no other page. */
export function shortPageId({ pageId, shortLength = 8 }: ListedPage): string {
  generatedId(pageId);
  return pageId.slice(0, shortLength);
}
/** A page's link handle: its work number when it has one, else its shortest unique ID prefix. */
export function pageHandle(page: ListedPage): string {
  return (page.workNumber && workNumber(page.workNumber)) || shortPageId(page);
}
/** The one listed page a selector names. A prefix shorter than a page's own may also name a deleted
 * page, which the list does not have: only the owner's lookup can tell. */
export function listedPage(pages: readonly ListedPage[], selector: string): string | undefined {
  const number = workNumber(selector);
  return pages.find((page) =>
    number
      ? page.workNumber === number
      : page.pageId.startsWith(selector) && selector.length >= (page.shortLength ?? 8),
  )?.pageId;
}
/** Named routes never enter the selector lookup. */
export function addressSelector(pathname: string): string | undefined {
  if (!pathname.startsWith(pageHome)) return undefined;
  const raw = pathname.slice(pageHome.length);
  if (pageHome === '/colab/' && raw.startsWith('p/')) return addressName(raw.slice(2));
  return addressName(raw) ? raw : undefined;
}

export function shortLocation(selector: string): string {
  requireValue(addressName(selector) === selector);
  return pagePath(selector);
}

/** Authored links can predate the public address. Only the door redirects. */
export function shortLocationPrefix(pathname: string, shell: boolean): string | undefined {
  return (
    addressSelector(pathname) ??
    (shell ? /^(?:\/colab)?\/p\/([0-9A-Za-z-]+)$/ : /^\/p\/([0-9A-Za-z-]+)$/).exec(pathname)?.[1]
  );
}

export function carriesThreadFragment(pathname: string, shell: boolean): boolean {
  if (addressSelector(pathname)) return true;
  return shell
    ? /^\/(?:page|colab)\/(?:pages|short)\/[0-9a-f-]+$/.test(pathname)
    : shortLocationPrefix(pathname, false) !== undefined;
}
export function shortPageUrl(origin: string, page: string, prefix: string): string {
  generatedId(page);
  requireValue(
    workNumber(prefix) === prefix || (validPagePrefix(prefix) && page.startsWith(prefix)),
  );
  const url = new URL(origin);
  requireValue(['http:', 'https:'].includes(url.protocol) && !url.username && !url.password);
  return new URL(shortLocation(prefix), url.origin).href;
}
