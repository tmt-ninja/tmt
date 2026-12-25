import { useState } from 'react';
import { createRoot } from 'react-dom/client';
import {
  Block,
  BlockDocument,
  ConnectedWorkBundle,
  ImageBlock,
  MockupBlock,
  PageView,
  PageViewToolbar,
  QuestionBlock,
} from '../src/blocks/index.js';
import '../src/blocks/blocks.css';

/** A private browser harness exercises the real component and records host callbacks. */
export function mountQuestion(kind: 'single' | 'multiple' | 'short' = 'single') {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  const result = document.createElement('output');
  result.dataset.answer = '';
  document.body.append(result);
  createRoot(host).render(
    <QuestionBlock
      kind={kind}
      title="Which screen first?"
      agent="gui-lead"
      choices={['Insert menu', 'Block handle']}
      onSend={(answer) => {
        result.textContent = JSON.stringify(answer);
      }}
    />,
  );
}

export function mountPageView() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  createRoot(host).render(
    <PageView
      title="Spec pages"
      rows={[
        {
          id: 'one',
          name: 'First page',
          title: 'First page',
          projects: ['spec'],
          stage: { id: 'waiting', label: 'Waiting' },
          updated: 'Today',
          author: 'Ben',
          access: 'Team',
        },
        {
          id: 'two',
          name: 'Second page',
          title: 'Second page',
          projects: ['spec'],
          stage: { id: 'active', label: 'Active' },
          updated: 'Yesterday',
          author: 'Night',
          access: 'Team',
        },
      ]}
    />,
  );
}

export function mountImages(layout: 'carousel' | 'grid' | 'single' = 'carousel') {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  const pixel = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==';
  createRoot(host).render(
    <ImageBlock
      layout={layout}
      images={[
        { src: pixel, alt: 'First', caption: 'First image' },
        { src: pixel, alt: 'Second', caption: 'Second image' },
      ]}
    />,
  );
}

/** Two 2400x1500 images, wider and taller than any test window, each with a grid to pan over. */
export function mountWideImages() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  const wide = (fill: string) =>
    `data:image/svg+xml;utf8,${encodeURIComponent(
      `<svg xmlns="http://www.w3.org/2000/svg" width="2400" height="1500"><defs><pattern id="g" width="100" height="100" patternUnits="userSpaceOnUse"><path d="M100 0H0V100" fill="none" stroke="#888" stroke-width="2"/></pattern></defs><rect width="2400" height="1500" fill="${fill}"/><rect width="2400" height="1500" fill="url(#g)"/></svg>`,
    )}`;
  createRoot(host).render(
    <ImageBlock
      layout="carousel"
      images={[
        { src: wide('#f4efe6'), alt: 'Wide one', caption: 'Wide first' },
        { src: wide('#e6eef4'), alt: 'Wide two', caption: 'Wide second' },
      ]}
    />,
  );
}

export function mountMockup() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  host.style.width = '300px';
  createRoot(host).render(
    <MockupBlock system="tmt-gui" version="0.1.0" size={390}>
      <button type="button">Inside stage</button>
    </MockupBlock>,
  );
}
/** What an Auto stage's root may be (#7244): a 200px card, a `width: 100%` root, and flex and grid
 * roots whose children have no width of their own; `tall` is a 1440 screen's worth of content. */
const framedContents = {
  card: (
    <div
      data-probe=""
      style={{ boxSizing: 'border-box', width: 200, height: 80, border: '1px solid' }}
    >
      A 200px card
    </div>
  ),
  full: (
    <div data-probe="" style={{ width: '100%', height: 80 }}>
      A full-width root
    </div>
  ),
  flex: (
    <div data-probe="" style={{ display: 'flex', gap: 8 }}>
      <div style={{ flex: 1, height: 40, background: 'currentColor' }} />
      <div style={{ flex: 1, height: 40, background: 'currentColor' }} />
    </div>
  ),
  grid: (
    <div data-probe="" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
      <div style={{ height: 40, background: 'currentColor' }} />
      <div style={{ height: 40, background: 'currentColor' }} />
    </div>
  ),
  wide: <div data-probe="" style={{ width: 700, height: 80, background: 'currentColor' }} />,
  // An open dialog in the stage, bounded by the stage as a scoped design-system dialog is: it adds
  // nothing to the content's height.
  dialog: (
    <>
      <p style={{ margin: 0 }}>Behind the dialog.</p>
      <div
        role="dialog"
        aria-label="Probe dialog"
        data-probe=""
        style={{
          position: 'fixed',
          inset: 0,
          width: 200,
          height: 'fit-content',
          maxHeight: 'calc(100cqh - 32px)',
          margin: 'auto',
          overflow: 'auto',
        }}
      >
        <div style={{ height: 300 }}>Dialog body</div>
      </div>
    </>
  ),
  // A sized design-system stage: a size container, whose content's width a measure cannot see.
  scoped: (
    <div data-probe="" data-tmt-ds-scope="" style={{ height: 80, display: 'flex', gap: 28 }}>
      <div data-part="240" style={{ width: 240, background: 'currentColor' }} />
      <div data-part="432" style={{ width: 432, background: 'currentColor' }} />
    </div>
  ),
  tall: (
    <div data-probe="" style={{ height: 900, background: 'var(--tmt-ui-surface-sheet)' }}>
      <button type="button">Inside stage</button>
    </div>
  ),
};
/** A mockup between two paragraphs whose text column is `column` wide (#7244), opening at `size`
 * and `theme`, drawing one of `framedContents`. */
export function mountFramedMockup({
  column = 720,
  size,
  theme,
  content = 'card',
  screens,
}: {
  column?: number;
  size?: 'auto' | number;
  theme?: 'light' | 'dark' | 'both';
  content?: keyof typeof framedContents;
  /** That many screens of the content, one at a time. */
  screens?: number;
}) {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  // The document's gutter sits left of the text column.
  host.style.width = `${column + 56}px`;
  createRoot(host).render(
    <BlockDocument>
      <Block kind="text" label="Text block">
        <p>Before the mockup.</p>
      </Block>
      <Block kind="mockup" label="Mockup block">
        <MockupBlock
          system="tmt-gui"
          version="0.1.0"
          size={size}
          theme={theme}
          screens={
            screens
              ? Array.from({ length: screens }, (_, n) => ({ label: `Screen ${n + 1}` }))
              : undefined
          }
        >
          {framedContents[content]}
        </MockupBlock>
      </Block>
      <Block kind="text" label="Text block">
        <p>After the mockup.</p>
      </Block>
    </BlockDocument>,
  );
}
export function mountScopedImages() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  const pixel = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==';
  createRoot(host).render(
    <>
      <button
        type="button"
        onClick={(event) => {
          event.currentTarget.textContent = 'Outside clicked';
        }}
      >
        Outside
      </button>
      {/* A 390 by 360 phone stage: the stage takes its content's height (#7244). */}
      <MockupBlock size={390}>
        <div style={{ height: 360 }}>
          <ImageBlock images={[{ src: pixel, alt: 'First', caption: 'First image' }]} />
        </div>
      </MockupBlock>
    </>,
  );
}

export function mountWorkBundle() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  let title = 'Initial page';
  let available = true;
  let changed = () => {};
  const source = {
    subscribe(
      _page: string,
      _signal: AbortSignal,
      publish: (
        data: { title: string; href: string; summary: string; needsYou: boolean } | undefined,
      ) => void,
    ) {
      changed = () =>
        publish(
          available
            ? { title, href: '/pages/page-1', summary: 'Page summary', needsYou: true }
            : undefined,
        );
      changed();
      return () => {
        changed = () => {};
      };
    },
  };
  createRoot(host).render(
    <>
      <button
        type="button"
        onClick={() => {
          title = 'Updated page';
          changed();
        }}
      >
        Change source
      </button>
      <button
        type="button"
        onClick={() => {
          available = false;
          changed();
        }}
      >
        Remove access
      </button>
      <ConnectedWorkBundle
        page="page-1"
        number={3}
        source={source}
        work="Keep this work"
        tickets={[{ label: '#12', href: 'https://github.com/tmt-ninja/tmt/issues/12' }]}
        onOpenTicket={() => {}}
      />
    </>,
  );
}
export function mountRacingWorkBundle() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  const pending = new Map<string, (value: { title: string; href: string }) => void>();
  const source = {
    subscribe(
      page: string,
      _signal: AbortSignal,
      publish: (value: { title: string; href: string }) => void,
    ) {
      pending.set(page, publish);
      return () => {};
    },
  };
  function Fixture() {
    const [page, setPage] = useState('first');
    return (
      <>
        <button type="button" onClick={() => setPage('second')}>
          Change page
        </button>
        <button
          type="button"
          onClick={() => pending.get('first')?.({ title: 'Stale first', href: '/first' })}
        >
          Resolve first
        </button>
        <button
          type="button"
          onClick={() => pending.get('second')?.({ title: 'Current second', href: '/second' })}
        >
          Resolve second
        </button>
        <ConnectedWorkBundle page={page} source={source} />
      </>
    );
  }
  createRoot(host).render(<Fixture />);
}

export function mountAnsweredQuestion() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  createRoot(host).render(
    <QuestionBlock
      title="Which screen first?"
      agent="gui-lead"
      state="answered"
      answer="Insert menu"
      saved={{ choices: ['Insert menu'] }}
      choices={['Insert menu', 'Block handle']}
      onSend={() => {}}
      onFollowUp={() => {}}
    />,
  );
}

export function mountPageViewToolbar() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  function Fixture() {
    const [filters, setFilters] = useState([{ id: 'project', label: 'Project: gui' }]);
    const [groupBy, setGroupBy] = useState<'state' | 'project' | 'owner' | 'none'>('state');
    const [visible, setVisible] = useState<readonly string[]>(['title', 'state', 'updated']);
    const columns = [
      { id: 'title', label: 'Title', required: true },
      { id: 'state', label: 'State' },
      { id: 'updated', label: 'Updated' },
    ].map((column) => ({ ...column, visible: visible.includes(column.id) }));
    return (
      <>
        <PageViewToolbar
          title="Spec pages"
          filters={filters}
          groupBy={groupBy}
          columns={columns}
          onRemoveFilter={(id) => setFilters((old) => old.filter((item) => item.id !== id))}
          onGroupChange={setGroupBy}
          onColumnsChange={setVisible}
        />
        <output data-columns="">{visible.join(',')}</output>
      </>
    );
  }
  createRoot(host).render(<Fixture />);
}
export function mountConfigurableMockup() {
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  function Fixture() {
    const [system, setSystem] = useState('tmt-gui');
    const [version, setVersion] = useState('follow');
    const [setting, setSetting] = useState('auto:viewer');
    return (
      <>
        <MockupBlock
          system={system}
          version={version}
          systems={[
            { id: 'tmt-gui', name: 'tmt GUI', versions: ['0.1.0'] },
            { id: 'brio', name: 'Brio', versions: ['2.0.0'] },
          ]}
          onSystemChange={(next) => {
            setSystem(next);
            setVersion('follow');
          }}
          onVersionChange={setVersion}
          onSettingsChange={(next) => setSetting(`${next.size}:${next.theme ?? 'viewer'}`)}
        >
          <button>Stage part</button>
        </MockupBlock>
        <output data-setting="">{`${system}@${version}:${setting}`}</output>
      </>
    );
  }
  createRoot(host).render(<Fixture />);
}
