import { ArchivedDraft } from './annotation-input.js';
import { BrowserAction } from '@tmt/browser-ui/react';
import type { ComposerEdit } from './components/message-composer-edit.js';
import {
  pendingFiles,
  persistable,
  sendCopies,
  type PendingFiles,
  type StoredDraft,
} from './draft-store.js';
import { text } from './strings.js';
import {
  anchorContext,
  sameAnchor,
  validateAnchor,
  type CommentView,
  type ThreadView,
} from './thread-records.js';
import { useState } from 'react';

/** The reserved draft key of the page Chat composer. */
export const CHAT_DRAFT = 'chat';

export interface SavedDraft {
  key: string;
  /** The quote of an unsent selection draft; absent for a thread whose record is gone. */
  quote?: string;
  text: string;
  unconfirmed?: boolean;
  /** The files whose upload was cut off: the message was not sent, and they are not saved. */
  files?: PendingFiles;
}

export function unconfirmedDrafts(
  drafts: ReadonlyMap<string, ComposerEdit>,
  kind: 'chat' | 'comment',
): SavedDraft[] {
  const prefix = `unconfirmed:${kind}:`;
  return [...drafts]
    .filter(
      ([key, edit]) => key.startsWith(prefix) && persistable(edit) && sendCopies.unconfirmed(key),
    )
    .map(([key, edit]) => {
      const files = pendingFiles(key);
      return { key, text: edit.value, unconfirmed: true, ...(files && { files }) };
    });
}

/**
 * The stored copies of answers that did arrive: this device's newest answer in the same place has
 * the same text, so only its confirmation was lost, or it was sent again (#8921). Such a copy is no
 * unconfirmed message, and putting it back would store the answer twice.
 */
export function arrivedAnswerCopies(
  drafts: ReadonlyMap<string, StoredDraft>,
  threads: readonly ThreadView[],
): string[] {
  const place = (thread: ThreadView, target: NonNullable<StoredDraft['destination']>) =>
    'writer' in target
      ? thread.ref.writer === target.writer && thread.ref.id === target.id
      : sameAnchor(thread.anchor, target);
  return [...drafts].flatMap(([key, { value, destination }]) => {
    if (!key.startsWith('unconfirmed:comment:') || !destination) return [];
    let newest: CommentView | undefined;
    for (const thread of threads) {
      if (thread.deleted || !place(thread, destination)) continue;
      for (const comment of thread.comments)
        if (
          comment.deviceAuthor === true &&
          !comment.deleted &&
          comment.questionId !== undefined &&
          (!newest || Number(comment.at) >= Number(newest.at))
        )
          newest = comment;
    }
    return newest?.body === value ? [key] : [];
  });
}

/**
 * Drafts the page cannot show in place: an unsent selection (the quote must be selected
 * again) and a reply to a thread that no longer exists. A draft for a live thread is shown
 * by that thread, and Chat shows its own. Nothing here sends, re-anchors or deletes.
 */
export function savedDrafts(
  drafts: ReadonlyMap<string, ComposerEdit>,
  threads: readonly ThreadView[] | undefined,
): SavedDraft[] {
  const live = new Set(
    (threads ?? []).filter((t) => !t.deleted).map((t) => `${t.ref.writer}:${t.ref.id}`),
  );
  const result: SavedDraft[] = [];
  for (const [key, edit] of drafts) {
    if (key.startsWith('unconfirmed:')) continue;
    if (key === CHAT_DRAFT || !persistable(edit)) continue;
    if (key.startsWith('{')) {
      try {
        const selector: unknown = JSON.parse(key);
        validateAnchor(selector);
        result.push({ key, quote: anchorContext(selector) || undefined, text: edit.value });
      } catch {
        // A key that is not a selector is not listed as one.
      }
    } else if (!live.has(key)) result.push({ key, text: edit.value });
  }
  return result;
}

/**
 * What Comments lists under its region. Kept drafts belong to the list: while a composer is in
 * view (a new thread's window or a thread's view) none is listed under it, and each returns once
 * that composer is closed. An interrupted send's recovery shows wherever the panel is.
 */
export function listedDrafts(
  drafts: ReadonlyMap<string, ComposerEdit>,
  threads: readonly ThreadView[] | undefined,
  composing: boolean,
): SavedDraft[] {
  return [
    ...(composing ? [] : savedDrafts(drafts, threads)),
    ...unconfirmedDrafts(drafts, 'comment'),
  ];
}

export function SavedDrafts({
  drafts,
  discard,
  archived = false,
  restore,
  canRestore,
  restoreDisabled = false,
}: {
  drafts: readonly SavedDraft[];
  discard(key: string): void;
  archived?: boolean;
  restore?(key: string): void;
  canRestore?(key: string): boolean;
  restoreDisabled?: boolean;
}) {
  const [copyFailed, setCopyFailed] = useState<string>();
  if (!drafts.length) return null;
  const unconfirmed = drafts.some((draft) => draft.unconfirmed);
  const heading = unconfirmed
    ? drafts.every((draft) => draft.unconfirmed)
      ? text.unconfirmedMessages
      : text.draftsAndUnconfirmed
    : text.savedDrafts;
  return (
    <section className="saved-drafts" data-testid="saved-drafts" aria-label={heading}>
      <h3>{heading}</h3>
      <ul>
        {drafts.map((draft) => {
          const restoreDraft = restore && (canRestore?.(draft.key) ?? true);
          return (
            <li key={draft.key} data-testid="saved-draft">
              {draft.quote !== undefined && <blockquote>{draft.quote}</blockquote>}
              {archived && !draft.unconfirmed ? (
                <ArchivedDraft value={draft.text} />
              ) : (
                <>
                  <p className="saved-draft-text">{draft.text}</p>
                  <p className="annotation-hint">
                    {draft.unconfirmed
                      ? draft.files
                        ? text.uploadInterrupted[draft.files]
                        : text.messageInterrupted
                      : draft.quote !== undefined
                        ? text.savedDraftQuote
                        : text.savedDraftThreadGone}
                  </p>
                  {draft.unconfirmed && (
                    <>
                      <BrowserAction
                        type="button"
                        label={
                          restoreDraft
                            ? text.messageInterruptedRestore
                            : text.messageInterruptedCopy
                        }
                        variant="text"
                        disabled={!!restoreDraft && restoreDisabled}
                        onActivate={(event) => {
                          if (!event.isTrusted) return;
                          if (restoreDraft) restore(draft.key);
                          else {
                            setCopyFailed(undefined);
                            void (async () => {
                              try {
                                await navigator.clipboard.writeText(draft.text);
                              } catch {
                                setCopyFailed(draft.key);
                              }
                            })();
                          }
                        }}
                      />
                      {copyFailed === draft.key && <p role="alert">{text.copyDraftFailed}</p>}
                    </>
                  )}
                  <BrowserAction
                    type="button"
                    label={
                      draft.unconfirmed ? text.messageInterruptedDismiss : text.savedDraftDiscard
                    }
                    variant="text"
                    onActivate={(event) => {
                      if (event.isTrusted) discard(draft.key);
                    }}
                  />
                </>
              )}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
