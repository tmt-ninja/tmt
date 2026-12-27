import { useContext, useLayoutEffect, useSyncExternalStore } from 'react';
import { accessEnd } from './access-end.js';
import { ShellHostSlot } from './colab-shell.js';
import { forgetPages } from './quick-switcher-source.js';
import { text } from './strings.js';
import type { PageTransport } from './transport.js';

/** Why the access ended, once it did. The shell around then names no machine and shows no pairing. */
export function useAccessEnd(transport: PageTransport): Error | undefined {
  const access = accessEnd(transport);
  const error = useSyncExternalStore(access.subscribe, access.error, access.error);
  const slot = useContext(ShellHostSlot);
  useLayoutEffect(() => {
    if (!error) return;
    forgetPages(transport);
    slot?.accessEnded?.();
    document.title = text.product;
  }, [error, slot, transport]);
  return error;
}
