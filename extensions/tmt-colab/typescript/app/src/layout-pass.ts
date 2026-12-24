import { flushSync } from 'react-dom';
import { trial } from './zz-trial.js';

/** Reads layout and may set state; what it writes into the document itself, it returns. */
type Read = () => void | (() => void);
let waiting = new Set<Read>();

function pass() {
  const reads = waiting;
  waiting = new Set();
  const writes: (() => void)[] = [];
  performance.mark('tabs:layout-pass');
  // State set by all of them is drawn once, before the paint.
  flushSync(() => {
    for (const read of reads) {
      const write = read();
      if (write) writes.push(write);
    }
  });
  for (const write of writes) write();
}

/** The one place that reads the page's layout after a drawing: every part says what it wants to know,
 * and all of it is read together once the drawing is in the document, before it is painted. A part
 * that reads by itself makes the browser work the whole page out again after each write (#9038). */
export function readLayout(read: Read): () => void {
  if (!trial('pass')) {
    read()?.();
    return () => {};
  }
  if (!waiting.size) queueMicrotask(pass);
  waiting.add(read);
  return () => void waiting.delete(read);
}
