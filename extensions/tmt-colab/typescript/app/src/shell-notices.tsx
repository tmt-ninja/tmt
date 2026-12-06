import { useShellBar } from '@tmt/browser-ui/react';
import { createContext, useContext, useLayoutEffect, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { addVisibilityListener, pageHidden, removeVisibilityListener } from './page-visibility.js';
import './shell-notices.css';

const Row = createContext<HTMLElement | null>(null);
const Update = createContext<ReactNode>(null);

/** The app root's update notice for the row. The root owns it, so the app build it compares
 * (app-build.ts) stays in the root's chunk, which carries the build stamp (verify-module-build). */
export const ShellUpdateNotice = Update.Provider;

/**
 * Colab's notices (an updated build, a refused pin) share one row under the shell's header,
 * inside the bar the shell gives Colab, so the bar's measured height moves the page down with it.
 * Empty, the row draws nothing. It is one of Colab's bar nodes: the shell holds it aside with
 * Colab's header while Colab is suspended, so no Colab notice shows on another route. When the
 * shell redraws the bar while Colab shows (adopting its top bar), the row goes back under it.
 * Outside a shell, the update notice draws in place.
 */
export function ShellNotices({ children }: { children: ReactNode }) {
  const bar = useShellBar();
  const update = useContext(Update);
  const [row, setRow] = useState<HTMLElement | null>(null);
  useLayoutEffect(() => {
    if (!bar) return;
    const node = bar.ownerDocument.createElement('div');
    node.className = 'colab-shell-notices';
    // Suspended, the shell has taken the row aside on purpose; it comes back with Colab's nodes.
    const keep = () => {
      if (!pageHidden() && node.parentNode !== bar) bar.append(node);
    };
    keep();
    const redraws = new MutationObserver(keep);
    redraws.observe(bar, { childList: true });
    addVisibilityListener(keep);
    setRow(node);
    return () => {
      redraws.disconnect();
      removeVisibilityListener(keep);
      node.remove();
      setRow(null);
    };
  }, [bar]);
  return (
    <Row.Provider value={row}>
      {bar ? row && update !== null && createPortal(update, row) : update}
      {children}
    </Row.Provider>
  );
}

/** A notice in Colab's row under the shell's header; outside a shell it draws in place. */
export function ShellNotice({ children }: { children: ReactNode }) {
  const bar = useShellBar();
  const row = useContext(Row);
  if (row) return createPortal(children, row);
  return bar ? null : children;
}
