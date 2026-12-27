import { BrowserAction, BrowserIconAction } from '@tmt/browser-ui/react';
import { Send } from 'lucide-react';
import { useContext, useRef, useState } from 'react';
import { ConversationPresentation } from './components/conversation-presentation.js';
import type { AskBinding, PageAsk } from './ask-panel.js';
import { ASK_RESEND_MS } from './ask-records.js';
import { ReadRefusedError } from './ask-remote.js';
import { text } from './strings.js';

/** An unconfirmed Ask of this pairing that may still go out again as the same operation (#9404). */
export const resendable = (record: PageAsk) =>
  record.state === 'uncertain' &&
  record.canTrack &&
  record.reply === undefined &&
  Date.now() - record.issuedAt <= ASK_RESEND_MS;

/** The same "Ask again" as an Ask that was not delivered has. */
export function ResendButton({
  busy,
  disabled,
  onResend,
}: {
  busy: boolean;
  disabled: boolean;
  onResend(): void;
}) {
  const chat = useContext(ConversationPresentation) === 'chat';
  const Action = chat ? BrowserAction : BrowserIconAction;
  return (
    <Action
      type="button"
      variant="text"
      label={chat ? text.chatRetry : text.askAgain}
      icon={chat ? undefined : <Send />}
      busy={busy}
      disabled={disabled}
      onActivate={(event) => {
        if (event.isTrusted) onResend();
      }}
    />
  );
}

/** Asks again for an operation outside the list of Asks, and says when that did not work. */
export function ResendAction({
  binding,
  blocked,
  record,
}: {
  binding?: AskBinding;
  blocked: boolean;
  record: PageAsk;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const sending = useRef(false);
  async function send() {
    if (!binding || blocked || sending.current) return;
    sending.current = true;
    setBusy(true);
    setError(undefined);
    try {
      await binding.resend(record.operationId);
    } catch (failure) {
      setError(
        failure instanceof ReadRefusedError ? text.askStateUnavailable : text.askActionFailed,
      );
    } finally {
      sending.current = false;
      setBusy(false);
    }
  }
  return (
    <span className="conversation-status ask-again-action">
      <ResendButton
        busy={busy}
        disabled={!binding || blocked || busy}
        onResend={() => void send()}
      />
      {error && (
        <span role="alert" title={error}>
          {error}
        </span>
      )}
    </span>
  );
}
