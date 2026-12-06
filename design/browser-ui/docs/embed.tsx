// The docs inside Design (#5866): the GUI and TUI design-system docs drawn in the host's document,
// not framed, since owner assets refuse framing. The host owns the URL, the header and the system
// switcher; the docs keep their nav, content and preview controls. Every docs style sits in
// @scope (.tmt-design-docs) in one generated stylesheet, a self-hosted asset of the host's build
// (the owner policy admits no inline style); the host already loads the browser-ui tokens and parts.
import '../generated/docs-embed.css';
import { useLayoutEffect, useRef, useState } from 'react';
import { drawFramesInline } from '../gallery/kit.js';
import { DocsApp } from './app.js';
import { ColabMock } from './mock-colab.js';
import { previewRoot } from './preview.js';
import { hostDocs } from './router.js';
import { canonicalPath, colabMockBase, tuiMockBase } from './routes.js';
import { TuiMock } from './tui-nav.js';
import { renderDocsPreview } from './lazy-preview.js';

export interface DesignDocsProps {
  /** The host path that holds the docs, such as `/colab/design`. */
  base: string;
  /** The host's current path and query, under `base`. */
  path: string;
  navigate(href: string): void;
}

/** The GUI and TUI docs, for a host that brings its own header and system switcher. */
export function DesignDocs({ base, path, navigate }: DesignDocsProps) {
  const root = useRef<HTMLDivElement>(null);
  const [ready, setReady] = useState(false);
  const trimmed = base.replace(/\/+$/, '');
  const inner = (path.startsWith(trimmed) ? path.slice(trimmed.length) : '').split('?')[0] || '/';
  useLayoutEffect(() => {
    hostDocs({ base: trimmed, path, navigate });
  }, [trimmed, path, navigate]);
  useLayoutEffect(() => {
    previewRoot(root.current!);
    drawFramesInline(renderDocsPreview);
    setReady(true);
    return () => {
      drawFramesInline(undefined);
      previewRoot(undefined);
      hostDocs(undefined);
    };
  }, []);
  // An old or bare docs path moves to its system's route, as on the docs site.
  const next = canonicalPath(inner);
  useLayoutEffect(() => {
    if (next) navigate(`${trimmed}${next}`);
  }, [next, trimmed, navigate]);
  const current = next ?? inner;
  const mock = current.startsWith(colabMockBase) || current.startsWith(tuiMockBase);
  return (
    // A mock screen has no head row of its own: it keeps the bar's offset (#7305).
    <div
      ref={root}
      className="tmt-design-docs"
      data-chrome="hosted"
      data-shell-head-none={mock ? '' : undefined}
    >
      {ready &&
        (current.startsWith(colabMockBase) ? (
          <ColabMock path={current} />
        ) : current.startsWith(tuiMockBase) ? (
          <TuiMock path={`/mock/tui${current.slice(tuiMockBase.length)}`} />
        ) : (
          <DocsApp path={current} />
        ))}
    </div>
  );
}
