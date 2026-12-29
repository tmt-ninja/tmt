import { ConversationPresentation } from './components/conversation-presentation.js';
import { BrowserAction, BrowserIconAction } from '@tmt/browser-ui/react';
import { Send } from 'lucide-react';
import { useContext, useEffect, useRef, useState } from 'react';
import type { AskBinding } from './ask-panel.js';
import type { AnswerBatchContext, CommentContext } from './thread-store.js';
import type { PreviewAttempt } from './ask-preview.js';
import { text } from './strings.js';

export type AskAgainInput = Pick<
  Parameters<AskBinding['prepare']>[0],
  'quote' | 'comment' | 'title' | 'url'
> & { context: CommentContext; batch?: AnswerBatchContext };

/** The request's owner keeps the retry fence and why the last retry failed while no action shows. */
export interface AskAgainRetry {
  pending: boolean;
  error?: string;
  begin(): boolean;
  end(error?: string): void;
}

/** How long a press waits for the connection that replaces the one it was made on. */
const RECONNECT_WAIT_MS = 10_000;

/** One explicit parent action, shared by local failures and signed refusals.
 * It prepares a new operation for the original UUID pair, never a comment. */
export function AskAgainAction({
  binding,
  blocked,
  input,
  recipient,
  retryOf,
  retry,
  settled,
  label,
}: {
  binding?: AskBinding;
  blocked: boolean;
  input: AskAgainInput;
  recipient: { machine: string; agent: string };
  retryOf: string | null;
  retry?: AskAgainRetry;
  /** Reports an attempted Send to its request owner even if this action has left the view. */
  settled?(outcome: Awaited<ReturnType<PreviewAttempt['send']>>): void;
  /** A word in place of the icon. Chat always shows one. */
  label?: string;
}) {
  const chat = useContext(ConversationPresentation) === 'chat';
  const word = label ?? (chat ? text.chatRetry : undefined);
  const [busy, setBusy] = useState(false);
  const [ownError, setOwnError] = useState<string>();
  const error = retry ? retry.error : ownError;
  const [uncertain, setUncertain] = useState(false);
  const sending = useRef(false);
  type Captured = Pick<Parameters<typeof AskAgainAction>[0], 'input' | 'recipient' | 'retryOf'>;
  /** A press that a reconnect stopped before anything was sent: it goes out once on the new one. */
  const [waiting, setWaiting] = useState<Captured>();
  const giveUp = useRef<(() => void) | undefined>(undefined);
  const owner = useRef(binding);
  owner.current = binding;
  const disabled = useRef(blocked);
  disabled.current = blocked;
  const active = useRef(true);
  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
      giveUp.current?.();
    };
  }, []);
  useEffect(() => {
    sending.current = false;
    setBusy(false);
    setOwnError(undefined);
  }, [binding]);
  async function send(again?: Captured) {
    if (!binding || blocked || sending.current || uncertain) return;
    // A press that waited still holds the owner's fence.
    if (!again && retry && !retry.begin()) return;
    sending.current = true;
    setBusy(true);
    setOwnError(undefined);
    const captured = again ?? structuredClone({ input, recipient, retryOf });
    // Chat's recorded row replaces the row that was clicked. The request's owner keeps the click
    // then, for as long as the same connection is in force.
    const current = () =>
      active.current
        ? owner.current === binding && !disabled.current
        : retry !== undefined && (!binding.current || binding.current() === binding);
    const replaced = () =>
      owner.current !== binding || (binding.current !== undefined && binding.current() !== binding);
    let unsent = true;
    let keepBusy = false;
    // A click abandoned before Send (binding replaced or conversation blocked) is reported,
    // never dropped silently; nothing was sent, so the reader can ask again.
    let abandoned = false;
    let reason: string = text.askDirectoryFailed;
    let failed: string | undefined;
    try {
      const destinations = await binding.destinations();
      if (!current()) {
        abandoned = true;
        return;
      }
      const matches = destinations.filter(
        (value) =>
          value.machine === captured.recipient.machine && value.agent === captured.recipient.agent,
      );
      if (matches.length !== 1) {
        failed = text.askRecipientMissing;
        return;
      }
      reason = text.askPrepareFailed;
      const attempt = await binding.prepare({
        ...captured.input,
        destination: matches[0],
        retryOf: captured.retryOf,
      });
      if (!current()) {
        abandoned = true;
        return;
      }
      // A thrown Send, unlike rejected preparation, may have started adoption.
      unsent = false;
      let outcome: Awaited<ReturnType<typeof attempt.send>>;
      try {
        outcome = await attempt.send();
      } catch {
        outcome = { state: 'uncertain' };
      }
      settled?.(outcome);
      if (outcome.adopted === false) {
        // The machine never had it, and its reservation is released.
        unsent = true;
        failed = text.askAdmissionFailed;
        return;
      }
      if (!active.current || owner.current !== binding) return;
      // Keep the fence until the admitted new record replaces this action.
      keepBusy = true;
      if (outcome.adopted !== true) setUncertain(true);
    } catch {
      if (current()) failed = reason;
      else abandoned = true;
    } finally {
      if (unsent && !again && active.current && replaced()) {
        // The same press, not a second one: nothing of it was adopted or sent.
        giveUp.current = () => {
          giveUp.current = undefined;
          retry?.end(text.askRetryCancelled);
          if (!active.current) return;
          setOwnError(text.askRetryCancelled);
          setWaiting(undefined);
          sending.current = false;
          setBusy(false);
        };
        setWaiting(captured);
      } else {
        // A replaced binding already reset busy; the failure still shows on this action.
        if (abandoned) failed = text.askRetryCancelled;
        retry?.end(failed);
        if (active.current) setOwnError(failed);
        if (active.current && owner.current === binding) {
          setBusy(keepBusy);
          if (!keepBusy) sending.current = false;
        }
      }
    }
  }
  const resume = useRef(send);
  resume.current = send;
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => giveUp.current?.(), RECONNECT_WAIT_MS);
    return () => clearTimeout(timer);
  }, [waiting]);
  useEffect(() => {
    if (!waiting || !binding || blocked) return;
    if (binding.current && binding.current() !== binding) return;
    giveUp.current = undefined;
    setWaiting(undefined);
    sending.current = false;
    void resume.current(waiting);
  }, [waiting, binding, blocked]);
  const Action = word ? BrowserAction : BrowserIconAction;
  return (
    <span className="conversation-status ask-again-action">
      {uncertain ? (
        <span role="status">{text.askUnconfirmed}</span>
      ) : (
        <Action
          type="button"
          variant="text"
          label={word ?? text.askAgain}
          icon={word ? undefined : <Send />}
          busy={busy || !!waiting || retry?.pending}
          disabled={!binding || blocked || !!waiting || retry?.pending}
          onActivate={(event) => {
            if (event.isTrusted) void send();
          }}
        />
      )}
      {error && (
        <span role="alert" title={error}>
          {error}
        </span>
      )}
    </span>
  );
}
