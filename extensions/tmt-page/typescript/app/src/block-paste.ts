import { linkHref } from '@tmt/browser-ui/blocks';
import {
  autolinks,
  BLOCK_TEXT_BYTES,
  keepsProp,
  richType,
  type Mark,
  validMarkValue,
} from './blocks.js';
import { type BlockOp, type BlockType, PAGE_PARENT } from './block-model.js';
import { insertBlock, MAX_INDENT, newTopics, topicLink } from './block-ops.js';
import type { BlockTree } from './block-tree.js';
import { parseMarkdown, type Block, type Inline } from './markdown.js';
import { inlineMarkdown } from './block-markdown.js';

/** One block a paste makes: its type, text, marks (code-point offsets) and props. */
export interface PastedBlock {
  type: Extract<
    BlockType,
    'paragraph' | 'heading' | 'list' | 'todo' | 'code' | 'callout' | 'quote' | 'topic'
  >;
  text: string;
  marks: Mark[];
  props?: Record<string, unknown>;
  /** It is in the topic before it. */
  inside?: true;
  /** The topic that was copied, or cut `from` a page (#9479). */
  topic?: { id: string; cut: boolean; from?: string };
  /** How many of that topic's blocks the clipboard does not hold, also where it is a heading. */
  left?: number;
}

/** The blocks that a paste into a text block makes, however many they are, or none: the editor's
 * own paste (one paragraph of text, a link, or nothing structured). */
export type Paste = { blocks: PastedBlock[] } | undefined;

const HEADINGS: Record<string, number> = { H1: 2, H2: 2, H3: 3, H4: 3, H5: 3, H6: 3 };
const BLOCK_TAGS = new Set(['P', 'DIV', 'LI', 'PRE', 'BLOCKQUOTE', 'SECTION', 'ARTICLE', 'TR']);
const DROPPED = new Set([
  'SCRIPT',
  'STYLE',
  'TEMPLATE',
  'NOSCRIPT',
  'HEAD',
  'TITLE',
  'META',
  'LINK',
]);
const INLINE_MARKS: Record<string, Mark['mark']> = {
  B: 'bold',
  STRONG: 'bold',
  I: 'italic',
  EM: 'italic',
  CODE: 'code',
  S: 'strike',
  DEL: 'strike',
  STRIKE: 'strike',
  U: 'underline',
  // A highlighter's mark is the yellow highlight; a colour from another app's CSS is not kept.
  MARK: 'highlight',
};

/** The settings a copied text block carries beside its text (`block-copy.ts`). A to-do's thread
 * stays with the to-do it was made for, and a topic's code comes from its own block: the page
 * refuses it on another. */
export const KEPT_PROPS: Readonly<Partial<Record<string, readonly string[]>>> = {
  paragraph: ['tone'],
  heading: ['level', 'topic'],
  list: ['style', 'indent'],
  todo: ['checked', 'assignee', 'due', 'indent'],
  callout: ['tone', 'label', 'heading'],
  quote: [],
  code: ['language', 'filename'],
};

/** The block a TMT page wrote as `node`, without its text. Any page can write these attributes, so
 * only a type and settings that such a block may have are taken. */
function ownBlock(node: Element): PastedBlock | undefined {
  const type = node.getAttribute('data-tmt-block') ?? '';
  if (!Object.hasOwn(KEPT_PROPS, type)) return undefined;
  let given: unknown;
  try {
    given = JSON.parse(node.getAttribute('data-tmt-props') ?? '{}');
  } catch {
    // Not ours: the block goes in without settings.
  }
  const values = new Map(Object.entries(given && typeof given === 'object' ? given : {}));
  const props = Object.fromEntries(
    KEPT_PROPS[type]!.filter((name) => keepsProp(type, name, values.get(name))).map((name) => [
      name,
      values.get(name),
    ]),
  );
  // The page takes any day up to 31; a date that no month has is not one (#9191).
  if (typeof props.due === 'string') {
    const [year, month, day] = props.due.split('-').map(Number);
    if (day! > new Date(Date.UTC(year!, month!, 0)).getUTCDate()) delete props.due;
  }
  // Only an H2 is a topic.
  if ((props.level ?? 2) !== 2) delete props.topic;
  return {
    type: type as PastedBlock['type'],
    text: '',
    marks: [],
    ...(Object.keys(props).length && { props }),
  };
}

/** A line feed and a tab are the only control characters a block's text keeps. */
const clean = (text: string) =>
  [...text]
    .filter((char) => {
      const code = char.codePointAt(0)!;
      return char === '\n' || char === '\t' || (code >= 0x20 && code !== 0x7f);
    })
    .join('');

/** Pasted plain text as a block holds it. */
export const plainText = (text: string) => clean(text.replace(/\r\n?/g, '\n'));

/**
 * What pasting `html` or `text` into a block of `into`'s type makes (#6742). HTML is parsed into an
 * inert document (nothing in it loads or runs): headings, list items, paragraphs and preformatted
 * text become blocks; bold, italic, code, strike, underline, a highlighter's `<mark>` and
 * http(s)/mailto links stay as marks; anything else pastes as its text, and an element with a `src`
 * (an image, a frame) is dropped. Plain text splits into paragraphs at blank lines; a single line
 * feed stays inside its block, and its inline Markdown becomes marks (#7218). Bare http(s) URLs in
 * the text become links (#7202). A plain block (code, a diagram's source), or one paragraph of plain
 * text with no URL, is left to the editor's own paste. Text longer than a block holds goes on in
 * the next paragraph (`split`); `beside` is what stays before and after the paste in its block.
 */
export function pasted(
  into: BlockType,
  html: string,
  text: string,
  beside: { before: string; after: string } = { before: '', after: '' },
): Paste {
  if (!richType(into)) return undefined;
  if (!html.trim() && !text.trim()) return undefined;
  const found = html.trim() ? fromHtml(html) : fromText(text);
  const plain = !html.trim();
  const source = plainText(text);
  // Plain text's inline Markdown converts once: a list's items through the list parser, other
  // text through the blocks' own rule (`fromText`, and the one paragraph here).
  const one: PastedBlock = { type: 'paragraph', text: source, marks: [] };
  const blocks = split((found ?? [plain ? markdowned(one) : one]).map(linked), beside);
  // One plain paragraph is the editor's own paste: it keeps today's caret and undo. Text whose
  // Markdown escapes were taken out is not that paragraph any more.
  const [first] = blocks;
  if (
    blocks.length === 1 &&
    first!.type === 'paragraph' &&
    !first!.marks.length &&
    !first!.props &&
    (!plain || found || first!.text === source)
  )
    return undefined;
  return { blocks };
}

/** The bytes of a code point in UTF-8. */
const bytesOf = (char: string) => {
  const code = char.codePointAt(0)!;
  return code < 0x80 ? 1 : code < 0x800 ? 2 : code < 0x10000 ? 3 : 4;
};
const size = (chars: readonly string[]) => chars.reduce((sum, char) => sum + bytesOf(char), 0);
const SENTENCE_END = /[.!?…。！？]/u;
const CLOSER = /["'”’»)\]」』）】]/u;
/** What belongs to the character before it. */
const JOINED = /\p{M}|\u200d/u;

/** How many of `chars` go into a block with room for `room` bytes: up to the last sentence end or
 * line feed, else the last white space, else as many as fit; none when a `shared` block has no room for
 * a whole word. */
function cut(chars: readonly string[], room: number, shared: boolean): number {
  let bytes = 0;
  let fits = 0;
  let sentence = 0;
  let space = 0;
  let ended = false;
  for (; fits < chars.length; fits++) {
    const char = chars[fits]!;
    bytes += bytesOf(char);
    if (bytes > room) break;
    if (/\s/u.test(char)) {
      space = fits + 1;
      if (ended || char === '\n') sentence = space;
    } else if (/[。！？]/u.test(char)) sentence = fits + 1;
    else if (CLOSER.test(char) && sentence === fits) sentence = fits + 1;
    ended = SENTENCE_END.test(char) || (ended && (CLOSER.test(char) || /\s/u.test(char)));
  }
  if (sentence || space || shared) return sentence || space;
  let at = fits;
  while (at > 0 && (JOINED.test(chars[at] ?? '') || chars[at - 1] === '\u200d')) at--;
  return at || fits;
}

/** `blocks` with each text that a block cannot hold going on in paragraphs after it, every
 * character kept. Code stays whole: the paste of a longer one is refused. */
function split(
  blocks: readonly PastedBlock[],
  { before, after }: { before: string; after: string },
): PastedBlock[] {
  const head = size([...before]);
  const tail = size([...after]);
  return blocks.flatMap((block, index) => {
    if (block.type === 'code') return [block];
    const chars = [...block.text];
    const parts: PastedBlock[] = [];
    let from = 0;
    let left = size(chars);
    for (;;) {
      const room = BLOCK_TEXT_BYTES - (index === 0 && !parts.length ? head : 0);
      const last = left <= room - (index === blocks.length - 1 ? tail : 0);
      if (last && !parts.length) return [block];
      const rest = chars.slice(from);
      // A whole rest that only the text after the paste does not fit beside leaves one part more.
      const count = last ? rest.length : cut(rest, room, !index && !parts.length && head > 0);
      const to = from + count;
      parts.push({
        ...(parts.length
          ? { type: 'paragraph' as const, ...((block.inside || block.topic) && { inside: true }) }
          : block),
        text: rest.slice(0, count).join(''),
        marks: block.marks.flatMap((mark) =>
          mark.from < to && mark.to > from
            ? [
                {
                  ...mark,
                  from: Math.max(mark.from, from) - from,
                  to: Math.min(mark.to, to) - from,
                },
              ]
            : [],
        ),
      });
      if (last) return parts;
      left -= size(rest.slice(0, count));
      from = to;
    }
  });
}

/** A block of plain text with its inline Markdown as marks, except in code (#7218). */
function markdowned(block: PastedBlock): PastedBlock {
  if (block.type === 'code') return block;
  const { s, marks } = inlineMarkdown(block.text, block.marks);
  return s === block.text && marks.length === block.marks.length
    ? block
    : { ...block, text: s, marks };
}

/** A block with its bare URLs linked, except in code. */
function linked(block: PastedBlock): PastedBlock {
  if (block.type === 'code') return block;
  const links = autolinks(block.text, block.marks);
  if (!links.length) return block;
  const marks = [...block.marks, ...links.map((link) => ({ ...link, mark: 'link' as const }))];
  return { ...block, marks };
}

function fromText(text: string): PastedBlock[] | undefined {
  const source = plainText(text);
  const markdown = parseMarkdown(source, globalThis.location?.origin ?? '', {
    thematicBreaks: false,
    document: true,
  });
  if (markdown.some((block) => block.kind === 'list')) {
    const list = fromMarkdownLists(markdown);
    if (list) return list;
  }
  const parts = source
    .split(/\n[ \t]*\n+/)
    .map((part) => part.replace(/^\n+|\n+$/g, ''))
    .filter((part) => part.trim());
  return parts.length > 1
    ? parts.map((part) => markdowned({ type: 'paragraph', text: part, marks: [] }))
    : undefined;
}

function fromMarkdownLists(tree: Block[]): PastedBlock[] | undefined {
  const out: PastedBlock[] = [];
  const paragraph = (children: Inline[]): PastedBlock => {
    const block: PastedBlock = { type: 'paragraph', text: '', marks: [] };
    let length = 0;
    const append = (part: Inline) => {
      const from = length;
      if ('value' in part) {
        block.text += part.value;
        length += [...part.value].length;
      } else {
        part.children.forEach(append);
      }
      if (from === length || part.kind === 'text') return;
      if (part.kind === 'link') {
        const value = linkHref(part.href);
        if (value) block.marks.push({ from, to: length, mark: 'link', value });
      } else {
        const mark = part.kind === 'strong' ? 'bold' : part.kind === 'emphasis' ? 'italic' : 'code';
        block.marks.push({ from, to: length, mark });
      }
    };
    children.forEach(append);
    return block;
  };
  const list = (block: Extract<Block, { kind: 'list' }>, indent: number): boolean => {
    for (const item of block.items) {
      const [head, ...rest] = item.blocks;
      if (head?.kind !== 'paragraph') return false;
      const value = paragraph(head.children);
      value.type = 'list';
      value.props = { style: block.ordered ? 'number' : 'bullet', ...(indent > 0 && { indent }) };
      out.push(value);
      for (const child of rest) {
        // Only list descendants carry indentation in the block model.
        if (child.kind !== 'list' || !list(child, Math.min(indent + 1, MAX_INDENT))) return false;
      }
    }
    return true;
  };
  for (const block of tree) {
    if (block.kind === 'list') {
      if (!list(block, 0)) return undefined;
    } else if (block.kind === 'paragraph') {
      out.push(paragraph(block.children));
    } else if (block.kind === 'heading') {
      // A page has two heading sizes: `#` and `##` take the larger one, as a message draws them.
      out.push({
        ...paragraph(block.children),
        type: 'heading',
        props: { level: block.level === 3 ? 3 : 2 },
      });
    } else {
      return undefined;
    }
  }
  return out;
}

/** The mark an element puts on its text: a color is one of the palette's, or a plain highlight. */
function drawnMark(node: Element): Pick<Mark, 'mark' | 'value'> | undefined {
  const mark = INLINE_MARKS[node.tagName];
  const color = node.getAttribute(`data-tmt-${mark ?? 'color'}`);
  if (mark && mark !== 'highlight') return { mark };
  if (validMarkValue('color', color)) return { mark: mark ?? 'color', value: color! };
  return mark && { mark, value: 'yellow' };
}

function fromHtml(html: string): PastedBlock[] | undefined {
  if (typeof DOMParser !== 'function') return undefined;
  const doc = new DOMParser().parseFromString(html, 'text/html');
  const blocks: PastedBlock[] = [];
  let open: PastedBlock | undefined;
  /** The open block came from a TMT page: its spaces are its text, and it may be empty. */
  let own = false;
  const close = () => {
    if (open && own) blocks.push({ ...open, marks: mergeMarks(open.marks) });
    else if (open && open.text.trim()) {
      trimBlock(open);
      blocks.push(open);
    }
    open = undefined;
    own = false;
  };
  const start = (block: PastedBlock) => {
    close();
    open = block;
  };
  type Drawn = Pick<Mark, 'mark' | 'value'>;
  const inline = (node: Node, marks: readonly Drawn[], href: string | undefined) => {
    if (node.nodeType === Node.TEXT_NODE) {
      open ??= { type: 'paragraph', text: '', marks: [] };
      const value = clean(node.textContent ?? '').replace(/[\s ]+/g, (space) =>
        own || open!.type === 'code' ? space : space.includes(' ') ? ' ' : ' ',
      );
      if (!value) return;
      const from = [...open.text].length;
      open.text += value;
      const to = [...open.text].length;
      if (open.type !== 'code') {
        for (const mark of marks) open.marks.push({ from, to, ...mark });
        if (href) open.marks.push({ from, to, mark: 'link', value: href });
      }
      return;
    }
    if (!(node instanceof Element)) return;
    const tag = node.tagName;
    if (DROPPED.has(tag) || node.hasAttribute('src')) return;
    if (tag === 'BR') {
      if (open) open.text += '\n';
      return;
    }
    // A table row is a paragraph with its cells apart, so it stays readable.
    if ((tag === 'TD' || tag === 'TH') && node.previousElementSibling && open?.text)
      open.text += ' | ';
    const topic = node.getAttribute('data-tmt-topic');
    if (topic !== null) {
      close();
      const first = blocks.length;
      for (const child of node.childNodes) inline(child, marks, href);
      close();
      const [title, ...rest] = blocks.splice(first);
      if (!title) return;
      const { props: _props, inside: _inside, ...own } = title;
      const left = Number(node.getAttribute('data-tmt-left'));
      const from = node.getAttribute('data-tmt-cut');
      blocks.push(
        {
          ...own,
          type: 'topic',
          topic: {
            id: topic,
            cut: node.hasAttribute('data-tmt-cut'),
            ...(from && { from }),
          },
          ...(left > 0 && { left }),
        },
        ...rest.map((one) => ({ ...flat(one), inside: true as const })),
      );
      return;
    }
    const block = ownBlock(node);
    if (block) {
      start(block);
      own = true;
      for (const child of node.childNodes) inline(child, marks, href);
      close();
      return;
    }
    const level = HEADINGS[tag];
    if (level) {
      start({ type: 'heading', text: '', marks: [], props: { level } });
      for (const child of node.childNodes) inline(child, marks, href);
      close();
      return;
    }
    if (tag === 'PRE') {
      start({ type: 'code', text: '', marks: [] });
      open!.text = clean(node.textContent ?? '').replace(/\n$/, '');
      close();
      return;
    }
    if (tag === 'LI') {
      const box = Array.from(node.querySelectorAll('input[type="checkbox"]')).find(
        (input) => input.closest('li') === node,
      );
      const ordered = node.parentElement?.tagName === 'OL';
      let indent = 0;
      for (
        let outer = node.parentElement?.closest('li');
        outer && indent < MAX_INDENT;
        outer = outer.parentElement?.closest('li')
      ) {
        indent++;
      }
      const depth = indent > 0 ? { indent } : {};
      start(
        box
          ? {
              type: 'todo',
              text: '',
              marks: [],
              ...((indent > 0 || box.hasAttribute('checked')) && {
                props: { ...depth, ...(box.hasAttribute('checked') && { checked: true }) },
              }),
            }
          : {
              type: 'list',
              text: '',
              marks: [],
              props: { ...depth, style: ordered ? 'number' : 'bullet' },
            },
      );
      for (const child of node.childNodes) {
        // A nested list is its own items, after this one.
        if (child instanceof Element && (child.tagName === 'UL' || child.tagName === 'OL')) {
          close();
          inline(child, marks, href);
        } else inline(child, marks, href);
      }
      close();
      return;
    }
    if (BLOCK_TAGS.has(tag) && !node.closest('li')) {
      close();
      for (const child of node.childNodes) inline(child, marks, href);
      close();
      return;
    }
    const mark = drawnMark(node);
    const link = tag === 'A' ? linkHref(node.getAttribute('href') ?? undefined) : undefined;
    for (const child of node.childNodes)
      inline(
        child,
        mark && !marks.some((one) => one.mark === mark.mark) ? [...marks, mark] : marks,
        link ?? href,
      );
  };
  for (const child of doc.body.childNodes) inline(child, [], undefined);
  close();
  return blocks.length ? blocks : undefined;
}

/** Leading and trailing spaces of a block go, and its marks follow the text that stays. */
function trimBlock(block: PastedBlock) {
  if (block.type === 'code') return;
  const scalars = [...block.text];
  let start = 0;
  let end = scalars.length;
  while (start < end && /[ \n]/.test(scalars[start]!)) start++;
  while (end > start && /[ \n]/.test(scalars[end - 1]!)) end--;
  block.text = scalars.slice(start, end).join('');
  block.marks = mergeMarks(
    block.marks
      .map((mark) => ({
        ...mark,
        from: Math.max(mark.from, start) - start,
        to: Math.min(mark.to, end) - start,
      }))
      .filter((mark) => mark.from < mark.to),
  );
}

/** Runs of one mark (and one link target) that touch become one. */
function mergeMarks(marks: Mark[]): Mark[] {
  const out: Mark[] = [];
  for (const mark of [...marks].sort((a, b) => a.from - b.from)) {
    const last = [...out]
      .reverse()
      .find((run) => run.mark === mark.mark && run.value === mark.value);
    if (last && last.to >= mark.from) last.to = Math.max(last.to, mark.to);
    else out.push({ ...mark });
  }
  return out.sort((a, b) => a.from - b.from || a.mark.localeCompare(b.mark));
}

/** A pasted topic where none can be: a heading. */
export function flat({ topic, inside: _inside, ...block }: PastedBlock): PastedBlock {
  return topic ? { ...block, type: 'heading', props: { level: 2 } } : block;
}

/** Whether a pasted block is a topic that was cut on this page and is not back yet. */
export function isCutTopic(tree: BlockTree, { topic }: PastedBlock): boolean {
  const was = topic?.cut ? tree.get(topic.id) : undefined;
  return !!was?.deleted && was.type === 'topic';
}

/** New blocks after `after`, or first in the topic `into`, one for each pasted one, in one gesture
 * (#9057). A whole topic that was cut on this page comes back as itself, with all that is in it; a
 * copied one is a new topic. In a topic a cut one is a link to it, back where it was, and a copied
 * one is a heading and its blocks (#9479). */
export function insertPasted(
  tree: BlockTree,
  after: string | undefined,
  blocks: readonly PastedBlock[],
  newId: () => string,
  into?: string,
): { ops: BlockOp[]; ids: string[]; left: number } {
  const parent = into ?? (after ? tree.parentOf(after) : PAGE_PARENT);
  const ids: string[] = [];
  let left = 0;
  /** The topic that the blocks go into, and its last one; none for a topic that is whole again. */
  let topic: { id: string; last: string | null } | undefined;
  let whole = false;
  const ops = blocks.flatMap((pasted): BlockOp[] => {
    if (pasted.inside && whole) return [];
    whole = false;
    const last = ids.at(-1) ?? after ?? null;
    if (parent !== PAGE_PARENT && isCutTopic(tree, pasted)) {
      // It is back where it was, and its line leads there.
      whole = true;
      const id = newId();
      ids.push(id);
      const { id: topic } = pasted.topic!;
      return [{ op: 'restore', id: topic }, ...topicLink(tree.get(topic)!, parent!, last, id)];
    }
    const given = parent === PAGE_PARENT ? pasted : flat(pasted);
    let block = given;
    const was = block.topic && tree.get(block.topic.id);
    if (block.topic) {
      if (was && isCutTopic(tree, block)) {
        whole = true;
        ids.push(was.id);
        return [
          { op: 'restore', id: was.id },
          { op: 'move', id: was.id, parent: PAGE_PARENT, after: last },
        ];
      }
      if (!newTopics.allowed) block = flat(block);
    }
    left += given.left ?? 0;
    const id = newId();
    const { type, text, marks, props } = block;
    const place = block.inside && topic ? { parent: topic.id, after: topic.last } : undefined;
    if (place) topic!.last = id;
    else {
      ids.push(id);
      topic = block.topic && { id, last: null };
    }
    const own = { id, type, text, ...(props && { props }) };
    return [
      place || (last !== null && last !== after)
        ? { op: 'insert', parent: parent!, after: last, ...own, ...place }
        : insertBlock(tree, { ...own, after, ...(into && { parent: into }) }),
      ...marks.map(({ from, to, mark, value }): BlockOp => ({
        op: 'text',
        id,
        format: { from, to, mark, value: value ?? true },
      })),
    ];
  });
  return { ops, ids, left };
}
