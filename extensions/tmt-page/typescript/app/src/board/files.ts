import { binary, encodeBinary } from '@tmt/colab-client';
import type { BoardLine } from './line.js';
import { PICTURE_BYTES } from './pictures.js';

/** The board did not take a picture, or does not have it. `message` is the serve's reason. */
export class BoardFileRefused extends Error {
  constructor(
    readonly code: string,
    message?: string,
  ) {
    super(message ?? code);
  }
}

/** The browser asks before it leaves the page, until the returned function is called. */
export function askBeforeLeaving(): () => void {
  const ask = (event: Event) => event.preventDefault();
  globalThis.addEventListener('beforeunload', ask);
  return () => globalThis.removeEventListener('beforeunload', ask);
}

const PART_BYTES = 32 * 1024;
/** So many parts are on their way at once. What a person draws goes out between them. */
const AHEAD = 4;

interface Job {
  readonly id: string;
  /** The parts to send, or those that came. */
  readonly parts: Uint8Array<ArrayBuffer>[];
  kind: string;
  /** Unknown until the first part of a read is here. */
  count: number;
  /** The first part that was not asked for or sent yet, and how many are done. */
  next: number;
  done: number;
  finish(picture: Blob): void;
  fail(error: unknown): void;
}

/**
 * The pictures of an open board (#9466), each named by its bytes. One is added and one is read at a
 * time. After a lost connection the one under way starts again.
 */
export class BoardFiles {
  #line?: BoardLine;
  readonly #adds: Job[] = [];
  readonly #reads: Job[] = [];
  /** What this tab has, or is reading. */
  readonly #pictures = new Map<string, Promise<Blob>>();

  constructor(readonly board: string) {}

  async add(picture: Blob): Promise<string> {
    if (picture.size > PICTURE_BYTES)
      throw new BoardFileRefused(
        'COLAB_CAPACITY',
        'The picture is larger than 1 MiB. Cut it or make it smaller.',
      );
    const bytes = new Uint8Array(await picture.arrayBuffer());
    const hash = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes));
    const id = Array.from(hash, (byte) => byte.toString(16).padStart(2, '0')).join('');
    await this.#store(id, picture.type, bytes);
    this.#pictures.set(id, Promise.resolve(picture));
    return id;
  }
  read(id: string): Promise<Blob> {
    const known = this.#pictures.get(id);
    if (known) return known;
    const read = this.#start(this.#reads, { id, parts: [], kind: '', count: 0 });
    this.#pictures.set(id, read);
    // It can be asked for again, as when its item was here before the picture.
    read.catch(() => this.#pictures.delete(id));
    return read;
  }
  /** Stores a picture again that this tab has. The serve says at once if it still has it too. */
  async keep(id: string): Promise<void> {
    const picture = await this.#pictures.get(id)?.catch(() => undefined);
    if (!picture)
      throw new BoardFileRefused(
        'COLAB_STATE_MISSING',
        'A picture is not with the board any more. Add it again.',
      );
    await this.#store(id, picture.type, new Uint8Array(await picture.arrayBuffer()));
  }

  connect(line: BoardLine) {
    this.#line = line;
    for (const jobs of [this.#adds, this.#reads]) {
      const [job] = jobs;
      if (job) Object.assign(job, { next: 0, done: 0 });
      this.#go(jobs);
    }
  }
  disconnect() {
    this.#line = undefined;
  }
  close(why = new BoardFileRefused('COLAB_UNAVAILABLE')) {
    this.#closed = why;
    this.disconnect();
    for (const job of [...this.#adds.splice(0), ...this.#reads.splice(0)]) job.fail(why);
  }
  /** A picture that was still made smaller comes after that. */
  #closed?: BoardFileRefused;

  receive(frame: Record<string, unknown>) {
    if (!this.#line) return;
    const adding = frame.type === 'board-file-added';
    if (frame.type === 'board-file-refused') {
      const jobs = [this.#adds, this.#reads].find(([job]) => job?.id === frame.file);
      jobs?.shift()?.fail(new BoardFileRefused(frame.code as string, frame.message as string));
      if (jobs) this.#go(jobs);
      return;
    }
    const mine = adding ? this.#adds : this.#reads;
    const [job] = mine;
    if (job?.id !== frame.file) return; // the end of one that started again
    if (adding) job.done = frame.next as number;
    else {
      if (frame.index !== job.done) return;
      job.kind = frame.kind as string;
      job.count = frame.count as number;
      job.parts[job.done++] = binary(frame.bytes, PART_BYTES);
    }
    if (job.done >= job.count) {
      mine.shift();
      job.finish(new Blob(job.parts, { type: job.kind }));
    }
    this.#go(mine);
  }

  async #store(id: string, kind: string, bytes: Uint8Array<ArrayBuffer>) {
    const parts = [];
    for (let at = 0; at < bytes.length; at += PART_BYTES)
      parts.push(bytes.subarray(at, at + PART_BYTES));
    if (!parts.length) throw new BoardFileRefused('COLAB_INVALID');
    const stay = askBeforeLeaving();
    await this.#start(this.#adds, { id, parts, kind, count: parts.length }).finally(stay);
  }
  #start(jobs: Job[], job: Pick<Job, 'id' | 'parts' | 'kind' | 'count'>) {
    return new Promise<Blob>((finish, fail) => {
      if (this.#closed) return fail(this.#closed);
      jobs.push({ ...job, next: 0, done: 0, finish, fail });
      if (jobs.length === 1) this.#go(jobs);
    });
  }
  #go(jobs: Job[]) {
    const [job] = jobs;
    if (!job || !this.#line) return;
    // The answer to the first part says whether there is any use in the others.
    const until = job.done ? Math.min(job.count, job.done + AHEAD) : 1;
    for (; job.next < until; job.next++)
      if (jobs === this.#adds)
        this.#line.send('board-file-add', {
          board: this.board,
          file: job.id,
          index: job.next,
          count: job.count,
          bytes: encodeBinary(job.parts[job.next]!),
        });
      else this.#line.send('board-file-read', { board: this.board, file: job.id, index: job.next });
  }
}
