import { BrowserIconAction } from '@tmt/browser-ui/react';
import { useLexicalComposerContext } from '@lexical/react/LexicalComposerContext';
import { HISTORY_PUSH_TAG } from 'lexical';
import { AtSign, Check, ChevronDown } from 'lucide-react';
import { useState, type ReactNode, type Ref } from 'react';
import { createPortal } from 'react-dom';
import type { AgentDestination } from '../live-ask.js';
import { text } from '../strings.js';
import { AgentChip } from './agent-chip.js';
import { Listbox } from './listbox.js';
import { $insertMentionTrigger, $toggleMessageMention } from './message-composer-document.js';
import type { RecipientKey } from './message-composer-edit.js';
import './message-toolbar.css';

/** The agents this message asks; the recipient line names them and its list changes them. */
export type AskedAgent = RecipientKey & { agentName: string };
const CREATOR_ROW = 'creator-start';
const key = (agent: RecipientKey) => `${agent.machine}:${agent.agent}`;

/**
 * The row inside the field under the text: Attach and Mention at the start, Send at the end. Who is
 * asked is a control in the recipient line (m11, #7089): rendered from here into `recipientSlot`,
 * inside the editor's composer, so a choice in its list edits the same mention tokens the text
 * holds and never keeps a second list.
 */
export function MessageToolbar({
  attach,
  send,
  asked,
  candidates,
  creator,
  disabled,
  recipientSlot,
  asks = true,
  recipientContent,
}: {
  attach?: ReactNode;
  /** Absent where the host's frame draws Send, as Chat's shared composer does. */
  send?: ReactNode;
  asked: readonly AskedAgent[];
  candidates?: readonly AgentDestination[];
  /** The page creator, when the composer starts a fresh message with their mention. */
  creator?: { name: string; enabled: boolean; toggle(): void };
  disabled: boolean;
  /** Where the recipient line holds its control; absent while the line says something else. */
  recipientSlot?: HTMLElement | null;
  /** False where no agent can be asked: the @ button is left out. */
  asks?: boolean;
  /** The control's text: the agents asked, as the line names them (with any offline state); absent
   * while the directory cannot say, it names the mentioned agents. */
  recipientContent?: ReactNode;
}) {
  const [editor] = useLexicalComposerContext();
  const [open, setOpen] = useState(false);
  const askedKeys = new Set(asked.map(key));
  // The control's name says what it does and who is asked now; its text is the names alone.
  const pill = asked.length
    ? text.recipientAsks(asked.map((agent) => agent.agentName))
    : text.recipientCommentOnly;
  const options = [
    // The person is not offered; a mention of them already there can still be taken off.
    ...(candidates ?? [])
      .filter((agent) => !agent.person || askedKeys.has(key(agent)))
      .map((agent) => ({
        value: key(agent),
        label: `@${agent.agentName}`,
        // An agent that cannot be asked can still be taken off.
        disabled: agent.online !== 'online' && !askedKeys.has(key(agent)),
        selected: askedKeys.has(key(agent)),
      })),
    ...(creator
      ? [
          {
            value: CREATOR_ROW,
            label: text.recipientCreatorStart(creator.name),
            selected: creator.enabled,
          },
        ]
      : []),
  ];
  const choose = (value: string) => {
    if (disabled) return;
    // The list hands focus back to its trigger; the writer carries on typing.
    queueMicrotask(() => editor.focus());
    if (value === CREATOR_ROW) {
      creator?.toggle();
      return;
    }
    const agent = candidates?.find((candidate) => key(candidate) === value);
    if (!agent) return;
    editor.update(
      () => $toggleMessageMention({ machine: agent.machine, agent: agent.agent }, agent.agentName),
      {
        tag: HISTORY_PUSH_TAG,
        discrete: true,
      },
    );
  };
  const recipients = (
    <Listbox
      label={text.recipientMenu}
      options={options}
      value=""
      multiple
      disabled={disabled || options.length === 0}
      onChange={choose}
      popup={{ width: 280, align: 'start', className: 'recipient-list' }}
      renderOption={(option) => {
        const agent = candidates?.find((candidate) => key(candidate) === option.value);
        return agent ? (
          <span className="recipient-row">
            <span
              className="recipient-dot"
              data-online={agent.online === 'online' || undefined}
              aria-hidden
            />
            <AgentChip name={`@${agent.agentName}`} mark={false} machine={agent.machineName} />
            <span className="recipient-state">
              {agent.online === 'online'
                ? text.messageMentionState.online
                : text.messageMentionState.offline}
            </span>
            {askedKeys.has(key(agent)) && <Check className="recipient-check" aria-hidden />}
          </span>
        ) : (
          <span className="recipient-row recipient-creator" data-on={creator?.enabled || undefined}>
            <span>{option.label}</span>
            {creator?.enabled && <Check className="recipient-check" aria-hidden />}
          </span>
        );
      }}
      inputTrigger={{
        open,
        onOpenChange: setOpen,
        render: (trigger) => (
          <button
            {...trigger}
            ref={trigger.ref as Ref<HTMLButtonElement>}
            role={undefined}
            type="button"
            className="recipient-control"
            data-asking={asked.length > 0 || undefined}
            aria-label={`${text.recipientMenu}: ${pill}`}
            disabled={disabled || options.length === 0}
            onClick={(event) => {
              if (event.isTrusted) setOpen(!open);
            }}
          >
            <span>
              {recipientContent ??
                (asked.length
                  ? asked.map((agent) => agent.agentName).join(', ')
                  : text.recipientCommentOnly)}
            </span>
            <ChevronDown aria-hidden />
          </button>
        ),
      }}
    />
  );
  return (
    <div className="message-toolbar">
      {recipientSlot && createPortal(recipients, recipientSlot)}
      <div className="message-toolbar-tools">
        {attach}
        {asks && (
          <BrowserIconAction
            type="button"
            variant="text"
            label={text.messageMention}
            icon={<AtSign />}
            disabled={disabled}
            onActivate={(event) => {
              if (!event.isTrusted) return;
              editor.update($insertMentionTrigger, { tag: HISTORY_PUSH_TAG, discrete: true });
              editor.focus();
            }}
          />
        )}
      </div>
      <div className="message-toolbar-end">{send}</div>
    </div>
  );
}
