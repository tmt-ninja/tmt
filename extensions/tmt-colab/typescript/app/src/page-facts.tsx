import type { WorkBundleSource } from '@tmt/browser-ui/blocks';
import { createContext, use, type Context, type ReactNode } from 'react';
import type { BlockImageSource } from './block-images.js';
import type { SectionSummary } from './bootstrap.js';
import type { Drawings } from './diagram-block.js';
import type { StructuredAnnotation } from './frame-geometry.js';
import type { ParentPageViewSource } from './parent-page-view.js';
import type { QuestionPage } from './structured-question.js';

/**
 * What a page knows beside its blocks' own content. It arrives in pieces after the page's first
 * drawing, and changes without the blocks. So each part that shows a fact reads that one here, and
 * a fact that comes or changes draws its readers and no block (#9109).
 */
export interface PageFacts {
  /** The person may annotate the blocks now. */
  annotatable?: boolean;
  annotations?: ReadonlyMap<string, readonly StructuredAnnotation[]>;
  /** Telling the page's agent about a broken diagram: its label, and why it waits while the agent is
   * busy (#7157). Absent, no diagram offers it. */
  diagramTell?: { label: string; blocked?: string };
  /** What its diagrams were last drawn as. */
  drawings?: Drawings;
  /** The page's attachment list and authorized read, for image blocks; absent draws each image in
   * its error state. */
  imageSource?: BlockImageSource;
  /** The page's locks are read: until then, no lock is not yet known to be none. */
  locksRead?: boolean;
  /** A live page view's owner list, gated on owner-only content; absent draws its unavailable
   * state. */
  pageViewSource?: ParentPageViewSource;
  /** The page's question registry and discussion, for question blocks to answer through. */
  questionPage?: QuestionPage;
  /** Counted sections by heading block ID (#6619): a mark before each heading and its count. */
  sections?: ReadonlyMap<string, SectionSummary>;
  todoNumbers?: Readonly<Record<string, string>>;
  /** A work bundle's page metadata, gated the same way; absent draws it unavailable. */
  workSource?: WorkBundleSource;
}

const fact = <K extends keyof PageFacts>() => createContext<PageFacts[K]>(undefined);
const contexts: { [K in keyof Required<PageFacts>]: Context<PageFacts[K]> } = {
  annotatable: fact<'annotatable'>(),
  annotations: fact<'annotations'>(),
  diagramTell: fact<'diagramTell'>(),
  drawings: fact<'drawings'>(),
  imageSource: fact<'imageSource'>(),
  locksRead: fact<'locksRead'>(),
  pageViewSource: fact<'pageViewSource'>(),
  questionPage: fact<'questionPage'>(),
  sections: fact<'sections'>(),
  todoNumbers: fact<'todoNumbers'>(),
  workSource: fact<'workSource'>(),
};
const NAMES = Object.keys(contexts) as (keyof PageFacts)[];

/** Gives the page's facts to the blocks inside. */
export function PageFactsProvider({
  facts,
  children,
}: {
  facts: PageFacts;
  children: ReactNode;
}): ReactNode {
  return NAMES.reduce<ReactNode>((inside, name) => {
    const Provider = contexts[name].Provider as Context<unknown>['Provider'];
    return <Provider value={facts[name]}>{inside}</Provider>;
  }, children);
}

export const usePageFact = <K extends keyof PageFacts>(name: K): PageFacts[K] =>
  use(contexts[name] as Context<PageFacts[K]>);
