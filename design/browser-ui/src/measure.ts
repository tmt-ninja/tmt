type Read = () => () => void;
const readers = new WeakMap<Element, Set<Read>>();
let observer: ResizeObserver | undefined;

/** Read every changed box after layout, then apply the results together before paint. */
export function watchMeasure(node: Element, read: Read, viewport = false) {
  const resize = (observer ??= new ResizeObserver((entries) => {
    const writes = entries.flatMap(({ target }) =>
      Array.from(readers.get(target) ?? [], (fn) => fn()),
    );
    for (const write of writes) write();
  }));
  const group = readers.get(node) ?? new Set<Read>();
  readers.set(node, group);
  group.add(read);
  const refresh = () => {
    if (!group.has(read)) return;
    resize.unobserve(node);
    resize.observe(node);
  };
  refresh();
  if (viewport) {
    window.addEventListener('scroll', refresh);
    window.addEventListener('resize', refresh);
  }
  return {
    refresh,
    dispose() {
      window.removeEventListener('scroll', refresh);
      window.removeEventListener('resize', refresh);
      group.delete(read);
      if (!group.size) resize.unobserve(node);
    },
  };
}
