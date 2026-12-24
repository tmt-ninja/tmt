import { createContext, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { ACTIVITY_READ_INTERVAL_MS } from './ask-attempt.js';
import { ReadRefusedError, SessionEndedError } from './ask-remote.js';
import type { AskBinding } from './ask-panel.js';
import type { AgentDestination } from './live-ask.js';

/** What a composer knows about the agents it can ask. `ready` with no agents is a real answer;
 * `loading` and `failed` are not, and the composer must not offer an Ask for either. A failure
 * carries Remote's refusal code when Remote refused the read, as a reference for the reader. */
export type AgentDirectory =
  | { state: 'loading' }
  | { state: 'failed'; code?: string }
  | { state: 'ready'; agents: AgentDestination[] };

const LOADING: AgentDirectory = { state: 'loading' };

/** The reads a composer's binding offers: `destinations()` is the Ask admission read; the others
 * are optional and say when that read should be made again (#7087). */
export interface DirectorySource {
  destinations(): Promise<AgentDestination[]>;
  destinationsFresh?(): boolean;
  onDestinationsChanged?(listener: () => void): () => void;
}

/**
 * One agent directory read per binding, shared by every composer that binding mounts (#7087). Each
 * mount used to read again, so the reads followed the layout: windows, cards and kept views each
 * cost Remote control appends, and the door refused them after about 110.
 *
 * The first composer starts the read and later ones take its answer. Retry reads once for all of
 * them. A composer that mounts on a read the binding calls stale, or on a failed one, reads once
 * more, at most once per `ACTIVITY_READ_INTERVAL_MS` and never while a read is under way; so does
 * the binding's signal that the agents changed. A refresh that fails keeps the list it has. A read
 * that settles after a newer one started is ignored.
 */
export class DirectoryStore {
  #directory: AgentDirectory = LOADING;
  #attempt = 0;
  #started = false;
  #reading = false;
  #attemptedAt = -Infinity;
  #listeners = new Set<() => void>();
  #unsignal: (() => void) | undefined;
  constructor(
    private source: DirectorySource,
    private now: () => number = () => performance.now(),
  ) {}
  readonly subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    if (this.#listeners.size === 1)
      this.#unsignal = this.source.onDestinationsChanged?.(() => this.#read(false));
    return () => {
      this.#listeners.delete(listener);
      if (this.#listeners.size) return;
      this.#unsignal?.();
      this.#unsignal = undefined;
    };
  };
  readonly snapshot = () => this.#directory;
  /** A composer mounted: read unless a read is under way, still stands, or was tried within the
   * interval. */
  mounted() {
    if (!this.#started) return this.#read(true);
    if (this.#reading || this.now() - this.#attemptedAt < ACTIVITY_READ_INTERVAL_MS) return;
    if (this.#directory.state === 'failed' || this.source.destinationsFresh?.() === false)
      this.#read(false);
  }
  /** The reader asked again: every composer shows `loading` until the new answer. */
  retry() {
    this.#read(true);
  }
  #read(reset: boolean) {
    this.#started = true;
    this.#reading = true;
    this.#attemptedAt = this.now();
    const attempt = ++this.#attempt;
    // A refresh keeps the list it has until the new one lands; it is the same binding's list.
    if (reset || this.#directory.state !== 'ready') this.#set(LOADING);
    void this.source.destinations().then(
      (agents) => {
        if (attempt !== this.#attempt) return;
        this.#reading = false;
        this.#set({ state: 'ready', agents });
      },
      (error: unknown) => {
        if (attempt !== this.#attempt) return;
        this.#reading = false;
        // A failed refresh keeps the list: the binding's agents did not stop being askable.
        if (this.#directory.state === 'ready') return;
        this.#set({
          state: 'failed',
          ...(error instanceof ReadRefusedError || error instanceof SessionEndedError
            ? { code: error.code }
            : {}),
        });
      },
    );
  }
  #set(directory: AgentDirectory) {
    if (this.#directory === directory) return;
    this.#directory = directory;
    for (const listener of this.#listeners) listener();
  }
}

const stores = new WeakMap<DirectorySource, DirectoryStore>();
const directoryStore = (source: DirectorySource) => {
  let store = stores.get(source);
  if (!store) stores.set(source, (store = new DirectoryStore(source)));
  return store;
};
const noSubscription = () => () => {};
const loading = () => LOADING;

/** Discovery belongs to the binding. A new binding (Reconnect replaced the Ask facade) has its own
 * store, which shows `loading` in the same render, so no list from the old binding can enable an
 * Ask. Composers of one binding share its read (#7087). */
export function useAgentDirectory(binding: DirectorySource | undefined): {
  directory: AgentDirectory;
  retry(): void;
} {
  const store = binding ? directoryStore(binding) : undefined;
  const snapshot = store?.snapshot ?? loading;
  const directory = useSyncExternalStore(store?.subscribe ?? noSubscription, snapshot, snapshot);
  useEffect(() => store?.mounted(), [store]);
  return { directory, retry: () => store?.retry() };
}

/** What an Ask list offers (#7122): every agent but the row Core marks as the person, who is not
 * someone to ask. Only the mark decides it, never a name or presence. This narrows choices only:
 * a mention, typed or kept in a draft, still resolves against the whole directory. */
export function offeredAgents<T extends { person?: true }>(agents: readonly T[]): T[] {
  return agents.filter((agent) => !agent.person);
}

/** False where no agent can ever be asked: a browser on another machine than the space (#8762).
 * An agent list that is only absent for now does not change it. */
export const AgentsOffered = createContext(true);

/** Read-only presentation scope, distinct from the composer's destination admission. */
export const AgentPresentation = createContext<readonly AgentDestination[]>([]);

/** Page/binding, admission and new-operation changes invalidate the previous read immediately.
 * No polling, retained driver history, recovery or Ask admission occurs here. */
export function useAgentPresentation(
  binding: Pick<AskBinding, 'observeDestinations'> | undefined,
  page: string,
  admitted: boolean,
  operations: string,
): readonly AgentDestination[] {
  const previous = useRef<{ page: string; operations: string } | undefined>(undefined);
  const [settled, setSettled] = useState<{
    binding: unknown;
    page: string;
    operations: string;
    agents: AgentDestination[];
  }>();
  // Discard a replaced scope, even when the same binding or operation set later returns.
  if (
    settled &&
    (!admitted ||
      settled.binding !== binding ||
      settled.page !== page ||
      settled.operations !== operations)
  )
    setSettled(undefined);
  useEffect(() => {
    if (!admitted || !binding?.observeDestinations) return;
    let active = true;
    const settle = (agents: AgentDestination[]) => {
      if (active) setSettled({ binding, page, operations, agents });
    };
    const changed = previous.current?.page === page && previous.current.operations !== operations;
    previous.current = { page, operations };
    void binding.observeDestinations(changed ? undefined : 'presentation').then(
      (observation) => settle(observation.kind === 'ready' ? observation.destinations : []),
      () => settle([]),
    );
    return () => {
      active = false;
    };
  }, [binding, page, admitted, operations]);
  return admitted &&
    settled &&
    settled.binding === binding &&
    settled.page === page &&
    settled.operations === operations
    ? settled.agents
    : [];
}
