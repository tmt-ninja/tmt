import { ChevronDown, ChevronUp, Pencil, Plus, X } from 'lucide-react';
import {
  Fragment,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type FocusEvent,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { Button, Textarea, UiTheme } from '../ui/index.js';
import { useBusyMark } from '../busy-mark.js';
import { BrowserDisclosure } from '../disclosure.js';

export interface QuestionBlockProps {
  /** The decision, in one line. */
  title: string;
  /** The background under the title: what the answer decides and what each choice means. Text
   * keeps its line breaks; a host may give its own rendering of it, such as a Markdown subset. */
  description?: ReactNode;
  /** A page writer adds the description a question lacks; the card names what is missing. */
  onDescribe?(): void;
  agent: string;
  kind?: 'single' | 'multiple' | 'short';
  choices?: readonly string[];
  /** Whether an Other answer may be written beside the choices (the default). */
  other?: boolean;
  otherMax?: number;
  state?: 'waiting' | 'answered' | 'dismissed';
  answer?: string;
  /** The answer as it was given, which the form opens with when an answered question is opened to
   * change it: changing one choice keeps the rest (#6749). */
  saved?: { choices: readonly string[]; other?: string; text?: string };
  busy?: boolean;
  /** The given answer is on its way: no write of it is confirmed yet, or its agent is not asked. */
  sending?: boolean;
  /** The given answer is stored, but its agent was not told, or may not have been. */
  undelivered?: boolean | 'unconfirmed';
  error?: string;
  onSend?(answer: { choices: string[]; other?: string; text?: string }): void;
  onRetry?(): void;
  /** A page writer opens the question editor from the recipient line. */
  onEdit?(): void;
  onUndo?(): void;
  onFollowUp?(): void;
  /** Host-owned conversation. The optional draft action changes a pick without sending it. */
  choiceAction?(choice: string): ReactNode;
  renderDiscussion?(apply?: (choice: string) => void): ReactNode;
  /** The round asked now, from 2 on: the question was asked again in the same block. */
  round?: number;
  /** The rounds asked before it, oldest first, each with the answer it got. They fold under the
   * card, closed until opened. */
  earlierRounds?: readonly QuestionRound[];
}

/** A round of a question asked before the current one, as it was asked and answered. */
export interface QuestionRound {
  round: number;
  title: string;
  answer?: string;
}

/** The host owns answer persistence; this part owns only its in-progress selection and text. */
export function QuestionBlock({
  title,
  description,
  onDescribe,
  agent,
  kind = 'single',
  choices = [],
  other: otherAllowed = true,
  otherMax = kind === 'short' ? 200 : 2000,
  state = 'waiting',
  answer,
  saved,
  busy = false,
  sending = false,
  undelivered = false,
  error,
  onSend,
  onRetry,
  onEdit,
  onUndo,
  onFollowUp,
  choiceAction,
  renderDiscussion,
  round,
  earlierRounds = [],
}: QuestionBlockProps) {
  const id = useId();
  const text = useRef<HTMLTextAreaElement>(null);
  const otherChoice = useRef<HTMLInputElement>(null);
  const [selected, setSelected] = useState<string[]>([]);
  const [other, setOther] = useState(false);
  const [value, setValue] = useState('');
  const [otherAttempted, setOtherAttempted] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [folded, setFolded] = useState(false);
  // A question answered in this session stays in place at its open height so answering never shifts
  // blocks below (#8043). A question loaded already-answered still renders its compact strip.
  const [stayInPlace, setStayInPlace] = useState(false);
  const [editingAnswer, setEditingAnswer] = useState(false);
  const [heldHeight, setHeldHeight] = useState<number>();
  const [lastRound, setLastRound] = useState(round);
  if (lastRound !== round) {
    setLastRound(round);
    setFolded(false);
    setStayInPlace(false);
    setEditingAnswer(false);
    setHeldHeight(undefined);
    setExpanded(false);
    setSelected([]);
    setOther(false);
    setOtherAttempted(false);
    setValue('');
  }
  const lastAnswer = useRef(answer);
  if (answer !== undefined) lastAnswer.current = answer;
  const card = useRef<HTMLElement>(null);
  const populateFromSaved = () => {
    if (saved) {
      const kept = kind === 'short' ? [] : saved.choices.filter((item) => choices.includes(item));
      setSelected(kind === 'single' ? kept.slice(0, 1) : kept);
      setOther(otherAllowed && saved.other !== undefined);
      setValue((otherAllowed ? saved.other : undefined) ?? saved.text ?? '');
    }
  };
  /** Opens an answered question's form with its answer in place. */
  const open = () => {
    populateFromSaved();
    setExpanded(true);
  };
  /** Unlocks an in-place answered card to change its answer without shifting height. */
  const openChange = () => {
    populateFromSaved();
    setEditingAnswer(true);
  };
  const focusAnswer = () =>
    card.current
      ?.querySelector<HTMLElement>('textarea:not(:disabled), input:not(:disabled)')
      ?.focus();
  useLayoutEffect(() => {
    if (expanded || editingAnswer) focusAnswer();
  }, [expanded, editingAnswer]);
  useEffect(() => {
    if (other) text.current?.focus();
  }, [other]);
  // A write confirmed at once goes straight to Answered, so the words never flicker.
  const sendingShown = useBusyMark(sending);
  const missed = undelivered === 'unconfirmed' ? 'Delivery unconfirmed' : 'Not delivered';
  const status = sending
    ? { mark: '◆', words: sendingShown ? 'Not sent yet' : 'Waiting for your answer' }
    : undelivered
      ? { mark: '◆', words: missed }
      : { mark: '✓', words: 'Answered' };
  if (state === 'dismissed')
    return (
      <div className="tmt-block-question-dismissed">
        Question removed{' '}
        {onUndo && (
          <button type="button" onClick={onUndo}>
            Undo
          </button>
        )}
      </div>
    );
  if (state === 'answered' && !expanded && !stayInPlace)
    return (
      <button
        className="tmt-block-question-answered"
        type="button"
        aria-expanded={false}
        onClick={open}
      >
        <span aria-hidden="true">{status.mark}</span>
        <span>{title}</span>
        <span>
          {sending ? `Not sent yet: ${answer}` : undelivered ? `${missed}: ${answer}` : answer}
        </span>
      </button>
    );
  const inPlaceAnswered = state === 'answered' && stayInPlace && !editingAnswer;
  const shownChoices = inPlaceAnswered && saved ? saved.choices : selected;
  const shownOther = inPlaceAnswered && saved ? saved.other !== undefined : other;
  const shownValue = inPlaceAnswered && saved ? (saved.other ?? saved.text ?? answer ?? '') : value;
  const otherNeedsText = !inPlaceAnswered && other && !value.trim();
  const otherInvalid = otherNeedsText && otherAttempted;
  const valid =
    kind === 'short' ? !!value.trim() : (selected.length > 0 || other) && !otherNeedsText;
  const send = () => {
    if (busy || !onSend) return;
    if (otherNeedsText) {
      setOtherAttempted(true);
      return;
    }
    if (valid) {
      const height = card.current?.getBoundingClientRect().height;
      if (height) setHeldHeight((previous) => Math.max(previous ?? 0, height));
      if (!expanded) setStayInPlace(true);
      setEditingAnswer(false);
      onSend({
        choices: selected,
        ...(other ? { other: value.trim() } : {}),
        ...(kind === 'short' ? { text: value.trim() } : {}),
      });
    }
  };
  const choose = (choice: string, checked: boolean) => {
    if (kind === 'single') {
      setSelected([choice]);
      setOther(false);
      setOtherAttempted(false);
      setValue('');
    } else
      setSelected((previous) =>
        checked ? [...previous, choice] : previous.filter((item) => item !== choice),
      );
  };
  const keys = (event: KeyboardEvent<HTMLElement>) => {
    if (
      folded ||
      event.defaultPrevented ||
      event.nativeEvent.isComposing ||
      event.keyCode === 229 ||
      (event.target as Element).closest('.tmt-block-question-discussion')
    )
      return;
    if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
      event.preventDefault();
      send();
    }
    if (event.key === 'Escape' && other) {
      event.preventDefault();
      setOther(false);
      setOtherAttempted(false);
      setValue('');
      otherChoice.current?.focus();
      return;
    }
    if (
      kind !== 'short' &&
      !event.altKey &&
      !event.ctrlKey &&
      !event.metaKey &&
      !event.shiftKey &&
      !(event.target instanceof HTMLTextAreaElement) &&
      !(
        event.target instanceof HTMLInputElement &&
        !['radio', 'checkbox'].includes(event.target.type)
      ) &&
      /^[1-9]$/.test(event.key)
    ) {
      const index = Number(event.key) - 1;
      if (index === choices.length && otherAllowed) {
        event.preventDefault();
        setOther(true);
        if (kind === 'single') setSelected([]);
      } else if (choices[index] !== undefined) {
        event.preventDefault();
        const choice = choices[index]!;
        choose(choice, !selected.includes(choice));
      }
    }
  };
  return (
    <UiTheme>
      <section
        ref={card}
        className="tmt-block-question"
        data-answered={inPlaceAnswered ? '' : undefined}
        style={heldHeight && !folded ? { minHeight: heldHeight } : undefined}
        role="group"
        aria-label={title}
        aria-describedby={!folded && description ? `${id}-description` : undefined}
        onKeyDown={inPlaceAnswered ? undefined : keys}
        onClick={(event) => {
          if (
            !folded &&
            state === 'waiting' &&
            !(event.target as Element).closest(
              'button, input, textarea, label, a, .tmt-block-question-discussion',
            ) &&
            !window.getSelection()?.toString()
          )
            focusAnswer();
        }}
      >
        <div className="tmt-block-question-mark" aria-hidden="true">
          {inPlaceAnswered && !sending && !undelivered ? '✓' : '?'}
        </div>
        <div className="tmt-block-question-content">
          {expanded && (
            <button
              className="tmt-block-question-answered"
              type="button"
              aria-expanded={true}
              onClick={() => setExpanded(false)}
            >
              <span aria-hidden="true">{status.mark}</span>
              <span>{title}</span>
              <span>{answer ?? lastAnswer.current}</span>
            </button>
          )}
          <div className="tmt-block-question-eyebrow">
            <span key={state === 'answered' || expanded ? 'answered' : 'waiting'}>
              <span className="tmt-block-question-status-mark" aria-hidden="true">
                {state === 'answered' || expanded ? status.mark : '◆'}
              </span>{' '}
              {`${state === 'answered' || expanded ? status.words : 'Waiting for your answer'}${round !== undefined && round > 1 ? ` · Round ${round}` : ''} · ${agent}`}
            </span>
            {onEdit && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                aria-label="Edit question"
                title="Edit question"
                onClick={onEdit}
              >
                <Pencil size={14} aria-hidden="true" />
              </Button>
            )}
            {renderDiscussion && !expanded && (
              <button
                type="button"
                className="tmt-block-question-fold"
                aria-label={(folded ? 'Expand ' : 'Collapse ') + title}
                aria-controls={id + '-body'}
                aria-expanded={!folded}
                onClick={() => setFolded(!folded)}
              >
                {folded ? (
                  <ChevronDown size={16} aria-hidden="true" />
                ) : (
                  <ChevronUp size={16} aria-hidden="true" />
                )}
              </button>
            )}
          </div>
          <h3 className="tmt-block-question-heading">{title}</h3>
          {folded && (
            <div className="tmt-block-question-summary">
              {inPlaceAnswered
                ? answer
                : [...selected, ...(other || kind === 'short' ? [value] : [])]
                    .filter(Boolean)
                    .join(', ')}
            </div>
          )}
          <div id={id + '-body'} hidden={folded} className="tmt-block-question-body">
            {description ? (
              <div className="tmt-block-question-description" id={`${id}-description`}>
                {description}
              </div>
            ) : (
              onDescribe && (
                <p className="tmt-block-question-description" data-missing="">
                  No description yet.
                  <Button type="button" variant="ghost" size="sm" onClick={onDescribe}>
                    Add a description
                  </Button>
                </p>
              )
            )}
            {kind !== 'short' && (
              <fieldset className="tmt-ui-choices" data-layout="inline">
                <legend className="tmt-ui-choices-legend">Choices</legend>
                <div
                  className="tmt-block-question-choices"
                  data-discuss={choiceAction ? true : undefined}
                >
                  {choices.map((choice, index) => (
                    <Fragment key={`${choice}-${index}`}>
                      <label className="tmt-ui-choice">
                        <input
                          type={kind === 'multiple' ? 'checkbox' : 'radio'}
                          className={kind === 'multiple' ? 'tmt-ui-checkbox' : 'tmt-ui-radio'}
                          aria-label={choice}
                          aria-keyshortcuts={index < 9 ? String(index + 1) : undefined}
                          name={id}
                          disabled={inPlaceAnswered}
                          checked={shownChoices.includes(choice)}
                          onChange={(event) => choose(choice, event.target.checked)}
                        />
                        <span className="tmt-ui-choice-text">{choice}</span>
                        {index < 9 && (
                          <kbd className="tmt-ui-choice-hint" aria-hidden="true">
                            {index + 1}
                          </kbd>
                        )}
                      </label>
                      {choiceAction?.(choice)}
                    </Fragment>
                  ))}
                  {otherAllowed && (
                    <label className="tmt-ui-choice">
                      <input
                        type={kind === 'multiple' ? 'checkbox' : 'radio'}
                        className={kind === 'multiple' ? 'tmt-ui-checkbox' : 'tmt-ui-radio'}
                        ref={otherChoice}
                        aria-label="Other…"
                        aria-keyshortcuts={
                          choices.length < 9 ? String(choices.length + 1) : undefined
                        }
                        name={id}
                        disabled={inPlaceAnswered}
                        checked={shownOther}
                        onChange={(event) => {
                          setOther(event.target.checked);
                          if (kind === 'single') setSelected([]);
                          if (!event.target.checked) {
                            setOtherAttempted(false);
                            setValue('');
                          }
                        }}
                      />
                      <span className="tmt-ui-choice-text">Other…</span>
                      {choices.length < 9 && (
                        <kbd className="tmt-ui-choice-hint" aria-hidden="true">
                          {choices.length + 1}
                        </kbd>
                      )}
                    </label>
                  )}
                </div>
              </fieldset>
            )}
            {(kind === 'short' || shownOther) && (
              <div className="tmt-block-question-input">
                <Textarea
                  ref={text}
                  aria-label={kind === 'short' ? 'Your answer' : 'Other: your answer'}
                  aria-describedby={`${id}-count`}
                  aria-invalid={otherInvalid || undefined}
                  className={otherNeedsText ? 'tmt-block-question-other-empty' : undefined}
                  placeholder="Write your answer"
                  disabled={inPlaceAnswered}
                  value={shownValue}
                  onChange={(event) => {
                    setValue(Array.from(event.target.value).slice(0, otherMax).join(''));
                    setOtherAttempted(false);
                  }}
                  onKeyDown={(event) => {
                    // Enter sends from this one-line field; Shift+Enter is a new line, and an IME's
                    // Enter only ends its composition (229 is Safari's composing key).
                    if (
                      event.key === 'Enter' &&
                      !event.shiftKey &&
                      !event.altKey &&
                      !event.ctrlKey &&
                      !event.metaKey &&
                      !event.nativeEvent.isComposing &&
                      event.keyCode !== 229
                    ) {
                      event.preventDefault();
                      send();
                    }
                  }}
                  rows={1}
                />
                <span
                  id={`${id}-count`}
                  className={otherNeedsText ? 'tmt-block-question-other-hint' : undefined}
                >
                  {otherNeedsText
                    ? 'Enter a response for Other.'
                    : Array.from(value).length >= otherMax * 0.8
                      ? `${Array.from(value).length} / ${otherMax}`
                      : ''}
                </span>
              </div>
            )}
            {error && (
              <div role="alert">
                {error}
                {onRetry && (
                  <button type="button" onClick={onRetry}>
                    Retry
                  </button>
                )}
              </div>
            )}
            {renderDiscussion && (
              <div className="tmt-block-question-discussion">
                {renderDiscussion(
                  inPlaceAnswered
                    ? undefined
                    : (choice) => {
                        if (choices.includes(choice) && !selected.includes(choice))
                          choose(choice, true);
                      },
                )}
              </div>
            )}
            <div className="tmt-block-question-actions">
              {inPlaceAnswered ? (
                <Button
                  key="change"
                  type="button"
                  variant="secondary"
                  className="tmt-block-question-change"
                  onClick={openChange}
                >
                  Change answer
                </Button>
              ) : (
                <Button
                  key="send"
                  type="button"
                  disabled={!valid || busy || !onSend}
                  aria-disabled={!valid || busy || !onSend}
                  onClick={send}
                >
                  Send
                </Button>
              )}
              {(inPlaceAnswered || expanded) && onFollowUp && (
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => {
                    if (inPlaceAnswered) openChange();
                    onFollowUp();
                  }}
                >
                  Follow up
                </Button>
              )}
            </div>
            {earlierRounds.length > 0 && (
              <div className="tmt-block-question-rounds">
                <BrowserDisclosure summary={`Earlier rounds (${earlierRounds.length})`}>
                  <ol>
                    {earlierRounds.map((earlier) => (
                      <li key={earlier.round}>
                        <span className="tmt-block-question-round">Round {earlier.round}</span>
                        <span>{earlier.title}</span>
                        <span className="tmt-block-question-round-answer">
                          {earlier.answer ?? 'No answer'}
                        </span>
                      </li>
                    ))}
                  </ol>
                </BrowserDisclosure>
              </div>
            )}
          </div>
        </div>
      </section>
    </UiTheme>
  );
}

export interface QuestionBlockEditorProps {
  title: string;
  /** The background under the title. A question is not done without one. */
  description?: string;
  kind?: 'single' | 'multiple' | 'short';
  choices?: readonly string[];
  /** Who receives the answers. Without one, `error` says why no one can be asked. */
  recipient?: string;
  /** A control that picks the recipient, drawn on the recipient line in place of its name. The host
   * owns it. The editor closes when focus leaves it, so the control keeps focus on its own trigger
   * while its menu is used (a disabled trigger drops focus). */
  recipientControl?: ReactNode;
  error?: string;
  /** The most choices a question holds. */
  maxChoices?: number;
  /** The longest title, in characters, and the longest description, in UTF-8 bytes. A longer title
   * the question already has may stay and be shortened. */
  maxTitle?: number;
  maxDescriptionBytes?: number;
  /** Focus the title when the editor opens (the default). */
  autoFocus?: boolean;
  onTitle(title: string): void;
  /** The description, never blank. A host that resolves `false` refused it: the editor then stays
   * open with the text the person typed. */
  onDescription(description: string): void | Promise<boolean>;
  onKind(kind: 'single' | 'multiple' | 'short'): void;
  onChoices(choices: string[]): void;
  /** The editor closes: Done (`asked`), Esc, or focus leaving it. Pending text is committed first.
   * Done does not close a question without a description, and nothing closes over text that could
   * not be saved. A host whose question does not exist yet keeps it only on Done. */
  onDone(asked: boolean): void;
}

/** A press on the editor's own buttons keeps the field focused, so focus never leaves the editor
 * in between (Safari does not focus a pressed button). */
const keepFocus = (event: { preventDefault(): void }) => event.preventDefault();

const points = (value: string) => Array.from(value).length;
const bytes = (value: string) => new TextEncoder().encode(value).length;

const KIND_LABELS = [
  ['single', 'One choice'],
  ['multiple', 'Several'],
  ['short', 'Short answer'],
] as const;

/**
 * A question block's editor: the waiting card's own box, type and rows, with the title, the
 * description and the choices as fields, the answer kind in place of Send, and "Other…" kept as the
 * fixed last choice. The host commits each change; this part holds only the text being typed.
 */
export function QuestionBlockEditor({
  title,
  description = '',
  kind = 'single',
  choices = [],
  recipient,
  recipientControl,
  error,
  maxChoices = 20,
  maxTitle = 200,
  maxDescriptionBytes = 2000,
  autoFocus = true,
  onTitle,
  onDescription,
  onKind,
  onChoices,
  onDone,
}: QuestionBlockEditorProps) {
  const id = useId();
  const section = useRef<HTMLElement>(null);
  const titleField = useRef<HTMLTextAreaElement>(null);
  const descriptionField = useRef<HTMLTextAreaElement>(null);
  const [titleDraft, setTitleDraft] = useState(title);
  const [descriptionDraft, setDescriptionDraft] = useState(description);
  /** Done was pressed without a description. */
  const [attempted, setAttempted] = useState(false);
  /** The host refused the description; the draft is what the person typed. */
  const [refused, setRefused] = useState(false);
  /** The page's description stays out of the field while a save of the draft is unsettled or was
   * refused: the page then shows the earlier text, and the draft is the person's. */
  const held = useRef(false);
  const [draft, setDraft] = useState<string[]>([...choices]);
  /** The choice field to focus next; -1 is the title. */
  const [focusAt, setFocusAt] = useState<number>();
  // The page's choices come in while no choice is being typed.
  const shown = JSON.stringify(choices);
  useEffect(() => {
    const active = document.activeElement;
    if (!(active instanceof HTMLInputElement && active.dataset.choiceField !== undefined))
      setDraft(JSON.parse(shown) as string[]);
  }, [shown]);
  useEffect(() => {
    if (document.activeElement !== titleField.current) setTitleDraft(title);
  }, [title]);
  useEffect(() => {
    if (!held.current && document.activeElement !== descriptionField.current)
      setDescriptionDraft(description);
  }, [description]);
  useEffect(() => {
    // A titled question that lacks its description opens on what is missing.
    if (autoFocus)
      (title.trim() && !description.trim() ? descriptionField : titleField).current?.focus();
    // Only when the editor opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  useLayoutEffect(() => {
    if (focusAt === undefined) return;
    const fields = section.current?.querySelectorAll<HTMLInputElement>('[data-choice-field]');
    (fields?.[focusAt] ?? titleField.current)?.focus();
    setFocusAt(undefined);
  }, [focusAt]);
  const commitChoices = (next: string[] = draft) => {
    onChoices(next.map((choice) => choice.trim()).filter(Boolean));
  };
  // A title may not grow past the limit; one that was longer already may still be shortened.
  const titlePoints = points(titleDraft);
  const titleOver = titlePoints > maxTitle && titlePoints > points(title);
  const commitTitle = () => {
    if (titleDraft !== title && !titleOver) onTitle(titleDraft);
  };
  const described = descriptionDraft.trim();
  const descriptionBytes = bytes(described);
  const descriptionOver = descriptionBytes > maxDescriptionBytes;
  /** Sends the description when it can be: `false` when the host refused it. A blank or too long
   * one is not sent, and stays in the field. */
  const commitDescription = async (): Promise<boolean> => {
    if (!described || descriptionOver || described === description) return true;
    held.current = true;
    const saved = (await onDescription(described)) !== false;
    held.current = !saved;
    setRefused(!saved);
    return saved;
  };
  /** Done asks for what is missing. Esc and focus leaving close without it, and the card then names
   * it. Text that cannot be saved keeps the editor open either way. */
  const done = async (asked = false) => {
    commitTitle();
    commitChoices();
    if (asked && !described) {
      setAttempted(true);
      descriptionField.current?.focus();
      return;
    }
    if (titleOver) {
      if (asked) titleField.current?.focus();
      return;
    }
    if (descriptionOver) {
      if (asked) descriptionField.current?.focus();
      return;
    }
    if (await commitDescription()) onDone(asked);
  };
  const leave = (event: FocusEvent<HTMLElement>) => {
    if (!section.current?.contains(event.relatedTarget as Node | null)) void done();
  };
  const keys = (event: KeyboardEvent<HTMLElement>) => {
    if (event.nativeEvent.isComposing) return;
    // Keys typed here stay out of the page's own shortcuts.
    event.stopPropagation();
    if (event.key === 'Escape') {
      event.preventDefault();
      void done();
    }
  };
  const choiceKeys = (event: KeyboardEvent<HTMLInputElement>, index: number) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === 'Enter') {
      event.preventDefault();
      if (!draft[index]?.trim()) return;
      if (draft.length < maxChoices) {
        setDraft([...draft.slice(0, index + 1), '', ...draft.slice(index + 1)]);
        setFocusAt(index + 1);
      }
      commitChoices(draft);
    } else if (event.key === 'Backspace' && !draft[index] && draft.length > 0) {
      event.preventDefault();
      const next = draft.filter((_, at) => at !== index);
      setDraft(next);
      commitChoices(next);
      setFocusAt(index - 1);
    }
  };
  const remove = (index: number) => {
    const next = draft.filter((_, at) => at !== index);
    setDraft(next);
    commitChoices(next);
    setFocusAt(next.length ? Math.min(index, next.length - 1) : -1);
  };
  const add = () => {
    setDraft((previous) => [...previous, '']);
    setFocusAt(draft.length);
  };
  const marker = kind === 'multiple' ? 'tmt-ui-checkbox' : 'tmt-ui-radio';
  return (
    <UiTheme>
      <section
        ref={section}
        className="tmt-block-question"
        data-editing=""
        role="group"
        aria-label="Edit question"
        onKeyDown={keys}
        onBlur={leave}
      >
        <div className="tmt-block-question-mark" aria-hidden="true">
          ?
        </div>
        <div className="tmt-block-question-content">
          {recipientControl ? (
            <div className="tmt-block-question-eyebrow" data-control="">
              <span>✎ Editing · Answers go to</span>
              {recipientControl}
            </div>
          ) : (
            <div className="tmt-block-question-eyebrow">
              {recipient ? `✎ Editing · Answers go to ${recipient}` : '✎ Editing'}
            </div>
          )}
          <h3 className="tmt-block-question-heading">
            <textarea
              ref={titleField}
              className="tmt-block-question-title"
              aria-label="Question"
              placeholder="Write the question"
              rows={1}
              value={titleDraft}
              onChange={(event) => setTitleDraft(event.target.value.replace(/\n/g, ' '))}
              onBlur={commitTitle}
              aria-invalid={titleOver || undefined}
              aria-describedby={`${id}-title-note`}
              onKeyDown={(event) => {
                if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
                event.preventDefault();
                commitTitle();
                descriptionField.current?.focus();
              }}
            />
          </h3>
          <span
            id={`${id}-title-note`}
            className="tmt-block-question-note"
            data-invalid={titleOver ? '' : undefined}
            role={titleOver ? 'alert' : undefined}
          >
            {titleOver
              ? `Keep the question to ${maxTitle} characters (now ${titlePoints}). Put the background in the description.`
              : titlePoints >= maxTitle * 0.8
                ? `${titlePoints} / ${maxTitle}`
                : ''}
          </span>
          <div className="tmt-block-question-describe">
            <textarea
              ref={descriptionField}
              className="tmt-block-question-description-field"
              aria-label="Description"
              aria-required="true"
              aria-invalid={descriptionOver || refused || (attempted && !described) || undefined}
              aria-describedby={`${id}-description-note`}
              placeholder="Add the background: what this decides and what each choice means"
              rows={2}
              value={descriptionDraft}
              onChange={(event) => {
                setDescriptionDraft(event.target.value);
                setRefused(false);
              }}
              onBlur={(event) => {
                // Leaving the editor saves it through `leave`.
                if (section.current?.contains(event.relatedTarget as Node | null))
                  void commitDescription();
              }}
            />
            <span
              id={`${id}-description-note`}
              className="tmt-block-question-note"
              data-invalid={
                descriptionOver || refused || (attempted && !described) ? '' : undefined
              }
              role={descriptionOver || refused || (attempted && !described) ? 'alert' : undefined}
            >
              {descriptionOver
                ? `The description is too long: ${descriptionBytes} of ${maxDescriptionBytes} bytes. Shorten it to save it.`
                : refused
                  ? 'The description was not saved. Your text is kept here; press Done to try again.'
                  : attempted && !described
                    ? 'Add a description: the background for this decision.'
                    : descriptionBytes >= maxDescriptionBytes * 0.8
                      ? `${descriptionBytes} / ${maxDescriptionBytes} bytes`
                      : ''}
            </span>
          </div>
          {kind !== 'short' ? (
            <fieldset className="tmt-ui-choices" data-layout="inline">
              <legend className="tmt-ui-choices-legend">Choices</legend>
              <div className="tmt-block-question-choices">
                {draft.map((choice, index) => (
                  <div className="tmt-block-question-choice-edit" key={index}>
                    <span className={marker} aria-hidden="true" />
                    <input
                      data-choice-field=""
                      aria-label={`Choice ${index + 1}`}
                      placeholder="Choice"
                      value={choice}
                      onChange={(event) => {
                        const value = event.target.value;
                        setDraft((previous) =>
                          previous.map((item, at) => (at === index ? value : item)),
                        );
                      }}
                      onBlur={(event) => {
                        if (section.current?.contains(event.relatedTarget as Node | null))
                          commitChoices();
                      }}
                      onKeyDown={(event) => choiceKeys(event, index)}
                    />
                    <Button
                      type="button"
                      size="icon-xs"
                      variant="ghost"
                      onMouseDown={keepFocus}
                      aria-label={`Remove choice ${index + 1}`}
                      onClick={() => remove(index)}
                    >
                      <X aria-hidden="true" />
                    </Button>
                  </div>
                ))}
                <div className="tmt-block-question-choice-edit" data-fixed="">
                  <span className={marker} aria-hidden="true" />
                  <span className="tmt-ui-choice-text">Other…</span>
                </div>
                {draft.length < maxChoices && (
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onMouseDown={keepFocus}
                    onClick={add}
                  >
                    <Plus aria-hidden="true" />
                    Add a choice
                  </Button>
                )}
              </div>
            </fieldset>
          ) : (
            <div className="tmt-block-question-input">
              <Textarea
                aria-label="Answer field"
                placeholder="Write your answer"
                rows={1}
                disabled
              />
            </div>
          )}
          {error && <div role="alert">{error}</div>}
          <div className="tmt-block-question-kind">
            <div className="tmt-block-segments" role="group" aria-label="Answer type">
              {KIND_LABELS.map(([value, label]) => (
                <button
                  key={value}
                  type="button"
                  aria-pressed={kind === value}
                  onMouseDown={keepFocus}
                  onClick={() => kind !== value && onKind(value)}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
          <Button type="button" onMouseDown={keepFocus} onClick={() => void done(true)}>
            Done
          </Button>
        </div>
      </section>
    </UiTheme>
  );
}
