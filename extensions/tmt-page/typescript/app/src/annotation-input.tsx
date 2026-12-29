import { askMountUrl } from './short-links.js';
import type { FromPage } from './thread-records.js';
import './annotation-composer.css';
import type { ComposerConnectionPresentation } from './page-notices.js';
import { ConversationPresentation } from './components/conversation-presentation.js';
import { attachmentInputHandlers, useAttachmentDropTarget } from './attachment-drop.js';
import { BrowserAction, BrowserIconAction, type BrowserActionProps } from '@tmt/browser-ui/react';
import { BrowserChatComposer } from '@tmt/browser-ui/chat';
import { ArrowUp } from 'lucide-react';
import { BoardButton } from './board/button.js';
import {
  Fragment,
  useCallback,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import { useCreatorDefault } from './creator-default.js';
import { AttachmentDraft, FILES_RECONNECT_MS, type PrepareResult } from './attachment-draft.js';
import { AttachmentStaleError } from './attachment-service.js';
import { AttachButton, PendingAttachments } from './attachment-tray.js';
import { AgentsOffered, useAgentDirectory } from './agent-directory.js';
import { AgentChip, agentSentence, agentsSentence } from './components/agent-chip.js';
import { MessageComposer } from './components/message-composer.js';
import { MessageToolbar } from './components/message-toolbar.js';
import {
  sameComposerContent,
  type ComposerActivation,
  type ComposerEdit,
  type ComposerRecovery,
} from './components/message-composer-edit.js';
import type { RegisteredAgent } from './question-registry.js';
import {
  keptMentions,
  messageRecipient,
  recipientEdit,
  recipientMatches,
} from './message-recipient.js';
import {
  messageSendRefusal,
  messageSendCopy,
  messageSendSaved,
  messageSendFailureReference,
  type MessageSendReference,
  type MessageSendStage,
} from './message-send-refusal.js';
import { byteLength } from './closed.js';
import { FAILED_MARK, text } from './strings.js';
import { CommentSendFailures } from './comment-send-failures.js';
import { NoticeLine } from './components/notice-line.js';
import { filesNamed, rememberEchoMessage } from './message-attachments.js';
import type { AskBinding, PageAsk } from './ask-panel.js';
import type { CommentBinding } from './thread-store.js';
import { MessageEchoContext, messageEcho, type MessageEcho } from './message-echo.js';
import { captureConversation } from './thread-store.js';
import { holdSend } from './answer-handover.js';
import { copiedMessage, PendingMessageContext } from './draft-store.js';
import {
  anchorContext,
  COMMENT_BYTES,
  type DiscussionRef,
  type ThreadAnchor,
  type ThreadView,
} from './thread-records.js';

import {
  discussionKey,
  sendCommentAsks,
  ThreadSendFailureContext,
  type MessageSendFailure,
} from './comment-send.js';
export type { MessageSendFailure } from './comment-send.js';

const sameKey = (a: { machine?: string; agent: string }, b: { machine?: string; agent: string }) =>
  a.machine === b.machine && a.agent === b.agent;

/** A draft that holds the default mention and no word of the writer's. */
const untouchedDefault = ({ value, edited, mentions }: ComposerEdit) =>
  !edited && !!mentions?.[0]?.defaultCreator && value.trimEnd().length === mentions[0].range.end;

/** A trusted page action captured a send independently of the live composer draft. */
export type QuickChatSend = {
  id: string;
  owner: RegisteredAgent;
  body: string;
  consumed(): void;
};

/** One trusted input. Enter is an explicit effect; disclosure never prepares or sends an intent. */
export function AnnotationInput({
  binding,
  discussion,
  anchor,
  thread,
  asks,
  title,
  owner,
  initialValue,
  questionTopic,
  diagramReport,
  initialEdit,
  activation,
  quickChatSend,
  mayFocus,
  recovery,
  onDraft,
  onBusy,
  onFailure,
  onRecorded,
  onUnsent,
  blocked,
  recoveryRequired = false,
  keepsTyping = false,
  connectionPresentation,
  archived = false,
  cancel,
  showCancel = false,
  card = false,
  committed,
  fromPage,
}: {
  /** A Work page's Chat opened on a page under it: the page each turn was said on (#7314). */
  fromPage?: FromPage;
  binding?: AskBinding;
  discussion?: CommentBinding;
  anchor: ThreadAnchor | null;
  thread?: ThreadView;
  asks: readonly PageAsk[];
  title: string;
  /** The page's owner, whom a new message asks by default; the name is display only. */
  owner?: RegisteredAgent;
  /** A draft kept from an earlier close of the same selection. */
  initialValue?: string;
  /** Visible subject of a pre-answer discussion. Only the sent text includes the subject. */
  questionTopic?: string;
  /** A diagnostic draft must resolve an agent before either send affordance is enabled. */
  diagramReport?: string;
  initialEdit?: ComposerEdit;
  activation?: ComposerActivation;
  quickChatSend?: QuickChatSend;
  /** Whether a composer that has just been drawn may take the focus; it does by default. */
  mayFocus?: () => boolean;
  recovery?: ComposerRecovery;
  /** Reports every value, so the owner can keep an unsent draft. */
  onDraft?(value: string, edit: ComposerEdit): void;
  /** Reports this composer's send in flight; its owner keeps the composer mounted meanwhile. */
  onBusy?(busy: boolean): void;
  /** The message is recorded; its delivery may still be running (recovery is on the thread). */
  onRecorded?(): void;
  /** Whether this composer holds a failed row: a send that failed before it was recorded. */
  onUnsent?(unsent: boolean): void;
  /** A closing owner retains delivery recovery outside the composer. */
  onFailure?(failure: MessageSendFailure): void;
  blocked: boolean;
  /** Recovery keeps local editing available; blocked still fences every publish. */
  recoveryRequired?: boolean;
  /** While `blocked` holds the send, the field takes text: switched off, it would drop the caret
   * under the person each time (#9465). */
  keepsTyping?: boolean;
  connectionPresentation?: ComposerConnectionPresentation;
  archived?: boolean;
  cancel(): void;
  showCancel?: boolean;
  /** A new thread's window (m3, #7089): Cancel and Comment end the field's row instead of Send. */
  card?: boolean;
  committed(ref: DiscussionRef, nextDraft?: ComposerEdit): void;
}) {
  const presentation = useContext(ConversationPresentation);
  const chat = presentation === 'chat';
  // With an echo host, the composer clears as the echo appears; a send that fails before it
  // is recorded leaves a failed row that holds the draft until Retry or Edit.
  const echoHost = useContext(MessageEchoContext);
  const pendingMessages = useContext(PendingMessageContext);
  const creatorPreference = useCreatorDefault();
  const { directory, retry } = useAgentDirectory(binding);
  const agents = directory.state === 'ready' ? directory.agents : undefined;
  // The owner's record supplies both identity and label at once, before the directory is read. A
  // person who owns the page is never asked by default: no default mention and no row for them.
  const ownerIsPerson = !!agents?.some((agent) => agent.person && agent.agent === owner?.id);
  const creator =
    owner && !ownerIsPerson
      ? { agent: owner.id, machine: undefined, agentName: owner.name }
      : undefined;
  function freshEdit(): ComposerEdit {
    if (!creator || (!creatorPreference.enabled && !diagramReport))
      return { value: diagramReport ?? '', edited: false };
    const token = `@${creator.agentName}`;
    return {
      value: `${token} ${diagramReport ?? ''}`,
      edited: false,
      mentions: [
        {
          key: { machine: creator.machine, agent: creator.agent },
          range: { start: 0, end: token.length },
          defaultCreator: true,
        },
      ],
    };
  }
  const [edit, setEdit] = useState<ComposerEdit>(
    () => initialEdit ?? (initialValue ? { value: initialValue } : freshEdit()),
  );
  const value = edit.value;
  const statusId = useId();
  // The recipient line's control renders here from inside the editor (m11, #7089).
  const [recipientSlot, setRecipientSlot] = useState<HTMLElement | null>(null);
  const initialized = useRef(initialEdit !== undefined || !!initialValue || !!creator);
  const [failures, setFailures] = useState<MessageSendFailure[]>([]);
  const threadFailures = useContext(ThreadSendFailureContext);
  const failureOwner = onFailure ? null : threadFailures;
  // A conversation shows them under the message, and only a composer without one shows its own.
  const visibleFailures = failureOwner ? [] : failures;
  function recordFailure(failure: MessageSendFailure) {
    if (onFailure) onFailure(failure);
    else if (failureOwner) failureOwner.record(failure);
    else setFailures((previous) => [...previous, failure]);
  }
  const [resetKey, setResetKey] = useState(0);
  const [busy, setBusy] = useState(false);
  const [retention, setRetention] = useState<'pending' | 'failed'>();
  const warnBeforeLeaving = useCallback((event: BeforeUnloadEvent) => {
    event.preventDefault();
    event.returnValue = true;
  }, []);
  useEffect(
    () => () => window.removeEventListener('beforeunload', warnBeforeLeaving),
    [warnBeforeLeaving],
  );
  // While an echo shows the send, the composer stays as it is: no grey, no busy mark.
  const [echoing, setEchoing] = useState(false);
  const latestEdit = useRef(edit);
  latestEdit.current = edit;
  // The draft a failed row holds. While it exists the composer is inert; only Retry and Edit act.
  const [unsent, setUnsent] = useState<{
    edit: ComposerEdit;
    echo: MessageEcho;
    retained?: string;
    separate: boolean;
  }>();
  const unsentRef = useRef(unsent);
  unsentRef.current = unsent;
  const reportUnsent = useRef(onUnsent);
  reportUnsent.current = onUnsent;
  useEffect(() => reportUnsent.current?.(!!unsent), [unsent]);
  const focusAfterEdit = useRef(false);
  const recovered = useRef<string | undefined>(undefined);
  function putBack(addition: ComposerEdit) {
    const current = latestEdit.current;
    const separator = current.value ? '\n' : '';
    const offset = current.value.length + separator.length;
    const mentions = [
      ...(current.mentions ?? []),
      ...(addition.mentions ?? []).map((mention) => ({
        ...mention,
        range: { start: mention.range.start + offset, end: mention.range.end + offset },
      })),
    ];
    const next: ComposerEdit = {
      value: current.value + separator + addition.value,
      edited: true,
      ...(mentions.length ? { mentions } : {}),
    };
    initialized.current = true;
    setEdit(next);
    setResetKey((key) => key + 1);
    onDraft?.(next.value, next);
    queueMicrotask(() => section.current?.querySelector<HTMLElement>('[role="combobox"]')?.focus());
  }
  useEffect(() => {
    if (!recovery || recovered.current === recovery.id) return;
    recovered.current = recovery.id;
    putBack(recovery.edit);
    recovery.consumed();
  }, [recovery]); // eslint-disable-line react-hooks/exhaustive-deps
  const sending = useRef(false);
  // The last send's Asks: the next send's Asks wait for them, keeping each agent's order (#7489).
  const dispatched = useRef<Promise<void>>(Promise.resolve());
  // Sends whose Asks are still running. The composer takes new text, but a send in flight still
  // holds its window as before: only the fence moved, not what Escape and Cancel may close.
  const delivering = useRef(0);
  const [deliveringCount, setDeliveringCount] = useState(0);
  const [error, setError] = useState<{
    reference: MessageSendReference;
    occurrence: number;
  }>();
  const failureSequence = useRef(0);
  const failureNotice = useRef<HTMLParagraphElement>(null);
  function refuse(reference: MessageSendReference) {
    // A repeated identical refusal must create a fresh alert for assistive technology.
    setError({ reference, occurrence: ++failureSequence.current });
  }
  useEffect(() => {
    if (error && failureNotice.current?.getClientRects().length)
      failureNotice.current.scrollIntoView({ block: 'nearest' });
  }, [error]);
  const [recorded, setRecorded] = useState<DiscussionRef>();
  const section = useRef<HTMLElement>(null);
  const [retrying, setRetrying] = useState(false);
  const focusAfterRetry = useRef(false);
  const attachments = useRef(discussion?.attachments);
  useEffect(() => {
    attachments.current = discussion?.attachments;
  }, [discussion?.attachments]);
  const [files] = useState(() => new AttachmentDraft(() => attachments.current));
  const staged = useSyncExternalStore(files.subscribe, files.getSnapshot);
  // Leaving unsent releases what the composer stored; the local bytes just drop.
  useEffect(() => () => files.dispose(), [files]);
  useEffect(() => {
    if (directory.state !== 'loading') setRetrying(false);
  }, [directory.state]);
  useEffect(() => {
    // A retry that had keyboard focus keeps it. The busy action is natively disabled, so focus
    // moves only once it is enabled again (failed) or gone (ready: the composer takes it).
    if (directory.state === 'loading' || retrying || !focusAfterRetry.current) return;
    focusAfterRetry.current = false;
    (directory.state === 'failed'
      ? section.current?.querySelector<HTMLElement>('[data-agent-retry] button')
      : section.current?.querySelector<HTMLElement>('[role="combobox"]')
    )?.focus();
  }, [directory.state, retrying]);
  function reportDraft(current: ComposerEdit) {
    // A retained Chat send already has its own unconfirmed record. Keep the
    // actual composer (including any newer typing) separate on reload.
    const kept = unsent && !unsent.separate && !(chat && unsent.retained) ? unsent.edit : current;
    onDraft?.(kept.value, kept);
  }
  useEffect(() => {
    reportDraft(edit);
  }, [value, edit, unsent]); // eslint-disable-line react-hooks/exhaustive-deps
  // The host still sees a send in flight until its Asks are done, as before (#7489).
  useEffect(() => onBusy?.(busy || deliveringCount > 0), [busy, deliveringCount]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (initialized.current || !creator) return;
    initialized.current = true;
    setEdit((previous) =>
      previous.edited || (previous.value && previous.value !== diagramReport)
        ? previous
        : freshEdit(),
    );
  }, [owner, directory, creatorPreference.enabled, diagramReport]); // eslint-disable-line react-hooks/exhaustive-deps
  // A default that nobody typed follows the page: to its new owner, or away when it has none or the
  // read says that the owner is the person. A kept draft is the writer's own: what it mentions
  // stays, and is sent.
  const keptDraft = useRef(
    (initialEdit !== undefined && !untouchedDefault(initialEdit)) || !!initialValue,
  );
  useEffect(() => {
    if (keptDraft.current) return;
    const seeded = latestEdit.current.mentions?.find((mention) => mention.defaultCreator);
    if (latestEdit.current.edited || !seeded || seeded.key.agent === creator?.agent) return;
    if (!creator) initialized.current = false;
    setEdit(freshEdit());
  }, [creator?.agent]); // eslint-disable-line react-hooks/exhaustive-deps
  const decide = (current: ComposerEdit) =>
    messageRecipient({
      writable: !archived && !blocked && !!discussion,
      edit: current,
      destinations: agents,
    });
  const decision = decide(edit);
  // The pill names everyone this message mentions, including an agent that cannot be asked now:
  // the helper line says why Send is held, and the list can still take that mention off.
  const asked = decision.mentions
    .filter(
      (mention, index, all) => all.findIndex((other) => sameKey(other.key, mention.key)) === index,
    )
    .map((mention) => ({
      ...mention.key,
      agentName:
        agents?.find((agent) => sameKey(agent, mention.key))?.agentName ??
        value.slice(mention.range.start + 1, mention.range.end),
    }));
  const quote = anchorContext(thread?.anchor ?? anchor);
  const audience = decision.agents.length > 0 && (
    <>
      {decision.agents.map((agent, index) => (
        <Fragment key={`${agent.machine}:${agent.agent}`}>
          {index > 0 && ', '}
          <AgentChip name={agent.agentName} mark={false} />
          {agent.presence === 'offline' && ' (offline)'}
        </Fragment>
      ))}
    </>
  );
  // What stops or shapes a send, said after the line's control (#7089).
  const problem: ReactNode = decision.tooMany ? (
    text.messageRecipientLimit
  ) : decision.ambiguous.length ? (
    agentSentence(text.messageAmbiguous, decision.ambiguous[0])
  ) : decision.unavailable.length ? (
    agentSentence(text.messageRecipientUnavailable, decision.unavailable[0])
  ) : decision.unknown.length ? (
    audience ? (
      <>
        {text.messageUnknown(decision.unknown[0])} {agentsSentence(text.messageAsks, audience)}
      </>
    ) : (
      `${text.messageUnknown(decision.unknown[0])} ${text.messageUnknownComment}`
    )
  ) : agents?.length === 0 ? (
    chat ? (
      text.messageComment
    ) : (
      text.messageAgentsEmpty
    )
  ) : undefined;
  const nextDraft = useRef(freshEdit);
  nextDraft.current = freshEdit;
  function clearDraft() {
    initialized.current = true;
    // A diagram report seeds only the original annotation. Reapplying it on
    // reset would hand the sent report to the thread as a new reply.
    const fresh = diagramReport ? { value: '', edited: false } : nextDraft.current();
    latestEdit.current = fresh;
    setEdit(fresh);
    setResetKey((key) => key + 1);
  }
  /** The messages that this composer still works on, a failed row's too: no other tab says of one that
   * its agents were not asked (#9803). */
  const held = useRef(new Map<string, () => void>());
  const letGo = (message: string) => {
    held.current.get(message)?.();
    held.current.delete(message);
  };
  const gone = useRef(false);
  useEffect(() => {
    gone.current = false;
    return () => {
      // A failed row goes with its composer. A send still under way lets go at its end.
      gone.current = true;
      const row = unsentRef.current?.retained;
      if (row) letGo(copiedMessage(row));
    };
  }, []);
  /** Edit: the failed row's full draft moves back into this composer and the row goes. */
  function editUnsent() {
    const row = unsentRef.current;
    if (!row) return;
    if (row.retained) letGo(copiedMessage(row.retained));
    echoHost?.remove(row.echo.local);
    unsentRef.current = undefined;
    setUnsent(undefined);
    if (row.separate) putBack(row.edit);
    else {
      initialized.current = true;
      setEdit(row.edit);
      setResetKey((key) => key + 1);
      focusAfterEdit.current = true;
    }
  }
  useEffect(() => {
    if (unsent || !focusAfterEdit.current) return;
    focusAfterEdit.current = false;
    section.current?.querySelector<HTMLElement>('[role="combobox"]')?.focus();
  }, [unsent]);
  // The new discussion takes over from this window: nothing more is sent from it.
  const handed = useRef(false);
  const sendGate = (current: ComposerEdit, allowed: boolean, needsBinding: boolean) => ({
    sending: sending.current,
    recorded: !!recorded || handed.current,
    archived,
    blocked,
    discussion: !!discussion,
    allowed,
    needsBinding,
    binding: !!binding,
    value: current.value,
  });
  async function send(
    current: ComposerEdit = edit,
    {
      fromUnsentRow = false,
      separate = false,
    }: { fromUnsentRow?: boolean; separate?: boolean } = {},
  ) {
    // While a failed row holds a draft, only its Retry sends; the composer hint says so.
    if (unsentRef.current && !fromUnsentRow) return;
    // Only this explicit retry or a deliberate text edit clears a previous refusal.
    setError(undefined);
    let stage: MessageSendStage = 'admission';
    let ownsSend = false;
    let origin: Awaited<ReturnType<CommentBinding['create']>> | undefined;
    let echoed: MessageEcho | undefined;
    let awaitingRetention: string | undefined;
    let failedReference: MessageSendReference | undefined;
    let retained: string | undefined;
    let asking = false;
    let handedOver = false;
    const leavingUpload = (event: BeforeUnloadEvent) => warnBeforeLeaving(event);
    // Gives up this send's fence once; a later send's fence is its own.
    const release = () => {
      if (!ownsSend) return;
      ownsSend = false;
      sending.current = false;
      setBusy(false);
      setEchoing(false);
    };
    // With an echo, a failure before the record is reported once, on the failed row.
    const fail = (reference: MessageSendReference) => {
      if (echoed && !origin) failedReference = reference;
      else refuse(reference);
    };
    try {
      const admitted = decide(current);
      if (diagramReport && !admitted.agents.length) return;
      const refusal = messageSendRefusal(
        sendGate(current, admitted.allowed, !!admitted.agents.length),
      );
      if (refusal) {
        if (refusal !== 'S8') refuse(refusal);
        return;
      }
      stage = 'capture';
      const captured = {
        value: questionTopic ? questionTopic + '\n' + current.value : current.value,
        destinations: structuredClone(admitted.agents),
        anchor: structuredClone(anchor),
        thread: thread?.ref,
        threadRevision: thread?.revision,
        title,
        conversation: captureConversation(thread, asks),
        // A Work page's Chat on a page under it (#7314): this address names the page it was said
        // on, so the Ask links the Work page from the origin alone.
        url: askMountUrl(),
      };
      sending.current = true;
      ownsSend = true;
      setFailures([]);
      setBusy(true);
      // A file that was given and is still being read belongs to this message. One that cannot be
      // read, or is taken away meanwhile, stops the send: the draft stays (#9494).
      if (!separate && !(await files.whole())) return;
      if (!separate) files.saying(captured.value);
      const oversized = byteLength(captured.value) > COMMENT_BYTES;
      const uploads = separate ? undefined : filesNamed(files.getSnapshot().chips);
      retained = fromUnsentRow ? unsentRef.current?.retained : undefined;
      if (retained) pendingMessages?.resume(retained);
      // Capture the echo once. A retry keeps its row's identity. Before retention, Chat only
      // presents the recipients' status; the composer still owns and displays the draft.
      const retried = unsentRef.current;
      const sendEcho = echoHost
        ? messageEcho(
            captured.value,
            [],
            captured.destinations.map(({ machine, agent, agentName }) => ({
              machine,
              agent,
              agentName,
            })),
          )
        : undefined;
      if (sendEcho && retried) {
        sendEcho.local = retried.echo.local;
        sendEcho.at = retried.echo.at;
      }
      // After a refusal, an explicit second Send acknowledges the missing recovery copy.
      if (!oversized && pendingMessages && !retained && retention !== 'failed') {
        // The echo may replace the composer only after its text is recoverable on reload.
        window.addEventListener('beforeunload', warnBeforeLeaving);
        setRetention('pending');
        if (chat && sendEcho?.recipients.length && !retried) {
          awaitingRetention = sendEcho.local;
          echoHost?.show({ ...sendEcho, awaitingRetention: true });
        }
        retained = await pendingMessages
          .retain(
            chat ? 'chat' : 'comment',
            // Resolved: after a reload the copy alone names the agents to ask (#9803).
            { ...current, mentions: keptMentions(admitted.mentions), edited: true },
            captured.thread ?? captured.anchor ?? undefined,
            uploads,
            // Files are stored under their message's ID, so its copy has the same one.
            uploads && files.getSnapshot().messageId,
          )
          .catch(() => undefined);
        if (!retained) {
          setRetention('failed');
          return;
        }
        window.removeEventListener('beforeunload', warnBeforeLeaving);
        setRetention(undefined);
      }
      if (retained && discussion && !held.current.has(copiedMessage(retained)))
        held.current.set(
          copiedMessage(retained),
          holdSend(discussion.deviceId, [copiedMessage(retained)]),
        );
      if (echoHost && sendEcho) {
        if (retried) {
          unsentRef.current = undefined;
          setUnsent(undefined);
        }
        echoed = {
          ...sendEcho,
          attachments: separate
            ? []
            : files.getSnapshot().chips.map(({ id, filename, mediaType, size }) => ({
                id,
                filename,
                mediaType,
                size,
                preview: files.preview(id),
              })),
          ...(uploads && { uploaded: files.uploaded }),
        };
        echoHost.show(echoed);
        awaitingRetention = undefined;
        setEchoing(true);
        if (!separate && sameComposerContent(current, latestEdit.current)) clearDraft();
      }
      // Oversized text cannot reach the discussion writer or its encrypted recovery store.
      // It still gets the same local failed row and Edit path as a refused comment record.
      if (oversized) {
        fail('S12');
        return;
      }
      stage = 'attachments';
      let prepared: PrepareResult = { ok: true, attach: undefined };
      if (!separate) {
        // Only this page holds the files until they are stored, so leaving asks first (#9337).
        if (uploads) window.addEventListener('beforeunload', leavingUpload);
        const watched = files.subscribe(() => {
          if (!uploads || !echoed || echoed.uploaded === files.uploaded) return;
          echoed = { ...echoed, uploaded: files.uploaded };
          echoHost?.show(echoed);
        });
        // Retry is the explicit second try that each file's own button is in the composer (#9339).
        const ready =
          uploads && fromUnsentRow ? files.again(FILES_RECONNECT_MS) : Promise.resolve();
        prepared = await ready.then(() => files.prepareThrough()).finally(watched);
      }
      if (!prepared.ok) {
        fail('S10');
        return;
      }
      if (uploads && retained) retained = await pendingMessages!.uploaded(retained);
      // The copy names its message, and a retry is the same message (#9419).
      const attach =
        prepared.attach ??
        (retained ? { messageId: copiedMessage(retained), stored: [] } : undefined);
      stage = 'record';
      // A Work page's Chat turn said on a page under it names that page (#7314).
      const from = chat ? fromPage : undefined;
      origin = captured.thread
        ? await discussion!.reply(
            captured.thread,
            captured.value,
            captured.threadRevision,
            attach,
            undefined,
            undefined,
            from,
          )
        : chat
          ? await discussion!.createChat!(captured.value, attach, from)
          : await discussion!.create(captured.value, captured.anchor, attach);
      const copied = retained;
      const unboxed =
        copied && captured.destinations.length
          ? pendingMessages?.stored(copied).catch(() => {})
          : undefined;
      const settled = () => {
        if (copied) void pendingMessages?.clear(copied).catch(() => {});
      };
      if (!unboxed) {
        settled();
        if (copied) letGo(copiedMessage(copied));
      }
      if (retention === 'failed') {
        window.removeEventListener('beforeunload', warnBeforeLeaving);
        setRetention(undefined);
      }
      onRecorded?.();
      stage = 'dispatch';
      window.removeEventListener('beforeunload', leavingUpload);
      if (echoed) {
        rememberEchoMessage(echoed.local, origin.message, uploads);
        echoHost?.show((echoed = { ...echoed, uploaded: undefined, message: origin.message }));
      }
      if (!separate) files.committed();
      // Messages reach their agents in the order they were sent: this send's Asks start once the
      // previous send from this composer, or into this discussion, has finished asking.
      const sentTo = discussionKey(origin.thread);
      const before = threadFailures?.asking.get(sentTo);
      const previous = Promise.all([dispatched.current, before]);
      const recordedOrigin = origin;
      // Runs to its end whatever becomes of this composer: each agent is asked, and one that could
      // not be is recorded where the discussion shows it (#9222).
      const ask = async () => {
        // The browser asks before it leaves: the agents still in line would never be asked.
        const leaving = (event: BeforeUnloadEvent) => warnBeforeLeaving(event);
        if (captured.destinations.length) window.addEventListener('beforeunload', leaving);
        try {
          await previous;
          const deliveries: MessageEcho['deliveries'][number][] = [];
          const missed = await sendCommentAsks(
            binding,
            recordedOrigin,
            captured.destinations,
            {
              quote,
              comment: captured.value,
              title: captured.title,
              url: captured.url,
              conversation: captured.conversation,
            },
            undefined,
            (operationId, outcome, { machine, agent }) => {
              if (
                outcome.adopted === true &&
                outcome.state !== 'preview' &&
                outcome.state !== 'preparing'
              )
                deliveries.push({
                  operationId,
                  state: outcome.state,
                  recipient: { machine, agent },
                });
              if (echoed) {
                echoed = { ...echoed, deliveries: [...deliveries] };
                echoHost?.show(echoed);
              }
            },
            recordFailure,
          );
          // Each agent was asked. Otherwise the copy still names the others after a reload (#9803).
          if (!missed.length) void unboxed?.then(settled);
          if (echoed) echoed = { ...echoed, deliveries };
        } finally {
          if (copied) letGo(copiedMessage(copied));
          window.removeEventListener('beforeunload', leaving);
        }
      };
      const asked = ask();
      const own = asked.catch(() => {});
      dispatched.current = own;
      threadFailures?.ask(sentTo, own);
      asking = true;
      setDeliveringCount(++delivering.current);
      if (chat && echoed) {
        // Recorded and shown: its recipients' delivery settles on that row, so Chat takes the next
        // message now instead of waiting for every agent to be reached (#7489). A thread's composer
        // keeps its send until the Asks are done.
        setError(undefined);
        release();
      }
      const next = () =>
        sameComposerContent(current, latestEdit.current) ? undefined : latestEdit.current;
      if (!chat && !captured.thread && threadFailures) {
        // Stored: the new discussion takes over from this window and shows each agent's delivery,
        // also one that fails, while the Asks go on here (#9222).
        handedOver = true;
        handed.current = true;
        committed(origin.thread, next());
      }
      await asked;
      if (!separate && !echoed && sameComposerContent(current, latestEdit.current)) clearDraft();
      if (!(chat && echoed)) setError(undefined);
      if (!handedOver) committed(origin.thread, next());
    } catch (failure) {
      if (!origin && failure instanceof AttachmentStaleError) {
        files.stale(failure.attachmentIds);
        fail('S14');
        return;
      }
      fail(origin ? 'S13' : messageSendFailureReference(stage, failure));
      if (origin) {
        if (!separate && !echoed && sameComposerContent(current, latestEdit.current)) clearDraft();
        setRecorded(origin.thread);
      }
    } finally {
      window.removeEventListener('beforeunload', leavingUpload);
      // Unrecorded, its recovery copy is an unconfirmed message from now on (#7544).
      if (retained && !origin) pendingMessages?.settle(retained);
      // Only a failed row of a composer that stands goes on with it; an Ask lets go at its own end.
      if (retained && !asking && (origin || !echoed || gone.current))
        letGo(copiedMessage(retained));
      // A refused second activation never releases the first send's busy fence.
      release();
      if (asking) setDeliveringCount(--delivering.current);
      if (awaitingRetention) echoHost?.remove(awaitingRetention);
      if (echoed && origin) echoHost?.show({ ...echoed, sending: false });
      if (echoed && !origin) {
        // Not recorded: the echo becomes the failed row, which holds this exact draft.
        const failed: MessageEcho = {
          ...echoed,
          uploaded: undefined,
          failure: {
            reference: failedReference ?? messageSendFailureReference(stage, undefined),
            retry: () => void send(current, { fromUnsentRow: true, separate }),
            edit: editUnsent,
          },
        };
        echoHost?.show(failed);
        unsentRef.current = { edit: current, echo: failed, retained, separate };
        setUnsent(unsentRef.current);
        // Reported directly: a composer closed mid-send never runs the draft effect again.
        if (!separate && !(chat && retained)) onDraft?.(current.value, current);
      }
    }
  }
  // The page has the message of a failed row after all: only its confirmation was lost. The same send
  // goes on from there, once: it stores nothing again, and its agents are asked (#9800).
  const wentOn = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!unsent?.retained || blocked || wentOn.current === unsent.retained) return;
    if (!pendingMessages?.arrived?.(unsent.retained)) return;
    // A new connection reads its agents first; until then this send would be refused.
    const { allowed, agents: asked } = decide(unsent.edit);
    if (messageSendRefusal(sendGate(unsent.edit, allowed, !!asked.length))) return;
    wentOn.current = unsent.retained;
    void send(unsent.edit, { fromUnsentRow: true, separate: unsent.separate });
  });
  const quickSendConsumed = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!chat || !quickChatSend || quickSendConsumed.current === quickChatSend.id) return;
    if (directory.state === 'loading') return;
    quickSendConsumed.current = quickChatSend.id;
    quickChatSend.consumed();
    const { owner: asked, body } = quickChatSend;
    const choices = agents?.filter(
      (agent) => !agent.person && recipientMatches({ agent: asked.id }, agent),
    );
    if (choices?.length !== 1) {
      refuse('S6');
      return;
    }
    const addressed = recipientEdit(choices);
    void send({ ...addressed, value: addressed.value + body }, { separate: true });
  }, [quickChatSend, directory]); // eslint-disable-line react-hooks/exhaustive-deps
  const attachable =
    !archived && !!discussion?.attachments && !busy && !blocked && !recorded && !unsent;
  const drop = useAttachmentDropTarget(files, attachable);
  const fileHandlers = attachmentInputHandlers(files, attachable, !!drop);
  const lineMessage: ReactNode | undefined =
    retention === 'failed'
      ? text.draftsNotSaved
      : unsent
        ? text.messageUnsentFirst
        : recoveryRequired
          ? text.sendOnHold
          : binding && directory.state === 'loading'
            ? text.messageAgentsChecking
            : binding && directory.state === 'failed'
              ? `${text.messageAgentsUnavailable} ${text.messageCommentAvailable}`
              : diagramReport && !decision.agents.length
                ? text.diagram.chooseRecipient
                : problem;
  const agentsOffered = useContext(AgentsOffered);
  const asking = lineMessage === undefined && !!audience;
  // The connection's words are the panel's notice: the line stays, empty, so the box keeps its height.
  const quiet = connectionPresentation?.body === null;
  const recipientHint = quiet ? (
    <div className="annotation-hint" aria-hidden="true" />
  ) : (
    <div
      id={statusId}
      role="status"
      className="annotation-hint"
      data-unsent={(!connectionPresentation && unsent) || undefined}
      tabIndex={connectionPresentation?.phase === 'ended' ? 0 : undefined}
    >
      {connectionPresentation ? (
        connectionPresentation.body
      ) : (
        // Who is asked is the line's control (m11, #7089): it leads every form of the line from one
        // slot, so the open list never remounts as the directory resolves or a first agent is
        // chosen. Asking reads "Send to {agents} · Enter to send"; otherwise the state follows it.
        <>
          {asking ? <span className="recipient-prefix">{`${text.messageSendTo} `}</span> : null}
          <span className="recipient-slot" ref={setRecipientSlot} />
          <span
            className="recipient-message"
            data-unknown={decision.unknown.length > 0 || undefined}
          >
            {lineMessage !== undefined
              ? agentsOffered && ` · `
              : asking
                ? ` ${text.messageEnterSend}`
                : agentsOffered
                  ? text.messageNoAgentEnterSend
                  : text.messageOnlyEnterSend}
            {lineMessage}
          </span>
        </>
      )}
      {!busy &&
        !recoveryRequired &&
        !connectionPresentation &&
        binding &&
        directory.state === 'failed' &&
        directory.code && (
          <>
            {' '}
            <small className="failure-reference">
              {text.failureCodeLabel}{' '}
              <code className="tmt-ui-code" data-failure-reference>
                {directory.code}
              </code>
            </small>
          </>
        )}
    </div>
  );
  const sendFailureNotice = error && (
    <NoticeLine
      key={error.occurrence}
      ref={failureNotice}
      role="alert"
      className="annotation-send-notice"
      data-send-refusal={error.reference}
    >
      {!messageSendSaved(error.reference) && (
        <span className="annotation-send-mark" aria-hidden="true">
          {FAILED_MARK}{' '}
        </span>
      )}
      {messageSendCopy(error.reference, decision.agents[0]?.agentName)}{' '}
      {text.messageSendReference(error.reference)}
    </NoticeLine>
  );
  if (archived)
    return (
      <section className="annotation-compose" data-testid="annotation-compose" ref={section}>
        <ArchivedDraft value={value} />
        <p className="annotation-hint">{text.archivePosting}</p>
        {sendFailureNotice}
      </section>
    );
  // A conversation's composer is the shared chat composer: Chat's (#7026), and a thread's from its
  // first send (#7415). The unsent new-thread card is a form instead: Cancel and Comment end its field.
  const framed = chat || (presentation === 'discussion' && !(card && !echoing && !unsent));
  // A send in flight fences the composer without greying it; any other reason keeps the disabled look.
  const inFlight = busy && !echoing && retention !== 'pending',
    inert = !!unsent || (blocked && !recoveryRequired && !keepsTyping) || !!recorded || !discussion;
  const sendActionProps = {
    type: 'button',
    label: text.askSend,
    variant: 'primary',
    busy: inFlight,
    disabled:
      (!!diagramReport && !decision.agents.length) ||
      !!messageSendRefusal({
        ...sendGate(edit, decision.allowed, !!decision.agents.length),
        sending: busy && retention !== 'pending',
      }) ||
      !!unsent ||
      staged.chips.some((chip) => chip.state.kind === 'uploading'),
    onActivate: (event) => {
      if (event.isTrusted) void send();
    },
  } satisfies BrowserActionProps;
  /* Sent files leave with the echo; a failed row holds them until Edit. With nothing staged there is
     no tray at all, so Chat's composer reserves no band above its text (Ben, 12-02). */
  const pendingAttachments = discussion?.attachments &&
    !echoing &&
    !unsent &&
    (staged.chips.length > 0 || staged.notices.length > 0) && (
      <PendingAttachments
        draft={files}
        disabled={!attachable}
        onRemoved={() => {
          section.current
            ?.querySelector<HTMLElement>('[role="combobox"]')
            ?.focus({ preventScroll: true });
        }}
      />
    );
  const toolbar = (sendAction?: ReactNode) => (
    <MessageToolbar
      attach={
        discussion?.attachments && (
          <>
            <AttachButton draft={files} disabled={!attachable} />
            <BoardButton
              chat={chat}
              inTopic={discussion.inTopic}
              thread={thread}
              page={discussion.scope?.pageId}
              draft={files}
              disabled={!attachable}
            />
          </>
        )
      }
      send={sendAction}
      asked={asked}
      candidates={agents}
      creator={
        creator
          ? {
              name: creator.agentName,
              enabled: creatorPreference.enabled,
              toggle: creatorPreference.toggle,
            }
          : undefined
      }
      disabled={inFlight || inert}
      recipientSlot={agentsOffered ? recipientSlot : undefined}
      asks={agentsOffered}
      recipientContent={audience || undefined}
    />
  );
  return (
    <section
      className="annotation-compose"
      data-chat={chat || undefined}
      data-unsent={unsent ? '' : undefined}
      data-connection={connectionPresentation?.phase}
      data-testid="annotation-compose"
      ref={section}
      {...fileHandlers}
    >
      <MessageComposer
        activation={diagramReport && resetKey > 0 ? undefined : activation}
        edit={edit}
        onChange={(next) => {
          initialized.current = true;
          // A toggle-added chip plus whitespace is still only a default seed. Manual
          // chips and nonblank body edits remain deliberately edited drafts.
          const remainder = next.mentions
            ?.filter((mention) => mention.defaultCreator)
            .reduceRight(
              (body, mention) => body.slice(0, mention.range.start) + body.slice(mention.range.end),
              next.value,
            );
          const seedOnly =
            next.mentions?.some((mention) => mention.defaultCreator) && !remainder?.trim();
          const typed = { ...next, edited: !seedOnly };
          setEdit(typed);
          // At once: a composer that is replaced before the next render would lose it (#9459).
          reportDraft(typed);
          // Mention normalization can report a new edit object without any deliberate text edit.
          if (next.value !== value) setError(undefined);
          if (!next.value.trim() && retention === 'failed') {
            window.removeEventListener('beforeunload', warnBeforeLeaving);
            setRetention(undefined);
          }
        }}
        label={text.messageLabel}
        placeholder={text.messagePlaceholder}
        candidates={agents}
        creatorDefault={
          creator
            ? {
                key: { machine: creator.machine, agent: creator.agent },
                label: creator.agentName,
                enabled: creatorPreference.enabled,
                revision: creatorPreference.revision,
              }
            : undefined
        }
        // One notice slot that takes no room: a refusal, a recipient that was not reached, or a
        // recorded message's next step floats just above the field, so neither the history nor
        // the field moves, and an empty slot leaves no gap above the text (#5911).
        header={
          <div className="annotation-notice-slot">
            {sendFailureNotice}
            <CommentSendFailures
              failures={visibleFailures}
              binding={binding}
              blocked={blocked || busy || !!recorded}
              retry={threadFailures?.retry}
              settled={(failure, outcome) => {
                setFailures((previous) =>
                  outcome.adopted === true
                    ? previous.filter((value) => value !== failure)
                    : outcome.adopted === false
                      ? previous
                      : previous.map((value) =>
                          value === failure ? { ...value, uncertain: true } : value,
                        ),
                );
              }}
            />
            {recorded && (chat || !thread) && (
              <BrowserAction
                type="button"
                label={chat ? text.messageAnother : text.messageOpenRecorded}
                variant="text"
                onActivate={(event) => {
                  if (event.isTrusted) {
                    if (chat) {
                      setRecorded(undefined);
                      setError(undefined);
                      clearDraft();
                    } else committed(recorded);
                  }
                }}
              />
            )}
          </div>
        }
        accessory={
          !framed && (
            <>
              {pendingAttachments}
              {toolbar(
                // From the first send (its echo, or its failed row) the window is a thread: Send, as
                // the record has.
                card && !echoing && !unsent ? (
                  <>
                    <BrowserAction
                      type="button"
                      variant="text"
                      label={text.commentCancel}
                      disabled={busy}
                      onActivate={(event) => {
                        if (event.isTrusted && !sending.current && !delivering.current) cancel();
                      }}
                    />
                    {/* The recipient line says who is asked; the button's name stays (m3). */}
                    <BrowserAction {...sendActionProps} label={text.annotationComment} />
                  </>
                ) : (
                  <BrowserIconAction {...sendActionProps} icon={<ArrowUp />} />
                ),
              )}
            </>
          )
        }
        // The shared chat composer: the recipient line over the field, files, tools and Send under
        // the text. It renders inside the editor, so its tools edit this draft.
        frame={
          framed
            ? (field) => (
                <BrowserChatComposer
                  label={text.messageLabel}
                  recipientHint={recipientHint}
                  editor={field}
                  attachments={pendingAttachments || undefined}
                  tools={toolbar()}
                  sendLabel={text.askSend}
                  sendDisabled={sendActionProps.disabled || inFlight || inert}
                  onSend={() => void send()}
                />
              )
            : undefined
        }
        describedBy={quiet ? undefined : statusId}
        resetKey={resetKey}
        autoFocus={mayFocus ?? true}
        disabled={inFlight || inert}
        busy={inFlight && !inert}
        onSubmit={(event, current) => {
          if (event.isTrusted && !event.isComposing && event.keyCode !== 229) void send(current);
        }}
        onCancel={(event) => {
          if (
            event.isTrusted &&
            !event.repeat &&
            !event.isComposing &&
            event.keyCode !== 229 &&
            !event.altKey &&
            !event.ctrlKey &&
            !event.metaKey &&
            !event.shiftKey &&
            // Chat's Escape closes Chat, which keeps the send (#5870). A new thread's window is put
            // away with its first send still running, as its Back does (#7415). Elsewhere a send in
            // flight holds its composer.
            ((!sending.current && !delivering.current) || chat || (framed && !thread))
          )
            cancel();
        }}
      />
      <div className="annotation-helper">
        {!framed && recipientHint}
        {binding &&
          !busy &&
          !recoveryRequired &&
          !connectionPresentation &&
          (directory.state === 'failed' || retrying) && (
            <span data-agent-retry>
              <BrowserAction
                type="button"
                label={text.messageAgentsRetry}
                variant="text"
                busy={retrying}
                onActivate={(event) => {
                  if (!event.isTrusted) return;
                  focusAfterRetry.current = event.currentTarget === document.activeElement;
                  setRetrying(true);
                  retry();
                }}
              />
            </span>
          )}
        {showCancel && (
          <BrowserAction
            type="button"
            variant="text"
            label={text.commentCancel}
            disabled={busy}
            onActivate={(event) => {
              if (event.isTrusted && !sending.current && !delivering.current) cancel();
            }}
          />
        )}
      </div>
    </section>
  );
}

/** Retained local text has no publication actions once its page is archived. */
export function ArchivedDraft({ value }: { value: string }) {
  const [failed, setFailed] = useState(false);
  return value ? (
    <div className="archive-unsent-draft">
      <p>{text.unsentDraft}</p>
      <pre>{value}</pre>
      <BrowserAction
        type="button"
        variant="text"
        label={text.copyDraft}
        onActivate={(event) => {
          if (event.isTrusted)
            void navigator.clipboard.writeText(value).catch(() => setFailed(true));
        }}
      />
      {failed && <p role="alert">{text.copyDraftFailed}</p>}
    </div>
  ) : null;
}
