import { BrowserAction } from '@tmt/browser-ui/react';
import { CodeTextBlock } from '@tmt/browser-ui/blocks';
import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import { flushSync } from 'react-dom';
import { keepReadingPlace } from './reading-place.js';
import { mountDiagram } from './diagram-paint.js';
import { admitDiagram } from './diagram-source.js';
import type { DiagramTheme, Drawn } from './diagram-draw.js';
import { text as strings } from './strings.js';
import { getTheme, subscribeTheme } from './theme.js';
import { useMedia } from './use-media.js';

/** Mermaid's colours, each from the design system's role for it in the theme shown now. */
const ROLES: Readonly<Record<string, string>> = {
  background: '--tmt-ui-surface-paper',
  primaryColor: '--tmt-ui-surface-code',
  mainBkg: '--tmt-ui-surface-code',
  secondaryColor: '--tmt-ui-surface-sheet',
  tertiaryColor: '--tmt-ui-surface-sheet',
  primaryTextColor: '--tmt-ui-color-text',
  secondaryTextColor: '--tmt-ui-color-text',
  tertiaryTextColor: '--tmt-ui-color-text',
  textColor: '--tmt-ui-color-text',
  nodeTextColor: '--tmt-ui-color-text',
  titleColor: '--tmt-ui-color-text',
  primaryBorderColor: '--tmt-ui-color-edge',
  nodeBorder: '--tmt-ui-color-edge',
  lineColor: '--tmt-ui-color-secondary',
  clusterBkg: '--tmt-ui-surface-sheet',
  clusterBorder: '--tmt-ui-surface-rule',
  edgeLabelBackground: '--tmt-ui-surface-paper',
  labelBackgroundColor: '--tmt-ui-surface-paper',
  // A sequence's notes, otherwise Mermaid's yellow.
  noteBkgColor: '--tmt-ui-surface-sheet',
  noteTextColor: '--tmt-ui-color-text',
  noteBorderColor: '--tmt-ui-color-edge',
};

/** The theme a diagram is drawn in: each role resolved to the colour it shows now. All of them
 * are written before the first is read, so the browser computes them once. */
function diagramTheme(host: Element, dark: boolean): DiagramTheme {
  const doc = host.ownerDocument;
  const probe = doc.createElement('span');
  probe.hidden = true;
  probe.style.fontFamily = 'var(--tmt-ui-font-body)';
  const probes = Object.entries(ROLES).map(([name, role]) => {
    const one = doc.createElement('span');
    one.style.color = `var(${role})`;
    probe.append(one);
    return [name, one] as const;
  });
  host.append(probe);
  const variables = Object.fromEntries(
    probes.map(([name, one]) => [name, getComputedStyle(one).color]),
  );
  const { fontFamily } = getComputedStyle(probe);
  const { font } = getComputedStyle(doc.body);
  probe.remove();
  return { dark, variables, fontFamily, font };
}

let drawer: Promise<typeof import('./diagram-draw.js')> | undefined;
/** Each drawing's own SVG id. Mermaid first removes any element that already has the id it draws
 * under, so a redraw under the block's id alone would take the kept drawing off the page before the
 * new one lands. */
let draws = 0;

/** The size of each drawing this session has made, by source: its room is kept when the page is
 * shown again. A theme changes no size. */
const sizes = new Map<string, string>();

/** How far a block is from the screen, in px: 0 on it, and last of all once it is gone. */
function awayFromScreen(node: Element): number {
  if (!node.isConnected) return Infinity;
  const { top, bottom } = node.getBoundingClientRect();
  return Math.max(0, top - window.innerHeight, -bottom);
}

export interface DiagramBlockProps {
  /** The block's ID: its drawings' SVG ids start with it, so two diagrams never share their styles. */
  id: string;
  title?: string;
  /** The block's text: its Mermaid source. */
  source: string;
  /** The source is open in the editor (`children`): the drawing of what the page holds sits under it. */
  editing?: boolean;
  children?: ReactNode;
  drawings?: Drawings;
  tellLabel?: string;
  /** Why Tell waits (the page's agent is busy, #7157): Tell stays, disabled with this reason. */
  tellBlocked?: string;
  onTell?(message: string, trigger: HTMLElement): void;
}

type View = { key: string; drawn?: Drawn; failed?: true };
/** The last drawing of each diagram of a page, by block: its cleaned SVG, and the source and theme it
 * was drawn from. It is kept with a page this window left, so a return draws nothing again (#9038). */
export type Drawings = Map<string, { readonly key: string; readonly svg: string }>;

/**
 * A diagram block (#6746): its source drawn as a flowchart, sequence, state, Gantt or class diagram
 * in the page's theme, with the source a disclosure away. A source the page does not draw, or one Mermaid cannot read, is never a blank:
 * the block says why and which line, and shows the source as it is.
 */
export function DiagramBlock({
  id,
  title,
  source,
  editing,
  children,
  drawings,
  tellLabel,
  tellBlocked,
  onTell,
}: DiagramBlockProps): ReactNode {
  const tellReason = useId();
  const dark = useSyncExternalStore(subscribeTheme, getTheme) === 'dark';
  const admitted = admitDiagram(source);
  const key = `${dark}\n${source}`;
  const [host, setHost] = useState<HTMLElement | null>(null);
  const [view, setView] = useState<View>(() => {
    const drawn = drawings?.get(id);
    return drawn?.key === key ? { key, drawn } : { key: '' };
  });
  useEffect(() => {
    if (!admitted.ok || !host || view.key === key) return;
    let live = true;
    drawer ??= import('./diagram-draw.js');
    void drawer
      .then(({ drawDiagram }) =>
        drawDiagram(`diagram-${id}-${++draws}`, admitted.source, diagramTheme(host, dark), () =>
          live ? awayFromScreen(host) : Infinity,
        ),
      )
      .then(
        (drawn) => {
          const size = 'svg' in drawn && /\sviewBox="([-\d.e ]+)"/.exec(drawn.svg)?.[1];
          if (size) sizes.set(source, size);
          if (live && 'svg' in drawn) drawings?.set(id, { key, svg: drawn.svg });
          if (live) keepReadingPlace(host, () => flushSync(() => setView({ key, drawn })));
        },
        () => {
          // A drawer that did not load is asked again next time.
          drawer = undefined;
          if (live) setView({ key, failed: true });
        },
      );
    return () => {
      live = false;
    };
    // `admitted` follows `source`; `key` holds both inputs, and `view` is only read for a kept one.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, host, id]);
  const shown = view.key === key ? view : undefined;
  const fresh = shown?.drawn && 'svg' in shown.drawn ? shown.drawn.svg : undefined;
  // While a new source or theme draws, the last drawing stays in place: the block keeps its
  // height instead of shrinking to "Drawing…" and growing back.
  const kept =
    !shown && admitted.ok && view.drawn && 'svg' in view.drawn ? view.drawn.svg : undefined;
  const size = !shown && admitted.ok ? sizes.get(source) : undefined;
  const drawn =
    fresh ?? kept ?? (size && `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${size}"></svg>`);
  const error = shown?.drawn && 'error' in shown.drawn ? shown.drawn.error : undefined;
  // Mermaid can locate an unexpected EOF on the line after the authored source.
  const lastLine = error?.line === undefined ? undefined : source.split('\n').length;
  const endsEarly = error?.line !== undefined && lastLine !== undefined && error.line > lastLine;
  const line = endsEarly ? lastLine : error?.line;
  const why = !admitted.ok
    ? admitted.reason === 'lines'
      ? strings.diagram.lines(admitted.limit)
      : strings.diagram[admitted.reason]
    : shown?.failed
      ? strings.diagram.unavailable
      : undefined;
  return (
    <figure
      ref={setHost}
      className="structured-diagram"
      data-state={fresh ? 'drawn' : error || why ? 'refused' : 'drawing'}
      aria-busy={drawn && !fresh ? true : undefined}
      data-kind={admitted.ok ? admitted.kind : undefined}
    >
      {title && <figcaption className="structured-diagram-title">{title}</figcaption>}
      {editing && <CodeTextBlock editing>{children}</CodeTextBlock>}
      {drawn ? (
        <>
          <DiagramDrawing
            svg={drawn}
            label={title ?? strings.diagram.label}
            // Only a flowchart can turn top-down; the other kinds have one layout.
            hint={editing && admitted.ok && admitted.kind === 'flowchart'}
          />
          {!editing && (
            <details className="structured-diagram-details">
              {/* Opening the source reads it; a click elsewhere on the block edits it. */}
              <summary onClick={(event) => event.stopPropagation()}>
                {strings.diagram.showSource}
              </summary>
              <DiagramSourceLines source={source} />
            </details>
          )}
        </>
      ) : error || why ? (
        <>
          <div className="structured-diagram-problem" role={error ? 'alert' : 'status'}>
            <strong>{error ? strings.diagram.unreadable(line, endsEarly) : why}</strong>
            {error && <pre className="structured-diagram-message">{error.excerpt}</pre>}
            {error?.detail && (
              // Mermaid's own list of what it expected: there for whoever wants it.
              <details className="structured-diagram-details">
                <summary onClick={(event) => event.stopPropagation()}>
                  {strings.diagram.details}
                </summary>
                <pre className="structured-diagram-message">{error.detail}</pre>
              </details>
            )}
            {error && <span>{strings.diagram.fix}</span>}
            {tellLabel && onTell && !editing && (error || shown?.failed) && (
              <BrowserAction
                type="button"
                variant="secondary"
                presentation="compact"
                label={tellLabel}
                disabled={tellBlocked !== undefined}
                disabledReason={tellBlocked}
                disabledReasonId={tellReason}
                onActivate={(event) => {
                  event.stopPropagation();
                  if (
                    event.isTrusted &&
                    tellBlocked === undefined &&
                    event.currentTarget instanceof HTMLElement
                  )
                    onTell(
                      error
                        ? strings.diagram.report(line, error.detail ?? error.excerpt)
                        : strings.diagram.unavailable,
                      event.currentTarget,
                    );
                }}
              />
            )}
          </div>
          {source && !editing && <DiagramSourceLines source={source} />}
        </>
      ) : (
        <p className="structured-diagram-drawing" data-pending="">
          {strings.diagram.drawing}
        </p>
      )}
    </figure>
  );
}

/** A drawing shrinks to its column only while its text stays at least 11px (Mermaid draws 16px);
 * narrower than that it keeps its size and scrolls. */
const FIT_SCALE = 11 / 16;

/**
 * The drawn SVG, shrunk to its column when that keeps its text readable, else at its own size. A
 * diagram that scrolls sideways is a tab stop whose name says it scrolls.
 */
function DiagramDrawing({ svg, label, hint }: { svg: string; label: string; hint?: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const [wide, setWide] = useState(false);
  // On a phone every diagram but the smallest scrolls; on a wider screen a flowchart that still
  // scrolls is told, while its source is open, how it would fit.
  const phone = useMedia('(max-width: 760px)');
  useLayoutEffect(() => {
    const node = box.current;
    if (!node) return;
    const mounted = mountDiagram(node, svg);
    if (!mounted) return;
    const { drawing } = mounted;
    const natural = drawing.viewBox.baseVal?.width || drawing.getBBox().width;
    const least = natural * FIT_SCALE;
    // Its column's width while that is enough, else its own. CSS decides, so the height is right at
    // once: to read the column's width here would lay out the page once more for each diagram (#9038).
    drawing.style.width = `max(min(100%, ${natural}px), min(${natural}px, (${least}px - 100%) * 9999))`;
    const observer = new ResizeObserver(([entry]) => setWide(entry!.contentRect.width < least));
    observer.observe(node);
    return () => {
      observer.disconnect();
      mounted.clear();
    };
  }, [svg]);
  return (
    <>
      <div
        ref={box}
        className="structured-diagram-drawing"
        role="img"
        aria-label={wide ? strings.diagram.scrolls(label) : label}
        tabIndex={wide ? 0 : undefined}
      />
      {hint && wide && !phone && <p className="structured-diagram-hint">{strings.diagram.wide}</p>}
    </>
  );
}

/** The source as typed, each line numbered as an editor numbers it. */
function DiagramSourceLines({ source }: { source: string }) {
  return (
    <pre className="structured-diagram-source">
      {source.split('\n').map((line, at) => (
        <span key={at} className="structured-diagram-line">
          <span className="structured-diagram-number" aria-hidden="true">
            {at + 1}
          </span>
          {line}
          {'\n'}
        </span>
      ))}
    </pre>
  );
}
