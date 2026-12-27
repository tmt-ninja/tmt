import { ConversationPresentation } from './conversation-presentation.js';
import { ConversationOwnWriter } from './conversation-window.js';
import {
  useContext,
  useEffect,
  useState,
  type ComponentPropsWithoutRef,
  type ReactNode,
} from 'react';
import { BrowserAvatar } from '@tmt/browser-ui/react';
import { BrowserChatBubble } from '@tmt/browser-ui/chat';
import { text } from '../strings.js';
import { compactRelativeTime } from '../display-time.js';
import { AgentChip } from './agent-chip.js';

/** Presentation only: callers supply admitted labels, text and trusted actions. */
export function ConversationTurn({
  role,
  author,
  at,
  authorTitle,
  bylineTestId,
  meta,
  actions,
  status,
  undelivered,
  delivery,
  references,
  writer,
  children,
  className = '',
  ...attributes
}: Omit<ComponentPropsWithoutRef<'article'>, 'role'> & {
  role: 'user' | 'agent';
  author: string;
  at: number;
  authorTitle?: string;
  bylineTestId?: string;
  meta?: ReactNode;
  actions?: ReactNode;
  status?: ReactNode;
  /** The agents that did not get the message. It stands at the words, before the line of the others. */
  undelivered?: ReactNode;
  delivery?: ReactNode;
  /** Chips for this page's blocks a reply cites (#7056). */
  references?: ReactNode;
  /** A person's turn: its writer, so Chat draws another person's message on the other side. */
  writer?: string;
}) {
  const chat = useContext(ConversationPresentation) === 'chat';
  const ownWriter = useContext(ConversationOwnWriter);
  const own = role === 'user' && (!writer || !ownWriter || writer === ownWriter);
  // The clock is read as the turn mounts, so a mounted batch of older turns draws once rather than
  // again after an effect (#8489). A turn whose time changes reads it again.
  const [clock, setClock] = useState(() => ({ at, now: Date.now() }));
  useEffect(() => {
    if (clock.at !== at) setClock({ at, now: Date.now() });
  }, [at, clock.at]);
  const now = clock.now;
  const dateTime = new Date(Math.min(at, now)).toISOString();
  const time = compactRelativeTime(at, now);
  // Chat draws each turn as the shared chat bubble (#7026); the person's own turns carry their
  // name for assistive technology only, as the bubble's side already says who wrote them.
  if (chat)
    return (
      <article {...attributes} className={`conversation-turn ${className}`} data-turn-role={role}>
        {!own ? (
          <BrowserChatBubble
            side="agent"
            name={author}
            time={time}
            dateTime={dateTime}
            references={references}
            status={status}
            actions={actions}
          >
            {children}
          </BrowserChatBubble>
        ) : (
          <BrowserChatBubble
            side="own"
            ownLabel={text.askYou}
            time={time}
            dateTime={dateTime}
            references={references}
            status={status}
            actions={actions}
          >
            {children}
          </BrowserChatBubble>
        )}
        {undelivered && <div className="conversation-delivery">{undelivered}</div>}
        {delivery && <div className="conversation-delivery">{delivery}</div>}
      </article>
    );
  return (
    <article {...attributes} className={`conversation-turn ${className}`} data-turn-role={role}>
      <div className="comment-main conversation-main">
        <header>
          <BrowserAvatar
            name={author}
            kind={role === 'agent' ? 'agent' : 'person'}
            size="s"
            decorative
          />
          <p className="comment-byline" title={authorTitle} data-testid={bylineTestId}>
            <span className="conversation-author">
              {role === 'agent' ? <AgentChip name={author} mark={false} /> : author}
            </span>{' '}
            <span className="conversation-time-separator">· </span>
            <time dateTime={dateTime} title={dateTime}>
              {time}
            </time>
            {meta}
          </p>
          {(actions || chat) && <span className="comment-header-end">{actions}</span>}
        </header>
        <div className="conversation-body">
          {children}
          {references && <div className="reply-block-references">{references}</div>}
        </div>
        {undelivered && <div className="conversation-delivery">{undelivered}</div>}
        {/* A person's message always holds its status line, so a state change swaps the words in
            place instead of adding or removing a row (#5911). */}
        {(status || role === 'user') && <div className="conversation-turn-status">{status}</div>}
        {delivery && <div className="conversation-delivery">{delivery}</div>}
      </div>
    </article>
  );
}
