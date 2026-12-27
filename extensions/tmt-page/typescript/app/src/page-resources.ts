import { digest, text } from '@tmt/colab-client';
import { autolinks } from './blocks.js';
import { conversationRecordKey } from './conversation-record-key.js';
import { parseMarkdown, type Block, type Inline } from './markdown.js';
import { classifyPageLink, colabLink } from './page-link-request.js';
import { blockReferenceRanges, type ReplyBlockScope } from './reply-block-references.js';
import { conversationAsks } from './thread-store.js';
import {
  byGuest,
  guestName,
  isChatThread,
  type CommentView,
  type DiscussionRef,
} from './thread-records.js';
import type { PageView } from './transport.js';

export type ResourceGroup = 'github' | 'colab' | 'attachment' | 'other';

export interface ResourceOccurrence {
  readonly chat: boolean;
  readonly thread?: DiscussionRef;
  readonly recordKey: string;
  readonly author: string;
  readonly at: number;
}

type LinkTarget = {
  readonly kind: 'url' | 'colab';
  readonly href: string;
};

type AttachmentTarget = {
  readonly kind: 'attachment';
  readonly descriptor: NonNullable<CommentView['attachments']>[number];
  readonly message: DiscussionRef;
  readonly revision: string;
};

export interface PageResource {
  readonly key: string;
  readonly group: ResourceGroup;
  readonly title: string;
  readonly target: LinkTarget | AttachmentTarget;
  readonly first: ResourceOccurrence;
  readonly latest: ResourceOccurrence;
}

interface ResourceContext {
  readonly base: string;
  readonly space: string;
  readonly page: string;
  readonly shell: boolean;
  readonly hrefForPage: (id: string, anchor?: string) => string;
  readonly blockScope?: ReplyBlockScope;
}

type Candidate = Omit<PageResource, 'key' | 'first' | 'latest'> & { identity: string };

const ID = '[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}';
const COLAB_TOKEN = new RegExp(
  `(?:^|[\\s(])colab://(?:(page)/(${ID})|(block)/(${ID})/(${ID}))(?=$|[\\s).,;!?])`,
  'gu',
);

function inlineTitle(children: readonly Inline[]): string {
  return children
    .map((node) => ('value' in node ? node.value : inlineTitle(node.children)))
    .join('');
}

/** The portable key only canonicalizes ordinary ASCII DNS hosts. Navigation still uses the
 * classified browser href, separately from what is hashed. */
function webResourceIdentity(authoredHref: string): string {
  const match = /^(https?):\/\/([A-Za-z0-9.-]+)(?::([0-9]+))?([/?#][^]*)?$/iu.exec(authoredHref);
  if (!match) return authoredHref;
  const scheme = match[1]!.toLowerCase();
  const host = match[2]!.toLowerCase();
  const labels = host.replace(/\.$/u, '').split('.');
  if (
    !labels.every((label) => /^[a-z0-9-]+$/u.test(label) && !label.startsWith('xn--')) ||
    /^(?:[0-9]+|0x[0-9a-f]*)$/u.test(labels.at(-1)!)
  )
    return authoredHref;
  const port = match[3] === undefined ? undefined : Number(match[3]);
  const authority =
    port === undefined || port === (scheme === 'http' ? 80 : 443) ? host : `${host}:${port}`;
  const rest = match[4] ?? '';
  const delimiter = rest.search(/[?#]/u);
  const suffix = delimiter === -1 ? '' : rest.slice(delimiter);
  const path = (delimiter === -1 ? rest : rest.slice(0, delimiter)) || '/';
  const segments = path.slice(1).split('/');
  const normalized: string[] = [];
  for (const [index, segment] of segments.entries()) {
    const dots = segment.replace(/%2e/giu, '.');
    if (dots !== '.' && dots !== '..') {
      normalized.push(segment);
      continue;
    }
    if (dots === '..') normalized.pop();
    if (index === segments.length - 1) normalized.push('');
  }
  return `${scheme}://${authority}/${normalized.join('/')}${suffix}`;
}

function links(body: string, context: ResourceContext): Candidate[] {
  // The rail count and related pages need this index even with Resources closed. Every
  // supported URL or citation contains a literal :// or a page path before Markdown parsing.
  if (!body.includes('://') && !/\/(?:page|p)\//iu.test(body)) return [];
  const found: Candidate[] = [];
  const classify = (raw: string) => {
    if (/[\s\p{Cc}\\]/u.test(raw) || !/^(?:https?:\/\/|\/(?:page|(?:colab\/)?p)\/)/iu.test(raw))
      return { kind: 'refused' } as const;
    // A reader link is a bearer credential, not a resource: its seed never enters a row (#7354).
    if (colabLink(raw)?.kind === 'reader') return { kind: 'refused' } as const;
    return classifyPageLink(raw, context.base, context.space, context.shell);
  };
  const add = (raw: string, title?: string, authoredHref = raw) => {
    const target = classify(raw);
    if (target.kind === 'refused') return;
    if (target.kind === 'internal') {
      const prefix = target.route.split('/').at(-1)!;
      const id = context.page.startsWith(prefix) ? context.page : prefix;
      found.push({
        identity: JSON.stringify([context.space, id, target.anchor ?? '']),
        group: 'colab',
        title: title?.trim() || target.label,
        target: { kind: 'colab', href: target.href },
      });
      return;
    }
    const url = new URL(target.href);
    found.push({
      identity: webResourceIdentity(authoredHref),
      group:
        url.hostname === 'github.com' &&
        /^\/[^/]+\/[^/]+\/(pull|issues)\/\d+(?:\/|$)/u.test(url.pathname)
          ? 'github'
          : 'other',
      title: title?.trim() || url.href,
      target: { kind: 'url', href: url.href },
    });
  };
  const inlines = (nodes: readonly Inline[]) => {
    for (const node of nodes) {
      switch (node.kind) {
        case 'text':
          if (context.blockScope)
            for (const { reference } of blockReferenceRanges(node.value, context.blockScope))
              add(context.hrefForPage(context.page, `block-${reference.blockId}`), reference.label);
          for (const token of node.value.matchAll(COLAB_TOKEN)) {
            const page = token[2] ?? token[4]!;
            const block = token[5];
            add(context.hrefForPage(page, block ? `block-${block}` : undefined));
          }
          for (const link of autolinks(node.value)) add(link.value);
          break;
        case 'link':
          add(node.href, inlineTitle(node.children), node.authoredHref);
          break;
        case 'strong':
        case 'emphasis':
          inlines(node.children);
          break;
      }
    }
  };
  const blocks = (nodes: readonly Block[]) => {
    for (const node of nodes) {
      if (node.kind === 'paragraph' || node.kind === 'heading') inlines(node.children);
      if (node.kind === 'table') for (const row of [node.head, ...node.rows]) row.forEach(inlines);
      if (node.kind === 'quote') blocks(node.children);
      if (node.kind === 'list') for (const item of node.items) blocks(item.blocks);
    }
  };
  blocks(
    parseMarkdown(body, new URL(context.base).origin, {
      outsideLinks: true,
      shell: context.shell,
      classifyLink: (href) => {
        if (href.length > 2048) return { kind: 'none' };
        const target = classify(href);
        if (target.kind === 'refused') return { kind: 'none' };
        return { kind: target.kind === 'internal' ? 'page' : 'outside', href };
      },
    }),
  );
  return found;
}

function compareOccurrences(a: ResourceOccurrence, b: ResourceOccurrence): number {
  return a.at - b.at || (a.recordKey < b.recordKey ? -1 : a.recordKey > b.recordKey ? 1 : 0);
}

/** Index only admitted conversation records for the currently open page. Rebuilding on edits and
 * deletes also recomputes provenance. This projection stores no occurrence history. */
export async function projectPageResources(
  view: Pick<PageView, 'threads' | 'asks'>,
  context: ResourceContext,
): Promise<PageResource[]> {
  const index = new Map<string, Omit<PageResource, 'key'>>();
  const add = ({ identity, ...candidate }: Candidate, occurrence: ResourceOccurrence) => {
    const key = `${candidate.target.kind}:${identity}`;
    const previous = index.get(key);
    const first =
      previous && compareOccurrences(previous.first, occurrence) <= 0 ? previous.first : occurrence;
    if (previous && compareOccurrences(previous.latest, occurrence) >= 0)
      index.set(key, { ...previous, first });
    else index.set(key, { ...candidate, first, latest: occurrence });
  };
  for (const thread of view.threads ?? []) {
    if (thread.deleted || thread.pageId !== context.page || thread.spaceId !== context.space)
      continue;
    const chat = isChatThread(thread);
    const messages = thread.comments.filter((comment) => !comment.deleted);
    for (const comment of messages) {
      const occurrence = {
        chat,
        thread: thread.ref,
        recordKey: conversationRecordKey('comment', comment.ref.writer, comment.messageId),
        author: byGuest(comment) ? guestName(comment.deviceName) : comment.deviceName,
        at: Number(comment.at),
      };
      for (const match of links(comment.body, context)) add(match, occurrence);
      for (const descriptor of comment.attachments ?? [])
        add(
          {
            identity: descriptor.attachmentId,
            group: 'attachment',
            title: descriptor.filename,
            target: {
              kind: 'attachment',
              descriptor,
              message: { writer: comment.ref.writer, id: comment.messageId },
              revision: comment.revision,
            },
          },
          occurrence,
        );
    }
    for (const ask of conversationAsks(thread, view.asks ?? [])) {
      if (!ask.reply || ask.thread !== thread.threadId) continue;
      const occurrence = {
        chat,
        thread: thread.ref,
        recordKey: conversationRecordKey('reply', ask.writer, ask.operationId),
        author: ask.agentName,
        at: ask.issuedAt,
      };
      for (const match of links(ask.reply, context)) add(match, occurrence);
    }
  }
  for (const ask of view.asks ?? []) {
    if (ask.thread || ask.intentOnly) continue;
    const body = ask.deliveredMessage ?? ask.message;
    for (const match of links(body, context))
      add(match, {
        chat: true,
        recordKey: conversationRecordKey('ask', ask.writer, ask.operationId),
        author: ask.deviceName,
        at: ask.issuedAt,
      });
    if (ask.reply)
      for (const match of links(ask.reply, context))
        add(match, {
          chat: true,
          recordKey: conversationRecordKey('reply', ask.writer, ask.operationId),
          author: ask.agentName,
          at: ask.issuedAt,
        });
  }
  const rows = await Promise.all(
    [...index].map(async ([identity, resource]) => {
      const separator = identity.indexOf(':');
      const bytes = await digest(text(identity.slice(separator + 1)));
      const hash = Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
      return { ...resource, key: `${resource.target.kind}:${hash}` };
    }),
  );
  return rows.sort((a, b) => compareOccurrences(b.latest, a.latest));
}
