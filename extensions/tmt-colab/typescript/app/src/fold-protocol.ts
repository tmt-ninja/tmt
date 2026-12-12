import { validateEditLockLimits } from './edit-locks.js';
import { validTeam } from './team.js';
import { validPageIcon } from './page-icon.js';
import { validateResourceState, type ResourceState } from './resource-state.js';
import { metadataRequest } from '@tmt/colab-client';
import { validateNeedsYouAcknowledgement } from './needs-you-acknowledgement.js';
import { validateDiscussionRecord } from './thread-records.js';
import { validateShell, type Shell } from './shell.js';
import { validateBlocks, type BlockEntry } from './blocks.js';
import { canonical } from './closed.js';
import { validateWork, type StoredWork } from './work.js';
import {
  validateTemplateMark,
  validateTemplateSource,
  type TemplateMark,
  type TemplateSource,
} from './template-marks.js';
import {
  validatePageCreator,
  validateQuestionRegistry,
  validateRegisteredAgent,
  type RegisteredAgent,
  type PageCreator,
  type RegisteredQuestion,
} from './question-registry.js';
import {
  attachment,
  coreId,
  editRequest,
  exactKeys,
  generatedId,
  requireValue,
  text,
} from '@tmt/colab-client';
/** Plaintext-only decoder protocol. No CryptoKeys or transport capabilities. */
// Mirror decoder.rs: UPDATE_BYTES, WRITE_TAIL_UPDATES, WRITE_TAIL_BYTES, UPDATES, STATE_BYTES and
// BASELINE_UPDATE_BYTES, and limits.rs OWN_RECORDS. Read admission is wider; prepare/check still use
// write limits.
export const SOURCE_BYTES = 2 * 1024 * 1024;
export const CONTENT_CHUNK_BYTES = 192 * 1024;
export const UPDATE_BYTES = 256 * 1024;
/** Records in one own update. */
export const OWN_RECORDS = 32;
export const WRITE_TAIL_UPDATES = 200;
export const WRITE_TAIL_BYTES = 4 * 1024 * 1024;
export const READ_TAIL_UPDATES = 5_000;
export const STATE_BYTES = 24 * 1024 * 1024;
export const BASELINE_UPDATE_BYTES = STATE_BYTES + UPDATE_BYTES + 1024;
export const WORK_FIELD_KEYS = ['owner', 'priority', 'next', 'blocked', 'team', 'agent'] as const;
export type OwnRoot = 'threads' | 'intents' | 'messages' | 'replies';
export type FoldCommand =
  | { type: 'apply'; updates: Uint8Array[]; own?: OwnUpdate[]; blockBase?: number }
  | { type: 'check'; updates: Uint8Array[]; own?: OwnUpdate[] }
  | { type: 'checkpoint'; update: Uint8Array; writer?: string }
  /** The state encoding of one writer's own document, or an empty update when it must not be
   * published as a checkpoint (see `encodeOwn` in the worker). Reads only; commits nothing. */
  | { type: 'encode-own'; writer: string }
  /** Whether `update` sets an own key of `writer` that already holds a different value. Reads
   * only; commits nothing. The result's `update` is empty when there is no conflict and
   * non-empty when there is, so a conflict is an answer, never a rejected command. A key
   * holding the byte-identical value is already present, not a conflict. */
  | { type: 'own-conflict'; writer: string; update: Uint8Array }
  | {
      type: 'prepare-own';
      writer: string;
      records: OwnRecord[];
    }
  | {
      type: 'baseline';
      update: Uint8Array;
      title: string;
      sourceDigest: Uint8Array;
      commitment: Uint8Array;
    };
export interface OwnRecord {
  root: OwnRoot;
  key: string;
  value: JsonValue;
}
export interface CreationRecipient {
  machineId: string;
  agentId: string;
}
export function validateCreationRecipient(value: unknown): asserts value is CreationRecipient {
  requireValue(value !== null && typeof value === 'object');
  exactKeys(value, ['machineId', 'agentId']);
  requireValue(typeof value.machineId === 'string' && typeof value.agentId === 'string');
  generatedId(value.machineId);
  coreId(value.agentId);
}
/** A block map delta against the last committed worker reply named by the apply request. */
export interface BlockPatch {
  base: number;
  changes: Record<string, BlockEntry | null>;
}

export interface Projection {
  creator?: PageCreator;
  questions?: RegisteredQuestion[];
  template?: TemplateMark;
  fromTemplate?: TemplateSource;
  /** Structured content retains an empty wire text container; never render it as HTML. */
  pageType?: 'shell' | 'blocks';
  shell?: Shell;
  /** A page of blocks (`pageType` `blocks`): its `blocks` root, validated by `validateBlocks`. */
  blocks?: Record<string, BlockEntry>;
  /** An ordinary page's sub-pages and summary (`meta.work`); never on a dashboard. */
  work?: StoredWork;
  pageState?: 'todo' | 'in-progress' | 'done';
  resources?: ResourceState;
  owner?: RegisteredAgent;
  priority?: 'high' | 'normal' | 'low';
  next?: string;
  blocked?: string;
  /** The squad whose Work page this is (#7314); the owner admits one page per team. */
  team?: string;
  /** The saved agent whose own page this is (#7522); the owner admits one page per agent. */
  agent?: RegisteredAgent;
  attachments?: attachment.AttachmentDescriptor[];
  /** The time (ms) a page was converted in place to blocks (`meta.convertedAt`); a page of blocks
   * alone has it. */
  convertedAt?: number;
  legacyLayout?: { layout: 'column' | 'full' | 'canvas'; layoutReason?: string };
  creationRecipient?: CreationRecipient;
  source: string;
  title: string;
  /** The page's icon (`meta.icon`, #6997): one emoji, as `validPageIcon` says. */
  icon?: string;
  publisherAgent?: string;
  originalAuthor?: string;
  /** How Colab frames the page (`meta.layout`); absent is `freeform`. Mirrors decoder.rs. */
  layout?: 'column' | 'full' | 'canvas';
  /** Why a `canvas` page draws its own frame (`meta.layoutReason`); canvas only. */
  layoutReason?: string;
}
/** One trimmed line, at most 1024 UTF-8 bytes. Mirrors `valid_layout_reason` in decoder.rs. */
export const LAYOUT_REASON_BYTES = 1024;
function validLayoutReason(value: unknown): boolean {
  return (
    typeof value === 'string' &&
    value !== '' &&
    value.trim() === value &&
    text(value).length <= LAYOUT_REASON_BYTES &&
    !/[\p{Cc}]/u.test(value)
  );
}
export interface OwnUpdate {
  writer: string;
  update: Uint8Array;
}
export interface AdmittedUpdate extends OwnUpdate {
  namespace: 'content' | 'own';
}
export type JsonValue =
  | null
  | boolean
  | number
  | string
  | JsonValue[]
  | { [key: string]: JsonValue };
export interface OwnProjection {
  threads: Record<string, JsonValue>;
  messages: Record<string, JsonValue>;
  intents: Record<string, JsonValue>;
  replies: Record<string, JsonValue>;
}
export type OwnState = Record<string, OwnProjection>;
/** Retired proposal records remain in the writer document but are not projected. */
export function retiredDiscussionRecord(root: string, value: unknown): boolean {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const record = value as Record<string, unknown>;
  return (
    (root === 'threads' && record.kind === 'thread' && Object.hasOwn(record, 'proposal')) ||
    (root === 'messages' && record.kind === 'proposal-decision')
  );
}
export function validateOwn(value: unknown): asserts value is OwnState {
  requireValue(value !== null && typeof value === 'object' && !Array.isArray(value));
  requireValue(text(JSON.stringify(value)).length <= STATE_BYTES);
  const pending: unknown[] = [value];
  while (pending.length) {
    const item = pending.pop();
    if (item === null || typeof item === 'boolean') continue;
    if (typeof item === 'string') {
      text(item);
      continue;
    }
    if (typeof item === 'number') {
      requireValue(Number.isFinite(item));
      continue;
    }
    requireValue(item !== undefined && typeof item === 'object');
    if (Array.isArray(item)) for (const child of item) pending.push(child);
    else {
      requireValue(
        Object.getPrototypeOf(item) === Object.prototype || Object.getPrototypeOf(item) === null,
      );
      for (const child of Object.values(item)) pending.push(child);
    }
  }
  let threads = 0;
  const entries = Object.entries(value);
  requireValue(entries.length <= 256);
  for (const [writer, roots] of entries) {
    generatedId(writer);
    exactKeys(roots, ['threads', 'messages', 'intents', 'replies']);
    for (const map of Object.values(roots))
      requireValue(map !== null && typeof map === 'object' && !Array.isArray(map));
    const projection = roots as unknown as OwnProjection;
    for (const [root, map] of Object.entries(projection)) {
      for (const [key, record] of Object.entries(map)) {
        if (
          record &&
          typeof record === 'object' &&
          !Array.isArray(record) &&
          (record as Record<string, unknown>).kind === 'attachment-publication'
        ) {
          const publication = attachment.attachmentPublication(record);
          requireValue(root === 'intents' && key === publication.attachmentId);
        }
        if (
          record &&
          typeof record === 'object' &&
          !Array.isArray(record) &&
          (record as Record<string, unknown>).kind === 'edit-request'
        )
          editRequest.editorRequest(record, root, key);
        if (
          record &&
          typeof record === 'object' &&
          !Array.isArray(record) &&
          (record as Record<string, unknown>).kind === 'needs-you-handled'
        ) {
          requireValue(root === 'messages');
          validateNeedsYouAcknowledgement(key, record);
        }
        if (
          record &&
          typeof record === 'object' &&
          !Array.isArray(record) &&
          (record as Record<string, unknown>).kind === 'edit-result'
        )
          metadataRequest.editResult(record, root, key);
        if (
          record &&
          typeof record === 'object' &&
          !Array.isArray(record) &&
          ['thread', 'comment', 'thread-status', 'thread-notification'].includes(
            String((record as Record<string, unknown>).kind),
          )
        )
          validateDiscussionRecord(root, key, record);
      }
    }
    threads += Object.keys(projection.threads).length;
    for (const message of Object.values(projection.messages)) {
      if (message !== null && typeof message === 'object' && Object.hasOwn(message, 'body')) {
        const body = (message as Record<string, unknown>).body;
        requireValue(typeof body === 'string' && text(body).length <= 16 * 1024);
      }
    }
  }
  requireValue(threads <= 1000);
  validateEditLockLimits(value as OwnState);
}

export interface FoldResult extends Projection {
  own: OwnState;
  update: Uint8Array;
}
export function validateProjection(value: unknown): asserts value is Projection {
  if (!value || typeof value !== 'object') throw new Error('Invalid decoder projection');
  const blocksPage = (value as Projection).pageType === 'blocks';
  // A dashboard has none of these; a page of blocks has a creator, questions and a state, and what
  // it was made from, but no template; an ordinary page has them all.
  if (
    ['creator', 'questions', 'pageState', 'resources', ...WORK_FIELD_KEYS].some((key) =>
      Object.hasOwn(value, key),
    )
  )
    requireValue(
      !Object.hasOwn(value, 'shell') && (!Object.hasOwn(value, 'pageType') || blocksPage),
    );
  if (Object.hasOwn(value, 'template'))
    requireValue(!Object.hasOwn(value, 'pageType') && !Object.hasOwn(value, 'shell'));
  if (Object.hasOwn(value, 'fromTemplate'))
    requireValue(
      !Object.hasOwn(value, 'shell') && (!Object.hasOwn(value, 'pageType') || blocksPage),
    );
  if (Object.hasOwn(value, 'convertedAt')) {
    const at = (value as Projection).convertedAt;
    requireValue(blocksPage && Number.isSafeInteger(at) && (at as number) >= 0);
  }
  if (Object.hasOwn(value, 'legacyLayout')) {
    const legacy = (value as Projection).legacyLayout;
    requireValue(blocksPage && Object.hasOwn(value, 'convertedAt'));
    requireValue(!!legacy && typeof legacy === 'object' && !Array.isArray(legacy));
    exactKeys(legacy, [
      'layout',
      ...(Object.hasOwn(legacy!, 'layoutReason') ? ['layoutReason'] : []),
    ]);
    requireValue(
      (legacy!.layout === 'column' || legacy!.layout === 'full' || legacy!.layout === 'canvas') &&
        (legacy!.layout === 'canvas'
          ? typeof legacy!.layoutReason === 'string' && validLayoutReason(legacy!.layoutReason)
          : legacy!.layoutReason === undefined),
    );
  }
  if (Object.hasOwn(value, 'pageState'))
    requireValue(
      ['todo', 'in-progress', 'done'].includes((value as Projection).pageState as string),
    );
  if (Object.hasOwn(value, 'icon')) requireValue(validPageIcon((value as Projection).icon));
  if (Object.hasOwn(value, 'resources')) validateResourceState((value as Projection).resources);
  const workFields = value as Projection;
  if (Object.hasOwn(value, 'owner')) validateRegisteredAgent(workFields.owner);
  if (Object.hasOwn(value, 'priority'))
    requireValue(['high', 'normal', 'low'].includes(workFields.priority as string));
  if (Object.hasOwn(value, 'team')) requireValue(validTeam(workFields.team));
  if (Object.hasOwn(value, 'agent')) validateRegisteredAgent(workFields.agent);
  for (const key of ['next', 'blocked'] as const) {
    if (Object.hasOwn(value, key)) {
      const line = workFields[key];
      requireValue(
        typeof line === 'string' &&
          [...line].length > 0 &&
          [...line].length <= 200 &&
          !/[\p{Cc}\p{Cs}]/u.test(line),
      );
    }
  }
  if (Object.hasOwn(value, 'template')) validateTemplateMark((value as Projection).template);
  if (Object.hasOwn(value, 'fromTemplate'))
    validateTemplateSource((value as Projection).fromTemplate);
  if (Object.hasOwn(value, 'creator')) validatePageCreator((value as Projection).creator);
  if (Object.hasOwn(value, 'questions')) validateQuestionRegistry((value as Projection).questions);
  const { source, title, publisherAgent, originalAuthor, creationRecipient, layout, layoutReason } =
    value as Projection;
  // The `blocks` root belongs to a page of blocks and to nothing else.
  requireValue(Object.hasOwn(value, 'blocks') === blocksPage);
  if (blocksPage) {
    // No dashboard value; `source` is empty, or the frozen legacy source of a converted page, which
    // is never rendered or written. Work, attachments and what it was made from are checked below
    // as an ordinary page's are, and a template or a layout is refused above and below.
    requireValue(!Object.hasOwn(value, 'shell'));
    validateBlocks((value as Projection).blocks);
  } else if (Object.hasOwn(value, 'pageType') || Object.hasOwn(value, 'shell')) {
    const structured = value as Projection;
    requireValue(
      structured.pageType === 'shell' &&
        Object.hasOwn(value, 'shell') &&
        source === '' &&
        !Object.hasOwn(value, 'attachments'),
    );
    validateShell(structured.shell);
  }
  if (Object.hasOwn(value, 'work')) {
    requireValue(!Object.hasOwn(value, 'pageType') || blocksPage);
    validateWork((value as Projection).work);
  }
  if (Object.hasOwn(value, 'attachments'))
    attachment.attachmentList((value as Projection).attachments, attachment.DOCUMENT_ATTACHMENTS);
  // A reason belongs to a canvas and to nothing else; a dashboard has no layout.
  requireValue(
    (layout === undefined || layout === 'column' || layout === 'full' || layout === 'canvas') &&
      (layoutReason === undefined ? layout !== 'canvas' : layout === 'canvas') &&
      (layoutReason === undefined || validLayoutReason(layoutReason)) &&
      (layout === undefined || !Object.hasOwn(value, 'pageType')),
  );
  if (Object.hasOwn(value, 'creationRecipient')) validateCreationRecipient(creationRecipient);
  if (
    typeof source !== 'string' ||
    typeof title !== 'string' ||
    (publisherAgent !== undefined &&
      (typeof publisherAgent !== 'string' ||
        !publisherAgent ||
        text(publisherAgent).length > 128 ||
        /[\p{Cc}]/u.test(publisherAgent))) ||
    (originalAuthor !== undefined &&
      (typeof originalAuthor !== 'string' ||
        !originalAuthor ||
        text(originalAuthor).length > 128 ||
        /[\p{Cc}]/u.test(originalAuthor))) ||
    text(source).length > SOURCE_BYTES ||
    text(title).length > UPDATE_BYTES
  )
    throw new Error('Invalid decoder projection');
}

/** Detached admitted snapshot. Batch preparation has no publication capability. */
export interface ContentSnapshot extends Projection {
  own: OwnState;
}
export interface PrepareContentCommand {
  type: 'prepare-content';
  source: string;
  base: ContentSnapshot;
  /** A typed change to `meta.attachments`, bound to `source`; absent keeps the list. */
  attachments?: attachment.DocumentChange;
}
export type ContentPreparation =
  | { kind: 'noop'; projection: ContentSnapshot }
  | { kind: 'updates'; projection: ContentSnapshot; updates: Uint8Array[] };
export type DecoderCommand = FoldCommand | PrepareContentCommand;

/** A batch's envelope-sized deltas are bounded independently of read state. */
export function validateContentUpdates(updates: unknown): asserts updates is Uint8Array[] {
  requireValue(
    Array.isArray(updates) && updates.length > 0 && updates.length <= WRITE_TAIL_UPDATES,
  );
  let bytes = 0;
  for (const update of updates) {
    requireValue(
      update instanceof Uint8Array && update.length > 0 && update.length <= UPDATE_BYTES,
    );
    bytes += update.length;
    requireValue(bytes <= WRITE_TAIL_BYTES);
  }
}
export function sameContent(a: ContentSnapshot, b: ContentSnapshot): boolean {
  return (
    a.source === b.source &&
    a.title === b.title &&
    a.icon === b.icon &&
    canonical(a.resources) === canonical(b.resources) &&
    Object.hasOwn(a, 'pageState') === Object.hasOwn(b, 'pageState') &&
    a.pageState === b.pageState &&
    WORK_FIELD_KEYS.every(
      (key) =>
        Object.hasOwn(a, key) === Object.hasOwn(b, key) && canonical(a[key]) === canonical(b[key]),
    ) &&
    a.publisherAgent === b.publisherAgent &&
    a.originalAuthor === b.originalAuthor &&
    Object.hasOwn(a, 'creator') === Object.hasOwn(b, 'creator') &&
    canonical(a.creator) === canonical(b.creator) &&
    Object.hasOwn(a, 'questions') === Object.hasOwn(b, 'questions') &&
    canonical(a.questions) === canonical(b.questions) &&
    Object.hasOwn(a, 'template') === Object.hasOwn(b, 'template') &&
    canonical(a.template) === canonical(b.template) &&
    Object.hasOwn(a, 'fromTemplate') === Object.hasOwn(b, 'fromTemplate') &&
    canonical(a.fromTemplate) === canonical(b.fromTemplate) &&
    Object.hasOwn(a, 'convertedAt') === Object.hasOwn(b, 'convertedAt') &&
    a.convertedAt === b.convertedAt &&
    Object.hasOwn(a, 'legacyLayout') === Object.hasOwn(b, 'legacyLayout') &&
    canonical(a.legacyLayout) === canonical(b.legacyLayout) &&
    a.layout === b.layout &&
    a.layoutReason === b.layoutReason &&
    a.icon === b.icon &&
    Object.hasOwn(a, 'creationRecipient') === Object.hasOwn(b, 'creationRecipient') &&
    a.creationRecipient?.machineId === b.creationRecipient?.machineId &&
    a.creationRecipient?.agentId === b.creationRecipient?.agentId &&
    Object.hasOwn(a, 'work') === Object.hasOwn(b, 'work') &&
    canonical(a.work) === canonical(b.work) &&
    Object.hasOwn(a, 'blocks') === Object.hasOwn(b, 'blocks') &&
    canonical(a.blocks) === canonical(b.blocks) &&
    Object.hasOwn(a, 'attachments') === Object.hasOwn(b, 'attachments') &&
    JSON.stringify(a.attachments?.map(attachment.attachmentDescriptor)) ===
      JSON.stringify(b.attachments?.map(attachment.attachmentDescriptor)) &&
    JSON.stringify(a.own) === JSON.stringify(b.own)
  );
}
