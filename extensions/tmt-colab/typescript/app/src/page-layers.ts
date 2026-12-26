import { useCallback, useMemo, useRef, type RefObject } from 'react';
import { useInlineSlots } from './inline-slots.js';
import { inspectQuestions } from './questions.js';
import { useQuestionLayer } from './question-layer.js';
import { useReviewLayer } from './review-layer.js';
import { useReadingLayer } from './reading-layer.js';
import type { PageBinding, PageSnapshot, PageView } from './transport.js';
import type { ThreadView } from './thread-records.js';
import type {
  AnchorCheck,
  mountRenderer,
  QuestionAnchor,
  RenderState,
  ReviewAnchor,
} from './renderer.js';
import type { ComposerConnectionPresentation } from './page-notices.js';

/** One composition owns the admitted state and actions of the page's inline layers. */
export function usePageLayers({
  snapshot,
  view,
  binding,
  renderer,
  host,
  state,
  contentRevision,
  discussionBlocked,
  statusCoordinator,
  connectionPresentation,
  readingHint,
}: {
  snapshot: PageSnapshot;
  view: PageView;
  binding: RefObject<PageBinding | undefined>;
  renderer: RefObject<Awaited<ReturnType<typeof mountRenderer>> | null>;
  host: RefObject<HTMLDivElement | null>;
  state: RenderState | 'loading';
  /** Counts sources the open frame applied in place; each one places the layers again. */
  contentRevision: number;
  discussionBlocked: boolean;
  statusCoordinator: PageBinding['status'];
  connectionPresentation?: ComposerConnectionPresentation;
  readingHint?: string;
}) {
  const { questions, groups, reviews, readings } = useMemo(
    () => inspectQuestions(view.source),
    [view.source],
  );
  const inlineSlots = useInlineSlots({
    renderer,
    host,
    state,
    contentRevision,
    source: view.source,
    // The inline layers mount only once the discussion is verified (`discussionPending`), after
    // the page is ready: measuring has to run again then, or their slots are never requested.
    identity: `${groups.map((group) => group.id).join(',')}|${reviews.map((review) => review.id).join(',')}|${readings.map((reading) => reading.id).join(',')}|${view.discussionPending ? 'pending' : 'verified'}`,
  });
  const associatedQuestionThreads = useRef<(id: string) => readonly ThreadView[]>(() => []);
  const reviewLayer = useReviewLayer({
    reviews,
    questions,
    snapshot,
    view,
    binding,
    discussionBlocked,
    statusCoordinator,
    slotPositions: inlineSlots.positions,
    places: inlineSlots.places,
    questionThreads: associatedQuestionThreads,
  });
  const readingLayer = useReadingLayer({
    readings,
    snapshot,
    view,
    binding,
    blocked: discussionBlocked,
    status: statusCoordinator,
    renderer,
    hint: readingHint,
    slotPositions: inlineSlots.positions,
    places: inlineSlots.places,
    readingIds: inlineSlots.readingIds,
  });
  const questionLayer = useQuestionLayer({
    questions,
    groups,
    reviews: reviewLayer.blocks,
    readings: readingLayer.blocks,
    onRecorded: reviewLayer.answered,
    snapshot,
    view,
    renderer,
    state,
    contentRevision,
    slots: inlineSlots.positions,
    places: inlineSlots.places,
    blocked: discussionBlocked,
    connectionPresentation,
  });
  associatedQuestionThreads.current = questionLayer.associated;
  const { onQuestions } = questionLayer;
  const { onAnchors: onReviewAnchors } = reviewLayer;
  const { onAnchors: onReadingAnchors } = readingLayer;
  const onQuestionAnchors = useCallback(
    (anchored: QuestionAnchor[], reviewed: ReviewAnchor[], checked?: AnchorCheck) => {
      onQuestions(anchored, checked);
      onReviewAnchors(reviewed, checked);
    },
    [onQuestions, onReviewAnchors],
  );
  return {
    readings,
    inlineSlots,
    reviewLayer,
    readingLayer,
    questionLayer,
    onQuestionAnchors,
    onReadingAnchors,
  };
}
