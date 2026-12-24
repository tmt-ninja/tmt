import { classify, type FailureCause } from './connection-state.js';

/** The machine itself said that this device may not open the space any more. */
const REMOVED: readonly FailureCause[] = ['revoked', 'unpaired', 'expired'];

export const isRemoved = (error: unknown): boolean =>
  error instanceof Error && REMOVED.includes(classify(error).cause);

/**
 * Leave nothing of the space on a device that was removed (#8762). Only a new document lets go of
 * everything at once: the page, its open panels, the tabs and what they hold. It is out of sight
 * before that, and the document that follows says how to pair again.
 */
export function leaveSpace(reload = () => location.reload()): void {
  document.documentElement.style.setProperty('display', 'none', 'important');
  document.title = 'tmt';
  // No question about unsent input holds the page: there is nobody left to send it to.
  window.addEventListener('beforeunload', (event) => event.stopImmediatePropagation(), {
    capture: true,
  });
  reload();
}
