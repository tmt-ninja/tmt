import { useEffect, useState } from 'react';
import type { AskBinding, PageAsk } from './ask-panel.js';
import type { ThreadView } from './thread-records.js';
import type { PageTransport } from './transport.js';
import type { ThreadBinding } from './thread-store.js';

/**
 * The Chat of the Work page a page is under (#7314): its threads, asks and writers from a second
 * page binding that lives only while the page that opened it does. `unavailable` when the viewer
 * cannot open it or cannot write its discussion: Chat then stays on the page's own thread.
 */
export type WorkChat =
  | { state: 'opening' }
  | { state: 'unavailable' }
  | {
      state: 'ready';
      title: string;
      threads: readonly ThreadView[];
      asks: readonly PageAsk[];
      ask?: AskBinding;
      discussion: ThreadBinding;
    };

export function useWorkChat(
  transport: PageTransport,
  workPageId: string | undefined,
): WorkChat | undefined {
  const [chat, setChat] = useState<WorkChat>();
  useEffect(() => {
    setChat(workPageId ? { state: 'opening' } : undefined);
    if (!workPageId) return;
    const abort = new AbortController();
    let close: (() => void) | undefined;
    transport.page(workPageId, abort.signal).then(
      (snapshot) => {
        const binding = snapshot.binding;
        if (abort.signal.aborted) {
          binding?.close();
          return;
        }
        if (!binding?.discussion) {
          binding?.close();
          setChat({ state: 'unavailable' });
          return;
        }
        const discussion = binding.discussion;
        const unsubscribe = binding.subscribe(
          (view) =>
            setChat({
              state: 'ready',
              title: view.title || snapshot.title,
              threads: view.threads ?? [],
              asks: view.asks ?? [],
              ...(binding.ask ? { ask: binding.ask } : {}),
              discussion,
            }),
          () => setChat({ state: 'unavailable' }),
        );
        close = () => {
          unsubscribe();
          binding.close();
        };
      },
      () => {
        if (!abort.signal.aborted) setChat({ state: 'unavailable' });
      },
    );
    // The second binding closes with the route that opened it, or when the Work page changes.
    return () => {
      abort.abort();
      close?.();
    };
  }, [transport, workPageId]);
  return chat;
}
