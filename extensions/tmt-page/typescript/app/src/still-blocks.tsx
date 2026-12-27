import { type PageFacts, PageFactsProvider } from './page-facts.js';
import { loadBlocks } from './blocks-code.js';
import { lazy, memo, type ComponentProps } from 'react';
import { sameData, shallowSame, useSteady, useSteadyHandlers } from './steady.js';
import type { LiveStructuredPage } from './structured-page-live.js';

// The page's route waits for the same code before it shows the page (router.tsx).
const LazyStructuredPage = lazy(() =>
  loadBlocks().then(({ LiveStructuredPage }) => ({ default: LiveStructuredPage })),
);
type BlocksProps = ComponentProps<typeof LiveStructuredPage>;

/** What the page does for its blocks. It writes these inline, so they are new on every render; the
 * blocks only call them from events and effects, never to decide what to draw. */
const HANDLERS = [
  'onAnnotateBlock',
  'onCloseRemoved',
  'onDownloadFile',
  'onLink',
  'onLockedChange',
  'onOpenAnnotation',
  'onTellDiagram',
] as const satisfies readonly (keyof BlocksProps)[];
const Blocks = memo(
  function Blocks({ blocks }: { blocks: BlocksProps; draftSession: unknown; draftOwner: unknown }) {
    return <LazyStructuredPage {...blocks} />;
  },
  (previous, next) =>
    // The blocks read the draft store's session as they draw, so its change draws them too.
    previous.draftSession === next.draftSession &&
    previous.draftOwner === next.draftOwner &&
    shallowSame(previous.blocks, next.blocks),
);

/** The page's blocks, drawn again only when what they show changes: opening a panel, or typing in
 * one, draws the page around a long document and leaves the document alone (#8816). What the page
 * knows beside its blocks goes past them, to the parts that show it (`PageFacts`). */
export function StillBlocks({ facts, ...props }: BlocksProps & { facts: PageFacts }) {
  const blocks = useSteadyHandlers<BlocksProps>(props, HANDLERS);
  // The page writes its question facts inline too: the same ones keep their object.
  const questionPage = useSteady(facts.questionPage, (a, b) => !!a && !!b && shallowSame(a, b));
  // Every block shows its comments: found again in changed text, the same ones keep their object.
  const annotations = useSteady(
    facts.annotations,
    (a, b) => !!a && !!b && sameData([...a], [...b]),
  );
  return (
    <PageFactsProvider facts={{ ...facts, annotations, questionPage }}>
      <Blocks
        blocks={blocks}
        draftSession={props.blockDrafts?.ownerDraftSession?.()}
        draftOwner={props.blockDrafts?.recoveryOwner?.()}
      />
    </PageFactsProvider>
  );
}
