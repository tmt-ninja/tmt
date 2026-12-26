import { useEffect, useId, useMemo, useState } from 'react';
import { BrowserAction, BrowserField, BrowserIconAction, BusyMark } from '@tmt/browser-ui/react';
import { BrowserThreadList } from '@tmt/browser-ui/thread-list';
import { ArrowLeft } from 'lucide-react';
import type { PageAsk } from './ask-panel.js';
import { byteLength } from './closed.js';
import { MessageComposer } from './components/message-composer.js';
import { cardOrder, threadCard, threadKey } from './comments-listing.js';
import { guestText } from './share-strings.js';
import { text } from './strings.js';
import { ThreadWindow } from './thread-panel.js';
import {
  COMMENT_BYTES,
  isChatThread,
  threadNumbers,
  type DiscussionRef,
  type ThreadAnchor,
  type ThreadView,
} from './thread-records.js';
import type { ThreadBinding } from './thread-store.js';

/** The longest name that a comment can carry. */
const NAME_LENGTH = 64;

/** What an address that edits may do in the page's comments. */
export interface GuestDiscussion {
  /** The writer of this browser's own comments. */
  readonly writer: string;
  create(body: string, anchor: ThreadAnchor): Promise<DiscussionRef>;
  reply(thread: DiscussionRef, body: string): Promise<void>;
  edit(message: DiscussionRef, revision: string, body: string): Promise<void>;
}
/** The comment being read or written: a thread, or a new one about `anchor`. */
export type GuestComment = { thread: string } | { anchor: ThreadAnchor };

const refused = async (): Promise<never> => {
  throw new Error('Not available to a guest');
};
/** The shared thread window's binding. A guest has no agent, file or status action in it. */
function windowBinding({ writer, edit }: GuestDiscussion): ThreadBinding {
  return {
    deviceId: writer,
    edit,
    create: refused,
    createChat: refused,
    reply: refused,
    setStatus: refused,
    setStatuses: refused,
    notificationFailed: refused,
    updateThread: refused,
  } as unknown as ThreadBinding;
}

function Composer({
  draft,
  onDraft,
  blocked,
  name,
  onName,
  send,
}: {
  draft: string;
  onDraft(value: string): void;
  blocked: boolean;
  name: string;
  onName?(name: string): void;
  send(body: string): Promise<void>;
}) {
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const [sent, setSent] = useState(0);
  // Asked with the first comment, and never before: reading and editing need no name.
  const [naming, setNaming] = useState(!name);
  const [called, setCalled] = useState(name);
  const field = useId();
  const ready =
    !busy &&
    !blocked &&
    !!draft.trim() &&
    (!naming || !!called.trim()) &&
    byteLength(draft) <= COMMENT_BYTES;
  const submit = () => {
    if (!ready) return;
    setBusy(true);
    setFailed(false);
    if (naming) {
      onName?.(called.trim());
      setNaming(false);
    }
    void send(draft)
      .then(
        () => {
          onDraft('');
          setSent((count) => count + 1);
        },
        () => setFailed(true),
      )
      .finally(() => setBusy(false));
  };
  return (
    <div className="guest-composer">
      {failed && <p role="alert">{text.commentFailed}</p>}
      {naming ? (
        <BrowserField
          controlId={field}
          label={guestText.yourName}
          renderControl={(control) => (
            <input
              {...control}
              value={called}
              maxLength={NAME_LENGTH}
              autoComplete="nickname"
              disabled={busy}
              onChange={(event) => setCalled(event.target.value)}
            />
          )}
        />
      ) : (
        <div className="guest-name">
          <span>{guestText.commentAs(name)}</span>
          {onName && (
            <BrowserAction
              type="button"
              variant="text"
              label={guestText.changeName}
              onActivate={() => setNaming(true)}
            />
          )}
        </div>
      )}
      <MessageComposer
        label={text.messageLabel}
        placeholder={text.messagePlaceholder}
        edit={{ value: draft }}
        resetKey={sent}
        disabled={busy}
        busy={busy}
        autoFocus={!naming}
        onChange={(next) => onDraft(next.value)}
        onSubmit={submit}
      />
      <BrowserAction
        type="button"
        variant="primary"
        label={guestText.commentSend}
        busy={busy}
        busyMark={<BusyMark />}
        disabled={!ready}
        onActivate={(event) => {
          if (event.isTrusted) submit();
        }}
      />
    </div>
  );
}

export function GuestComments({
  threads,
  asks,
  discussion,
  open,
  onOpen,
  drafts,
  onDraft,
  blocked,
  name,
  onName,
  viewing,
  title,
  blockText,
}: {
  threads: readonly ThreadView[];
  asks: readonly PageAsk[];
  discussion: GuestDiscussion;
  open?: GuestComment;
  onOpen(comment?: GuestComment): void;
  /** Text not sent, by thread or by what a new thread is about. */
  drafts: ReadonlyMap<string, string>;
  onDraft(key: string, value: string): void;
  blocked: boolean;
  name: string;
  /** Without it the name is the one that the page was shared with. */
  onName?(name: string): void;
  /** This address only reads. */
  viewing: boolean;
  title: string;
  /** A block's text, or nothing once the block left the page. */
  blockText(id: string): string | undefined;
}) {
  const binding = useMemo(() => windowBinding(discussion), [discussion]);
  const listed = threads.filter((thread) => !thread.deleted && !isChatThread(thread));
  const numbers = threadNumbers(listed);
  const thread =
    open && 'thread' in open ? listed.find((one) => threadKey(one) === open.thread) : undefined;
  // A new thread's window stays until the page has the thread, then the thread takes its place.
  const [arriving, setArriving] = useState<string>();
  const arrived = arriving && listed.some((one) => threadKey(one) === arriving) ? arriving : '';
  useEffect(() => {
    if (!arrived) return;
    setArriving(undefined);
    onOpen({ thread: arrived });
  }, [arrived, onOpen]);
  if (thread || (open && 'anchor' in open)) {
    const anchor = open && 'anchor' in open ? open.anchor : undefined;
    const key = thread ? threadKey(thread) : JSON.stringify(anchor);
    const about = thread ? thread.anchor : anchor;
    const subject = about && 'block' in about ? blockText(about.block) : undefined;
    const gone = !!about && 'block' in about && subject === undefined;
    return (
      <div className="guest-thread">
        <BrowserIconAction
          type="button"
          variant="text"
          label={text.discussionBack}
          icon={<ArrowLeft />}
          onActivate={() => onOpen()}
        />
        <ThreadWindow
          key={key}
          thread={thread}
          anchor={anchor}
          wholeBlock={!!anchor && 'block' in anchor && !anchor.quote}
          subject={subject || undefined}
          number={thread && numbers.get(key)}
          attached={!gone}
          anchorsChecked
          selection={null}
          binding={binding}
          title={title}
          asks={asks}
          close={() => onOpen()}
          blocked={blocked}
          archived={viewing}
          composer={
            viewing ? null : (
              <Composer
                name={name}
                onName={onName}
                draft={drafts.get(key) ?? ''}
                onDraft={(value) => onDraft(key, value)}
                blocked={blocked}
                send={async (body) => {
                  if (thread) return discussion.reply(thread.ref, body);
                  const made = await discussion.create(body, anchor!);
                  setArriving(`${made.writer}:${made.id}`);
                }}
              />
            )
          }
        />
      </div>
    );
  }
  return (
    <BrowserThreadList
      label={text.threadList}
      unseenLabel={text.threadCardNew}
      items={cardOrder(listed, asks).map((one) =>
        threadCard(one, { asks, ownDevice: discussion.writer, blockText }),
      )}
      onOpen={(id) => onOpen({ thread: id })}
      empty={
        <div className="comments-empty">
          <h3>{text.commentsEmptyNone}</h3>
          {!viewing && <p>{text.commentsEmptyBlocksHint}</p>}
        </div>
      }
    />
  );
}
