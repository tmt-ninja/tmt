import { pageHome } from '@tmt/browser-ui/shell';
import { inShell } from './entry.js';
import {
  addressSelector,
  pageSelector,
  shortLocationPrefix,
  topicSelector,
  validPagePrefix,
  workNumber,
} from './short-links.js';
import { validShellAnchor } from './shell.js';

export const PAGE_LINK_BYTES = 8 * 1024;
export interface PageLinkRequest {
  type: 'colab.render.link';
  renderId: string;
  href: string;
  newTab: boolean;
}

/** Frame identity fences a lifetime, never proof of a genuine link activation. */
export function pageLinkRequest(value: unknown, renderId: string): value is PageLinkRequest {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const v = value as Record<string, unknown>;
  return (
    Object.keys(v).length === 4 &&
    v.type === 'colab.render.link' &&
    v.renderId === renderId &&
    typeof v.href === 'string' &&
    v.href.length <= PAGE_LINK_BYTES &&
    new TextEncoder().encode(v.href).length <= PAGE_LINK_BYTES &&
    typeof v.newTab === 'boolean'
  );
}

/** The app route of a `/page/<prefix>[#anchor]` link and of its older forms, `/p/` and inside the app
 * `/colab/p/`. A topic's code goes to the topic, which asks about a page of the same number too
 * (#9479); only the app opens one. Undefined for any other path, `refused` for a link of that form whose anchor cannot be read. */
export function shortLinkRoute(
  pathname: string,
  hash: string,
  shell = inShell(),
): { prefix: string; route: string; anchor?: string } | 'refused' | undefined {
  // An ID prefix in lower case, or a work number in any case, routed in its canonical form.
  const written = shortLocationPrefix(pathname, shell);
  const topic = shell && written ? topicSelector(written) : undefined;
  const prefix = topic ?? (written && (workNumber(written) ?? written));
  if (!prefix || (!topic && pageSelector(prefix) !== prefix)) return undefined;
  let anchor: string | undefined;
  try {
    anchor = hash ? decodeURIComponent(hash.slice(1)) : undefined;
  } catch {
    return 'refused';
  }
  if (anchor?.startsWith('anchor=')) anchor = anchor.slice(7);
  if (anchor !== undefined && !validShellAnchor(anchor)) return 'refused';
  return {
    prefix,
    route: `/${topic ? 'topics' : 'short'}/${prefix}`,
    ...(anchor ? { anchor } : {}),
  };
}

export type PageLinkTarget =
  | { kind: 'refused' }
  | { kind: 'external'; href: string }
  | { kind: 'internal'; href: string; route: string; anchor?: string; label: string };

const PAGE_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

/** The page link forms remote-channel-v1 names (#7353): `/page/<id>`, `/p/<id>`, `/colab/p/<id>` and the
 * reader entry `/read/<linkId>`, with a page selector or a legacy ID of 4 to 64 characters, with no query or credentials. */
const COLAB_PATH = /^\/(?:(read)|(?:colab\/)?p)\/([A-Za-z0-9_-]{4,64})$/u;

export interface ColabLink {
  origin: string;
  kind: 'page' | 'reader';
  id: string;
  /** A reader link's fragment carries its bearer seed: read its `page=` only, never show it. */
  hash: string;
}

/** A URL in a Colab page link form, on any origin. The form grants nothing: the caller decides
 * whether its origin is this app's or a registered remote's. */
export function colabLink(value: string): ColabLink | undefined {
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return;
  }
  if (url.username || url.password || url.search) return;
  const id = addressSelector(url.pathname);
  if (id) return { origin: url.origin, kind: 'page', id, hash: url.hash };
  const match = COLAB_PATH.exec(url.pathname);
  if (!match) return;
  return { origin: url.origin, kind: match[1] ? 'reader' : 'page', id: match[2]!, hash: url.hash };
}

/** How the link bar prints an outside link: a reader link's fragment, its bearer seed, as `#…`. */
export function shownLink(href: string): { origin: string; rest: string } {
  const url = new URL(href);
  const rest = href.slice(url.origin.length);
  return {
    origin: url.origin,
    rest:
      colabLink(href)?.kind === 'reader' && url.hash
        ? rest.slice(0, rest.indexOf('#')) + '#…'
        : rest,
  };
}

/** Only this trusted base and space may select app navigation; author bases have no role. */
export function classifyPageLink(
  href: string,
  base: string,
  space?: string,
  shell = inShell(),
): PageLinkTarget {
  if (
    !href ||
    href.length > PAGE_LINK_BYTES ||
    new TextEncoder().encode(href).length > PAGE_LINK_BYTES ||
    [...href].some((c) => c.charCodeAt(0) <= 32 || c.charCodeAt(0) === 127 || c === '\\')
  )
    return { kind: 'refused' };
  let url: URL;
  const owner = new URL(base);
  try {
    url = new URL(href, owner);
  } catch {
    return { kind: 'refused' };
  }
  if (url.username || url.password) return { kind: 'refused' };
  if (space !== undefined && url.origin === owner.origin) {
    if (url.search) return { kind: 'refused' };
    const short = shortLinkRoute(url.pathname, url.hash, shell);
    let prefix: string | undefined;
    let route: string | undefined;
    let anchor: string | undefined;
    // The app's own page route inside the shell (`/colab/pages/<id>`, what its router links a
    // page as, a block mention's other page included): the same page whatever the door's scheme,
    // an http loopback door too (#6749). Its fragment names one element of it.
    const own = shell ? /^\/colab\/pages\/([0-9a-f-]+)$/.exec(url.pathname) : null;
    if (short === 'refused') return { kind: 'refused' };
    if (short) {
      ({ prefix, route, anchor } = short);
    } else if (own) {
      if (!PAGE_ID.test(own[1]!)) return { kind: 'refused' };
      try {
        anchor = url.hash ? decodeURIComponent(url.hash.slice(1)) : undefined;
      } catch {
        return { kind: 'refused' };
      }
      prefix = own[1];
      route = `/pages/${own[1]}`;
    } else if (url.pathname === owner.pathname) {
      const fields = new URLSearchParams(url.hash.slice(1));
      const keys = [...fields.keys()].sort().join(',');
      const path = fields.get('path') ?? '';
      const page = path.match(/^\/(pages|short)\/([0-9a-f-]+)$/);
      if (
        (keys !== 'path,space' && keys !== 'anchor,path,space') ||
        fields.get('space') !== space ||
        !page ||
        !validPagePrefix(page[2]) ||
        (page[1] === 'pages' && !PAGE_ID.test(page[2]))
      )
        return { kind: 'refused' };
      prefix = page[2];
      route = path;
      anchor = fields.get('anchor') ?? undefined;
    } else return { kind: 'refused' };
    if (anchor !== undefined && !validShellAnchor(anchor)) return { kind: 'refused' };
    return {
      kind: 'internal',
      href: url.href,
      route,
      ...(anchor ? { anchor } : {}),
      label: `${pageHome}${prefix}${anchor ? `#${anchor}` : ''}`,
    };
  }
  // URL canonicalization accepts legacy numeric IPv4 and expanded IPv6 spellings. The HTTP
  // exception is literal loopback, so inspect an authored authority before normalization too.
  const authority = href.match(/^(?:http:)?\/\/(\[[^\]]+\]|[^:/?#]+)(?::[0-9]+)?(?:[/?#]|$)/i);
  const host = authority ? authority[1].toLowerCase() : owner.hostname;
  const loopback = host === url.hostname && ['localhost', '127.0.0.1', '[::1]'].includes(host);
  return url.protocol === 'https:' || (url.protocol === 'http:' && loopback)
    ? { kind: 'external', href: url.href }
    : { kind: 'refused' };
}
