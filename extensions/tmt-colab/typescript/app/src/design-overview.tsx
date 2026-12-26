import { pageHome } from '@tmt/browser-ui/shell';
/** A design system's overview (#7113, mockup n6): its root page in Design. The host draws the
 * system's head row and tabs; Components and Tokens draw their cards as one sandboxed canvas
 * document per tab, through the renderer a Design page uses, so a system's own tags draw there as
 * on its pages. Principles and Versions are the system's own text. */
import { useEffect, useMemo, useRef, useState } from 'react';
import type { BrowserTab } from '@tmt/browser-ui/static';
import type { Bundle } from '../../../../../design/systems/compiler.mjs';
import { mountRenderer } from './renderer.js';
import type { DesignSystemSource } from './design-system.js';
import { writePin } from './design-system-pages.js';
import type { DesignSystemEntry, DesignTreeNode } from './design-system-changes.js';
import { docsPageTag } from './design-docs-tag.js';

export type DesignTab = 'components' | 'tokens' | 'principles' | 'versions';
export const designTabs: readonly BrowserTab[] = (
  [
    ['components', 'Components'],
    ['tokens', 'Tokens'],
    ['principles', 'Principles'],
    ['versions', 'Versions'],
  ] as const
).map(([id, label]) => ({ id, label, tabId: `design-tab-${id}`, panelId: `design-panel-${id}` }));
export const isDesignTab = (value: string | null): value is DesignTab =>
  designTabs.some((tab) => tab.id === value);

const treeNodes = (node: DesignTreeNode): DesignTreeNode[] => [
  node,
  ...node.children.flatMap(treeNodes),
];
/** The docs page parts a system's docs helpers draw: whole pages, not components to show. */
const DOCS_PAGE_PARTS = new Set(['FoundationPage', 'PatternPage', 'DocsComponentPage']);
/** A component card tries at most this many of its examples for one that draws something. */
const PREVIEW_EXAMPLES = 3;
const FOUNDATION = 'foundation';

/** The tab a system's page sits under: its tokens under Tokens, its principles under Principles,
 * every other page under Components, where the page tree lives. */
export function pageTab(system: DesignSystemEntry, node: DesignTreeNode): DesignTab {
  if (system.builtIn)
    return node.key?.startsWith('tokens/')
      ? 'tokens'
      : node.key === 'principles'
        ? 'principles'
        : 'components';
  return node.tag === FOUNDATION ? 'tokens' : 'components';
}

interface Card {
  /** The page the card opens. */
  page: string;
  title: string;
  /** The examples the preview may show, in order, with the system's own tags: it shows the first
   * that draws something to see, and none leaves the card its title. */
  previews: readonly string[];
  /** A page drawn small, from its top. */
  sample?: true;
  /** The line under the title. */
  detail: string;
}
type BundleComponent = Bundle['components'][number];

/** One card per component page, in tree order. A built-in page names its component by its docs
 * path; a space system's page carries its tag. Only components are cards: a built-in docs page with
 * no tag of its own, and a docs helper (a component whose part draws a whole docs page), stay in the
 * tree. */
function componentCards(system: DesignSystemEntry, bundle: Bundle): Card[] {
  const byTag = new Map(bundle.components.map((component) => [component.tag, component]));
  return treeNodes(system.tree).flatMap((node) => {
    const tag = system.builtIn
      ? /^(components|browser)\//.test(node.key ?? '')
        ? docsPageTag(node.key!)
        : undefined
      : node.tag;
    if (tag === undefined || node.kind === 'section') return [];
    const full = `${system.prefix}-${tag}`;
    const component: BundleComponent | undefined = byTag.get(full);
    if (system.builtIn && !component) return [];
    if (component?.uiParts?.some((part) => DOCS_PAGE_PARTS.has(part))) return [];
    return [
      {
        page: node.id,
        title: node.title,
        previews: (component?.examples ?? []).slice(0, PREVIEW_EXAMPLES).map((e) => e.markup),
        detail: full,
      },
    ];
  });
}

/** One card per foundation page, its sample the system's foundation component drawn at that page.
 * The built-in system's token pages name theirs by docs path; a space system's foundation pages by
 * their title. A page whose name matches none still has its card, with no sample. */
function tokenCards(system: DesignSystemEntry, bundle: Bundle): Card[] {
  const tag = `${system.prefix}-${FOUNDATION}`;
  const foundation = bundle.components.find((component) => component.tag === tag);
  const names: readonly string[] = foundation?.props.page?.enum ?? [];
  const sample = (name: string | undefined) =>
    name ? [`<${tag} page="${escape(name)}"></${tag}>`] : [];
  return treeNodes(system.tree).flatMap((node): Card[] => {
    if (node.kind === 'section') return [];
    if (system.builtIn) {
      const name = /^tokens\/(.+)$/.exec(node.key ?? '')?.[1];
      return name
        ? [
            {
              page: node.id,
              title: node.title,
              previews: sample(name),
              detail: node.key!,
              sample: true,
            },
          ]
        : [];
    }
    if (node.tag !== FOUNDATION) return [];
    const name = names.find((item) => item === node.title.toLowerCase());
    return [
      { page: node.id, title: node.title, previews: sample(name), detail: tag, sample: true },
    ];
  });
}

const escape = (text: string) =>
  text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
/** In the canvas, each preview shows its first example that draws something to see: visible text, a
 * form control, or an image, chart or picture at least 32 px across. A preview with none is marked empty, and the
 * card keeps its title and line (#7113). It runs again as the system's parts draw. */
const PREVIEW_CHOICE = `<script>(() => {
  const range = document.createRange();
  const CONTROLS = 'input, textarea, select, [role="checkbox"], [role="switch"], [role="combobox"], [role="textbox"]';
  // A box drawn at least size px each way, inside every box that clips it on the way up to the
  // example: a visually hidden label (a 1 px clip), a closed popover or a faded part draws nothing.
  const drawn = (box, from, example, size) => {
    let [left, top, right, bottom] = [box.left, box.top, box.right, box.bottom];
    for (let at = from; at && at !== example; at = at.parentElement) {
      const style = getComputedStyle(at);
      if (style.visibility === 'hidden' || style.opacity === '0') return false;
      const clips = style.overflowX !== 'visible' || style.overflowY !== 'visible' ||
        style.clip !== 'auto' || style.clipPath !== 'none';
      if (!clips) continue;
      const edge = at.getBoundingClientRect();
      [left, top] = [Math.max(left, edge.left), Math.max(top, edge.top)];
      [right, bottom] = [Math.min(right, edge.right), Math.min(bottom, edge.bottom)];
    }
    return right - left >= size && bottom - top >= size;
  };
  const seen = (example) => {
    const texts = document.createTreeWalker(example, NodeFilter.SHOW_TEXT);
    for (let text = texts.nextNode(); text; text = texts.nextNode()) {
      if (!text.data.trim()) continue;
      range.selectNodeContents(text);
      if (drawn(range.getBoundingClientRect(), text.parentElement, example, 3)) return true;
    }
    return (
      [...example.querySelectorAll('img, svg, canvas, video')].some((media) =>
        drawn(media.getBoundingClientRect(), media, example, 32),
      ) ||
      // A form control is content too. A hidden native input (1 px, or faded under a styled control)
      // is not; a 16 px checkbox drawn small in its card still is.
      [...example.querySelectorAll(CONTROLS)].some((control) =>
        drawn(control.getBoundingClientRect(), control, example, 8),
      )
    );
  };
  // Every example is measured drawn: the cards' data-measuring shows them all (docs.css) and goes
  // again in the same task, between two frames. No part sees itself resized, so none redraws for
  // it, and the choice settles instead of feeding the observer below. A card's own attributes
  // change only when its choice does.
  const mark = (node, name, on) => {
    if (node.hasAttribute(name) !== on) node.toggleAttribute(name, on);
  };
  const choose = () => {
    const cards = document.querySelector('.docs-overview-cards');
    if (!cards) return;
    cards.setAttribute('data-measuring', '');
    const choices = [...cards.querySelectorAll('.docs-overview-stage')].map((stage) => [
      stage,
      [...stage.children].find(seen),
    ]);
    cards.removeAttribute('data-measuring');
    for (const [stage, shown] of choices) {
      for (const example of stage.children) mark(example, 'data-shown', example === shown);
      mark(stage, 'data-chosen', !!shown);
      mark(stage.parentElement, 'data-empty', !shown);
    }
  };
  let queued = 0;
  const later = () => { cancelAnimationFrame(queued); queued = requestAnimationFrame(choose); };
  new MutationObserver(later).observe(document.body, { childList: true, subtree: true, characterData: true });
  addEventListener('load', later);
  later();
})();</script>`;

/** A tab's canvas document: the cards in the docs chrome, pinned to the system. A card's link names
 * its page as a Design page link names one (`/p/<id>`). */
export function overviewSource(system: DesignSystemEntry, cards: readonly Card[]): string {
  const body = cards
    .map(
      (card) =>
        // A picture of the part: hidden from assistive technology and out of the tab order.
        `<div class="docs-overview-card"><div class="docs-overview-preview"${card.sample ? ' data-sample' : ''} aria-hidden="true" inert><div class="docs-overview-stage">` +
        card.previews
          .map((markup) => `<div class="docs-overview-example">${markup}</div>`)
          .join('') +
        `</div></div><a href="${pageHome}${encodeURIComponent(card.page)}">${escape(card.title)}</a>` +
        `<span>${escape(card.detail)}</span></div>`,
    )
    .join('\n');
  return writePin(
    `<div class="tmt-design-docs"><div class="docs-overview-cards">\n${body}\n</div></div>\n${PREVIEW_CHOICE}`,
    system.id,
  );
}

/** The page a canvas link names, when it is one of this system's pages. */
function linkedPage(system: DesignSystemEntry, href: string): DesignTreeNode | undefined {
  const [, raw] = /^\/(?:page|p)\/([^/?#]+)$/.exec(href) ?? [];
  if (!raw) return undefined;
  let id: string;
  try {
    id = decodeURIComponent(raw);
  } catch {
    return undefined;
  }
  return treeNodes(system.tree).find((node) => node.kind !== 'section' && node.id === id);
}

/** The system's bundle as Design shows it (the draft, a shown release, or the built-in), read again
 * when the draft changes. */
function useShownBundle(system: DesignSystemEntry, source: DesignSystemSource) {
  const [state, setState] = useState<{ bundle?: Bundle; failed?: string }>({});
  const [revision, setRevision] = useState(0);
  useEffect(
    () => source.watch(system.id, () => setRevision((value) => value + 1)),
    [system, source],
  );
  useEffect(() => {
    let live = true;
    source.draft(system.id).then(
      (bundle) => live && setState({ bundle: bundle as unknown as Bundle }),
      (failure: unknown) =>
        live && setState({ failed: failure instanceof Error ? failure.message : String(failure) }),
    );
    return () => {
      live = false;
    };
  }, [system, source, revision]);
  return state;
}

/** A tab's cards, drawn in one sandboxed canvas that takes its content's height. */
function OverviewCanvas({
  system,
  source,
  designSystems,
  open,
  href,
}: {
  system: DesignSystemEntry;
  source: string;
  designSystems: DesignSystemSource;
  open(node: DesignTreeNode): void;
  href(node: DesignTreeNode): string;
}) {
  const [node, setNode] = useState<HTMLDivElement | null>(null);
  const [ready, setReady] = useState(false);
  const opener = useRef({ open, href });
  opener.current = { open, href };
  useEffect(() => {
    if (!node) return;
    const controller = new AbortController();
    let frame: Awaited<ReturnType<typeof mountRenderer>> | undefined;
    setReady(false);
    mountRenderer(node, source, {
      signal: controller.signal,
      fitContent: true,
      inlinePreview: true,
      designSystem: designSystems,
      onState: () => {
        if (!controller.signal.aborted) setReady(true);
      },
      onLink: (request, active) => {
        const page = active ? linkedPage(system, request.href) : undefined;
        if (!page) return;
        // A modified or middle click opens the page in a new tab, as the Principles link does.
        if (request.newTab) window.open(opener.current.href(page), '_blank', 'noopener,noreferrer');
        else opener.current.open(page);
      },
    }).then(
      (handle) => {
        if (controller.signal.aborted) handle.destroy();
        else frame = handle;
      },
      () => undefined,
    );
    return () => {
      controller.abort();
      frame?.destroy();
      node.replaceChildren();
    };
  }, [node, source, system, designSystems]);
  return (
    <div className="design-overview-stage">
      {!ready && <p role="status">Loading…</p>}
      <div ref={setNode} className="design-overview-canvas" aria-busy={!ready || undefined} />
    </div>
  );
}

/** A tab of the overview: cards for Components and Tokens, text for Principles and Versions. */
export function DesignOverview({
  system,
  tab,
  designSystems,
  shownVersion,
  open,
  href,
}: {
  system: DesignSystemEntry;
  tab: DesignTab;
  designSystems: DesignSystemSource;
  /** The release a space system shows instead of its draft. */
  shownVersion?: string;
  open(node: DesignTreeNode): void;
  /** A page's address, for a link a viewer can open elsewhere too. */
  href(node: DesignTreeNode): string;
}) {
  const { bundle, failed } = useShownBundle(system, designSystems);
  const cards = useMemo(
    () =>
      !bundle
        ? undefined
        : tab === 'components'
          ? componentCards(system, bundle)
          : tab === 'tokens'
            ? tokenCards(system, bundle)
            : undefined,
    [bundle, system, tab],
  );
  if (tab === 'principles') {
    const principles = system.config.principles;
    // The built-in system has a whole page of them: the summary leads to it.
    const page = treeNodes(system.tree).find((node) => pageTab(system, node) === 'principles');
    return (
      <section className="design-overview-text" aria-label="Principles">
        {principles?.summary ? (
          <p>{principles.summary}</p>
        ) : (
          <p>This system names no principles.</p>
        )}
        {!!principles?.rules.length && (
          <ul>
            {principles.rules.map((rule) => (
              <li key={rule}>{rule}</li>
            ))}
          </ul>
        )}
        {page && (
          <p>
            <a
              href={href(page)}
              onClick={(event) => {
                if (
                  event.button ||
                  event.metaKey ||
                  event.ctrlKey ||
                  event.shiftKey ||
                  event.altKey
                )
                  return;
                event.preventDefault();
                open(page);
              }}
            >
              {`Read the ${page.title} page`}
            </a>
          </p>
        )}
      </section>
    );
  }
  if (tab === 'versions') {
    const releases = [...system.config.releases].reverse();
    return (
      <section className="design-overview-text" aria-label="Versions">
        <ol className="design-overview-versions">
          {system.builtIn ? (
            <li aria-current="true">
              <b>{system.version}</b> <span>Ships with this TMT.</span>
            </li>
          ) : (
            <li aria-current={!shownVersion || undefined}>
              <b>Draft</b> <span>{`The next Publish makes ${system.next}.`}</span>
            </li>
          )}
          {!system.builtIn &&
            releases.map((release) => (
              <li
                key={release.version}
                aria-current={release.version === shownVersion || undefined}
              >
                <b>{`Release ${release.version}`}</b>
                {release.at && <span>{release.at.slice(0, 10)}</span>}
              </li>
            ))}
        </ol>
      </section>
    );
  }
  if (failed)
    return (
      <p className="design-feedback" role="alert">
        {failed}
      </p>
    );
  if (!cards) return <p role="status">Loading…</p>;
  if (!cards.length)
    return (
      <p className="design-overview-text">
        {tab === 'tokens' ? 'This system has no token pages.' : 'This system has no components.'}
      </p>
    );
  return (
    <OverviewCanvas
      system={system}
      source={overviewSource(system, cards)}
      designSystems={designSystems}
      open={open}
      href={href}
    />
  );
}
