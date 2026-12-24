import { PageFactsProvider } from './page-facts.js';
import './ticket-drawer.css';
import { BrowserDrawer, BrowserIconAction } from '@tmt/browser-ui/react';
import { ExternalLink } from 'lucide-react';
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react';
import { BlockTree } from './block-tree.js';
import { blockRecords } from './block-projection.js';
import { usePageLinks } from './page-link-bar.js';
import type { PageRouting } from './page-routing.js';
import { verifiedQuestionStates } from './question-registry.js';
import { liveSections } from './section-view.js';
import { topicCodes } from './topics.js';
import { useBlockSources, useMockupMount } from './use-page-renderer.js';
import type { DesignSystemSource } from './design-system.js';
import { mountRenderer } from './renderer.js';
import type { PageSnapshot, PageTransport, PageView } from './transport.js';
import { ticketPageByPrefix, type TicketTarget } from './use-ticket-links.js';

const StructuredPage = lazy(() =>
  import('./structured-page.js').then(({ StructuredPage }) => ({ default: StructuredPage })),
);

type TargetPage = PageSnapshot &
  Pick<PageView, 'ownerOnlyContent' | 'ownerOnlyWorkBundle' | 'workFacts'>;
interface PreviewContext {
  transport: PageTransport;
  routing: PageRouting;
  base(): string;
  space?: string;
  designSystem?: DesignSystemSource;
}

export function TicketDrawer({
  space,
  routing,
  base,
  target,
  transport,
  current,
  designSystem,
  onDismiss,
  focusFallback,
}: PreviewContext & {
  target: TicketTarget;
  current: TargetPage;
  onDismiss(): void;
  focusFallback(): HTMLElement | null;
}) {
  const [loaded, setLoaded] = useState<TargetPage | 'unavailable'>();
  const page = target.kind === 'colab' ? target.page : undefined;
  const prefix = target.kind === 'colab' ? target.prefix : undefined;
  const [matched, setMatched] = useState<string>();
  const self = (page ?? matched) === current.id;
  const currentId = current.id;
  useEffect(() => {
    if ((!page && !prefix) || page === currentId) return;
    const controller = new AbortController();
    let held: PageSnapshot | undefined;
    let unsubscribe: (() => void) | undefined;
    const read = async () => {
      const id = page ?? ticketPageByPrefix(await transport.spaceHome(controller.signal), prefix!);
      controller.signal.throwIfAborted();
      if (!id) throw new Error('Page unavailable');
      setMatched(id);
      return id === currentId ? undefined : transport.page(id, controller.signal);
    };
    void read().then(
      (snapshot) => {
        if (!snapshot) return;
        if (controller.signal.aborted) {
          snapshot.binding?.close();
          return;
        }
        held = snapshot;
        setLoaded(snapshot);
        unsubscribe = snapshot.binding?.subscribe(
          (view) => {
            if (!controller.signal.aborted) setLoaded({ ...snapshot, ...view });
          },
          () => {
            if (!controller.signal.aborted) setLoaded('unavailable');
          },
        );
      },
      () => {
        if (!controller.signal.aborted) setLoaded('unavailable');
      },
    );
    return () => {
      controller.abort();
      unsubscribe?.();
      held?.binding?.close();
    };
  }, [page, prefix, currentId, transport]);

  const view = self ? current : loaded;
  let title = 'Colab page';
  if (target.kind === 'github') title = '#' + target.number;
  else if (view && view !== 'unavailable')
    title = target.workNumber ? target.workNumber + ' · ' + view.title : view.title;
  else if (target.workNumber) title = target.workNumber;
  const newTab = target.kind === 'github' ? 'Open on GitHub' : 'Open in new tab';
  return (
    <BrowserDrawer
      open
      title={title}
      panel="ticket-reference"
      focusFallback={focusFallback}
      onDismiss={onDismiss}
      headerActions={
        <BrowserIconAction
          type="button"
          label={newTab}
          variant="text"
          icon={<ExternalLink aria-hidden="true" />}
          onActivate={() => window.open(target.href, '_blank', 'noopener,noreferrer')}
        />
      }
    >
      {target.kind === 'github' ? (
        <p>{target.repository}</p>
      ) : (!page && !prefix) || view === 'unavailable' ? (
        <p role="status">This page could not be opened.</p>
      ) : !view ? (
        <p role="status">Loading page…</p>
      ) : view.pageType === 'blocks' ? (
        <Suspense fallback={<p role="status">Loading page…</p>}>
          <TicketBlocks
            snapshot={view}
            transport={transport}
            routing={routing}
            space={space}
            base={base}
            designSystem={designSystem}
          />
        </Suspense>
      ) : (
        <TicketPageContent snapshot={view} designSystem={designSystem} />
      )}
    </BrowserDrawer>
  );
}

function TicketBlocks({
  snapshot,
  transport,
  routing,
  space,
  base,
  designSystem,
}: PreviewContext & { snapshot: TargetPage }) {
  const host = useRef<HTMLDivElement>(null);
  const binding = useRef(snapshot.binding);
  binding.current = snapshot.binding;
  const sources = useBlockSources(transport, space, routing, binding, snapshot);
  const links = usePageLinks({
    base,
    space,
    navigate: routing.open,
    inset: () => 0,
    pageSurface: () => host.current?.parentElement ?? null,
  });
  // The preview's blocks and its mockups read the page's images through one input (#8036).
  const imageSource = useMemo(
    () => ({
      binding: snapshot.binding?.files?.attachments,
      descriptors: snapshot.attachments ?? [],
      ready: snapshot.attachmentsReady ?? !snapshot.discussionPending,
    }),
    [snapshot.binding, snapshot.attachments, snapshot.attachmentsReady, snapshot.discussionPending],
  );
  const mountMockup = useMockupMount(designSystem, links.request, imageSource);
  const { tree, codes } = useMemo(() => {
    const { records } = blockRecords(snapshot.blocks ?? {});
    return { tree: new BlockTree(records), codes: topicCodes(records) };
  }, [snapshot.blocks]);
  const sections = useMemo(() => {
    const waiting = new Set(
      verifiedQuestionStates(snapshot)
        ?.filter((q) => q.state === 'open')
        .map((q) => q.id),
    );
    return new Map(
      liveSections(tree.flat(), snapshot.workFacts?.sections, waiting).map((section) => [
        section.id,
        section,
      ]),
    );
  }, [tree, snapshot]);
  return (
    <div
      ref={host}
      className="colab-ticket-blocks canvas-structured"
      onClick={(event) => {
        // Local mentions are fragment anchors. Keep them in this document, off the opener's URL.
        const href = (event.target as Element)
          .closest('a[data-slot="block-mention"]')
          ?.getAttribute('href');
        if (!href?.startsWith('#block-')) return;
        event.preventDefault();
        if (event.metaKey || event.ctrlKey || event.shiftKey) {
          window.open(
            routing.pageHref(snapshot.id, { anchor: href.slice(1) }),
            '_blank',
            'noopener,noreferrer',
          );
          return;
        }
        event.currentTarget
          .querySelector(`[data-block-id="${CSS.escape(href.slice(7))}"]`)
          ?.scrollIntoView({ block: 'nearest' });
      }}
    >
      <PageFactsProvider
        facts={{ ...sources, sections, todoNumbers: snapshot.todoNumbers, imageSource }}
      >
        <StructuredPage
          readonly
          tree={tree}
          topicCodes={codes}
          mountMockup={mountMockup}
          blockPageHref={(page, block) => routing.pageHref(page, { anchor: 'block-' + block })}
          onLink={(href, newTab) => {
            links.request(
              {
                type: 'colab.render.link',
                renderId: crypto.randomUUID(),
                href,
                newTab,
              },
              true,
            );
          }}
        />
      </PageFactsProvider>
      {links.bar}
    </div>
  );
}

function TicketPageContent({
  snapshot,
  designSystem,
}: {
  snapshot: PageSnapshot;
  designSystem?: DesignSystemSource;
}) {
  const host = useRef<HTMLDivElement>(null);
  const [state, setState] = useState<'loading' | 'ready' | 'failed'>('loading');
  const source = snapshot.source;
  const ready = snapshot.attachmentsReady ?? !snapshot.discussionPending;
  const images = snapshot.binding?.files?.attachments;
  const descriptors = snapshot.attachments;
  const layout = snapshot.layout;
  const shell = snapshot.pageType === 'shell';
  useEffect(() => {
    if (shell) return;
    const controller = new AbortController();
    setState('loading');
    void mountRenderer(host.current!, source, {
      signal: controller.signal,
      fitContent: true,
      layout,
      designSystem,
      images: { binding: images, descriptors: descriptors ?? [], ready },
      onState: (state) => {
        if (!controller.signal.aborted) setState(state === 'ready' ? 'ready' : 'failed');
      },
    }).then(
      (handle) => {
        if (controller.signal.aborted) handle.destroy();
      },
      () => {
        if (!controller.signal.aborted) setState('failed');
      },
    );
    return () => controller.abort();
  }, [source, shell, layout, designSystem, images, descriptors, ready]);

  return (
    <>
      {shell || state === 'failed' ? <p role="status">This page could not be previewed.</p> : null}
      {!shell && state === 'loading' ? <p role="status">Loading page…</p> : null}
      <div className="colab-ticket-frame" ref={host} hidden={shell || state === 'failed'} />
    </>
  );
}
