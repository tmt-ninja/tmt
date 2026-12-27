import { useEffect, type RefObject } from 'react';

/**
 * Marks the host's edges when its scroller has content outside the viewport.
 * `key` restarts measurement when the scroller's content changes.
 */
export function useScrollEdges(host: RefObject<HTMLElement | null>, selector: string, key: string) {
  useEffect(() => {
    const node = host.current;
    const strip = node?.querySelector<HTMLElement>(selector);
    if (!node || !strip) return;
    const measure = () => {
      const hidden = strip.scrollWidth - strip.clientWidth > 1;
      node.toggleAttribute('data-edge-start', hidden && strip.scrollLeft > 1);
      node.toggleAttribute(
        'data-edge-end',
        hidden && strip.scrollLeft + strip.clientWidth < strip.scrollWidth - 1,
      );
    };
    measure();
    strip.addEventListener('scroll', measure, { passive: true });
    // An intrinsic content resize can move an edge without scrolling the viewport.
    const observer =
      typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(measure);
    observer?.observe(strip);
    for (const child of strip.children) observer?.observe(child);
    return () => {
      strip.removeEventListener('scroll', measure);
      observer?.disconnect();
      node.removeAttribute('data-edge-start');
      node.removeAttribute('data-edge-end');
    };
  }, [host, selector, key]);
}
