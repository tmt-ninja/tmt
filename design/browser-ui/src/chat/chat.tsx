import { useId, type MouseEvent, type ReactNode } from 'react';
import { ArrowUp } from 'lucide-react';
import { Button } from '../ui/button.js';
import './chat.css';

export type BrowserChatBubbleProps = {
  children: ReactNode;
  /** Host-owned block links or reference chips. */
  references?: ReactNode;
  /** Host-owned pending or failed delivery state, omitted after delivery. */
  status?: ReactNode;
  /** Host-owned actions such as Ask again and Retry. */
  actions?: ReactNode;
} & (
  | { side: 'own'; ownLabel: string; time?: string; dateTime?: string }
  | { side: 'agent'; name: string; time: string; dateTime?: string }
);

export function BrowserChatBubble(props: BrowserChatBubbleProps) {
  return (
    <div className="tmt-chat-message" data-side={props.side}>
      <div className="tmt-chat-bubble" data-side={props.side}>
        <div className={props.side === 'own' ? 'tmt-ui-visually-hidden' : 'tmt-chat-bubble-meta'}>
          {props.side === 'own' ? props.ownLabel : props.name}
          {props.time && (
            <>
              {' '}
              <span aria-hidden="true">·</span> <time dateTime={props.dateTime}>{props.time}</time>
            </>
          )}
        </div>
        <div className="tmt-chat-bubble-body">{props.children}</div>
        {props.references && <div className="tmt-chat-bubble-references">{props.references}</div>}
      </div>
      {(props.status || props.actions) && (
        <div className="tmt-chat-message-footer">
          {props.status && <div className="tmt-chat-message-status">{props.status}</div>}
          {props.actions && <div className="tmt-chat-message-actions">{props.actions}</div>}
        </div>
      )}
    </div>
  );
}

export interface BrowserChatTypingProps {
  name: string;
  /** The short state beside the name. */
  activity: string;
  /** The plain status that accompanies the decorative dots. */
  status: string;
}

export function BrowserChatTyping({ name, activity, status }: BrowserChatTypingProps) {
  return (
    <div className="tmt-chat-bubble" data-side="agent">
      <div className="tmt-chat-bubble-meta">
        {name} <span aria-hidden="true">·</span> {activity}
      </div>
      <div className="tmt-chat-typing" role="status" aria-live="polite">
        <span className="tmt-chat-typing-dots" aria-hidden="true">
          <span />
          <span />
          <span />
        </span>
        {status}
      </div>
    </div>
  );
}

export interface BrowserChatComposerProps {
  label: string;
  recipientHint: ReactNode;
  /** The host's editor, with its own draft, keyboard, and composition policy. */
  editor: ReactNode;
  attachments?: ReactNode;
  /** Host actions such as attach and mention. */
  tools?: ReactNode;
  sendLabel: string;
  sendDisabled?: boolean;
  onSend(event: MouseEvent<HTMLButtonElement>): void;
}

export function BrowserChatComposer({
  label,
  recipientHint,
  editor,
  attachments,
  tools,
  sendLabel,
  sendDisabled = false,
  onSend,
}: BrowserChatComposerProps) {
  const hint = useId();
  return (
    <div className="tmt-chat-composer" role="group" aria-label={label} aria-describedby={hint}>
      <div className="tmt-chat-composer-hint" id={hint}>
        {recipientHint}
      </div>
      <div className="tmt-chat-composer-field">
        {attachments && <div className="tmt-chat-composer-attachments">{attachments}</div>}
        <div className="tmt-chat-composer-editor">{editor}</div>
        <div className="tmt-chat-composer-actions">
          <div className="tmt-chat-composer-tools">{tools}</div>
          <Button
            className="tmt-chat-composer-send"
            type="button"
            size="icon-sm"
            aria-label={sendLabel}
            disabled={sendDisabled}
            onClick={(event) => {
              if (event.nativeEvent.isTrusted) onSend(event);
            }}
          >
            <ArrowUp aria-hidden="true" />
          </Button>
        </div>
      </div>
    </div>
  );
}
