import { useState } from 'react';
import {
  BrowserDisclosure,
  BrowserList,
  BrowserListRow,
  BrowserSection,
  BrowserTable,
  BrowserVisuallyHidden,
} from '../src/react.js';
import { BrowserTree } from '../src/tree.js';
import { BrowserDocumentTabs, type BrowserDocumentTab } from '../src/document-tabs.js';
import { Pair, Section } from './kit.js';

export function PageSectionsSection() {
  return (
    <Section id="section">
      <Pair title="BrowserSection · label">
        {() => (
          <BrowserSection heading="Needs you" headingLevel="none">
            <BrowserList label="Needs you">
              <BrowserListRow
                title={<a href="#section">Release plan for the remote channel</a>}
                metadata="ux-4 · 2 minutes ago"
                state={<span>◆ needs you</span>}
              />
            </BrowserList>
          </BrowserSection>
        )}
      </Pair>
      <Pair title="BrowserSection · title, divided">
        {() => (
          <>
            <BrowserSection heading="Browser opening" variant="title" headingLevel="none" divided>
              <p>Opens the printed link in this browser.</p>
            </BrowserSection>
            <BrowserSection heading="Paired devices" variant="title" headingLevel="none" divided>
              <p>No other device is paired.</p>
            </BrowserSection>
          </>
        )}
      </Pair>
    </Section>
  );
}

export function TablesSection() {
  return (
    <Section id="table">
      <Pair title="BrowserTable · numeric">
        {() => (
          <BrowserTable
            label="Usage by agent"
            numeric
            columns={['Agent', 'Tokens', 'Share', 'Turns']}
            rows={[
              ['ux-2', '1.2M', '61%', '48'],
              ['ux-4', '760K', '39%', '31'],
            ]}
          />
        )}
      </Pair>
      <Pair title="BrowserTable · text">
        {() => (
          <BrowserTable
            label="Published limits"
            columns={['Limit', 'Published allowance']}
            rows={[
              ['Document reads', '50,000 per day'],
              ['Stored data', '1 GiB'],
            ]}
          />
        )}
      </Pair>
    </Section>
  );
}

export function VisuallyHiddenSection() {
  return (
    <Section id="visually-hidden">
      <Pair title="tmt-ui-visually-hidden">
        {() => (
          <p>
            Saved<BrowserVisuallyHidden> — the draft is stored</BrowserVisuallyHidden>
          </p>
        )}
      </Pair>
    </Section>
  );
}

/** The capsule menu's teams and their agents (#7522), as the design system's tree. */
const TEAM_ROWS = [
  { id: 'core', label: 'tmt-core', depth: 0, count: 1, note: 'Core: discussion and tracking' },
  { id: 'pm', label: 'tmt-core-pm', depth: 1, count: 1 },
  { id: 'pm-1', label: 'pm-1', depth: 2, agent: true, count: 1 },
  { id: 'gui', label: 'tmt-gui', depth: 0, count: 2, note: 'GUI: tracking' },
  { id: 'gui-4', label: 'gui-4', depth: 1, agent: true, count: 1 },
  { id: 'gui-6', label: 'gui-6', depth: 1, agent: true },
  { id: 'gui-agy', label: 'gui-agy', depth: 1, agent: true, count: 1 },
  { id: 'tui', label: 'tmt-tui', depth: 0 },
  { id: 'go', label: 'tmt-go', depth: 0 },
];
/** Nine pages open in one window (#7522 tabs v2): one team page needs the reader. */
const OPEN_TABS: BrowserDocumentTab[] = [
  { id: 'gui', title: 'GUI discussion board', kind: 'team' },
  { id: 'core', title: 'Core: discussion and tracking', kind: 'team', attention: true },
  { id: 'gui-4', title: 'gui-4', kind: 'agent' },
  { id: 'release', title: 'Release plan' },
  { id: 'go', title: 'Go rewrite: progress and decisions', kind: 'team', syncing: true },
  { id: 'blog', title: 'Blog draft: PR bundling and CI' },
  { id: 'tui', title: 'TUI: polish and fixes', kind: 'team' },
  { id: 'mkt', title: 'tmt-mkt tracking', kind: 'team', attention: true },
  { id: 'settings', title: 'Settings notes' },
];
export function DocumentTabsFrame({
  maxWidth = 1030,
  count,
}: {
  maxWidth?: number;
  count?: number;
}) {
  const [tabs, setTabs] = useState(OPEN_TABS.slice(0, count));
  const [current, setCurrent] = useState('gui');
  return (
    <div style={{ maxWidth }}>
      <BrowserDocumentTabs
        tabs={tabs}
        current={current}
        label="Open pages"
        onSelect={setCurrent}
        onClose={(id) => setTabs((all) => all.filter((tab) => tab.id !== id))}
        onCloseOthers={(id) => setTabs((all) => all.filter((tab) => tab.id === id))}
        add={{ label: 'Open a page in a new tab', onAdd() {} }}
      />
    </div>
  );
}
export function DocumentTabsSection() {
  return (
    <Section id="document-tabs">
      <Pair
        stacked
        title="BrowserDocumentTabs"
        note="Tabs that do not fit wait behind +N; the current one stays."
      >
        {() => <DocumentTabsFrame />}
      </Pair>
      <Pair
        stacked
        title="BrowserDocumentTabs, one page"
        note="The only tab has no close button; the + opens another page."
      >
        {() => <DocumentTabsFrame count={1} />}
      </Pair>
      <Pair
        title="BrowserDocumentTabs, phone"
        note="Too narrow for two tabs: one count button and a sheet."
      >
        {() => <DocumentTabsFrame maxWidth={240} />}
      </Pair>
    </Section>
  );
}

export function TreeSection() {
  return (
    <Section id="tree">
      <Pair title="BrowserTree" note="The current row's parents start open; a filter from 8 rows.">
        {() => (
          <BrowserTree
            label="Teams"
            rows={TEAM_ROWS}
            current="gui-4"
            filterFrom={8}
            filterLabel="Filter teams and agents"
          />
        )}
      </Pair>
    </Section>
  );
}

export function DisclosureSection() {
  return (
    <Section id="disclosure">
      <Pair title="BrowserDisclosure">
        {() => (
          <>
            <BrowserDisclosure summary="Details" divided>
              <p>Machine ID: 4f2a-91c0</p>
            </BrowserDisclosure>
            <BrowserDisclosure summary="Details (open)" open>
              <p>Machine ID: 4f2a-91c0</p>
            </BrowserDisclosure>
          </>
        )}
      </Pair>
    </Section>
  );
}
