import type { ReactNode } from 'react';
import type { AgentDestination } from '../live-ask.js';
import type { RecipientKey } from '../message-recipient.js';

export type { RecipientKey } from '../message-recipient.js';
export type ComposerEdit = {
  value: string;
  /** Intact editing tokens; the parent revalidates every key against the current directory. */
  mentions?: { key: RecipientKey; range: { start: number; end: number }; defaultCreator?: true }[];
  /** False for an untouched creator seed; edited/restored blanks retain a removed default. */
  edited?: boolean;
};

/** The editor may deliver fresh snapshots of the same text and recipient tokens. */
export function sameComposerContent(a: ComposerEdit, b: ComposerEdit): boolean {
  return (
    a.value === b.value && JSON.stringify(a.mentions ?? []) === JSON.stringify(b.mentions ?? [])
  );
}

/** One parent request consumed by the mounted editor without resetting its draft. */
export type ComposerActivation = { id: string; insertMention: boolean; consumed(): void };

/** A person explicitly returned recovered text to the composer; never a send. */
export type ComposerRecovery = { id: string; edit: ComposerEdit; consumed(): void };

export type MessageComposerProps = {
  edit: ComposerEdit;
  onChange(edit: ComposerEdit): void;
  label: string;
  /** The composer's notice row, inside the input above the text. */
  header?: ReactNode;
  /** Optional presentation below text inside the shared input. */
  accessory?: ReactNode;
  /** A host frame around the whole field, such as Chat's shared composer (#7026). It renders
   * inside the editor, so tools in it edit the same draft and mentions. */
  frame?: (field: ReactNode) => ReactNode;
  placeholder?: string;
  disabled: boolean;
  /** `disabled` only because a write is in flight; see RichInputControlProps. */
  busy?: boolean;
  autoFocus?: boolean | (() => boolean);
  activation?: ComposerActivation;
  candidates?: readonly AgentDestination[];
  /** Explicit page preference transitions only; fresh defaults remain parent-owned. */
  creatorDefault?: { key: RecipientKey; label: string; enabled: boolean; revision: number };
  describedBy?: string;
  /** An intentional parent replacement starts a fresh editing/history lifetime. */
  resetKey?: string | number;
  onSubmit?(event: KeyboardEvent, edit: ComposerEdit): void;
  onCancel?(event: KeyboardEvent): void;
};
