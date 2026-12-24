import { useId, useState } from 'react';
import { Ellipsis, ListChecks, MessageCircle, MessagesSquare, MousePointer2 } from 'lucide-react';
import '../src/blocks/blocks.css';
import { TextBlock } from '../src/blocks/index.js';
import { BrowserChatBubble } from '../src/chat/index.js';
import { BrowserMenu } from '../src/menu.js';
import { BrowserSidePanel, BrowserSideRail } from '../src/side-rail/index.js';
import { DsScope } from '../src/ui/index.js';
import type { ComponentDoc } from './catalog.js';

type Tab = 'chat' | 'comments';

/** A page with the rail at its end, in a stage of the given width: the stage is the window the rail
 * and panel answer to, as a Colab page's window is. */
function SideRailExample({
  width,
  height = 520,
  open,
  selecting = false,
}: {
  width: number;
  height?: number;
  open?: Tab;
  selecting?: boolean;
}) {
  const panel = useId();
  const tabIds = useId();
  const [tab, setTab] = useState<Tab>(open ?? 'chat');
  const [shown, setShown] = useState(open !== undefined);
  const [selection, setSelection] = useState(selecting);
  const toggle = (next: Tab) => {
    if (shown && tab === next) setShown(false);
    else {
      setTab(next);
      setShown(true);
    }
  };
  return (
    <div className="docs-side-rail-frame">
      <DsScope style={{ width, height }}>
        <div className="tmt-ui-shell docs-side-rail-shell">
          <div className="tmt-ui-shell-content">
            <div className="tmt-ui-shell-main">
              <div className="tmt-ui-page">
                <h1 className="tmt-ui-page-title">Colab header and navigation</h1>
                <p>
                  Header D3 with the page icon; progress counts only the checklist; the side menu
                  stays collapsed.
                </p>
              </div>
            </div>
          </div>
          <BrowserSideRail
            label="Page tools"
            end={
              <BrowserMenu
                label="More"
                icon={
                  <>
                    <Ellipsis aria-hidden="true" />
                    <span className="tmt-side-rail-label" aria-hidden="true">
                      More
                    </span>
                  </>
                }
                items={[
                  { key: 'share', label: 'Share…' },
                  { key: 'source', label: 'Source' },
                  { key: 'export', label: 'Export page' },
                ]}
                onSelect={() => {}}
              />
            }
            callout={
              selection
                ? { item: 'select', content: 'Click an element or select text to comment' }
                : undefined
            }
            items={[
              {
                id: 'chat',
                label: 'Chat',
                icon: <MessageCircle />,
                attention: !shown,
                controls: panel,
                expanded: shown && tab === 'chat',
                onActivate: () => toggle('chat'),
              },
              {
                id: 'comments',
                label: 'Comments (3)',
                shortLabel: 'Comments',
                icon: <MessagesSquare />,
                count: 3,
                controls: panel,
                expanded: shown && tab === 'comments',
                onActivate: () => toggle('comments'),
              },
              {
                id: 'select',
                label: 'Select',
                icon: <MousePointer2 />,
                pressed: selection,
                ariaKeyShortcuts: 'c',
                onActivate: () => setSelection((on) => !on),
              },
              {
                id: 'tidy',
                label: 'Tidy to-dos',
                help: 'Ask the owner to tidy each section’s to-dos',
                icon: <ListChecks />,
                onActivate: () => {
                  setTab('chat');
                  setShown(true);
                },
              },
            ]}
          />
          <BrowserSidePanel
            id={panel}
            open={shown}
            label="Discussion"
            tabs={[
              {
                id: 'chat',
                label: 'Chat',
                tabId: `${tabIds}-chat`,
                panelId: `${tabIds}-chat-panel`,
              },
              {
                id: 'comments',
                label: 'Comments',
                count: 3,
                tabId: `${tabIds}-comments`,
                panelId: `${tabIds}-comments-panel`,
              },
            ]}
            current={tab}
            onTab={(next) => setTab(next as Tab)}
            closeLabel="Close discussion"
            onDismiss={() => setShown(false)}
          >
            {(current) =>
              current.id === 'chat'
                ? {
                    caption: 'With tmt-gui-lead · everyone with access to this page can read it',
                    body: (
                      <>
                        <BrowserChatBubble side="own" ownLabel="You" time="2 min ago">
                          <TextBlock>
                            How does the outline strip show while the menu is closed?
                          </TextBlock>
                        </BrowserChatBubble>
                        <BrowserChatBubble side="agent" name="tmt-gui-lead" time="2 min ago">
                          <TextBlock>
                            It stays at the page’s right edge and opens on hover.
                          </TextBlock>
                        </BrowserChatBubble>
                      </>
                    ),
                  }
                : { body: <p>Three open threads.</p> }
            }
          </BrowserSidePanel>
        </div>
      </DsScope>
    </div>
  );
}

export const sideRailDoc: ComponentDoc = {
  slug: 'side-rail',
  name: 'Side rail and panel',
  description:
    'A page’s own tools along the window’s end, and the Chat and Comments panel they open: it pushes the page from 1280px, lies over it narrower, and is a sheet above a bottom bar on a phone.',
  preview: () => <SideRailExample width={1280} open="chat" />,
  usage:
    "import { BrowserSidePanel, BrowserSideRail } from '@tmt/browser-ui/side-rail';\n// A frame shown while a page loads draws both again, inert, so nothing around the page moves.",
  variants: [
    ['At rest, 1280px', () => <SideRailExample width={1280} />],
    ['Comments over the page, 1024px', () => <SideRailExample width={1024} open="comments" />],
    ['Selecting, with its hint', () => <SideRailExample width={1024} selecting />],
    ['Phone bar, 390px', () => <SideRailExample width={390} height={720} />],
    ['Phone sheet, 390px', () => <SideRailExample width={390} height={720} open="chat" />],
  ],
  dos: [
    ['do', 'Keep the rail’s order: Chat, Comments, Select, Tidy to-dos.'],
    [
      'do',
      'Put the page’s More menu in `end`: after the separator on a wide window, the phone bar’s last item.',
    ],
    ['do', 'Let the panel push the page from 1280px, so nothing on the page is covered.'],
    ['dont', 'Put the outline in the panel: the outline strip stays its own control.'],
  ],
};
