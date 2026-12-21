import { BrowserAction, BrowserCommand } from '@tmt/browser-ui/react';
import { ConversationTurn } from './components/conversation-turn.js';
import {
  useCallback,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import type { RemoteClient, TerminalSend } from './ask-remote.js';
import { text } from './strings.js';
import './terminal-send-card.css';

/** How often an owner session rereads the waiting lines while the page is visible. */
export const TERMINAL_SEND_POLL_MS = 4000;

type Port = Pick<RemoteClient, 'terminalSendsOffered' | 'terminalSends' | 'answerTerminalSend'>;

export interface TerminalSends {
  /** Every line Core lists: waiting ones, and those settled in the last minutes. */
  sends: readonly TerminalSend[];
  /** When `sends` was read: the time waiting cards count down from. */
  now: number;
  answer(sendId: string, allow: boolean): Promise<void>;
}

const EMPTY: Omit<TerminalSends, 'answer'> = { sends: [], now: 0 };

/** One state per Remote session, so every open card settles together. It
 * reads only while something shows it and the page is visible, and only for a session whose
 * Remote offers terminal sends: the owner's own browser. Any other session never asks. */
class TerminalSendStore {
  #snapshot = EMPTY;
  #listeners = new Set<() => void>();
  #timer: ReturnType<typeof setTimeout> | undefined;
  #offered = false;
  #reading: Promise<void> | undefined;
  constructor(private readonly remote: Port) {}
  readonly subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    if (this.#listeners.size === 1) {
      document.addEventListener('visibilitychange', this.#visible);
      void this.#tick();
    }
    return () => {
      this.#listeners.delete(listener);
      if (!this.#listeners.size) {
        clearTimeout(this.#timer);
        this.#timer = undefined;
        document.removeEventListener('visibilitychange', this.#visible);
      }
    };
  };
  readonly snapshot = () => this.#snapshot;
  readonly answer = async (sendId: string, allow: boolean) => {
    if (!this.remote.answerTerminalSend) throw new Error(text.terminalSend.unavailable);
    try {
      const settled = await this.remote.answerTerminalSend(sendId, allow);
      this.#publish(this.#snapshot.sends.map((send) => (send.sendId === sendId ? settled : send)));
    } finally {
      await this.read();
    }
  };
  #publish(sends: readonly TerminalSend[]) {
    this.#snapshot = { sends, now: Date.now() };
    for (const listener of this.#listeners) listener();
  }
  readonly #visible = () => {
    if (document.visibilityState === 'visible' && this.#offered && this.#listeners.size) {
      clearTimeout(this.#timer);
      void this.#tick();
    }
  };
  async #tick() {
    clearTimeout(this.#timer);
    if (document.visibilityState === 'visible') await this.read();
    if (this.#listeners.size && this.#offered)
      this.#timer = setTimeout(() => void this.#tick(), TERMINAL_SEND_POLL_MS);
  }
  read(): Promise<void> {
    return (this.#reading ??= (async () => {
      try {
        if (!this.remote.terminalSendsOffered || !this.remote.terminalSends) return;
        this.#offered = await this.remote.terminalSendsOffered();
        this.#publish(this.#offered ? await this.remote.terminalSends() : []);
      } catch {
        // A failed read keeps what was shown; the next read replaces it.
      } finally {
        this.#reading = undefined;
      }
    })());
  }
}

const stores = new WeakMap<Port, TerminalSendStore>();
const idle = { subscribe: () => () => {}, snapshot: () => EMPTY };

/** The lines agents asked to type (#7184), shared by every view of one Remote session. */
export function useTerminalSends(remote: Port | undefined): TerminalSends {
  let store = remote ? stores.get(remote) : undefined;
  if (remote && !store) stores.set(remote, (store = new TerminalSendStore(remote)));
  const source = store ?? idle;
  const snapshot = useSyncExternalStore(source.subscribe, source.snapshot, source.snapshot);
  const answer = useCallback(
    (sendId: string, allow: boolean) =>
      store
        ? store.answer(sendId, allow)
        : Promise.reject(new Error(text.terminalSend.unavailable)),
    [store],
  );
  return useMemo(() => ({ ...snapshot, answer }), [snapshot, answer]);
}

/** A waiting line the person can still answer. */
export const waitingSend = (send: TerminalSend, now: number) =>
  send.state === 'pending' && now < send.expiresAtMs;

/** `member › terminal` never breaks inside: a hyphen in a name is a non-breaking one. */
function target(send: TerminalSend): string {
  const keep = (value: string) => value.replaceAll('-', '‑').replaceAll(' ', ' ');
  return `${keep(send.member)} › ${keep(send.terminal ?? text.terminalSend.terminal)}`;
}

function minutesLeft(send: TerminalSend, now: number): number {
  return Math.max(1, Math.ceil((send.expiresAtMs - now) / 60_000));
}

function clock(ms: number): string {
  return new Intl.DateTimeFormat(undefined, { timeStyle: 'short' }).format(new Date(ms));
}

/** One line an agent asked to type, as that agent's own Chat bubble. Waiting, it asks the person
 * to Allow or Decline; settled, it says how it ended, where and when. */
export function TerminalSendCard({
  send,
  answer,
  now,
}: {
  send: TerminalSend;
  answer(sendId: string, allow: boolean): Promise<void>;
  now: number;
}) {
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string>();
  const sending = useRef(false);
  const waiting = waitingSend(send, now);
  const hadFocus = useRef(false);
  const outcome = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!waiting && hadFocus.current && document.activeElement === document.body)
      outcome.current?.focus({ preventScroll: true });
  }, [waiting]);
  async function choose(allow: boolean) {
    // A double press sends once; a refusal keeps the buttons and says why.
    if (sending.current) return;
    sending.current = true;
    setBusy(true);
    setFailure(undefined);
    try {
      await answer(send.sendId, allow);
    } catch (error) {
      setFailure(
        error instanceof Error && error.message ? error.message : text.terminalSend.failed,
      );
    } finally {
      sending.current = false;
      setBusy(false);
    }
  }
  if (waiting) {
    const content = (
      <div
        className="terminal-send"
        data-state="pending"
        onFocus={() => {
          hadFocus.current = true;
        }}
        onBlur={() => {
          hadFocus.current = false;
        }}
      >
        <span className="terminal-send-chip">
          <span aria-hidden="true">◆</span> {text.terminalSend.waiting}
        </span>
        <p className="terminal-send-title">{text.terminalSend.title(send.sender, target(send))}</p>
        <BrowserCommand text={send.line} />
        <p className="terminal-send-note">{text.terminalSend.note}</p>
        {failure && (
          <p className="terminal-send-failure" role="alert">
            {failure}
          </p>
        )}
        <div className="terminal-send-actions">
          <BrowserAction
            type="button"
            variant="primary"
            label={text.terminalSend.allow}
            busy={busy}
            onActivate={(event) => {
              if (event.isTrusted) void choose(true);
            }}
          />
          <BrowserAction
            type="button"
            variant="secondary"
            label={text.terminalSend.decline}
            busy={busy}
            onActivate={(event) => {
              if (event.isTrusted) void choose(false);
            }}
          />
          <span className="terminal-send-expiry">
            {text.terminalSend.expires(minutesLeft(send, now))}
          </span>
        </div>
      </div>
    );
    return (
      <ConversationTurn role="agent" author={send.sender} at={send.createdAtMs}>
        {content}
      </ConversationTurn>
    );
  }
  const state = send.state === 'pending' ? 'expired' : send.state;
  const when = send.settledAtMs ?? send.expiresAtMs;
  return (
    <div className="terminal-send" data-state={state} tabIndex={-1} ref={outcome}>
      <span className="terminal-send-outcome">{text.terminalSend.outcome[state]}</span>
      <span className="terminal-send-summary">
        <span className="terminal-send-target">{target(send)}</span>
        {state === 'typed' ? (
          <>
            {' · '}
            <code>{send.line}</code>
          </>
        ) : (
          ` · ${state === 'failed' && send.failure ? send.failure : text.terminalSend.nothingTyped}`
        )}
      </span>
      <span className="terminal-send-when">
        {send.answeredVia ? `${send.answeredVia} · ${clock(when)}` : clock(when)}
      </span>
    </div>
  );
}
