import { BrowserSidePanel } from '@tmt/browser-ui/side-rail';
import { pageTodoGroups } from '../src/section-view.js';
import type { BlockRecord } from '../src/block-model.js';
import { PageAgentSend, TidyTodos } from '../src/tidy-panel.js';

/** The page's side panel with To-dos selected, drawn as the router draws it. */
export function TidyTab({ blocks }: { blocks: readonly BlockRecord[] }) {
  return (
    <BrowserSidePanel
      id="side"
      open
      label="Page panel"
      closeLabel="Close"
      onDismiss={() => {}}
      tabs={[
        { id: 'chat', label: 'Chat', tabId: 'side-chat', panelId: 'side-chat-panel' },
        { id: 'tidy', label: 'To-dos', tabId: 'side-tidy', panelId: 'side-tidy-panel' },
      ]}
      current="tidy"
      onTab={() => {}}
    >
      {(tab) =>
        tab.id === 'tidy'
          ? {
              body: <TidyTodos groups={pageTodoGroups(blocks)} counts={new Map()} />,
              footer: <PageAgentSend label="Send" disabled={false} send={() => {}} />,
            }
          : { body: null }
      }
    </BrowserSidePanel>
  );
}
