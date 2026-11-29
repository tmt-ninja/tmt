import { useCallback, useSyncExternalStore } from 'react';

/** Whether the shell shows a wide screen's side menu, which is always the collapsed rail (#6833,
 * #6997): the page's outline becomes a strip and the bar leads with the way back. The mounted Colab
 * module reads its host's shell; Colab's own app reads the page's shell. */
export function useRailCollapsed(shell?: Element): boolean {
  // The mounted Colab module and the host have separate copies of the shell module, so read the
  // applied state on the element rather than a module's own.
  const target = useCallback(
    () => shell ?? document.querySelector('.tmt-ui-shell') ?? undefined,
    [shell],
  );
  const read = useCallback(() => target()?.getAttribute('data-rail') === 'collapsed', [target]);
  const subscribe = useCallback(
    (notify: () => void) => {
      const observer = new MutationObserver(notify);
      const watched = { attributes: true, attributeFilter: ['data-rail'] };
      // Without a host's shell, the page's own may mount or change width later: watch the page.
      if (shell) observer.observe(shell, watched);
      else observer.observe(document.body, { ...watched, childList: true, subtree: true });
      return () => observer.disconnect();
    },
    [shell],
  );
  return useSyncExternalStore(subscribe, read, () => false);
}
