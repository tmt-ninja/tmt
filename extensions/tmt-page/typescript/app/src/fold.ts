import { pageOwner } from './question-registry.js';
import type { BaselineInput } from './baseline.js';
import { BLOCKS } from './blocks.js';
import { id as blockId, object } from './closed.js';
import { exactKeys, generatedId, requireValue } from '@tmt/colab-client';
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
  type AdmittedUpdate,
  type FoldPrefix,
  type FoldCommand,
  type FoldResult,
} from './fold-protocol.js';

/** How long the Worker's own script may take to arrive and start. It comes over the page's
 * connection, so a slow one or a busy machine must not count as a stalled decoder. */
const START_MS = 20_000;
const DECODE_BASE_MS = 2000;
const DECODE_MS_PER_MIB = 1000;
/** The bytes one command asks the decoder to read; commands that carry no foreign bytes count zero. */
function inputBytes(command: FoldCommand): number {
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
    default:
      return 0;
  }
}
/** The time budget of one command, once the Worker runs: a 2 s floor, growing 1 s per MiB read, so a
 * large legitimate checkpoint on a slow machine finishes while a stalled decoder is still
 * terminated. Input is capped by the state limits above, so the budget is too. */
export const decodeBudgetMs = (command: FoldCommand) =>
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
    resolve(value: FoldResult): void;
    reject(error: Error): void;
    writers: Set<string>;
    commit: boolean;
    /** One time budget for each step of the command, and how many steps are done. */
    budgets: readonly number[];
    done: number;
    blockBase?: number;
    baseline?: Pick<BaselineInput, 'title' | 'source'>;
  } | null = null;
  #started = false;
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
        if (!this.#started && object(event.data).started === true) {
          exactKeys(event.data, ['started']);
          this.#started = true;
          if (this.#pending) this.#limit(this.#pending.budgets[0]!);
          return;
        }
        if (Object.hasOwn(object(event.data), 'step')) {
          exactKeys(event.data, ['id', 'step']);
          const pending = this.#pending;
          requireValue(
            this.#started &&
              pending !== null &&
              event.data.id === pending.id &&
              event.data.step === pending.done + 1 &&
              pending.done + 1 < pending.budgets.length,
          );
          this.#limit(pending.budgets[++pending.done]!);
          return;
        }
        exactKeys(event.data, [
          'id',
          ...(this.#pending?.baseline ? ['baseline'] : []),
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
          ...(Object.hasOwn(event.data as object, 'topicOf') ? ['topicOf'] : []),
          ...(Object.hasOwn(event.data as object, 'board') ? ['board'] : []),
          ...(Object.hasOwn(event.data as object, 'legacyLayout') ? ['legacyLayout'] : []),
          ...(Object.hasOwn(event.data as object, 'creationRecipient')
            ? ['creationRecipient']
            : []),
        ]);
        const value = event.data as unknown as FoldResult & { id: number; error?: string };
        if (!this.#pending || value.id !== this.#pending.id || value.error)
          throw new Error('Rejected decoder output');
        requireValue(this.#pending.done === this.#pending.budgets.length - 1);
        // Check the intermediate decoded baseline against the signed source, even
        // when later updates have changed both fields in the final projection.
        if (this.#pending.baseline) {
          const proof = event.data.baseline;
          exactKeys(proof, ['source', 'title']);
          requireValue(
            proof.source === this.#pending.baseline.source &&
              proof.title === this.#pending.baseline.title,
          );
        }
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
            topicOf: value.topicOf,
            board: value.board,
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
        // Every reader of the page sees one owner; the raw fields stay for the export alone.
        const owner = pageOwner(value);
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
          ...(owner === undefined ? {} : { owner }),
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
          ...(Object.hasOwn(value, 'topicOf') ? { topicOf: value.topicOf } : {}),
          ...(Object.hasOwn(value, 'board') ? { board: value.board } : {}),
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
  run(
    input: FoldCommand,
    incremental = false,
    opening?: { baseline: BaselineInput | null; checkpoints: readonly AdmittedUpdate[] },
  ): Promise<FoldResult> {
    const base = incremental ? this.#blocks?.id : undefined;
    const command =
      input.type === 'apply' && base !== undefined ? { ...input, blockBase: base } : input;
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
    let prefix: FoldPrefix | undefined;
    const budgets: number[] = [];
    const baseline = opening?.baseline;
    if (opening) {
      if (command.type !== 'apply' || incremental || opening.checkpoints.length > 256)
        return Promise.reject(new Error('Invalid decoder opening'));
      const bytes =
        inputBytes(command) +
        (baseline?.update.length ?? 0) +
        opening.checkpoints.reduce((n, v) => n + v.update.length, 0);
      if (
        bytes > STATE_BYTES ||
        (baseline && (baseline.sourceDigest.length !== 32 || baseline.commitment.length !== 32))
      )
        return Promise.reject(new Error('Decoder opening capacity'));
      prefix = {
        baseline: baseline
          ? {
              type: 'baseline',
              update: baseline.update,
              title: baseline.title,
              commitment: baseline.commitment,
              sourceDigest: baseline.sourceDigest,
            }
          : undefined,
        checkpoints: opening.checkpoints.map(({ namespace, writer, update }) => {
          if (namespace === 'own') {
            generatedId(writer);
            writers.add(writer);
          }
          return { type: 'checkpoint', update, writer: namespace === 'own' ? writer : undefined };
        }),
      };
      // Each unpublished step still projects and bounds the entire state, and tells when it is
      // done: a decoder that stops is ended within the budget of the step it stopped in.
      if (prefix.baseline) budgets.push(decodeBudgetMs(prefix.baseline));
      for (const checkpoint of prefix.checkpoints) budgets.push(decodeBudgetMs(checkpoint));
    }
    budgets.push(decodeBudgetMs(command));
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
        writers,
        budgets,
        done: 0,
        ...(baseline ? { baseline: { source: baseline.source, title: baseline.title } } : {}),
        ...(command.type === 'apply' && command.blockBase !== undefined
          ? { blockBase: command.blockBase }
          : {}),
        commit:
          command.type !== 'check' &&
          command.type !== 'prepare-own' &&
          command.type !== 'encode-own' &&
          command.type !== 'own-conflict',
      };
      this.#limit(this.#started ? budgets[0]! : START_MS);
      try {
        this.#worker.postMessage({ id, command, ...(prefix ? { prefix } : {}) });
      } catch {
        this.#close('Decoder unavailable: post failed');
      }
    });
  }
  #limit(ms: number) {
    clearTimeout(this.#timer);
    this.#timer = setTimeout(() => this.#close('Decoder unavailable: timeout'), ms);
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
