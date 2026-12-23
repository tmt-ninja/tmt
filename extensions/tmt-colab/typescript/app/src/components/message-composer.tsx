import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { useLexicalComposerContext } from '@lexical/react/LexicalComposerContext';
import {
  $createTextNode,
  TextNode,
  $getSelection,
  $isRangeSelection,
  HISTORY_PUSH_TAG,
  KEY_DOWN_COMMAND,
  PASTE_COMMAND,
  COMMAND_PRIORITY_HIGH,
  SKIP_DOM_SELECTION_TAG,
} from 'lexical';
import { offeredAgents } from '../agent-directory.js';
import { resolveMessageMentions } from '../message-recipient.js';
import { Listbox } from './listbox.js';
import { sameComposerContent, type MessageComposerProps } from './message-composer-edit.js';
import { MessageMentionContext, MessageMentionView } from './message-mention-chip.js';
import { AgentChip } from './agent-chip.js';
import {
  $bindMessageMentions,
  $createMention,
  $createBlockCitation,
  $resolvePendingMessageMentions,
  $insertMentionTrigger,
  $messageCaret,
  $messageMentions,
  $messageText,
  $replaceMessage,
  $setDefaultCreator,
  $selectMessageRange,
  fuzzyMessageCandidates,
  mentionQuery,
} from './message-composer-document.js';
import { RichInputChipView, RichInputCore, RICH_INPUT_RESET_TAG } from '@tmt/browser-ui/rich-input';
import { RichInputControl } from '@tmt/browser-ui/rich-input-control';
import type { ComposerEdit } from './message-composer-edit.js';
import {
  blockReference,
  crossTopicPage,
  ReplyBlockReferenceContext,
} from '../reply-block-references.js';
import { BlockTree } from '../block-tree.js';
import { topicMentionEntries } from '../block-mention.js';
import { topicQuery } from '../topics.js';
import { useCitedTopicPages } from './reply-text.js';
import './message-composer.css';

/** One plaintext editing boundary; the parent owns draft, recipients, admission and effects. */
export function MessageComposer(props: MessageComposerProps) {
  const scope = useContext(ReplyBlockReferenceContext);
  const document = useMemo(
    () => ({
      ...messageDocument,
      replace(edit: ComposerEdit) {
        $replaceMessage(edit.value, edit.mentions, scope);
      },
    }),
    [scope],
  );
  return (
    <MessageMentionContext value={{ candidates: props.candidates, disabled: props.disabled }}>
      <RichInputChipView value={MessageMentionView}>
        <RichInputCore {...props} document={document}>
          {props.frame ? props.frame(<MessageField {...props} />) : <MessageField {...props} />}
        </RichInputCore>
      </RichInputChipView>
    </MessageMentionContext>
  );
}

const messageDocument = {
  read(previous: ComposerEdit): ComposerEdit {
    return { value: $messageText(), mentions: $messageMentions(), edited: previous.edited };
  },
  equal: sameComposerContent,
};

type ComposerQuery = NonNullable<ReturnType<typeof mentionQuery>> & { topic?: true };

function MessageField(props: MessageComposerProps) {
  const [editor] = useLexicalComposerContext();
  const blockScope = useContext(ReplyBlockReferenceContext);
  useCitedTopicPages(props.edit.value, blockScope);
  const latestBlockScope = useRef(blockScope);
  latestBlockScope.current = blockScope;
  const current = useRef(props);
  current.current = props;
  const [{ query, open }, setSuggestions] = useState<{
    query?: ComposerQuery;
    open: boolean;
  }>({ open: false });
  const setOpen = useCallback((open: boolean) => {
    setSuggestions((previous) => (previous.open === open ? previous : { ...previous, open }));
  }, []);
  const activated = useRef<string | undefined>(undefined);
  const activationId = props.activation?.id;
  useEffect(() => {
    if (!activationId || activated.current === activationId) return;
    let frame: number | undefined;
    let cancelled = false;
    const dispose = editor.registerRootListener((root) => {
      if (!root) return;
      if (frame !== undefined) cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        // Wait until the containing drawer or side panel tab is open and ready for focus.
        const admitted = () =>
          !cancelled &&
          root.isConnected &&
          !!root.closest(
            'dialog[open], .tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden])',
          ) &&
          !current.current.disabled &&
          current.current.activation?.id === activationId;
        if (!admitted()) return;
        editor.focus(() => {
          if (!admitted() || activated.current === activationId) return;
          const request = current.current.activation!;
          activated.current = activationId;
          if (request.insertMention)
            editor.update($insertMentionTrigger, { tag: HISTORY_PUSH_TAG, discrete: true });
          root.focus({ preventScroll: true });
          request.consumed();
        });
      });
    });
    return () => {
      cancelled = true;
      dispose();
      if (frame !== undefined) cancelAnimationFrame(frame);
    };
  }, [editor, activationId]);
  const preferenceRevision = useRef(props.creatorDefault?.revision ?? 0);
  useEffect(() => {
    const preference = props.creatorDefault;
    if (!preference || props.disabled || preferenceRevision.current === preference.revision) return;
    preferenceRevision.current = preference.revision;
    editor.update(() => $setDefaultCreator(preference.key, preference.label, preference.enabled), {
      tag: HISTORY_PUSH_TAG,
      discrete: true,
    });
  }, [editor, props.creatorDefault, props.disabled]);
  useEffect(() => {
    const candidates = props.candidates;
    if (candidates)
      editor.update(
        () => {
          $resolvePendingMessageMentions(candidates);
        },
        { discrete: true, tag: SKIP_DOM_SELECTION_TAG },
      );
  }, [editor, props.candidates]);
  // Offered rows only: typed and kept mentions bind against every candidate.
  const candidates = fuzzyMessageCandidates(
    offeredAgents(props.candidates ?? []),
    query?.query ?? '',
  );
  const topics =
    query?.topic && blockScope
      ? topicMentionEntries(new BlockTree(blockScope.blocks.values()), query.query)
      : [];
  const options = query?.topic
    ? topics.map((topic) => ({ value: topic.value, label: topic.label }))
    : candidates.map((agent) => ({
        value: `${agent.machine}:${agent.agent}`,
        label: `@${agent.agentName} · ${agent.machineName}${agent.presence === 'offline' ? ' · offline' : ''}`,
        disabled: agent.online !== 'online',
      }));
  useEffect(() => {
    const chipKeys = editor.registerCommand(
      KEY_DOWN_COMMAND,
      (event) =>
        event.target instanceof HTMLElement && !!event.target.closest("[data-variant='chip']"),
      COMMAND_PRIORITY_HIGH,
    );
    const paste = editor.registerCommand(
      PASTE_COMMAND,
      (event) => {
        const scope = latestBlockScope.current;
        if (!scope || current.current.disabled || !(event instanceof ClipboardEvent)) return false;
        if (event.clipboardData?.files.length) return false;
        const value = event.clipboardData?.getData('text/plain').trim();
        const selection = $getSelection();
        if (!value || !$isRangeSelection(selection)) return false;
        if (
          !blockReference(value, scope) &&
          !(scope.readOtherTopics && crossTopicPage(value, scope.pageId))
        )
          return false;
        event.preventDefault();
        selection.insertNodes([$createBlockCitation(value)]);
        return true;
      },
      COMMAND_PRIORITY_HIGH,
    );
    const bind = editor.registerNodeTransform(TextNode, () => {
      if (!editor.isComposing() && current.current.candidates)
        $bindMessageMentions(current.current.candidates);
    });
    const listener = editor.registerUpdateListener(
      ({ editorState, tags, dirtyElements, dirtyLeaves }) => {
        editorState.read(() => {
          const value = $messageText();
          const caret = $messageCaret();
          const mentions = $messageMentions();
          const ambiguous = resolveMessageMentions({ value, mentions }, current.current.candidates)
            .ambiguousTokens[0];
          const topic =
            caret === undefined || !latestBlockScope.current ? null : topicQuery(value, caret);
          const nextQuery: ComposerQuery | undefined = topic
            ? { ...topic, topic: true as const }
            : ((caret === undefined ? undefined : mentionQuery(value, caret)) ??
              (ambiguous ? { ...ambiguous.range, query: ambiguous.name } : undefined));
          const previous = current.current.edit;
          // Selection/normalization updates are not parent draft edits.
          const changed =
            !tags.has(RICH_INPUT_RESET_TAG) &&
            !!(dirtyElements.size || dirtyLeaves.size) &&
            !messageDocument.equal({ value, mentions }, previous);
          // The IME owns its transient selection; keep the open list's query/highlight until commit.
          if (editor.isComposing()) return;
          setSuggestions((previous) => {
            const queryChanged =
              nextQuery?.topic !== previous.query?.topic ||
              nextQuery?.start !== previous.query?.start ||
              nextQuery?.end !== previous.query?.end ||
              nextQuery?.query !== previous.query?.query;
            // DOM input can commit text before its caret. A newly admitted query opens
            // once selection arrives; Escape stays closed while that query is unchanged.
            const open = tags.has(RICH_INPUT_RESET_TAG)
              ? false
              : queryChanged || changed
                ? nextQuery !== undefined
                : previous.open;
            return queryChanged || open !== previous.open ? { query: nextQuery, open } : previous;
          });
        });
      },
    );
    return () => {
      chipKeys();
      paste();
      bind();
      listener();
    };
  }, [editor]);
  function choose(key: string) {
    if (!query || props.disabled) return;
    if (query.topic) {
      const topic = topics.find((item) => item.value === key);
      if (!topic || !blockScope) return;
      const value = `colab://block/${blockScope.pageId}/${topic.value}`;
      editor.update(
        () => {
          const selection = $selectMessageRange(query.start, query.end);
          selection.insertNodes([$createBlockCitation(value), $createTextNode(' ')]);
        },
        { tag: HISTORY_PUSH_TAG, discrete: true },
      );
      setOpen(false);
      return;
    }
    const agent = candidates.find((candidate) => `${candidate.machine}:${candidate.agent}` === key);
    if (!agent) return;
    const chosen = { machine: agent.machine, agent: agent.agent };

    editor.update(
      () => {
        const selection = $selectMessageRange(query.start, query.end);
        const token = `@${agent.agentName}`;
        const mention = $createMention(token, chosen);
        selection.insertNodes([mention, $createTextNode(' ')]);
        const active = $getSelection();
        if ($isRangeSelection(active)) active.format = 0;
      },
      { tag: HISTORY_PUSH_TAG, discrete: true },
    );
    setOpen(false);
  }
  return (
    <>
      <Listbox
        label={props.label}
        options={options}
        renderOption={(option) => {
          const agent = candidates.find(
            (candidate) => `${candidate.machine}:${candidate.agent}` === option.value,
          );
          return agent ? (
            <>
              <AgentChip
                name={`@${agent.agentName}`}
                machine={`${agent.machineName}${agent.presence === 'offline' ? ' · offline' : ''}`}
              />
            </>
          ) : (
            option.label
          );
        }}
        value=""
        disabled={props.disabled}
        onChange={choose}
        inputTrigger={{
          open: open && options.length > 0 && !props.disabled,
          onOpenChange: setOpen,
          render: (trigger) => (
            <RichInputControl
              {...props}
              className="message-composer-field"
              trigger={trigger}
              onKeyDownCapture={(event) => {
                const native = event.nativeEvent;
                // Chip actions keep their native keyboard activation; Enter here must not Send.
                if ((event.target as HTMLElement).closest('.agent-chip')) {
                  return;
                }
                if (trigger['aria-expanded'] === true) {
                  trigger.onKeyDown?.(event);
                  if (event.defaultPrevented) return;
                }
                if (event.key === 'Enter' && !event.shiftKey) {
                  let next = props.edit;
                  editor.update(
                    () => {
                      next = {
                        ...$bindMessageMentions(props.candidates ?? [], true),
                        edited: props.edit.edited,
                      };
                    },
                    { discrete: true },
                  );
                  const resolution = resolveMessageMentions(next, props.candidates);
                  if (resolution.ambiguous.length) {
                    const ambiguous = resolution.ambiguousTokens[0];
                    setSuggestions({
                      open: true,
                      query: { ...ambiguous.range, query: ambiguous.name },
                    });
                    event.preventDefault();
                    event.stopPropagation();
                    return;
                  }
                  if (props.onSubmit) {
                    event.preventDefault();
                    event.stopPropagation();
                    setOpen(false);
                    props.onSubmit(native, next);
                    return;
                  }
                }
                if (event.key === 'Escape' && props.onCancel) {
                  event.preventDefault();
                  event.stopPropagation();
                  props.onCancel(native);
                }
              }}
            />
          ),
        }}
      />
    </>
  );
}

export type {
  ComposerActivation,
  ComposerEdit,
  MessageComposerProps,
  RecipientKey,
} from './message-composer-edit.js';
