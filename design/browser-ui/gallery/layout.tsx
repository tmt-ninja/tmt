import {
  BrowserDisclosure,
  BrowserList,
  BrowserListRow,
  BrowserSection,
  BrowserTable,
  BrowserVisuallyHidden,
} from '../src/react.js';
import { BrowserTree } from '../src/tree.js';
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
