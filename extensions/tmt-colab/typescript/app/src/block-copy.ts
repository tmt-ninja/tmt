import { type BlockRecord, tableColumns, TEXT_TYPES } from './block-model.js';
import type { BlockTree } from './block-tree.js';
import { CALLOUT_PROPS } from './block-paste.js';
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
      if (tag) part = `<${tag}>${part}</${tag}>`;
      else if (mark.mark === 'link') part = `<a href="${escaped(mark.value ?? '')}">${part}</a>`;
    }
    out += part;
  }
  return out;
}

/** A list item or to-do inside as many lists as its indent asks for. */
function item(block: BlockRecord): string {
  const tag = block.type === 'list' && block.props.style === 'number' ? 'ol' : 'ul';
  const box =
    block.type === 'todo' ? `<input type="checkbox"${block.props.checked ? ' checked' : ''}>` : '';
  const depth = typeof block.props.indent === 'number' ? block.props.indent : 0;
  const body = `<${tag}><li>${box}${inline(block.text ?? '', block.marks)}</li></${tag}>`;
  return `<${tag}><li>`.repeat(depth) + body + `</li></${tag}>`.repeat(depth);
}

/** A callout as a plain box for any app, with what `pasted` needs to make it a callout again. */
function callout({ props, text, marks }: BlockRecord): string {
  const kept = CALLOUT_PROPS.filter((name) => typeof props[name] === 'string')
    .map((name) => ` data-${name}="${escaped(props[name] as string)}"`)
    .join('');
  return `<div data-tmt-block="callout"${kept}>${inline(text ?? '', marks)}</div>`;
}

/** What a cut of `ids` may take: only what the clipboard can hold. A picture, a mockup, a question
 * or a line stays, and so does a card around it, without its other blocks. */
export function cutBlocks(tree: BlockTree, ids: readonly string[]) {
  const all = tree.flat().filter((block) => ids.some((id) => tree.within(block.id, id)));
  const stay = all.filter(
    ({ type }) => !TEXT_TYPES.has(type) && type !== 'table' && type !== 'card',
  );
  const take = all.filter(({ id }) => !stay.some((kept) => tree.within(kept.id, id)));
  return { take: take.map(({ id }) => id), stay };
}

/** What `ids` and everything in them put on the clipboard, in page order. */
export function copiedBlocks(tree: BlockTree, ids: readonly string[]) {
  const text: string[] = [];
  const html: string[] = [];
  for (const block of tree.flat()) {
    if (!ids.some((id) => tree.within(block.id, id))) continue;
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
    if (block.type === 'list' || block.type === 'todo') html.push(item(block));
    else if (block.type === 'callout') html.push(callout(block));
    else if (block.type === 'code') html.push(`<pre>${escaped(block.text)}</pre>`);
    else {
      const tag = block.type === 'heading' ? `h${block.props.level === 3 ? 3 : 2}` : 'p';
      html.push(`<${tag}>${inline(block.text, block.marks)}</${tag}>`);
    }
  }
  return { text: text.join('\n\n'), html: html.join('') };
}
