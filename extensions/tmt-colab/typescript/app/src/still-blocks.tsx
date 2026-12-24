import { type PageFacts, PageFactsProvider } from './page-facts.js';
import { lazy, memo, useMemo, useRef, type ComponentProps } from 'react';
import type { LiveStructuredPage } from './structured-page-live.js';

// Structured pages (#6005) load their block parts and editor only when one opens.
const LazyStructuredPage = lazy(() =>
  import('./structured-page-live.js').then(({ LiveStructuredPage }) => ({
    default: LiveStructuredPage,
  })),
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
type Handler = (...args: unknown[]) => unknown;

const shallow = (a: object, b: object) => {
  const keys = Object.keys(a);
  return (
    keys.length === Object.keys(b).length &&
    keys.every((key) => Object.is(a[key as never], b[key as never]))
  );
};

const Blocks = memo(
  function Blocks({ blocks }: { blocks: BlocksProps; draftSession: unknown; draftOwner: unknown }) {
    return <LazyStructuredPage {...blocks} />;
  },
  (previous, next) =>
    // The blocks read the draft store's session as they draw, so its change draws them too.
    previous.draftSession === next.draftSession &&
    previous.draftOwner === next.draftOwner &&
    shallow(previous.blocks, next.blocks),
);

/** The page's blocks, drawn again only when what they show changes: opening a panel, or typing in
 * one, draws the page around a long document and leaves the document alone (#8816). What the page
 * knows beside its blocks goes past them, to the parts that show it (`PageFacts`). */
export function StillBlocks({ facts, ...props }: BlocksProps & { facts: PageFacts }) {
  const latest = useRef(props);
  latest.current = props;
  const handlers = useMemo(
    () =>
      Object.fromEntries(
        HANDLERS.map((name) => [
          name,
          (...args: unknown[]) => (latest.current[name] as Handler | undefined)?.(...args),
        ]),
      ),
    [],
  );
  const blocks: BlocksProps = { ...props };
  // A handler that is absent stays absent: the blocks offer the action only where there is one.
  for (const name of HANDLERS) if (props[name]) Object.assign(blocks, { [name]: handlers[name] });
  // The page writes its question facts inline too: the same ones keep their object.
  const questions = useRef(facts.questionPage);
  if (!facts.questionPage || !questions.current || !shallow(questions.current, facts.questionPage))
    questions.current = facts.questionPage;
  return (
    <PageFactsProvider facts={{ ...facts, questionPage: questions.current }}>
      <Blocks
        blocks={blocks}
        draftSession={props.blockDrafts?.ownerDraftSession?.()}
        draftOwner={props.blockDrafts?.recoveryOwner?.()}
      />
    </PageFactsProvider>
  );
}
