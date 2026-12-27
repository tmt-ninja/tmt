import type { BlockRecord } from './block-model.js';
import { autolinks, type Mark } from './blocks.js';
import { classifyPageLink } from './page-link-request.js';
import type { PageResource } from './page-resources.js';
import { workNumber } from './short-links.js';
import type { PageSummary } from './transport.js';

export type RelatedKind = 'parent' | 'child' | 'chat' | 'comment' | 'link';
export interface RelatedPage {
  id: string;
  title: string;
  kind: RelatedKind;
  at?: number;
}

type Context = { base: string; space: string; shell: boolean };
function prefix(href: string, context: Context) {
  const target = classifyPageLink(href, context.base, context.space, context.shell);
  if (target.kind === 'internal') return target.route.split('/').at(-1);
}

/** Read authored links without mounting author markup or resolving its base. */
export function documentLinks(blocks: readonly BlockRecord[], html: string, context: Context) {
  const links = new Set<string>();
  function add(href: string) {
    const id = prefix(href, context);
    if (id) links.add(id);
  }
  function scan(value: string, marks: readonly Mark[] = []) {
    for (const mark of marks) if (mark.mark === 'link' && mark.value) add(mark.value);
    for (const link of autolinks(value, marks)) add(link.value);
  }
  for (const block of blocks) {
    if (block.deleted || block.type === 'code') continue;
    if (block.text) scan(block.text, block.marks);
    for (const [id, value] of Object.entries(block.cells ?? {})) scan(value, block.cellMarks?.[id]);
  }
  if (html) {
    const template = document.createElement('template');
    template.innerHTML = html;
    for (const anchor of template.content.querySelectorAll('a[href]'))
      add(anchor.getAttribute('href')!);
  }
  return links;
}

/** One outbound row per admitted page. Visit hierarchy first so it wins equal timestamps.
 * Prefix ambiguity includes archived pages and this page, even though neither can be shown. */
export function relatedPages(
  pages: readonly PageSummary[],
  current: string,
  parent: string | undefined,
  children: readonly { id: string }[],
  links: ReadonlySet<string>,
  resources: readonly PageResource[],
  context: Context,
): RelatedPage[] {
  const byId = new Map(pages.map((page) => [page.id, page]));
  const rows = new Map<string, RelatedPage>();
  function add(id: string, kind: RelatedKind, timestamp?: number) {
    const page = byId.get(id);
    if (!page || id === current || page.archived || page.titleMissing || !page.title.trim()) return;
    const at = timestamp ?? page.lastUpdateAtMs ?? undefined;
    const old = rows.get(id);
    if (old && (old.at ?? -1) >= (at ?? -1)) return;
    rows.set(id, { id, title: page.title, kind, at });
  }
  if (parent) add(parent, 'parent');
  for (const child of children) add(child.id, 'child');
  const short = new Map<string, string | undefined>();
  function resolve(key: string) {
    if (byId.has(key)) return key;
    if (!short.has(key)) {
      const number = workNumber(key);
      const matches = pages.filter((page) =>
        number ? page.workNumber === number : page.id.startsWith(key),
      );
      short.set(key, matches.length === 1 ? matches[0]!.id : undefined);
    }
    return short.get(key);
  }
  for (const { target, latest } of resources) {
    if (target.kind !== 'colab') continue;
    const key = prefix(target.href, context);
    const id = key && resolve(key);
    if (id) add(id, latest.chat ? 'chat' : 'comment', latest.at);
  }
  for (const key of links) {
    const id = resolve(key);
    if (id) add(id, 'link');
  }
  return [...rows.values()].sort((a, b) => (b.at ?? -1) - (a.at ?? -1) || (a.id < b.id ? -1 : 1));
}
