/** A page of blocks as HTML, for export (#6004): the document's live blocks in order, one
 * deterministic rendering. Mirrors the native `blocks::html`; both run
 * `contracts/vectors/blocks-html-v1.json` and agree byte for byte. Deleted blocks and what is
 * under them are left out; siblings come in `(pos, id)` order; adjacent list and to-do items form
 * one nested list. Everything authored is escaped; a mockup's markup is written as stored. */

import { topicCodes } from './topics.js';
import { blockImages } from './block-image-list.js';
import { IMAGE_REFERENCE } from './document-images.js';

type Json = Record<string, unknown>;
type Entry = [id: string, block: Json];

/** The order marks nest in, outermost first. A colour sits inside a link so the link does not
 * repaint it; a highlight is outermost so its background is one piece. */
const MARKS = [
  'highlight',
  'link',
  'color',
  'bold',
  'italic',
  'strike',
  'underline',
  'code',
  'agent',
  'block',
] as const;
/** Each mark's tags; `value` is escaped. A colour is a palette name, never a colour (#7218). */
const TAGS: Readonly<Record<(typeof MARKS)[number], (value: string) => [string, string]>> = {
  highlight: (value) => [`<mark data-highlight="${value}">`, '</mark>'],
  link: (value) => [`<a href="${value}">`, '</a>'],
  color: (value) => [`<span data-color="${value}">`, '</span>'],
  bold: () => ['<strong>', '</strong>'],
  italic: () => ['<em>', '</em>'],
  strike: () => ['<s>', '</s>'],
  underline: () => ['<u>', '</u>'],
  code: () => ['<code>', '</code>'],
  agent: (value) => [`<span data-agent="${value}">`, '</span>'],
  block: (value) => blockSpan(value),
};

/** A block mark's span: a block on this page by its ID, or on another page with its page (#6208).
 * `value` is already escaped, and the validator admitted it. */
function blockSpan(value: string): [string, string] {
  const at = value.indexOf('/');
  return at < 0
    ? [`<span data-block="${value}">`, '</span>']
    : [`<span data-page="${value.slice(0, at)}" data-block="${value.slice(at + 1)}">`, '</span>'];
}

export function escape(value: string): string {
  let out = '';
  for (const c of value) {
    out +=
      c === '&'
        ? '&amp;'
        : c === '<'
          ? '&lt;'
          : c === '>'
            ? '&gt;'
            : c === '"'
              ? '&quot;'
              : c === "'"
                ? '&#39;'
                : c;
  }
  return out;
}

const str = (value: unknown): string | undefined => (typeof value === 'string' ? value : undefined);
const arr = (value: unknown): unknown[] => (Array.isArray(value) ? value : []);
const obj = (value: unknown): Json =>
  typeof value === 'object' && value !== null && !Array.isArray(value) ? (value as Json) : {};

/** The text of a `{s, marks}` value with its inline marks as tags; line feeds become `<br>`. */
function rich(value: unknown): string {
  const v = obj(value);
  const text = Array.from(str(v.s) ?? '');
  const marks = arr(v.marks).map(obj);
  const cuts = new Set<number>([0, text.length]);
  for (const mark of marks) {
    for (const key of ['from', 'to'] as const) {
      const at = mark[key];
      if (typeof at === 'number') cuts.add(Math.min(at, text.length));
    }
  }
  const sorted = [...cuts].sort((a, b) => a - b);
  let out = '';
  for (let i = 0; i + 1 < sorted.length; i++) {
    const from = sorted[i]!;
    const to = sorted[i + 1]!;
    const covering = (name: string) =>
      marks.find(
        (mark) =>
          mark.mark === name &&
          typeof mark.from === 'number' &&
          mark.from <= from &&
          typeof mark.to === 'number' &&
          mark.to >= to,
      );
    let open = '';
    let close = '';
    for (const name of MARKS) {
      const mark = covering(name);
      if (!mark) continue;
      const [start, end] = TAGS[name](escape(str(mark.value) ?? ''));
      open += start;
      close = end + close;
    }
    out += open + escape(text.slice(from, to).join('')).replaceAll('\n', '<br>') + close;
  }
  return out;
}

const plain = (value: unknown): string => escape(str(obj(value).s) ?? '').replaceAll('\n', '<br>');

function liveChildren(all: Json, parent: string): Entry[] {
  const items: Entry[] = Object.entries(all)
    .map(([id, b]): Entry => [id, obj(b)])
    .filter(([, b]) => b.parent === parent && b.deleted === undefined);
  items.sort(([ia, a], [ib, b]) => {
    const pa = str(a.pos) ?? '';
    const pb = str(b.pos) ?? '';
    return pa < pb ? -1 : pa > pb ? 1 : ia < ib ? -1 : ia > ib ? 1 : 0;
  });
  return items;
}

/** A topic's own code, or the one the page shows while none is stored. */
const topicCode = (all: Json, id: string, props: Json): string =>
  str(props.code) ??
  topicCodes(
    Object.entries(all).map(([key, value]) => {
      const block = obj(value);
      return {
        id: key,
        type: str(block.type) ?? '',
        props: obj(block.props),
        deleted: block.deleted !== undefined,
      };
    }),
  ).get(id) ??
  '';

const isItem = (block: Json) => block.type === 'list' || block.type === 'todo';

function item(block: Json): string {
  const props = obj(block.props);
  if (block.type !== 'todo') return rich(block.text);
  const note: string[] = [];
  const who = str(props.assignee);
  if (who !== undefined) note.push(escape(who));
  const due = str(props.due);
  if (due !== undefined) note.push(`due ${escape(due)}`);
  return `${rich(block.text)}${note.length === 0 ? '' : ` (${note.join(', ')})`}`;
}

function startList(tag: 'ol' | 'ul', depth: number): string {
  const type = tag === 'ol' ? ['', 'a', 'i'][depth] : ['', 'circle', 'square'][depth];
  return type ? `<${tag} type="${type}">` : `<${tag}>`;
}

/** Adjacent items as nested `ul`/`ol`. A jump in depth gets markerless intermediate parents. */
function listRun(run: Entry[]): string {
  let out = '';
  const open: string[] = [];
  for (const [, block] of run) {
    const props = obj(block.props);
    const indent = typeof props.indent === 'number' ? props.indent : 0;
    const depth = Math.max(0, Math.min(Math.floor(indent), 2));
    const tag = block.type === 'list' && props.style === 'number' ? 'ol' : 'ul';
    while (open.length > depth + 1) out += `</li></${open.pop()}>`;
    if (open.length === depth + 1) {
      if (open[depth] === tag) {
        out += '</li>';
      } else {
        out += `</li></${open[depth]}>${startList(tag, depth)}`;
        open[depth] = tag;
      }
    }
    const carried = open.length;
    while (open.length < depth + 1) {
      if (open.length > 0 && open.length > carried)
        out += '<li class="list-indent-gap" role="presentation">';
      const level = open.length;
      const kind = level === depth ? tag : 'ul';
      out += startList(kind, level);
      open.push(kind);
    }
    const kind =
      block.type === 'todo'
        ? props.checked === true
          ? ' class="todo done"'
          : ' class="todo"'
        : '';
    out += `<li${kind}>${item(block)}`;
  }
  for (let tag = open.pop(); tag !== undefined; tag = open.pop()) out += `</li></${tag}>`;
  return `${out}\n`;
}

function table(all: Json, id: string, block: Json): string {
  const props = obj(block.props);
  const columns = arr(props.columns).map(obj);
  let out = '<section class="tmt-ui-section">';
  const label = str(props.label);
  if (label !== undefined) {
    out += `<h2 class="tmt-ui-section-heading" data-variant="label">${escape(label)}</h2>`;
  }
  out += '<table>';
  if (props.header !== false && columns.length > 0) {
    out += '<thead><tr>';
    for (const column of columns) out += `<th>${escape(str(column.name) ?? '')}</th>`;
    out += '</tr></thead>';
  }
  out += '<tbody>';
  for (const [, row] of liveChildren(all, id)) {
    out += '<tr>';
    const cells = obj(row.cells);
    for (const column of columns) {
      const key = str(column.id);
      const cell = key !== undefined && key in cells ? rich(cells[key]) : '';
      out += `<td>${cell}</td>`;
    }
    out += '</tr>';
  }
  return `${out}</tbody></table></section>\n`;
}

/** A chart exports as its data: the title, then one row per series with a value per category
 * (`—` where it has none), so it reads offline with nothing to run (#6746). */
function chart(props: Json): string {
  const decimals = typeof props.decimals === 'number' ? Math.min(3, props.decimals) : 0;
  const unit = 10 ** decimals;
  /** A stored whole number with `decimals` places, exactly: 625 at 1 is `62.5`. */
  const shown = (value: number) =>
    decimals === 0
      ? String(value)
      : `${(value - (value % unit)) / unit}.${String(value % unit).padStart(decimals, '0')}`;
  let out = `<figure data-chart="${escape(str(props.kind) ?? '')}"><figcaption>${escape(str(props.title) ?? '')}</figcaption><table><thead><tr><th></th>`;
  for (const category of arr(props.categories)) out += `<th>${escape(str(category) ?? '')}</th>`;
  out += '</tr></thead><tbody>';
  for (const series of arr(props.series).map(obj)) {
    out += `<tr><th>${escape(str(series.name) ?? '')}</th>`;
    for (const value of arr(series.values))
      out += `<td>${typeof value === 'number' ? shown(value) : '—'}</td>`;
    out += '</tr>';
  }
  return `${out}</tbody></table></figure>\n`;
}

/** What an exported diagram says under its source. */
const DIAGRAM_NOTE = 'Open this page in Colab to see the diagram drawn.';

type Surface = 'export' | 'reader';

const readerPlaceholders: Readonly<Record<string, string>> = {
  mockup: 'Mockup',
  question: 'Interactive question',
  'page-view': 'Page view',
  'work-bundle': 'Work bundle',
};

/** An image or file block in the shared reader (#6969): the design system's own part, which the
 * frame resolves and opens full size as on an HTML page. As on the owner's page, only a
 * `colab-attachment:` source is ever drawn; any other image is a failed tile, never fetched,
 * and a file card with any other address has no Download. */
function readerImages(props: Json): string {
  const { images, files, variant, layout, size } = blockImages({ props });
  const items =
    variant === 'file'
      ? []
      : images.map(({ reference, ...image }) =>
          IMAGE_REFERENCE.test(reference)
            ? { ...image, src: reference }
            : { ...image, src: '', status: 'error' },
        );
  const cards = files.map(({ reference, ...file }) =>
    reference && IMAGE_REFERENCE.test(reference) ? { ...file, href: reference } : file,
  );
  return `<tmt-ui-image-block variant="${variant}" layout="${layout}" size="${size}" images="${escape(JSON.stringify(items))}" files="${escape(JSON.stringify(cards))}"></tmt-ui-image-block>\n`;
}

function render1(all: Json, id: string, block: Json, surface: Surface): string {
  if (
    surface === 'reader' &&
    typeof block.type === 'string' &&
    Object.hasOwn(readerPlaceholders, block.type)
  ) {
    return `<p><em>${readerPlaceholders[block.type]} is not shown in the shared reader.</em></p>\n`;
  }
  const props = obj(block.props);
  switch (block.type) {
    case 'paragraph':
      return `<p>${rich(block.text)}</p>\n`;
    case 'quote':
      return `<blockquote>${rich(block.text)}</blockquote>\n`;
    case 'divider':
      return '<hr>\n';
    case 'heading': {
      const level = props.level === 3 ? 3 : 2;
      // A topic, the page's big ticket, is an H2 (#7243).
      const topic = level === 2 && props.topic === true ? ' data-topic' : '';
      return `<h${level}${topic}>${rich(block.text)}</h${level}>\n`;
    }
    case 'topic': {
      const title = rich(block.text);
      // Its blocks are on a page of their own (#9479).
      if (props.archived !== undefined)
        return `<p data-topic-archived>${title} <code>${escape(topicCode(all, id, props))}</code> (archived)</p>\n`;
      return `<section data-topic>\n<h2 data-topic>${title}</h2>\n${children(all, id, surface)}</section>\n`;
    }
    case 'table':
      return table(all, id, block);
    case 'card': {
      const title = str(props.title);
      const meta = str(props.meta);
      let out = '';
      if (props.collapsible === true) {
        out += `<details class="tmt-ui-disclosure"${props.collapsed === true ? '' : ' open'}>`;
        out += `<summary>${title === undefined ? '' : escape(title)}</summary>`;
        if (meta !== undefined) out += `<p><small>${escape(meta)}</small></p>`;
        out += '\n';
        out += children(all, id, surface);
        return `${out}</details>\n`;
      }
      if (props.variant === 'section') {
        out += '<section class="tmt-ui-section">';
        if (title !== undefined) {
          out += `<h2 class="tmt-ui-section-heading" data-variant="label">${escape(title)}</h2>`;
        }
        out += '\n';
        out += children(all, id, surface);
        return `${out}</section>\n`;
      }
      out += '<section class="tmt-ui-section"><div class="tmt-ui-card">';
      if (title !== undefined || meta !== undefined) {
        out += '<div class="tmt-ui-card-head">';
        if (title !== undefined) out += `<h3 class="tmt-ui-card-title">${escape(title)}</h3>`;
        if (meta !== undefined) out += `<span class="tmt-ui-card-meta">${escape(meta)}</span>`;
        out += '</div>';
      }
      out += '\n';
      out += children(all, id, surface);
      return `${out}</div></section>\n`;
    }
    case 'question': {
      const choices = arr(props.choices);
      const kind = str(props.kind) ?? (choices.length === 0 ? 'short' : 'single');
      let out = `<tmt-question data-id="${escape(id)}" data-kind="${escape(kind)}"`;
      // Routing lives in the page's question registry, which a rendering must agree with and an
      // unassigned entry has no agent, so the markup carries no `data-agent`.
      out += `><p data-question>${plain(block.text)}</p>`;
      const description = str(props.description);
      if (description?.trim()) out += `<p data-question-description>${escape(description)}</p>`;
      for (const choice of choices) out += `<span data-choice>${escape(str(choice) ?? '')}</span>`;
      return `${out}</tmt-question>\n`;
    }
    case 'callout': {
      let out = '<div class="tmt-ui-notice" data-tinted';
      const tone = str(props.tone);
      if (tone !== undefined) out += ` data-tone="${escape(tone)}"`;
      out += '>';
      const label = str(props.label);
      if (label !== undefined) out += `<div class="tmt-ui-notice-eyebrow">${escape(label)}</div>`;
      const heading = str(props.heading);
      if (heading !== undefined) out += `<h3 class="tmt-ui-notice-heading">${escape(heading)}</h3>`;
      return `${out}<div class="tmt-ui-notice-body">${rich(block.text)}</div></div>\n`;
    }
    case 'code': {
      let out = '<pre';
      const name = str(props.filename);
      if (name !== undefined) out += ` data-filename="${escape(name)}"`;
      out += '><code';
      const language = str(props.language);
      if (language !== undefined) out += ` class="language-${escape(language)}"`;
      return `${out}>${escape(str(obj(block.text).s) ?? '')}</code></pre>\n`;
    }
    case 'image': {
      if (surface === 'reader') return readerImages(props);
      if (props.variant === 'file') {
        let out = '<ul>';
        for (const file of arr(props.files).map(obj)) {
          const name = escape(str(file.name) ?? '');
          const href = str(file.href);
          out += `<li>${href === undefined ? name : `<a href="${escape(href)}">${name}</a>`}</li>`;
        }
        return `${out}</ul>\n`;
      }
      let out = '';
      for (const image of arr(props.images).map(obj)) {
        out += `<figure><img src="${escape(str(image.src) ?? '')}"`;
        const alt = str(image.alt);
        if (alt !== undefined) out += ` alt="${escape(alt)}"`;
        out += '>';
        const caption = str(image.caption);
        if (caption !== undefined) out += `<figcaption>${escape(caption)}</figcaption>`;
        out += '</figure>\n';
      }
      return out;
    }
    case 'mockup': {
      // One element per screen (#7449), named by its label; a one-markup block is one screen.
      const screens = arr(props.screens).map(obj);
      if (screens.length === 0) return `<div data-mockup>${str(props.markup) ?? ''}</div>\n`;
      return screens
        .map((screen) => {
          const label = str(screen.label);
          const name = label === undefined ? '' : ` data-label="${escape(label)}"`;
          return `<div data-mockup${name}>${str(screen.markup) ?? ''}</div>\n`;
        })
        .join('');
    }
    case 'work-bundle': {
      let out = `<div data-work-bundle="${escape(str(props.page) ?? '')}"`;
      if (typeof props.number === 'number') out += ` data-number="${props.number}"`;
      out += '>';
      const work = str(props.work);
      if (work !== undefined) out += `<p>${escape(work)}</p>`;
      const tickets = arr(props.tickets).map(obj);
      if (tickets.length > 0) {
        out += '<ul>';
        for (const ticket of tickets) {
          out += `<li><a href="${escape(str(ticket.href) ?? '')}">${escape(str(ticket.label) ?? '')}</a></li>`;
        }
        out += '</ul>';
      }
      return `${out}</div>\n`;
    }
    case 'chart':
      return chart(props);
    case 'diagram': {
      // The source and a note: the export is the same bytes from every renderer, so the drawn
      // diagram, which depends on the browser and the theme, stays in Colab (#6746).
      const title = str(props.title);
      const caption = title === undefined ? '' : `<figcaption>${escape(title)}</figcaption>`;
      const body = escape(str(obj(block.text).s) ?? '');
      return `<figure data-diagram>${caption}<pre><code class="language-mermaid">${body}</code></pre><p>${DIAGRAM_NOTE}</p></figure>\n`;
    }
    case 'page-view': {
      let out = '<section class="tmt-ui-section" data-page-view>';
      const label = str(props.label);
      if (label !== undefined) {
        out += `<h2 class="tmt-ui-section-heading" data-variant="label">${escape(label)}</h2>`;
      }
      const rows = arr(props.rows).map(obj);
      if (rows.length > 0) {
        out += '<ul>';
        for (const row of rows) out += `<li>${escape(str(row.name) ?? '')}</li>`;
        out += '</ul>';
      }
      return `${out}</section>\n`;
    }
    default:
      return '';
  }
}

/** A level 2 heading, and whether it is a topic (#7243). */
function h2(block: Json): boolean | undefined {
  const props = (block.props ?? {}) as Json;
  return block.type === 'heading' && props.level !== 3 ? props.topic === true : undefined;
}

function children(all: Json, parent: string, surface: Surface): string {
  const items = liveChildren(all, parent);
  let out = '';
  // On the page's own level, a heading marked as a topic and everything up to the next
  // H2 or topic block is one section (#7243).
  let topic = false;
  let at = 0;
  while (at < items.length) {
    if (topic && items[at]![1].type === 'topic') {
      out += '</section>\n';
      topic = false;
    }
    const marked = parent === 'root' ? h2(items[at]![1]) : undefined;
    if (marked !== undefined) {
      if (topic) out += '</section>\n';
      if (marked) out += '<section data-topic>\n';
      topic = marked;
    }
    if (isItem(items[at]![1])) {
      let end = at;
      while (end < items.length && isItem(items[end]![1])) end++;
      out += listRun(items.slice(at, end));
      at = end;
    } else {
      out += render1(all, items[at]![0], items[at]![1], surface);
      at++;
    }
  }
  if (topic) out += '</section>\n';
  return out;
}

/** The first line of a rendering: the starter layer's section rhythm, which also marks the page as
 * one that uses the design system, so Colab paints its plain elements with the editorial layer. */
const STARTER =
  '<style>@layer tmt-starter{section{margin:0 0 16px}section>:last-child{margin-bottom:0}section[data-topic]{padding:12px 16px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:12px;background:var(--tmt-ui-surface-topic,#f6f4ef)}h2[data-topic]::before{content:"Topic";display:inline-block;margin-inline-end:8px;padding:0 6px;border:1px solid var(--tmt-ui-surface-rule,#e6e2da);border-radius:6px;font-size:13px;font-weight:500;line-height:1.4;vertical-align:middle}li.list-indent-gap{list-style:none}li.todo{list-style-type:"\\2610  "}li.done{list-style-type:"\\2611  "}}</style>\n';

/** The page's live blocks as HTML, each block-level fragment on its own line; nothing for a page
 * without live blocks. */
export function renderBlocks(blocks: unknown, surface: Surface = 'export'): string {
  const body = children(obj(blocks), 'root', surface);
  if (body === '') return '';
  if (surface === 'reader') {
    // The frame reserves a marker lane. Size the reading column against the full viewport
    // so its left edge matches the title in the outer document. An open dialog's scroll lock
    // turns the body's left margin into padding, which must not narrow the column.
    // Everything authored is escaped, so only `readerImages` writes the tag. A page without one
    // stays unpinned: a pinned page gets a fresh frame on every edit.
    // The block keeps the page's rhythm, and its focus ring is drawn inside the picture's frame,
    // as on the owner's page: the scrolling strip cuts off a ring outside it. The viewer's
    // title takes focus when it opens and draws no ring, as there.
    const pinned = body.includes('<tmt-ui-image-block ');
    const pin = pinned ? '<meta name="tmt-ds" content="tmt-gui">\n' : '';
    const imageStyle = pinned
      ? '<style>tmt-ui-image-block{display:block;margin-block:0 16px}tmt-ui-image-block figure>button:focus-visible{outline:calc(2 * var(--tmt-ui-focus-width)) solid var(--tmt-ui-color-focus);outline-offset:calc(-2 * var(--tmt-ui-focus-width))}:is(h1,h2)[tabindex="-1"]:focus-visible{outline:none}</style>'
      : '';
    return (
      pin +
      STARTER +
      '<style>body{box-sizing:content-box;width:min(1280px,calc(100vw - 32px));margin-inline:max(16px,calc((100vw - 1280px)/2)) 0}table{display:table;width:100%;table-layout:fixed}th,td{min-width:0;overflow-wrap:anywhere}</style>' +
      imageStyle +
      body
    );
  }
  return STARTER + body;
}
