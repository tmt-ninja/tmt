/** What the bare frame leaves out; style.css hides the same parts under `data-machine-asked`. */
const COVERED = [
  'body > :not(.tmt-ui-shell)',
  '.tmt-ui-shell > :not(.tmt-ui-shell-content, .tmt-ui-shell-open)',
  '.tmt-ui-shell-content > :not(.tmt-ui-shell-bar)',
  '.tmt-ui-shell-bar > :not(.tmt-ui-topbar)',
  '.tmt-ui-topbar :is(.tmt-ui-topbar-lead, .tmt-ui-topbar-title, .tmt-ui-topbar-controls)',
].join();

/**
 * Every tab follows the pairing: only the page's bare frame until the machine answered
 * (machine-watch.ts). An inert part loses the focus, so the caret goes back with the page.
 */
export function machineCover(): (covered: boolean) => void {
  let uncover: (() => void) | undefined;
  return (covered) => {
    if (covered === !!uncover) return;
    if (!covered) return uncover!();
    const focused = document.activeElement;
    const selection = document.getSelection();
    const { anchorNode, anchorOffset = 0, focusNode, focusOffset = 0 } = selection ?? {};
    const parts = [...document.querySelectorAll(COVERED)].filter(
      (part) => !part.hasAttribute('inert'),
    );
    document.documentElement.toggleAttribute('data-machine-asked', true);
    for (const part of parts) part.toggleAttribute('inert', true);
    uncover = () => {
      uncover = undefined;
      document.documentElement.removeAttribute('data-machine-asked');
      for (const part of parts) part.removeAttribute('inert');
      // Only a caret that the cover took goes back; the person may have moved on to the pill.
      if (
        !(focused instanceof HTMLElement) ||
        !parts.some((part) => part.contains(focused)) ||
        ![null, document.body, focused].includes(document.activeElement as HTMLElement | null)
      )
        return;
      focused.focus({ preventScroll: true });
      if (anchorNode?.isConnected && focusNode?.isConnected && focused.contains(anchorNode))
        try {
          selection!.setBaseAndExtent(anchorNode, anchorOffset, focusNode, focusOffset);
        } catch {
          // The text changed meanwhile: the browser's own place for the caret stands.
        }
    };
  };
}
