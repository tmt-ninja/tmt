import { useId, type ComponentPropsWithoutRef, type MouseEvent, type ReactNode } from 'react';
import { ArrowUp } from 'lucide-react';
import { Button } from '../ui/button.js';
import './chat.css';

export type BrowserChatBubbleProps = Omit<ComponentPropsWithoutRef<'div'>, 'children'> & {
  /** Outer element tag; defaults to `'div'`. */
  as?: 'div' | 'article';
  children: ReactNode;
  /** Host-owned block links or reference chips. */
  references?: ReactNode;
  /** Host-owned pending or failed delivery state, omitted after delivery. */
  status?: ReactNode;
  /** Host-owned actions such as Ask again and Retry. */
  actions?: ReactNode;
  /** Host-owned delivery notice below the bubble and footer. */
  delivery?: ReactNode;
} & (
    | { side: 'own'; ownLabel: string; time?: string; dateTime?: string }
    | { side: 'agent'; name: string; time: string; dateTime?: string }
  );

export function BrowserChatBubble(props: BrowserChatBubbleProps) {
  const {
    as: Tag = 'div',
    side,
    children,
    references,
    status,
    actions,
    delivery,
    className,
    time,
    dateTime,
    ...rest
  } = props;
  const label = props.side === 'own' ? props.ownLabel : props.name;
  const domProps = { ...rest } as Record<string, unknown>;
  delete domProps.ownLabel;
  delete domProps.name;
  return (
    <Tag
      {...(domProps as ComponentPropsWithoutRef<'div'>)}
      className={className ? `tmt-chat-message ${className}` : 'tmt-chat-message'}
      data-side={side}
    >
      <div className="tmt-chat-bubble" data-side={side}>
        <div className={side === 'own' ? 'tmt-ui-visually-hidden' : 'tmt-chat-bubble-meta'}>
          {label}
          {time && (
            <>
              {' · '}
              <time dateTime={dateTime}>{time}</time>
            </>
          )}
        </div>
        <div className="tmt-chat-bubble-body">{children}</div>
        {references && <div className="tmt-chat-bubble-references">{references}</div>}
      </div>
      {(status || actions) && (
        <div className="tmt-chat-message-footer">
          {status && <div className="tmt-chat-message-status">{status}</div>}
          {actions && <div className="tmt-chat-message-actions">{actions}</div>}
        </div>
      )}
      {delivery}
    </Tag>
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
