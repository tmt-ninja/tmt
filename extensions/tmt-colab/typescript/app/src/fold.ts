import { BLOCKS } from './blocks.js';
import { id as blockId, object } from './closed.js';
import { attachment, exactKeys, generatedId, requireValue } from '@tmt/colab-client';
import {
  BASELINE_UPDATE_BYTES,
  READ_TAIL_UPDATES,
  UPDATE_BYTES,
  STATE_BYTES,
  WRITE_TAIL_BYTES,
  WRITE_TAIL_UPDATES,
  WORK_FIELD_KEYS,
  validateProjection,
  validateOwn,
  type FoldCommand,
  type FoldResult,
  type DecoderCommand,
  type ContentSnapshot,
  type ContentPreparation,
  validateContentUpdates,
  sameContent,
} from './fold-protocol.js';

const DECODE_BASE_MS = 2000;
const DECODE_MS_PER_MIB = 1000;
/** The bytes one command asks the decoder to read; commands that carry no foreign bytes count zero. */
function inputBytes(command: DecoderCommand): number {
  switch (command.type) {
    case 'apply':
    case 'check':
      return (
        command.updates.reduce((n, v) => n + v.length, 0) +
        (command.own ?? []).reduce((n, v) => n + v.update.length, 0)
      );
    case 'checkpoint':
    case 'baseline':
    case 'own-conflict':
      return command.update.length;
    case 'prepare-content':
      return command.source.length + command.base.source.length;
    default:
      return 0;
  }
}
/** The time budget of one command: a 2 s floor, growing 1 s per MiB read, so a large legitimate
 * checkpoint on a slow machine finishes while a stalled decoder is still terminated. Input is
 * capped by the state limits above, so the budget is too. */
export const decodeBudgetMs = (command: DecoderCommand) =>
  DECODE_BASE_MS + Math.floor((inputBytes(command) * DECODE_MS_PER_MIB) / (1024 * 1024));

/** Fixed, non-sensitive reasons why a decoder cannot accept a command. */
export type DecoderUnavailableReason =
  | 'Decoder unavailable: busy'
  | 'Decoder unavailable: closed'
  | 'Decoder unavailable: worker error'
  | 'Decoder unavailable: invalid output'
  | 'Decoder unavailable: timeout'
  | 'Decoder unavailable: post failed';
type DecoderCloseReason = Exclude<DecoderUnavailableReason, 'Decoder unavailable: busy'>;

/** Preserve the exact JSON byte limit without serializing a large source when a conservative
 * bound already proves the complete state fits. JSON encodes each UTF-16 code unit in at most
 * six UTF-8 bytes; the empty source's quotes are already counted in the remaining JSON.
 * Near the limit, measure the original JSON exactly. */
export function withinStateBytes<T extends { source: string }>(value: T): boolean {
  const encoder = new TextEncoder();
  const rest = encoder.encode(JSON.stringify({ ...value, source: '' })).length;
  if (rest + value.source.length * 6 <= STATE_BYTES) return true;
  return encoder.encode(JSON.stringify(value)).length <= STATE_BYTES;
}

/** Decoder output is checked again by the authority-holding parent. Failure
 * terminates the Worker and flags the binding; callers must resync from scratch. */
export class Fold {
  #worker: Worker;
  #pending: {
    id: number;
    resolve(value: FoldResult | ContentPreparation): void;
    expected?: ContentSnapshot;
    noop?: boolean;
    reject(error: Error): void;
    writers: Set<string>;
    commit: boolean;
    blockBase?: number;
  } | null = null;
  #writers = new Set<string>();
  #blocks: { id: number; blocks: NonNullable<FoldResult['blocks']> } | undefined;
  #next = 0;
  #closed = false;
  #closedReason: DecoderCloseReason = 'Decoder unavailable: closed';
  #timer: ReturnType<typeof setTimeout> | undefined;
  constructor(
    worker = new Worker(new URL('./fold.worker.ts', import.meta.url), { type: 'module' }),
  ) {
    this.#worker = worker;
    worker.onerror = () => this.#close('Decoder unavailable: worker error');
    worker.onmessage = (event: MessageEvent<unknown>) => {
      try {
        if (this.#pending?.expected) {
          const value = event.data as ContentPreparation & { id: number; type: string };
          exactKeys(value, [
            'id',
            'type',
            'kind',
            'projection',
            ...(value.kind === 'updates' ? ['updates'] : []),
          ]);
          if (
            value.id !== this.#pending.id ||
            value.type !== 'prepared-content' ||
            (value.kind !== 'updates' && value.kind !== 'noop')
          )
            throw new Error('Invalid content preparation');
          exactKeys(value.projection, [
            'source',
            'title',
            'own',
            ...(Object.hasOwn(value.projection, 'icon') ? ['icon'] : []),
            ...(Object.hasOwn(value.projection, 'publisherAgent') ? ['publisherAgent'] : []),
            ...(Object.hasOwn(value.projection, 'originalAuthor') ? ['originalAuthor'] : []),
            ...(Object.hasOwn(value.projection, 'layout') ? ['layout'] : []),
            ...(Object.hasOwn(value.projection, 'layoutReason') ? ['layoutReason'] : []),
            ...(Object.hasOwn(value.projection, 'creationRecipient') ? ['creationRecipient'] : []),
            ...(Object.hasOwn(value.projection, 'creator') ? ['creator'] : []),
            ...(Object.hasOwn(value.projection, 'questions') ? ['questions'] : []),
            ...(Object.hasOwn(value.projection, 'template') ? ['template'] : []),
            ...(Object.hasOwn(value.projection, 'fromTemplate') ? ['fromTemplate'] : []),
            ...(Object.hasOwn(value.projection, 'convertedAt') ? ['convertedAt'] : []),
            ...(Object.hasOwn(value.projection, 'legacyLayout') ? ['legacyLayout'] : []),
            ...(Object.hasOwn(value.projection, 'attachments') ? ['attachments'] : []),
            ...(Object.hasOwn(value.projection, 'work') ? ['work'] : []),
            ...(Object.hasOwn(value.projection, 'pageState') ? ['pageState'] : []),
            ...(Object.hasOwn(value.projection, 'resources') ? ['resources'] : []),
            ...WORK_FIELD_KEYS.filter((key) => Object.hasOwn(value.projection, key)),
          ]);
          validateProjection(value.projection);
          validateOwn(value.projection.own);
          if (
            !sameContent(value.projection, this.#pending.expected) ||
            !withinStateBytes(value.projection)
          )
            throw new Error('Content preparation projection mismatch');
          if (value.kind === 'updates') validateContentUpdates(value.updates);
          if ((value.kind === 'noop') !== this.#pending.noop)
            throw new Error('Invalid content preparation outcome');
          const pending = this.#pending;
          this.#pending = null;
          clearTimeout(this.#timer);
          pending.resolve(
            value.kind === 'noop'
              ? { kind: 'noop', projection: value.projection }
              : { kind: 'updates', projection: value.projection, updates: value.updates },
          );
          return;
        }
        exactKeys(event.data, [
          'id',
          'source',
          'title',
          'update',
          'own',
          ...(Object.hasOwn(event.data as object, 'icon') ? ['icon'] : []),
          ...(Object.hasOwn(event.data as object, 'originalAuthor') ? ['originalAuthor'] : []),
          ...(Object.hasOwn(event.data as object, 'layout') ? ['layout'] : []),
          ...(Object.hasOwn(event.data as object, 'layoutReason') ? ['layoutReason'] : []),
          ...(Object.hasOwn(event.data as object, 'publisherAgent') ? ['publisherAgent'] : []),
          ...(Object.hasOwn(event.data as object, 'attachments') ? ['attachments'] : []),
          ...(Object.hasOwn(event.data as object, 'pageType') ? ['pageType'] : []),
          ...(Object.hasOwn(event.data as object, 'shell') ? ['shell'] : []),
          ...(Object.hasOwn(event.data as object, 'blocks') ? ['blocks'] : []),
          ...(Object.hasOwn(event.data as object, 'blockPatch') ? ['blockPatch'] : []),
          ...(Object.hasOwn(event.data as object, 'work') ? ['work'] : []),
          ...(Object.hasOwn(event.data as object, 'pageState') ? ['pageState'] : []),
          ...(Object.hasOwn(event.data as object, 'resources') ? ['resources'] : []),
          ...WORK_FIELD_KEYS.filter((key) => Object.hasOwn(event.data as object, key)),
          ...(Object.hasOwn(event.data as object, 'creator') ? ['creator'] : []),
          ...(Object.hasOwn(event.data as object, 'questions') ? ['questions'] : []),
          ...(Object.hasOwn(event.data as object, 'template') ? ['template'] : []),
          ...(Object.hasOwn(event.data as object, 'fromTemplate') ? ['fromTemplate'] : []),
          ...(Object.hasOwn(event.data as object, 'convertedAt') ? ['convertedAt'] : []),
          ...(Object.hasOwn(event.data as object, 'legacyLayout') ? ['legacyLayout'] : []),
          ...(Object.hasOwn(event.data as object, 'creationRecipient')
            ? ['creationRecipient']
            : []),
        ]);
        const value = event.data as unknown as FoldResult & { id: number; error?: string };
        if (!this.#pending || value.id !== this.#pending.id || value.error)
          throw new Error('Rejected decoder output');
        if (Object.hasOwn(event.data as object, 'blockPatch')) {
          const { blockPatch } = event.data;
          exactKeys(blockPatch, ['base', 'changes']);
          const previous = this.#blocks;
          requireValue(
            previous !== undefined &&
              blockPatch.base === previous.id &&
              blockPatch.base === this.#pending.blockBase &&
              !Object.hasOwn(value, 'blocks'),
          );
          const entries = Object.entries(object(blockPatch.changes));
          requireValue(entries.length <= 2 * BLOCKS);
          const blocks = { ...previous.blocks };
          for (const [key, block] of entries) {
            blockId(key);
            if (block === null) {
              requireValue(Object.hasOwn(blocks, key));
              delete blocks[key];
            } else blocks[key] = block as (typeof blocks)[string];
          }
          value.blocks = blocks;
        }
        validateProjection(value);
        validateOwn(value.own);
        requireValue(
          Object.keys(value.own).length === this.#pending.writers.size &&
            Object.keys(value.own).every((writer) => this.#pending!.writers.has(writer)),
        );
        if (
          !withinStateBytes({
            source: value.source,
            title: value.title,
            icon: value.icon,
            publisherAgent: value.publisherAgent,
            originalAuthor: value.originalAuthor,
            layout: value.layout,
            layoutReason: value.layoutReason,
            creationRecipient: value.creationRecipient,
            creator: value.creator,
            questions: value.questions,
            template: value.template,
            fromTemplate: value.fromTemplate,
            convertedAt: value.convertedAt,
            legacyLayout: value.legacyLayout,
            attachments: value.attachments,
            pageType: value.pageType,
            shell: value.shell,
            blocks: value.blocks,
            work: value.work,
            pageState: value.pageState,
            resources: value.resources,
            owner: value.owner,
            priority: value.priority,
            next: value.next,
            blocked: value.blocked,
            own: value.own,
          })
        )
          throw new Error('Decoder projection capacity');
        if (!(value.update instanceof Uint8Array) || value.update.length > UPDATE_BYTES)
          throw new Error('Invalid decoder output');
        const pending = this.#pending;
        if (pending.commit) {
          this.#writers = pending.writers;
          this.#blocks = value.blocks ? { id: pending.id, blocks: value.blocks } : undefined;
        }
        this.#pending = null;
        clearTimeout(this.#timer);
        pending.resolve({
          source: value.source,
          title: value.title,
          ...(value.icon === undefined ? {} : { icon: value.icon }),
          ...(value.originalAuthor === undefined ? {} : { originalAuthor: value.originalAuthor }),
          ...(value.layout === undefined ? {} : { layout: value.layout }),
          ...(value.layoutReason === undefined ? {} : { layoutReason: value.layoutReason }),
          ...(Object.hasOwn(value, 'attachments') ? { attachments: value.attachments } : {}),
          ...(Object.hasOwn(value, 'pageType')
            ? {
                pageType: value.pageType,
                ...(value.pageType === 'shell' ? { shell: value.shell } : {}),
              }
            : {}),
          ...(Object.hasOwn(value, 'blocks') ? { blocks: value.blocks } : {}),
          ...(Object.hasOwn(value, 'work') ? { work: value.work } : {}),
          ...(Object.hasOwn(value, 'pageState') ? { pageState: value.pageState } : {}),
          ...(Object.hasOwn(value, 'resources') ? { resources: value.resources } : {}),
          ...(Object.hasOwn(value, 'owner') ? { owner: value.owner } : {}),
          ...(Object.hasOwn(value, 'priority') ? { priority: value.priority } : {}),
          ...(Object.hasOwn(value, 'next') ? { next: value.next } : {}),
          ...(Object.hasOwn(value, 'blocked') ? { blocked: value.blocked } : {}),
          ...(Object.hasOwn(value, 'team') ? { team: value.team } : {}),
          ...(Object.hasOwn(value, 'agent') ? { agent: value.agent } : {}),
          ...(Object.hasOwn(value, 'creator') ? { creator: value.creator } : {}),
          ...(Object.hasOwn(value, 'questions') ? { questions: value.questions } : {}),
          ...(Object.hasOwn(value, 'template') ? { template: value.template } : {}),
          ...(Object.hasOwn(value, 'fromTemplate') ? { fromTemplate: value.fromTemplate } : {}),
          ...(Object.hasOwn(value, 'convertedAt') ? { convertedAt: value.convertedAt } : {}),
          ...(Object.hasOwn(value, 'legacyLayout') ? { legacyLayout: value.legacyLayout } : {}),
          ...(value.publisherAgent === undefined ? {} : { publisherAgent: value.publisherAgent }),
          ...(value.creationRecipient === undefined
            ? {}
            : { creationRecipient: value.creationRecipient }),
          own: value.own,
          update: value.update,
        });
      } catch {
        this.#close('Decoder unavailable: invalid output');
      }
    };
  }
  run(command: FoldCommand, incremental = false): Promise<FoldResult> {
    const base = incremental ? this.#blocks?.id : undefined;
    return this.#run(
      command.type === 'apply' && base !== undefined ? { ...command, blockBase: base } : command,
    ) as Promise<FoldResult>;
  }
  /** Private preparation seam; never commits or publishes these deltas. */
  prepareContent(
    source: string,
    base: ContentSnapshot,
    attachments?: attachment.DocumentChange,
  ): Promise<ContentPreparation> {
    if (base.pageType !== undefined)
      throw new Error('HTML source operations cannot replace a dashboard or a page of blocks');
    exactKeys(base, [
      'source',
      'title',
      'own',
      ...(Object.hasOwn(base, 'icon') ? ['icon'] : []),
      ...(Object.hasOwn(base, 'publisherAgent') ? ['publisherAgent'] : []),
      ...(Object.hasOwn(base, 'originalAuthor') ? ['originalAuthor'] : []),
      ...(Object.hasOwn(base, 'layout') ? ['layout'] : []),
      ...(Object.hasOwn(base, 'layoutReason') ? ['layoutReason'] : []),
      ...(Object.hasOwn(base, 'creationRecipient') ? ['creationRecipient'] : []),
      ...(Object.hasOwn(base, 'creator') ? ['creator'] : []),
      ...(Object.hasOwn(base, 'questions') ? ['questions'] : []),
      ...(Object.hasOwn(base, 'template') ? ['template'] : []),
      ...(Object.hasOwn(base, 'fromTemplate') ? ['fromTemplate'] : []),
      ...(Object.hasOwn(base, 'convertedAt') ? ['convertedAt'] : []),
      ...(Object.hasOwn(base, 'legacyLayout') ? ['legacyLayout'] : []),
      ...(Object.hasOwn(base, 'attachments') ? ['attachments'] : []),
      ...(Object.hasOwn(base, 'work') ? ['work'] : []),
      ...(Object.hasOwn(base, 'pageState') ? ['pageState'] : []),
      ...(Object.hasOwn(base, 'resources') ? ['resources'] : []),
      ...WORK_FIELD_KEYS.filter((key) => Object.hasOwn(base, key)),
    ]);
    validateProjection(base);
    validateProjection({ ...base, source });
    validateOwn(base.own);
    if (!withinStateBytes({ ...base, source })) throw new Error('Decoder input capacity');
    return this.#run({
      type: 'prepare-content',
      source,
      base: structuredClone(base),
      ...(attachments === undefined
        ? {}
        : { attachments: attachment.documentChange(structuredClone(attachments)) }),
    }) as Promise<ContentPreparation>;
  }
  #run(command: DecoderCommand): Promise<FoldResult | ContentPreparation> {
    if (this.#closed) return Promise.reject(new Error(this.#closedReason));
    if (this.#pending) return Promise.reject(new Error('Decoder unavailable: busy'));
    if (
      (command.type === 'apply' || command.type === 'check') &&
      (command.updates.length + (command.own?.length ?? 0) >
        (command.type === 'apply' ? READ_TAIL_UPDATES : WRITE_TAIL_UPDATES) ||
        command.updates.reduce((n, v) => n + v.length, 0) +
          (command.own ?? []).reduce((n, v) => n + v.update.length, 0) >
          (command.type === 'apply' ? STATE_BYTES : WRITE_TAIL_BYTES))
    )
      return Promise.reject(new Error('Decoder input capacity'));
    if (command.type === 'checkpoint' && command.update.length > STATE_BYTES)
      return Promise.reject(new Error('Decoder checkpoint capacity'));
    if (
      command.type === 'baseline' &&
      (command.update.length > BASELINE_UPDATE_BYTES ||
        command.sourceDigest.length !== 32 ||
        command.commitment.length !== 32)
    )
      return Promise.reject(new Error('Decoder baseline capacity'));
    const writers = new Set(this.#writers);
    for (const writer of command.type === 'prepare-own' ||
    command.type === 'encode-own' ||
    command.type === 'own-conflict'
      ? [command.writer]
      : command.type === 'checkpoint'
        ? command.writer === undefined
          ? []
          : [command.writer]
        : command.type === 'apply' || command.type === 'check'
          ? (command.own ?? []).map((v) => v.writer)
          : []) {
      generatedId(writer);
      writers.add(writer);
    }
    if (writers.size > 256) return Promise.reject(new Error('Decoder writer capacity'));
    return new Promise((resolve, reject) => {
      const id = ++this.#next;
      this.#pending = {
        id,
        resolve,
        reject,
        ...(command.type === 'prepare-content'
          ? {
              expected: { ...command.base, source: command.source },
              noop: command.source === command.base.source,
            }
          : {}),
        writers,
        ...(command.type === 'apply' && command.blockBase !== undefined
          ? { blockBase: command.blockBase }
          : {}),
        commit:
          command.type !== 'check' &&
          command.type !== 'prepare-own' &&
          command.type !== 'encode-own' &&
          command.type !== 'own-conflict' &&
          command.type !== 'prepare-content',
      };
      this.#timer = setTimeout(
        () => this.#close('Decoder unavailable: timeout'),
        decodeBudgetMs(command),
      );
      try {
        this.#worker.postMessage({ id, command });
      } catch {
        this.#close('Decoder unavailable: post failed');
      }
    });
  }
  get idle() {
    return !this.#closed && !this.#pending;
  }
  close() {
    this.#close('Decoder unavailable: closed');
  }
  #close(reason: DecoderCloseReason) {
    if (this.#closed) return;
    this.#closedReason = reason;
    this.#closed = true;
    clearTimeout(this.#timer);
    this.#worker.terminate();
    this.#blocks = undefined;
    this.#pending?.reject(new Error('Decoder failed or exceeded its time budget'));
    this.#pending = null;
  }
}
