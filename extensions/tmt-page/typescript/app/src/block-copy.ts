import { type BlockRecord, tableColumns, TEXT_TYPES } from './block-model.js';
import type { BlockTree } from './block-tree.js';
import { allOf, deleteBlocks, takenBy } from './block-ops.js';
import { insertPasted, KEPT_PROPS, type PastedBlock } from './block-paste.js';
import type { Mark } from './blocks.js';

/**
 * Selected blocks on the clipboard (#9057): plain text for any app, and HTML that `pasted` reads
 * back as the same kinds of text blocks. A block without a text (a picture, a line) has nothing to
 * copy; a card copies its title and what is in it.
 */

const escaped = (text: string) =>
  text.replace(
    /[&<>"]/g,
    (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[char]!,
  );

const TAGS: Partial<Record<Mark['mark'], string>> = {
  bold: 'strong',
  italic: 'em',
  code: 'code',
  strike: 's',
  underline: 'u',
  highlight: 'mark',
  color: 'span',
};

/** The text with its marks: cut where any mark starts or ends, so tags always nest. */
function inline(text: string, marks: readonly Mark[] = []): string {
  const scalars = [...text];
  const cuts = new Set([0, scalars.length]);
  for (const { from, to } of marks) cuts.add(from).add(to);
  const at = [...cuts].filter((cut) => cut <= scalars.length).sort((a, b) => a - b);
  let out = '';
  for (let n = 0; n + 1 < at.length; n++) {
    const from = at[n]!;
    let part = escaped(scalars.slice(from, at[n + 1]).join('')).replaceAll('\n', '<br>');
    for (const mark of marks) {
      if (mark.from > from || mark.to <= from) continue;
      const tag = TAGS[mark.mark];
      const color =
        mark.mark === 'color' || mark.mark === 'highlight'
          ? ` data-tmt-${mark.mark}="${escaped(mark.value ?? '')}"`
          : '';
      if (tag) part = `<${tag}${color}>${part}</${tag}>`;
      else if (mark.mark === 'link') part = `<a href="${escaped(mark.value ?? '')}">${part}</a>`;
    }
    out += part;
  }
  return out;
}

/** What only a TMT page reads: the block's type, and its settings that `pasted` takes back. */
function own({ type, props }: BlockRecord): string {
  const kept = (KEPT_PROPS[type] ?? []).filter((name) => props[name] !== undefined);
  const json = JSON.stringify(Object.fromEntries(kept.map((name) => [name, props[name]])));
  return ` data-tmt-block="${type}"${kept.length ? ` data-tmt-props="${escaped(json)}"` : ''}`;
}

/** A text block as any app reads it, and with `own` as a TMT page does. */
function textBlock(block: BlockRecord): string {
  const { type, props } = block;
  const text = block.text ?? '';
  // The first line feed in a `<pre>` is not part of its text.
  if (type === 'code') return `<pre${own(block)}>\n${escaped(text)}</pre>`;
  const inside = inline(text, block.marks);
  if (type === 'list' || type === 'todo') {
    // Inside as many lists as its indent asks for.
    const tag = type === 'list' && props.style === 'number' ? 'ol' : 'ul';
    const box = type === 'todo' ? `<input type="checkbox"${props.checked ? ' checked' : ''}>` : '';
    const depth = typeof props.indent === 'number' ? props.indent : 0;
    const item = `<${tag}><li${own(block)}>${box}${inside}</li></${tag}>`;
    return `<${tag}><li>`.repeat(depth) + item + `</li></${tag}>`.repeat(depth);
  }
  const tag =
    type === 'heading'
      ? `h${props.level === 3 ? 3 : 2}`
      : type === 'quote'
        ? 'blockquote'
        : type === 'callout'
          ? 'div'
          : 'p';
  return `<${tag}${own(block)}>${inside}</${tag}>`;
}

/** What `ids` lose on their way over the clipboard, to say so after a cut. */
export function lostBlocks(tree: BlockTree, ids: readonly string[]): LostKind[] {
  const lost = new Set<LostKind>();
  // A whole topic is itself again when it is pasted.
  const whole = takenBy(tree, ids).blocks.filter((id) => tree.get(id)!.type === 'topic');
  for (const id of ids) {
    const block = tree.get(id);
    if (!block || block.type === 'topic' || whole.some((topic) => tree.within(id, topic))) continue;
    if (block.type === 'table' || block.type === 'card') lost.add(block.type);
    else
      for (const name of Object.keys(block.props))
        if (!KEPT_PROPS[block.type]?.includes(name))
          lost.add(block.type === 'heading' && name === 'code' ? 'code' : 'setting');
    if (block.marks?.some(({ mark }) => mark === 'agent' || mark === 'block')) lost.add('mention');
  }
  return [...lost];
}
export type LostKind = 'table' | 'card' | 'mention' | 'code' | 'setting';

/** Whether the clipboard holds a block: its text, or for a container what is in it. */
const held = ({ type }: BlockRecord) => TEXT_TYPES.has(type) || type === 'table' || type === 'card';

/** What a cut of `ids` may take: only what the clipboard can hold. A picture, a mockup, a question
 * or a line stays, and so does a card around it, without its other blocks. A whole topic goes with
 * all that is in it: pasted on this page it is the same topic again (#9479). */
export function cutBlocks(tree: BlockTree, ids: readonly string[]) {
  const { blocks, titles } = takenBy(tree, ids);
  const topics = blocks.filter((id) => tree.get(id)!.type === 'topic');
  const all = tree
    .flat()
    .filter(({ id }) => titles.includes(id) || blocks.some((chosen) => tree.within(id, chosen)));
  const stay = all.filter(
    (block) => !held(block) && !topics.some((topic) => tree.within(block.id, topic)),
  );
  const take = all.filter(
    ({ id }) => titles.includes(id) || !stay.some((kept) => tree.within(kept.id, id)),
  );
  return { take: take.map(({ id }) => id), stay };
}

/** `blocks` pasted while `ids` are selected. They take the place of several, except of what a cut
 * leaves (#9191). One is where the keys are, also after a cut: they go in after it. */
export function pasteOver(
  tree: BlockTree,
  ids: readonly string[],
  blocks: readonly PastedBlock[],
  newId: () => string,
) {
  const { take, stay } = ids.length > 1 ? cutBlocks(tree, ids) : { take: [], stay: [] };
  // In place of the first ones of a topic that stays is in the topic.
  const into = take.length && takenBy(tree, ids).titles.includes(ids[0]!) ? ids[0] : undefined;
  const after = into ? undefined : take.length ? ids[0] : ids.at(-1);
  const made = insertPasted(tree, after, blocks, newId, into);
  return {
    left: made.left,
    ops: [...made.ops, ...deleteBlocks(tree, take)],
    last: made.ids.at(-1)!,
    take,
    stay,
  };
}

/** What `ids` and everything in them put on the clipboard, in page order. Only a topic that was `cut`
 * says so, with the page it was `cut` from: a paste brings that one back, and makes a new one of a
 * copy (#9479). */
export function copiedBlocks(tree: BlockTree, ids: readonly string[], cut?: string) {
  const text: string[] = [];
  const html: string[] = [];
  const { blocks, titles } = takenBy(tree, ids);
  /** The whole topic that is being written, and its last block. */
  let topic: string | undefined;
  const end = () => {
    if (topic !== undefined) html.push('</section>');
    topic = undefined;
  };
  for (const block of tree.flat()) {
    if (topic !== undefined && !tree.within(block.id, topic)) end();
    const title = titles.includes(block.id);
    if (!title && !blocks.some((id) => tree.within(block.id, id))) continue;
    if (block.type === 'topic') {
      if (!title) {
        topic = block.id;
        const left = allOf(tree, topic).filter((id) => !held(tree.get(id)!)).length;
        html.push(
          `<section data-tmt-topic="${topic}"${cut === undefined ? '' : ` data-tmt-cut="${cut}"`}${left ? ` data-tmt-left="${left}"` : ''}>`,
        );
      }
      text.push(block.text ?? '');
      html.push(textBlock({ ...block, type: 'heading', props: { level: 2 } }));
      continue;
    }
    if (block.type === 'table') {
      const columns = tableColumns(block.props);
      const rows = [
        columns.map(({ name }) => name),
        ...tree.rows(block.id).map((row) => columns.map(({ id }) => row.cells?.[id] ?? '')),
      ];
      text.push(rows.map((row) => row.join('\t')).join('\n'));
      const cells = (row: string[]) => row.map((cell) => `<td>${inline(cell)}</td>`).join('');
      html.push(`<table>${rows.map((row) => `<tr>${cells(row)}</tr>`).join('')}</table>`);
      continue;
    }
    if (block.type === 'card') {
      for (const [name, tag] of [
        ['title', 'h3'],
        ['meta', 'p'],
      ] as const) {
        const value = block.props[name];
        if (typeof value !== 'string' || !value) continue;
        text.push(value);
        html.push(`<${tag}>${escaped(value)}</${tag}>`);
      }
      continue;
    }
    if (block.text === undefined) continue;
    text.push(block.text);
    html.push(textBlock(block));
  }
  end();
  return { text: text.join('\n\n'), html: html.join('') };
}
