// The board of a conversation, beside its message box (#9466).
import './page.css';
import { BrowserIconAction } from '@tmt/browser-ui/react';
import { Presentation } from 'lucide-react';
import { useEffect, useMemo } from 'react';
import type { AttachmentDraft } from '../attachment-draft.js';
import { anchorQuote, type ThreadView } from '../thread-records.js';
import { chatOf, openBoard, registerBox, useDrawnByAgent } from './boards.js';

/** The page's Chat has one board, and so has each thread that is replied to. A comment that is not
 * sent yet has none. A topic's Chat is such a thread, so its board comes with its first message. */
export function BoardButton({
  chat,
  inTopic,
  thread,
  page = 'page',
  draft,
  disabled,
}: {
  chat: boolean | undefined;
  /** The page is one topic of it, opened on its own (#9479). */
  inTopic: boolean | undefined;
  thread: ThreadView | undefined;
  page: string | undefined;
  draft: AttachmentDraft;
  disabled: boolean;
}) {
  const passage = chat ? undefined : anchorQuote(thread?.anchor)?.exact;
  const key =
    chat && !inTopic ? chatOf(page).key : thread && `thread:${thread.ref.writer}:${thread.ref.id}`;
  const conversation = useMemo(
    () => key && { key, label: chat ? 'Chat' : 'Comment', ...(passage && { passage }) },
    [key, chat, passage],
  );
  useEffect(
    () =>
      conversation
        ? registerBox(conversation, (given) => void draft.addTogether(given))
        : undefined,
    [conversation, draft],
  );
  const drawn = useDrawnByAgent(key);
  if (!conversation) return null;
  return (
    <span className="board-open" data-drawn={drawn || undefined}>
      <BrowserIconAction
        type="button"
        variant="text"
        label={drawn ? 'Whiteboard, an agent drew on it' : 'Whiteboard'}
        icon={<Presentation aria-hidden="true" />}
        disabled={disabled}
        onActivate={() => openBoard(conversation)}
      />
    </span>
  );
}
