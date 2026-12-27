import { useRouter } from '@tanstack/react-router';
import {
  DividerBlock,
  HeadingBlock,
  ListItemBlock,
  QuoteBlock,
  TableBlock,
  TextBlock,
} from '@tmt/browser-ui/blocks';
import { Fragment, useContext, useMemo, useRef, type ReactNode } from 'react';
import {
  classifyHref,
  markdownLine,
  parseMarkdown,
  type Block,
  type Inline,
  type PhrasingInline,
} from '../markdown.js';
import { OutsideLinkContext } from '../page-link-bar.js';
import { shortLinkRoute } from '../page-link-request.js';
import { useScrollEdges } from '../scroll-edges.js';
import { text } from '../strings.js';
import { MessageText } from './message-text.js';
import './markdown-text.css';

/** A comment or Chat body as the safe Markdown subset (#4112). It builds React elements from the
 * parsed tree, so an author's text is never markup; mentions still become chips in the text. Each
 * block wears the page's own block parts (#7113), so a message reads like a Colab page. */
export function MarkdownText({
  value,
  tree: suppliedTree,
  names = [],
  className = '',
  origin,
  description = false,
  ...attributes
}: {
  value: string;
  tree?: readonly Block[];
  /** A question's description (#7452): paragraphs and lists, with code, bold, italic and links. */
  description?: boolean;
  names?: readonly string[];
  className?: string;
  /** The app's origin, for same-space links; the document's own unless a test supplies one. */
  origin?: string;
  'data-testid'?: string;
  'data-empty'?: boolean;
}) {
  const outside = useContext(OutsideLinkContext);
  const here = origin ?? location.origin;
  const tree = useMemo(
    () =>
      suppliedTree ??
      parseMarkdown(value, here, {
        ...(outside && { outsideLinks: true }),
        ...(description && { description }),
      }),
    [value, here, suppliedTree, outside, description],
  );
  const context = { names, origin: here, outside };
  return (
    <div {...attributes} className={`markdown-body ${className}`}>
      {blocksOf(tree, context, 0)}
    </div>
  );
}

interface Context {
  names: readonly string[];
  origin: string;
  /** The page's link bar for an outside URL; undefined keeps the URL as inert text. */
  outside?: (href: string, trigger: HTMLElement) => void;
}

// Blank lines between blocks stay in the text (hidden by the layout), so selecting and copying a body
// keeps its paragraphs apart.
/** A body as one line of phrasing inside the caller's own element (a preview: a notification, an
 * answered strip): strong, emphasis and inline code only, with no blocks, no links and no wrapper.
 * Mentions still become chips. */
export function InlineMarkdownText({
  value,
  names = [],
  origin,
}: {
  value: string;
  names?: readonly string[];
  origin?: string;
}) {
  const here = origin ?? location.origin;
  const line = useMemo(() => markdownLine(value, here), [value, here]);
  return phrasing(line, names);
}
function phrasing(nodes: readonly PhrasingInline[], names: readonly string[]): ReactNode {
  return nodes.map((node, index) => {
    switch (node.kind) {
      case 'text':
        return <MessageText key={index} value={node.value} names={names} />;
      case 'code':
        return (
          <code key={index} className="tmt-block-inline-code">
            {node.value}
          </code>
        );
      case 'strong':
        return <strong key={index}>{phrasing(node.children, names)}</strong>;
      case 'emphasis':
        return <em key={index}>{phrasing(node.children, names)}</em>;
    }
  });
}

// `nesting` is how many lists hold the block, for the page's marker shape at each level.
function blocksOf(blocks: readonly Block[], context: Context, nesting: number): ReactNode {
  return blocks.map((block, index) => (
    <Fragment key={index}>
      {index > 0 && '\n\n'}
      {blockOf(block, context, nesting)}
    </Fragment>
  ));
}
function blockOf(block: Block, context: Context, nesting: number): ReactNode {
  switch (block.kind) {
    case 'paragraph':
      return <TextBlock>{inlines(block.children, context)}</TextBlock>;
    case 'heading':
      // A page has two heading sizes: `#` and `##` take the larger one.
      return (
        <HeadingBlock level={block.level === 3 ? 3 : 2}>
          {inlines(block.children, context)}
        </HeadingBlock>
      );
    case 'code':
      return <MarkdownCode value={block.value} />;
    case 'divider':
      return <DividerBlock />;
    case 'quote':
      return <QuoteBlock>{blocksOf(block.children, context, nesting)}</QuoteBlock>;
    case 'list': {
      const indent = Math.min(nesting, 2) as 0 | 1 | 2;
      const items = block.items.map((item, index) => (
        <ListItemBlock
          key={index}
          as="li"
          marker={block.ordered ? 'number' : 'bullet'}
          number={item.number}
          indent={block.ordered ? 0 : indent}
        >
          {blocksOf(item.blocks, context, nesting + 1)}
        </ListItemBlock>
      ));
      return block.ordered ? <ol start={block.items[0]?.number}>{items}</ol> : <ul>{items}</ul>;
    }
    case 'table':
      return (
        <TableBlock
          label={text.markdownTable}
          columns={block.head.map((cell) => ({ name: inlines(cell, context) }))}
          rows={block.rows.map((row) => row.map((cell) => inlines(cell, context)))}
        />
      );
  }
}
function MarkdownCode({ value }: { value: string }) {
  const box = useRef<HTMLDivElement>(null);
  useScrollEdges(box, 'pre', value);
  return (
    <div ref={box} data-slot="code-block" className="tmt-block-code">
      <pre className="tmt-block-code-body" data-wrap="false">
        <code>{value}</code>
      </pre>
    </div>
  );
}

function inlines(nodes: readonly Inline[], context: Context): ReactNode {
  return nodes.map((node, index) => {
    switch (node.kind) {
      case 'text':
        return <MessageText key={index} value={node.value} names={context.names} />;
      case 'code':
        return (
          <code key={index} className="tmt-block-inline-code">
            {node.value}
          </code>
        );
      case 'strong':
        return <strong key={index}>{inlines(node.children, context)}</strong>;
      case 'emphasis':
        return <em key={index}>{inlines(node.children, context)}</em>;
      case 'link': {
        const children = inlines(node.children, context);
        if (classifyHref(node.href, context.origin).kind !== 'outside')
          return (
            <PageLink key={index} href={node.href}>
              {children}
            </PageLink>
          );
        // An outside URL never opens from here (#4083): the page's link bar shows it whole and
        // opens it only when the person confirms. With no bar, the words and then the URL.
        if (!context.outside)
          return (
            <Fragment key={index}>
              {children}
              {` (${node.authoredHref ?? node.href})`}
            </Fragment>
          );
        const open = context.outside;
        return (
          <button
            key={index}
            type="button"
            className="tmt-block-link markdown-outside-link"
            title={node.href}
            onClick={(event) => open(node.href, event.currentTarget)}
          >
            {children}
          </button>
        );
      }
    }
  });
}

/** A link to a page of this space. A plain click opens it in the app, like a page link in the page
 * (#4091); a modified or middle click stays the browser's own. */
export function PageLink({
  href,
  children,
  className = 'tmt-block-link',
  ...attributes
}: {
  href: string;
  children: ReactNode;
  className?: string;
  'data-page-reference'?: string;
}) {
  const router = useRouter({ warn: false });
  return (
    <a
      {...attributes}
      className={className}
      href={href}
      onClick={(event) => {
        if (
          !router ||
          !event.nativeEvent.isTrusted ||
          event.defaultPrevented ||
          event.button !== 0 ||
          event.metaKey ||
          event.ctrlKey ||
          event.shiftKey ||
          event.altKey
        )
          return;
        const url = new URL(href, location.href);
        const link = shortLinkRoute(url.pathname, url.hash);
        if (!link || link === 'refused') return;
        event.preventDefault();
        void router.navigate({
          to: link.route,
          search: link.anchor ? { anchor: link.anchor } : {},
        });
      }}
    >
      {children}
    </a>
  );
}
