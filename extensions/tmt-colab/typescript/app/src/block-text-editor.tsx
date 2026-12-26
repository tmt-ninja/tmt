import { ticketLinks, type TicketLinks } from './ticket-links.js';
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { LexicalExtensionComposer } from '@lexical/react/LexicalExtensionComposer';
import { ReactExtension } from '@lexical/react/ReactExtension';
import { ContentEditable } from '@lexical/react/LexicalContentEditable';
import { useLexicalComposerContext } from '@lexical/react/LexicalComposerContext';
import { PlainTextExtension } from '@lexical/plain-text';
import {
  $addUpdateTag,
  $hasUpdateTag,
  RootNode,
  $createParagraphNode,
  $createRangeSelection,
  $createRangeSelectionFromDom,
  $createTextNode,
  $getRoot,
  $getSelection,
  $isElementNode,
  $isRangeSelection,
  $isTextNode,
  $setSelection,
  BEFORE_INPUT_COMMAND,
  COMMAND_PRIORITY_CRITICAL,
  COMPOSITION_START_COMMAND,
  defineExtension,
  HISTORY_MERGE_TAG,
  KEY_DOWN_COMMAND,
  mergeRegister,
  PASTE_COMMAND,
  SKIP_DOM_SELECTION_TAG,
  type LexicalEditor,
  type LexicalNode,
  type TextNode,
} from 'lexical';
import { linkHref } from '@tmt/browser-ui/blocks';
import { drawnText, textRange } from './block-caret.js';
import { BlockLinkPopover, type LinkTarget } from './block-link-popover.js';
import { caretThrough, textRedraw } from './block-text-sync.js';
import { BLOCK_TEXT_BYTES, type Mark } from './blocks.js';
import { byteLength } from './closed.js';
import { marksTyped } from './block-marks.js';

/** The editor's update tag for text the page sent, so the change is not reported back as typing. */
const PAGE_TAG = 'tmt-block-page-text';

// Native caret scrolling stops at the viewport edge. A phone's floating page
// tools occupy its last lines. Only follow typing in the still-focused editor.
function revealTypedLine(root: HTMLElement | null) {
  if (!root || !root.closest('.structured-page-stage') || !matchMedia('(max-width: 760px)').matches)
    return;
  requestAnimationFrame(() => {
    const selection = window.getSelection();
    if (
      !root.contains(document.activeElement) ||
      !selection?.isCollapsed ||
      !selection.rangeCount ||
      !root.contains(selection.focusNode)
    )
      return;
    const rail = root.closest('.tmt-ui-shell')?.querySelector('.tmt-side-rail');
    const bar = rail?.getBoundingClientRect();
    if (!bar || bar.top <= innerHeight / 2) return;
    const caret = selection.getRangeAt(0).getBoundingClientRect();
    const delta = caret.bottom + 8 - bar.top;
    if (delta > 0) window.scrollBy({ top: Math.ceil(delta), behavior: 'instant' });
  });
}

// An editor remains mounted after focus moves to a composer. Keep its merged selection
// in Lexical without moving the browser selection (and subsequent typing) back into it.
function pageUpdateTags(editor: LexicalEditor, initial = false) {
  const root = editor.getRootElement();
  const tags = [PAGE_TAG, HISTORY_MERGE_TAG];
  if (!initial && !root?.contains(root.ownerDocument.activeElement))
    tags.push(SKIP_DOM_SELECTION_TAG);
  return tags;
}

const blockTextExtension = defineExtension({
  name: 'TmtBlockText',
  namespace: 'TmtBlockText',
  // No editor history: ⌘Z goes to the page's one history for this tab, in time order (#6742).
  dependencies: [PlainTextExtension, ReactExtension],
  // Inline code draws as the design system's, as it does at rest (`MarkedText`); strike and
  // underline draw as their text decorations (#7218).
  theme: {
    text: {
      code: 'tmt-block-inline-code',
      strikethrough: 'tmt-block-edit-strike',
      underline: 'tmt-block-edit-underline',
      underlineStrikethrough: 'tmt-block-edit-underline-strike',
    },
  },
  $initialEditorState: () => {
    $getRoot().append($createParagraphNode());
  },
  onError: (error: Error) => {
    throw error;
  },
});

/** Scalar offset `scalar` in `text` as a UTF-16 offset, and back: the merge counts scalar values,
 * the DOM and Lexical count UTF-16 units. */
export function utf16Offset(text: string, scalar: number): number {
  return [...text].slice(0, Math.max(0, scalar)).join('').length;
}
export function scalarOffset(text: string, utf16: number): number {
  return Array.from(text.slice(0, Math.max(0, utf16))).length;
}

const $text = () => $getRoot().getTextContent();
/** A place in the drawn text as a scalar offset into `text`. A line feed typed here is a line break
 * element, which `Range.toString()` leaves out (#9284). */
function drawnOffset(root: HTMLElement, text: string, node: Node, at: number): number {
  const before = root.ownerDocument.createRange();
  before.setStart(root, 0);
  before.setEnd(node, at);
  return scalarOffset(text, drawnText(before.cloneContents()).length);
}
function pointerOffset(root: HTMLElement, text: string, x: number, y: number): number | undefined {
  const doc = root.ownerDocument;
  const position = doc.caretPositionFromPoint?.(x, y);
  const range = position ? undefined : doc.caretRangeFromPoint?.(x, y);
  const node = position?.offsetNode ?? range?.startContainer;
  const at = position?.offset ?? range?.startOffset;
  if (!node || at === undefined || !root.contains(node)) return undefined;
  return drawnOffset(root, text, node, at);
}
/** The DOM selection in `root` as scalar offsets into `text`: where it starts and ends (the caret
 * is `at`, its anchor), or the text's end when there is none. */
export function domRange(
  root: HTMLElement,
  text: string,
): { at: number; from: number; to: number } {
  const selection = root.ownerDocument.getSelection();
  const end = [...text].length;
  if (!selection || selection.rangeCount === 0 || !root.contains(selection.anchorNode))
    return { at: end, from: end, to: end };
  const at = drawnOffset(root, text, selection.anchorNode!, selection.anchorOffset);
  const focus = root.contains(selection.focusNode)
    ? drawnOffset(root, text, selection.focusNode!, selection.focusOffset)
    : at;
  return { at, from: Math.min(at, focus), to: Math.max(at, focus) };
}
/** A Lexical point as a scalar offset in the block's text. */
const $scalar = (key: string, offset: number, type: 'text' | 'element'): number => {
  const text = $text();
  // One paragraph of text and line breaks. A caret on an empty line stands between two of them.
  const paragraph = $getRoot().getFirstChild();
  let before = 0;
  for (const [at, node] of ($isElementNode(paragraph) ? paragraph.getChildren() : []).entries()) {
    if (type === 'text' ? node.getKey() === key : at === offset && key === paragraph!.getKey())
      return scalarOffset(text, before + (type === 'text' ? offset : 0));
    before += node.getTextContentSize();
  }
  return offset === 0 ? 0 : [...text].length;
};
/** The selection as scalar offsets (anchor, focus), or the text's end when there is none. */
const $selected = (): { anchor: number; focus: number } => {
  const selection = $getSelection();
  if (!$isRangeSelection(selection)) {
    const end = [...$text()].length;
    return { anchor: end, focus: end };
  }
  const { anchor, focus } = selection;
  return {
    anchor: $scalar(anchor.key, anchor.offset, anchor.type),
    focus: $scalar(focus.key, focus.offset, focus.type),
  };
};
const $caret = (): number => $selected().anchor;

/** Lexical's text formats for the flag marks. A link draws with the design system's link look
 * (`.tmt-block-link`) and a colour or highlight with its palette token (#7218), as one node style;
 * an @agent or @block mark draws as its text while typed in. */
const FORMATS = {
  bold: 'bold',
  italic: 'italic',
  code: 'code',
  strike: 'strikethrough',
  underline: 'underline',
} as const;
const LINK_STYLE =
  'color: var(--tmt-ui-color-text-action); text-decoration: underline; text-underline-offset: 2px';
/** The node style for a part's link, colour and highlight; the values passed the page's check. */
const styleOf = (on: readonly Mark[]): string =>
  on
    .flatMap((mark) =>
      mark.mark === 'link'
        ? [LINK_STYLE]
        : mark.mark === 'color'
          ? [`color: var(--tmt-ui-color-mark-${mark.value})`]
          : mark.mark === 'highlight'
            ? [`background-color: var(--tmt-ui-surface-highlight-${mark.value})`]
            : [],
    )
    .join('; ');

const $linked = (node: LexicalNode | null) =>
  $isTextNode(node) && node.getStyle().includes(LINK_STYLE);
/** What is typed at the start or end of a link is not part of it (#9262), as `typedMarks` keeps
 * it: the caret there drops the link's look before Lexical gives it to the new text. */
const $leaveLink = () => {
  const selection = $getSelection();
  if (!$isRangeSelection(selection) || !selection.isCollapsed()) return false;
  const node = selection.anchor.getNode();
  if (!$isTextNode(node) || !$linked(node)) return false;
  const { offset } = selection.anchor;
  const beside =
    offset === 0
      ? node.getPreviousSibling()
      : offset === node.getTextContentSize()
        ? node.getNextSibling()
        : node;
  if (!$linked(beside))
    selection.setStyle(
      node
        .getStyle()
        .replace(LINK_STYLE, '')
        .replace(/^; |; $|(?<=; ); /, ''),
    );
  return false;
};

/** Gives Lexical the page's selection before it handles a key. It learns of a moved caret from
 * `selectionchange`, which comes after the keys that waited in line with the one that moved it: it
 * would act at the old place, and put the caret back there (#9293). */
const $takeSelection = (editor: LexicalEditor) => {
  const root = editor.getRootElement();
  const drawn = root?.ownerDocument.getSelection();
  if (!root || !drawn || !root.contains(drawn.anchorNode) || !root.contains(drawn.focusNode))
    return false;
  const taken = $createRangeSelectionFromDom(drawn, editor);
  const known = $getSelection();
  if (
    !taken ||
    ($isRangeSelection(known) && known.anchor.is(taken.anchor) && known.focus.is(taken.focus))
  )
    return false;
  const node = taken.anchor.getNode();
  if ($isTextNode(node)) {
    taken.format = node.getFormat();
    taken.setStyle(node.getStyle());
  }
  $setSelection(taken);
  return false;
};

/** The text split where its marks change, each part with the marks on it. */
function segments(text: string, marks: readonly Mark[] = []) {
  const chars = [...text];
  const cuts = new Set([0, chars.length]);
  for (const mark of marks)
    cuts.add(Math.min(mark.from, chars.length)).add(Math.min(mark.to, chars.length));
  const at = [...cuts].sort((a, b) => a - b);
  return at.slice(0, -1).map((from, i) => ({
    text: chars.slice(from, at[i + 1]).join(''),
    on: marks.filter((mark) => mark.from <= from && mark.to > from),
  }));
}

/** Replace the block's text and marks, and select scalar `anchor..focus` (a caret when equal). */
const $replace = (
  text: string,
  marks: readonly Mark[] | undefined,
  anchor: number,
  focus = anchor,
) => {
  const paragraph = $createParagraphNode();
  const nodes: TextNode[] = [];
  for (const part of segments(text, marks)) {
    const node = $createTextNode(part.text);
    for (const { mark } of part.on)
      if (mark in FORMATS) node.toggleFormat(FORMATS[mark as keyof typeof FORMATS]);
    const style = styleOf(part.on);
    if (style) node.setStyle(style);
    nodes.push(node);
  }
  paragraph.append(...nodes);
  $getRoot().clear().append(paragraph);
  const point = (scalar: number): [string, number, 'text' | 'element'] => {
    let left = utf16Offset(text, scalar);
    for (const [i, node] of nodes.entries()) {
      const size = node.getTextContentSize();
      if (left <= size && (left < size || i === nodes.length - 1))
        return [node.getKey(), left, 'text'];
      left -= size;
    }
    return [paragraph.getKey(), 0, 'element'];
  };
  const selection = $createRangeSelection();
  selection.anchor.set(...point(anchor));
  selection.focus.set(...point(focus));
  $setSelection(selection);
};
/** How text and marks look in the editor, as runs of one look: for telling whether the editor
 * already draws `marks`, so equal looks never redraw under the person's typing. A line feed has no
 * look: the editor holds one typed there as a node of its own. */
function looks(parts: { text: string; format: number; styled: string }[]): string {
  const runs: { text: string; format: number; styled: string }[] = [];
  for (const { text, ...look } of parts) {
    const part = { text: text.replaceAll('\n', ''), ...look };
    const last = runs.at(-1);
    if (last && last.format === part.format && last.styled === part.styled) last.text += part.text;
    else if (part.text) runs.push({ ...part });
  }
  return JSON.stringify(runs);
}
const FORMAT_BITS = { bold: 1, italic: 2, strike: 4, underline: 8, code: 16 } as const;
const looksOf = (text: string, marks: readonly Mark[] | undefined) =>
  looks(
    segments(text, marks).map((part) => ({
      text: part.text,
      format: part.on.reduce(
        (bits, { mark }) => bits | (FORMAT_BITS[mark as keyof typeof FORMAT_BITS] ?? 0),
        0,
      ),
      styled: styleOf(part.on),
    })),
  );
const $looks = () =>
  looks(
    $getRoot()
      .getAllTextNodes()
      .map((node) => ({
        text: node.getTextContent(),
        format: node.getFormat() & (1 | 2 | 4 | 8 | 16),
        styled: node.getStyle(),
      })),
  );

/** A selected range as scalar offsets, `from` ≤ `to`. */
export interface TextRange {
  from: number;
  to: number;
}

export interface BlockTextEditorProps {
  /** Names the editor for assistive technology: the block's type and opening text. */
  label: string;
  /** The text to show. A change from the page replaces the editor's text and places the caret. */
  text: string;
  /** The text's marks: the flag marks as Lexical formats, a link, colour or highlight as a style. A
   * change to them alone redraws the text and keeps the selection. */
  marks?: readonly Mark[];
  /** `text` is ahead of the page's: what is drawn keeps its look until the page holds it (#9291). */
  ahead?: boolean;
  /** Where the caret goes when `text` comes from the page, as a scalar offset. */
  caret: number;
  /** Moves with every text the page sends; the editor then shows `text` at `caret`. */
  version: number;
  /** The text the editor showed when `text` was made; keys taken since merge onto `text`. Absent
   * when the editor opens on `text`. */
  from?: string;
  /** `text` is not of this person's making: the caret goes on from where it stands, not to `caret`. */
  follows?: boolean;
  /** The latest text and caret, asked for when the editor draws, with what it shows until now;
   * `text` may be a little older. */
  draw?(
    seen?: Readonly<{ text: string; caret: number }>,
  ): Readonly<{ text: string; caret: number }> | undefined;
  /** What an editor that is only made now shows: keys may have come since `text`, which an earlier
   * editor of this text took (#9376). */
  first?(): Readonly<{ text: string; caret: number }>;
  /** The person typed: the editor's text and caret now. */
  textFits?(value: string): boolean;
  maxBytes?: number;
  onFull?(): void;
  onTyped(text: string, caret: number): void;
  /** Keys the block handles (Enter, Backspace at the start, Escape, the format keys); return true
   * to take one. `range` is the selection as scalar offsets, empty for a caret. */
  onKey?(event: KeyboardEvent, text: string, caret: number, range: TextRange): boolean;
  /** ⌘-click (Ctrl-click) on linked text: the page opens the link through its trusted path. */
  onLink?(href: string): void;
  references?: TicketLinks;
  /** A URL pasted over a selected range: the block may link the range instead of pasting. */
  onPasteUrl?(url: string, text: string, range: TextRange): boolean;
  /** The link popover set (a URL) or removed (`null`) the link on `range` of `text`; false when the
   * block took nothing. Without it ⌘K opens no popover (#7218). */
  onSetLink?(url: string | null, text: string, range: TextRange): boolean;
  /** Text or HTML pasted at `range`: true when the block made blocks of it instead (#6742). */
  onPasteStructure?(html: string, plain: string, text: string, range: TextRange): boolean;
  placeholder?: string;
}

/**
 * One focused block's text in Lexical (#6005). Only the focused block holds an editor; every other
 * block draws as static content. Text from the page replaces the editor's text with the merged text
 * at the caret the merge gives (`BlockTextSync`), under its own tag, so it is never reported back as
 * typing and merges into the undo history step it interrupts.
 */
export function BlockTextEditor(props: BlockTextEditorProps) {
  return (
    <LexicalExtensionComposer extension={blockTextExtension} contentEditable={null}>
      <Editor {...props} />
    </LexicalExtensionComposer>
  );
}

function Editor({
  label,
  text,
  marks,
  ahead = false,
  caret,
  version,
  from,
  follows,
  draw,
  first,
  onTyped,
  textFits,
  maxBytes = BLOCK_TEXT_BYTES,
  onFull,
  onKey,
  onPasteUrl,
  onSetLink,
  onPasteStructure,
  onLink,
  references,
  placeholder,
}: BlockTextEditorProps) {
  const [editor] = useLexicalComposerContext();
  const displayLinks = useMemo(
    () => (references ? ticketLinks(text, marks, references.href) : []),
    [text, marks, references],
  );
  const displayMarks = useMemo(
    () =>
      displayLinks.length
        ? [
            ...(marks ?? []),
            ...displayLinks.map(({ from, to, href }) => ({
              from,
              to,
              mark: 'link' as const,
              value: href,
            })),
          ]
        : marks,
    [marks, displayLinks],
  );
  const refused = useRef(false);
  const typed = useRef(onTyped);
  typed.current = onTyped;
  /** The text the last redraw from the page set. */
  const pageText = useRef<string | undefined>(undefined);
  /** The texts this editor instance has shown since its last redraw from the page: keys it took
   * after `from` are late only if it showed `from` (a new instance starts empty, which is not
   * typing). */
  const shownTexts = useRef<{ editor?: LexicalEditor; texts: Set<string> }>({ texts: new Set() });
  const admission = useRef({ marks: displayMarks, maxBytes, onFull, textFits });
  admission.current = { marks: displayMarks, maxBytes, onFull, textFits };
  // All of this happens with the render that shows the editor. An editor that takes the place of
  // another one has the text and the focus before the next key can come (#8368).
  //
  // Validate the pending tree before Lexical commits it. A native input can have
  // already changed the DOM; replacing the paragraph gives reconciliation fresh
  // nodes for both the displayed text and its selection.
  useLayoutEffect(
    () =>
      editor.registerNodeTransform(RootNode, () => {
        const { marks, maxBytes, onFull, textFits } = admission.current;
        if ($hasUpdateTag('tmt-block-refused-input')) return;
        const value = $text();
        if ($hasUpdateTag(PAGE_TAG) && value === pageText.current) return;
        const previous = editor.getEditorState();
        const before = previous.read($text);
        if (value === before || (byteLength(value) <= maxBytes && textFits?.(value) !== false))
          return;
        const { anchor, focus } = previous.read($selected);
        $addUpdateTag('tmt-block-refused-input');
        $replace(before, marks, anchor, focus);
        if (!refused.current) onFull?.();
        refused.current = true;
      }),
    [editor],
  );
  useLayoutEffect(
    () =>
      editor.registerUpdateListener(
        ({ tags, dirtyElements, dirtyLeaves, editorState, prevEditorState }) => {
          if (
            tags.has('tmt-block-refused-input') ||
            (dirtyElements.size === 0 && dirtyLeaves.size === 0)
          )
            return;
          const value = editorState.read($text);
          if (tags.has(PAGE_TAG) && value === pageText.current) return;
          if (value === prevEditorState.read($text)) return;
          refused.current = false;
          editorState.read(() => {
            const now = $text();
            if (shownTexts.current.editor === editor) shownTexts.current.texts.add(now);
            // Lexical can commit a keystroke in the same update as a redraw from the page: the tag
            // alone would hide that typing, so only the exact text the page set is not reported.
            if (tags.has(PAGE_TAG) && now === pageText.current) return;
            typed.current(now, $caret());
          });
          revealTypedLine(editor.getRootElement());
        },
      ),
    [editor],
  );
  useLayoutEffect(
    () =>
      mergeRegister(
        editor.registerCommand(
          KEY_DOWN_COMMAND,
          (_, at) => $takeSelection(at),
          COMMAND_PRIORITY_CRITICAL,
        ),
        editor.registerCommand(BEFORE_INPUT_COMMAND, $leaveLink, COMMAND_PRIORITY_CRITICAL),
        editor.registerCommand(COMPOSITION_START_COMMAND, $leaveLink, COMMAND_PRIORITY_CRITICAL),
        editor.registerCommand(PASTE_COMMAND, $leaveLink, COMMAND_PRIORITY_CRITICAL),
      ),
    [editor],
  );
  // Letters that are being composed stay as they are until the person is done. With `draw` nothing
  // is missed by waiting.
  const [composed, setComposed] = useState(0);
  const waits = useRef(false);
  useLayoutEffect(() => {
    // After Lexical's own handling of the same event.
    const ended = () => setTimeout(() => waits.current && setComposed((now) => now + 1));
    return editor.registerRootListener((root, before) => {
      before?.removeEventListener('compositionend', ended);
      root?.addEventListener('compositionend', ended);
    });
  }, [editor]);
  useLayoutEffect(() => {
    waits.current = !!draw && editor.isComposing();
    if (waits.current) return;
    const [now, kept] = editor.getEditorState().read(() => [$text(), $caret()]);
    // From the page while the focus is here, as with new marks below.
    const root = editor.getRootElement();
    const at = root?.contains(root.ownerDocument.activeElement) ? domRange(root, now).at : kept;
    // Initial text and the explicit focus on mount share the same Lexical update.
    const initial = shownTexts.current.editor !== editor;
    const seen = initial ? new Set<string>() : shownTexts.current.texts;
    const latest =
      draw?.(initial ? undefined : { text: now, caret: at }) ?? (initial ? first?.() : undefined);
    const { late, shown, texts } = latest
      ? { late: false, shown: latest.text, texts: new Set([latest.text]) }
      : textRedraw(seen, now, from, text);
    shownTexts.current = { editor, texts };
    if (now === shown) return;
    pageText.current = latest ? shown : text;
    editor.update(
      () =>
        late
          ? $replace(shown, marksTyped(text, shown, displayMarks), caretThrough(now, shown, at))
          : $replace(
              shown,
              marksTyped(text, shown, displayMarks),
              latest?.caret ?? (follows && now === from ? caretThrough(now, shown, at) : caret),
            ),
      { tag: pageUpdateTags(editor, initial) },
    );
    // Only a new text from the page moves the caret; the caret alone never does.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editor, version, composed]);
  // New marks on the text the editor shows (a format key, another writer's) redraw it where the
  // selection is; marks for a text the editor no longer shows wait for that text.
  useLayoutEffect(() => {
    if (ahead || editor.isComposing()) return;
    const [now, drawn] = editor.getEditorState().read(() => [$text(), $looks()]);
    if (now !== text || drawn === looksOf(text, displayMarks)) return;
    // The selection from the DOM: Lexical takes a caret move on the next `selectionchange`, so
    // its own selection can still be an earlier one, and the redraw would put the caret back.
    const root = editor.getRootElement();
    const dom = root ? domRange(root, text) : undefined;
    pageText.current = text;
    editor.update(
      () => {
        const { anchor, focus } = dom
          ? { anchor: dom.at, focus: dom.at === dom.from ? dom.to : dom.from }
          : $selected();
        $replace(text, displayMarks, anchor, focus);
      },
      { tag: pageUpdateTags(editor) },
    );
  }, [editor, displayMarks, text, ahead]);
  useLayoutEffect(() => {
    const root = editor.getRootElement();
    if (!root) return;
    const beforeInput = (event: InputEvent) => {
      if (!event.cancelable || !event.inputType.startsWith('insert') || !event.data) return;
      const value = drawnText(root);
      const { from, to } = domRange(root, value);
      const next =
        value.slice(0, utf16Offset(value, from)) + event.data + value.slice(utf16Offset(value, to));
      if (byteLength(next) <= maxBytes && textFits?.(next) !== false) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      if (!refused.current) onFull?.();
      refused.current = true;
    };
    root.addEventListener('beforeinput', beforeInput, true);
    return () => root.removeEventListener('beforeinput', beforeInput, true);
  }, [editor, maxBytes, onFull, textFits]);
  // Lexical puts the text and the caret into the page a moment after this. A redraw in between
  // (the page's next view) finds the focus elsewhere and leaves the caret alone, so the keys after
  // it had no place (#9228): both are in the page when this ends.
  useLayoutEffect(() => {
    editor.focus();
    editor.update(() => {}, { discrete: true });
  }, [editor]);
  /** The range ⌘K opened the link popover on, with the text it was opened in (#7218). */
  const [link, setLink] = useState<LinkTarget & { text: string }>();
  /** Close the popover; with `refocus`, the text takes the focus back with the range selected
   * (focus in the field took the editor's selection away). */
  const closeLink = (refocus: boolean) => {
    setLink(undefined);
    if (!refocus || !link) return;
    const now = editor.getEditorState().read($text);
    if (now === link.text) {
      pageText.current = now;
      editor.update(() => $replace(now, displayMarks, link.from, link.to), {
        tag: [PAGE_TAG, HISTORY_MERGE_TAG],
      });
    }
    editor.focus();
  };
  // The field takes the focus, which drops the selection; a decoration keeps the target marked
  // while the popover is open, as the comment composer does.
  useEffect(() => {
    const root = editor.getRootElement();
    if (!link || !root || typeof Highlight === 'undefined') return;
    const range = textRange(
      root,
      utf16Offset(link.text, link.from),
      utf16Offset(link.text, link.to),
    );
    if (!range) return;
    CSS.highlights.set('tmt-block-link-target', new Highlight(range));
    return () => {
      CSS.highlights.delete('tmt-block-link-target');
    };
  }, [editor, link]);
  /** ⌘/Ctrl+K: a selection opens the popover on it, a caret in a link selects that link and opens
   * it; a caret anywhere else does nothing. */
  const openLink = (now: string, from: number, to: number) => {
    const links = (marks ?? []).filter((mark) => mark.mark === 'link');
    const run =
      from === to
        ? links.find((mark) => mark.from <= from && from <= mark.to)
        : links.find((mark) => mark.from <= from && to <= mark.to);
    if (from === to && !run) return;
    const range = from === to ? { from: run!.from, to: run!.to } : { from, to };
    if (from === to) {
      pageText.current = now;
      editor.update(() => $replace(now, displayMarks, range.from, range.to), {
        tag: [PAGE_TAG, HISTORY_MERGE_TAG],
      });
    }
    setLink({ ...range, value: typeof run?.value === 'string' ? run.value : '', text: now });
  };
  const content = (
    <ContentEditable
      className="tmt-block-editor-text"
      aria-label={label}
      {...(placeholder
        ? {
            'aria-placeholder': placeholder,
            placeholder: (
              <div className="tmt-block-editor-placeholder" aria-hidden="true">
                {placeholder}
              </div>
            ),
          }
        : { placeholder: null })}
      onPointerOver={(event) => {
        const node = event.target;
        if (
          references &&
          node instanceof HTMLElement &&
          node.style.textDecoration.includes('underline')
        )
          node.title = '⌘/Ctrl-click to open in a new tab';
      }}
      onClickCapture={(event) => {
        if (!(event.metaKey || event.ctrlKey)) return;
        const now = editor.getEditorState().read($text);
        const at =
          pointerOffset(event.currentTarget, now, event.clientX, event.clientY) ??
          domRange(event.currentTarget, now).at;
        const reference =
          now === text && displayLinks.find((link) => link.from <= at && link.to > at);
        if (reference && references) {
          event.preventDefault();
          event.stopPropagation();
          references.open(reference.href, true);
          return;
        }
        const run = marks?.find((mark) => mark.mark === 'link' && mark.from <= at && mark.to > at);
        const href = linkHref(run?.value);
        if (!href || !onLink) return;
        event.preventDefault();
        onLink(href);
      }}
      onPasteCapture={(event) => {
        const plain = event.clipboardData.getData('text/plain');
        const url = plain.trim();
        const now = editor.getEditorState().read($text);
        const { from, to } = domRange(event.currentTarget, now);
        if (onPasteUrl && linkHref(url) && from < to && onPasteUrl(url, now, { from, to })) {
          event.preventDefault();
          event.stopPropagation();
          return;
        }
        const html = event.clipboardData.getData('text/html');
        if (onPasteStructure?.(html, plain, now, { from, to })) {
          event.preventDefault();
          event.stopPropagation();
        }
      }}
      onKeyDownCapture={(event) => {
        // An IME composition owns its keys until it ends.
        if (event.nativeEvent.isComposing) return;
        const now = editor.getEditorState().read($text);
        // The caret from the DOM: Lexical takes a selection change on the next `selectionchange`,
        // so at a keydown its own selection can still be an earlier one.
        const { at, from, to } = domRange(event.currentTarget, now);
        if (
          onSetLink &&
          (event.metaKey || event.ctrlKey) &&
          !event.altKey &&
          !event.shiftKey &&
          event.key.toLowerCase() === 'k'
        ) {
          event.preventDefault();
          event.stopPropagation();
          openLink(now, from, to);
          return;
        }
        if (onKey?.(event, now, at, { from, to })) {
          event.preventDefault();
          event.stopPropagation();
        }
      }}
    />
  );
  if (!link) return content;
  const range = { from: link.from, to: link.to };
  return (
    <>
      {content}
      <BlockLinkPopover
        target={link}
        onApply={(url) => {
          closeLink(true);
          onSetLink?.(url, link.text, range);
        }}
        onRemove={() => {
          closeLink(true);
          onSetLink?.(null, link.text, range);
        }}
        onOpen={(href) => {
          closeLink(false);
          onLink?.(href);
        }}
        onClose={closeLink}
      />
    </>
  );
}
