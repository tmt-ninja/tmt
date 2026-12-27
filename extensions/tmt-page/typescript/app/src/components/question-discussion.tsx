import { MessageCircle, X } from 'lucide-react';
import { useId, useRef, useState, type ReactNode } from 'react';
import { AnnotationInput } from '../annotation-input.js';
import type { AskBinding, PageAsk } from '../ask-panel.js';
import type { RegisteredAgent } from '../question-registry.js';
import type { ComposerConnectionPresentation } from '../page-notices.js';
import type { ThreadBinding } from '../thread-store.js';
import type { ThreadAnchor, ThreadView } from '../thread-records.js';

interface Discussion {
  anchor?: ThreadAnchor;
  thread?: ThreadView;
  recipient?: RegisteredAgent;
  discussion?: ThreadBinding;
  ask?: AskBinding;
  asks: readonly PageAsk[];
  title: string;
  blocked: boolean;
  /** `blocked` passes by itself: the answer is on its way, or the connection comes back. */
  passing: boolean;
  connectionPresentation?: ComposerConnectionPresentation;
}

/** A question's admitted recipient is the initial mention for discussion and follow-up. */
export function questionMention(recipient: Discussion['recipient']) {
  if (!recipient) return undefined;
  return {
    value: '@' + recipient.name + ' ',
    mentions: [
      {
        key: { agent: recipient.id, machine: undefined },
        range: { start: 0, end: recipient.name.length + 1 },
      },
    ],
    edited: false,
  };
}

/** The choice is context for an ordinary comment, never an answer. Keep one composer
 * mounted through disclosure changes so that edits, attachments and recovery survive. */
export function useQuestionDiscussion({
  anchor,
  thread,
  recipient,
  discussion,
  ask,
  asks,
  title,
  blocked,
  passing,
  connectionPresentation,
}: Discussion) {
  const id = useId();
  const toggle = useRef<HTMLButtonElement>(null);
  const [opened, setOpened] = useState<boolean>();
  const [topic, setTopic] = useState<string>();
  const [sending, setSending] = useState(false);
  const [unsent, setUnsent] = useState(false);
  const locked = sending || unsent;
  const close = () => {
    setOpened(false);
    toggle.current?.focus({ preventScroll: true });
  };
  const show = (choice?: string) => {
    if (!locked) setTopic(choice);
    setOpened(true);
  };
  if (!discussion || !anchor) return {};
  const choiceAction = (choice: string) => (
    <button
      type="button"
      className="question-discuss-option"
      aria-label={'Discuss ' + choice}
      title={'Discuss ' + choice}
      aria-controls={id}
      aria-pressed={!!opened && topic === choice}
      disabled={locked || blocked}
      onClick={(event) => {
        if (!event.isTrusted) return;
        if (opened && topic === choice) close();
        else show(choice);
      }}
    >
      <MessageCircle size={15} aria-hidden="true" />
    </button>
  );
  const renderDiscussion = (apply?: (choice: string) => void, history?: ReactNode) => (
    <div className="question-discussion">
      <button
        ref={toggle}
        className="question-discuss-toggle"
        type="button"
        aria-expanded={!!opened}
        aria-controls={id}
        onClick={(event) => {
          if (!event.isTrusted) return;
          if (opened) close();
          else show(topic);
        }}
      >
        <MessageCircle size={15} aria-hidden="true" />
        {opened ? 'Hide discussion' : apply ? 'Discuss' : 'Follow up'}
      </button>
      <div id={id} hidden={!opened} className="question-discuss-panel">
        {opened !== undefined && (
          <>
            {history}
            {topic && (
              <div className="question-discuss-context">
                <span>About “{topic}”</span>
                {apply && (
                  <button
                    type="button"
                    disabled={blocked}
                    onClick={(event) => {
                      if (event.isTrusted) apply(topic);
                    }}
                  >
                    Use in draft
                  </button>
                )}
                <button
                  type="button"
                  aria-label="Remove option reference"
                  disabled={locked}
                  onClick={() => setTopic(undefined)}
                >
                  <X size={14} aria-hidden="true" />
                </button>
              </div>
            )}
            <AnnotationInput
              binding={ask}
              discussion={discussion}
              anchor={thread?.anchor ?? anchor}
              thread={thread}
              asks={asks}
              title={title}
              questionTopic={topic ? 'About “' + topic + '”' : 'Question discussion'}
              owner={recipient}
              initialEdit={questionMention(recipient)}
              onBusy={setSending}
              onUnsent={setUnsent}
              blocked={blocked}
              keepsTyping={passing}
              connectionPresentation={connectionPresentation}
              cancel={close}
              committed={() => {}}
            />
            <small>Messages here do not submit your answer.</small>
          </>
        )}
      </div>
    </div>
  );
  return { choiceAction, renderDiscussion };
}
