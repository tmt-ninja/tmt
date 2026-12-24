type Read = () => (() => void) | void;
const targets = new Map<Element, Set<Read>>();
let observer: ResizeObserver | undefined;
export function watchMeasure(node: Element, read: Read) {
  const resize = (observer ??= new ResizeObserver((entries) => {
    const reads = new Set<Read>();
    for (const entry of entries) targets.get(entry.target)?.forEach((fn) => reads.add(fn));
    performance.mark('batch-start');
    const commits = Array.from(reads, (fn) => fn());
    performance.mark('batch-read');
    for (const commit of commits) if (commit) commit();
    performance.mark('batch-end');
  }));
  const group = targets.get(node) ?? new Set<Read>();
  targets.set(node, group);
  group.add(read);
  const refresh = () => {
    if (!group.has(read)) return;
    resize.unobserve(node);
    resize.observe(node);
  };
  refresh();
  return {
    refresh,
    dispose() {
      group.delete(read);
      if (!group.size) {
        resize.unobserve(node);
        targets.delete(node);
      }
    },
  };
}
