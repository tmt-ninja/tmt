import { BrowserIconAction, BusyMark, useBusyMark } from '@tmt/browser-ui/react';
import {
  Check,
  CircleAlert,
  ChevronDown,
  ChevronUp,
  MessageCircle,
  Pencil,
  Trash2,
} from 'lucide-react';
import { forwardRef } from 'react';
import { markdownPlainText } from '../markdown.js';
import { questionText, type Question } from '../questions.js';
import { text } from '../strings.js';
import './answered-strip.css';
import { InlineMarkdownText } from './markdown-text.js';

/** The compact, viewer-only summary of a recorded answer, or of one on its way (`unsent`). */
export const AnsweredStrip = forwardRef<
  HTMLButtonElement,
  {
    question: Question;
    answer: string;
    /** Its Send still works: the line cannot open. */
    pending?: boolean;
    /** On its way: not stored yet, or its agents are not asked yet. */
    unsent?: boolean;
    /** Stored, but an agent that it names was not told, or may not have been. */
    undelivered?: boolean | 'unconfirmed';
    expanded: boolean;
    panelId: string;
    onToggle(): void;
    onChangeAnswer?(): void;
    onFollowUp?(): void;
    onDismiss?(): void;
  }
>(function AnsweredStrip(
  {
    question,
    answer,
    pending = false,
    unsent = false,
    undelivered = false,
    expanded,
    panelId,
    onToggle,
    onChangeAnswer,
    onFollowUp,
    onDismiss,
  },
  ref,
) {
  const marked = useBusyMark(unsent);
  const missed = undelivered === 'unconfirmed' ? text.askUnconfirmed : text.askNotDelivered;
  const summary = questionText(markdownPlainText(answer, location.origin));
  return (
    <div className="answered-strip-row">
      <button
        type="button"
        ref={ref}
        className="question-line answered-strip"
        data-state={unsent ? 'sending' : undelivered ? 'undelivered' : 'answered'}
        aria-label={`${question.title}, ${unsent ? text.answerNotSentYet : undelivered ? missed : 'Answered'}: ${summary}`}
        aria-expanded={expanded}
        aria-controls={panelId}
        aria-disabled={pending || undefined}
        onClick={(event) => {
          if (event.isTrusted && !pending) onToggle();
        }}
      >
        <span className="answered-strip-mark" aria-hidden="true">
          {unsent && marked ? (
            <BusyMark />
          ) : undelivered && !unsent ? (
            <CircleAlert size={13} />
          ) : (
            <Check size={13} visibility={unsent ? 'hidden' : undefined} />
          )}
        </span>
        <span className="answered-strip-title">{question.title}</span>
        {!expanded && (
          <span className="question-line-answer">
            <InlineMarkdownText value={answer} />
          </span>
        )}
        {unsent && marked && (
          <span className="answered-strip-sending">{text.answerNotSentYet}</span>
        )}
        {undelivered && !unsent && <span className="answered-strip-sending">{missed}</span>}
        {!expanded && !unsent && (
          <span className="answered-strip-chevron" aria-hidden="true">
            <ChevronDown size={14} />
          </span>
        )}
      </button>
      {expanded && (
        <span className="answered-strip-actions">
          {onChangeAnswer && (
            <BrowserIconAction
              type="button"
              variant="text"
              label="Change answer"
              icon={<Pencil />}
              onActivate={(event) => {
                if (event.isTrusted) onChangeAnswer();
              }}
            />
          )}
          {onFollowUp && (
            <BrowserIconAction
              type="button"
              variant="text"
              label="Follow up"
              icon={<MessageCircle />}
              onActivate={(event) => {
                if (event.isTrusted) onFollowUp();
              }}
            />
          )}
          {onDismiss && (
            <BrowserIconAction
              type="button"
              variant="text"
              label="Remove from page"
              icon={<Trash2 />}
              onActivate={(event) => {
                if (event.isTrusted) onDismiss();
              }}
            />
          )}
          <BrowserIconAction
            type="button"
            variant="text"
            label="Collapse"
            icon={<ChevronUp />}
            onActivate={(event) => {
              if (event.isTrusted) onToggle();
            }}
          />
        </span>
      )}
    </div>
  );
});
