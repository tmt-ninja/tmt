import { useId, useState } from 'react';
import { AtSign, Image, Paperclip } from 'lucide-react';
import { BrowserChatBubble, BrowserChatComposer, BrowserChatTyping } from '../src/chat/index.js';
import { BrowserChip } from '../src/chips.js';
import { emptyRichInputValue, RichInput, type RichInputValue } from '../src/rich-input/index.js';
import { Button } from '../src/ui/index.js';
import type { ComponentDoc } from './catalog.js';

const recipient = 'tmt-gui-lead';
const draft = `Please use the new outline marks @${recipient}.`;
const mentionStart = draft.indexOf('@');

function ChatExample({ mode }: { mode: 'conversation' | 'typing' | 'filled' }) {
  const outline = useId();
  const reply = useId();
  const [value, setValue] = useState<RichInputValue>(
    mode === 'filled'
      ? {
          value: draft,
          chips: [
            {
              kind: 'mention',
              text: `@${recipient}`,
              range: {
                start: mentionStart,
                end: mentionStart + recipient.length + 1,
              },
            },
          ],
        }
      : emptyRichInputValue,
  );
  const [attached, setAttached] = useState(mode === 'filled');
  const [messages, setMessages] = useState<string[]>([]);
  const [reset, setReset] = useState(0);
  const canSend = !!value.value.trim() || attached;
  const send = (current: RichInputValue) => {
    if (!current.value.trim() && !attached) return;
    setMessages((previous) => [...previous, current.value.trim() || 'outline.png']);
    setValue(emptyRichInputValue);
    setAttached(false);
    setReset((previous) => previous + 1);
  };
  return (
    <section className="docs-chat-example" aria-label="Chat example">
      <div className="docs-chat-example-transcript">
        <BrowserChatBubble side="own" ownLabel="You" time="15:29" dateTime="15:29">
          <p id={outline}>
            {mode === 'typing' ? (
              'Keep the outline markers as short lines.'
            ) : (
              <>
                Keep the <a href={`#${reply}`}>outline markers</a> as short lines.
              </>
            )}
          </p>
        </BrowserChatBubble>
        {mode === 'typing' ? (
          <BrowserChatTyping
            name={recipient}
            activity="Working"
            status="Received. Updating the mockup."
          />
        ) : (
          <BrowserChatBubble
            side="agent"
            name={recipient}
            time="15:30"
            dateTime="15:30"
            references={<a href={`#${outline}`}>↳ Outline</a>}
          >
            <p id={reply}>Updated the outline. The markers now use short, straight lines.</p>
            {mode === 'filled' && (
              <>
                <p>
                  The guide shows how to keep heading markers readable on a narrow viewport. Review
                  the proposed spacing in{' '}
                  <a href="https://example.com/design/colab/outline/heading-markers-and-section-progress">
                    https://example.com/design/colab/outline/heading-markers-and-section-progress
                  </a>
                  .
                </p>
                <pre>
                  <code>
                    {'outlineSpacing({ heading: "compact", preserveSectionProgress: true });'}
                  </code>
                </pre>
              </>
            )}
          </BrowserChatBubble>
        )}
        {messages.map((message, index) => (
          <BrowserChatBubble key={index} side="own" ownLabel="You">
            {message}
          </BrowserChatBubble>
        ))}
      </div>
      <BrowserChatComposer
        label="Chat composer"
        recipientHint={
          <>
            傳給 <strong>{recipient}</strong> · Enter 送出
          </>
        }
        sendLabel="Send message"
        sendDisabled={!canSend}
        onSend={() => send(value)}
        attachments={
          attached && (
            <BrowserChip
              label="outline.png · 38 KB"
              content={
                <>
                  <Image aria-hidden="true" />
                  outline.png · 38 KB
                </>
              }
              removeLabel="Remove outline.png"
              onRemove={() => setAttached(false)}
            />
          )
        }
        tools={
          <>
            <Button
              type="button"
              size="icon-sm"
              variant="ghost"
              aria-label="Attach sample screenshot"
              disabled={attached}
              onClick={() => setAttached(true)}
            >
              <Paperclip aria-hidden="true" />
            </Button>
            <Button
              type="button"
              size="icon-sm"
              variant="ghost"
              aria-label="Insert mention"
              onClick={() => {
                const token = `@${recipient}`;
                const prefix = value.value ? `${value.value} ` : '';
                setValue({
                  value: prefix + token,
                  chips: [
                    ...value.chips,
                    {
                      kind: 'mention',
                      text: token,
                      range: { start: prefix.length, end: prefix.length + token.length },
                    },
                  ],
                });
                setReset((previous) => previous + 1);
              }}
            >
              <AtSign aria-hidden="true" />
            </Button>
          </>
        }
        editor={
          <RichInput
            shape="multi"
            label="Message"
            placeholder="Write a message…"
            value={value}
            onChange={setValue}
            onSubmit={send}
            resetKey={reset}
          />
        }
      />
    </section>
  );
}

export const chatDoc: ComponentDoc = {
  slug: 'chat',
  name: 'Chat',
  description: 'Message bubbles, agent activity, and the composer for a page conversation.',
  preview: () => <ChatExample mode="conversation" />,
  usage:
    "import { BrowserChatBubble, BrowserChatComposer, BrowserChatTyping } from '@tmt/browser-ui/chat';",
  variants: [
    ['Agent is typing', () => <ChatExample mode="typing" />],
    ['Draft with attachment and mention', () => <ChatExample mode="filled" />],
  ],
};
