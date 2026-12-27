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

/** A saved thread can keep the retry fence while its action is unmounted. */
export interface AskAgainRetry {
  pending: boolean;
  begin(): boolean;
  end(): void;
}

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
}: {
  binding?: AskBinding;
  blocked: boolean;
  input: AskAgainInput;
  recipient: { machine: string; agent: string };
  retryOf: string | null;
  retry?: AskAgainRetry;
  /** Reports an attempted Send to its request owner even if this action has left the view. */
  settled?(outcome: Awaited<ReturnType<PreviewAttempt['send']>>): void;
}) {
  const label = useContext(ConversationPresentation) === 'chat' ? text.chatRetry : undefined;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [uncertain, setUncertain] = useState(false);
  const sending = useRef(false);
  const owner = useRef(binding);
  owner.current = binding;
  const disabled = useRef(blocked);
  disabled.current = blocked;
  const active = useRef(true);
  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
    };
  }, []);
  useEffect(() => {
    sending.current = false;
    setBusy(false);
    setError(undefined);
  }, [binding]);
  async function send() {
    if (!binding || blocked || sending.current || uncertain || (retry && !retry.begin())) return;
    sending.current = true;
    setBusy(true);
    setError(undefined);
    const captured = structuredClone({ input, recipient, retryOf });
    // Chat's recorded row replaces the row that was clicked. The request's owner keeps the click
    // then, for as long as the same connection is in force.
    const current = () =>
      active.current
        ? owner.current === binding && !disabled.current
        : retry !== undefined && (!binding.current || binding.current() === binding);
    let keepBusy = false;
    // A click abandoned before Send (binding replaced or conversation blocked) is reported,
    // never dropped silently; nothing was sent, so the reader can ask again.
    let abandoned = false;
    let reason: string = text.askDirectoryFailed;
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
        setError(text.askRecipientMissing);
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
      let outcome: Awaited<ReturnType<typeof attempt.send>>;
      try {
        outcome = await attempt.send();
      } catch {
        outcome = { state: 'uncertain' };
      }
      settled?.(outcome);
      if (!active.current || owner.current !== binding) return;
      if (outcome.adopted !== false) {
        keepBusy = true;
        if (outcome.adopted !== true) setUncertain(true);
        // Keep the fence until the admitted new record replaces this action.
        return;
      }
      setError(text.askAdmissionFailed);
    } catch {
      if (current()) setError(reason);
    } finally {
      retry?.end();
      if (active.current && owner.current === binding) {
        setBusy(keepBusy);
        if (!keepBusy) sending.current = false;
      }
      // A replaced binding already reset busy; the failure still shows on this action.
      if (abandoned && active.current) setError(text.askRetryCancelled);
    }
  }
  const Action = label ? BrowserAction : BrowserIconAction;
  return (
    <span className="conversation-status ask-again-action">
      {uncertain ? (
        <span role="status">{text.askUnconfirmed}</span>
      ) : (
        <Action
          type="button"
          variant="text"
          label={label ?? text.askAgain}
          icon={label ? undefined : <Send />}
          busy={busy || retry?.pending}
          disabled={!binding || blocked || retry?.pending}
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
