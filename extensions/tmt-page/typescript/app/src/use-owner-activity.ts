import { useEffect, useRef } from 'react';
import { addVisibilityListener, pageHidden, removeVisibilityListener } from './page-visibility.js';
import type { PageTransport } from './transport.js';
import { activityOwners, type WorkItem } from './work-home-model.js';

/** An owner without an answer is asked for again this soon, and at most so many times (#9811). */
const REASK_MS = 2_000;
const REASKS = 3;

/**
 * The owners' activity (decision on #6474, option a): one bounded batch on events that already
 * happen (opening, the tab becoming visible, a list re-read), and a few more only while a read
 * failed or left an owner out. The list answer never waits for it: when what it observed changed,
 * the list is read again and its rows show it.
 */
export function useOwnerActivity(
  transport: PageTransport,
  items: readonly WorkItem[],
  listed: unknown,
  reread: () => void,
) {
  const owners = activityOwners(items).join('\n');
  const seen = useRef<string>(undefined);
  // The list re-read this hook asks for must not ask again: only opening, the tab becoming visible
  // and a list re-read from elsewhere read activity (#6578 review).
  const own = useRef(false);
  /** How often it asked again for what the last read did not say, or `undefined`: it said all. */
  const missing = useRef<number>(undefined);
  useEffect(() => {
    const read = transport.workActivity;
    if (!read || !owners) return;
    const controller = new AbortController();
    let timer: number | undefined;
    const again = () => {
      window.clearTimeout(timer);
      const tries = missing.current;
      if (tries === undefined || tries >= REASKS) return;
      timer = window.setTimeout(() => {
        // A hidden tab reads when it is shown.
        if (!pageHidden()) run(tries + 1);
      }, REASK_MS);
    };
    const run = (tries = 0) => {
      window.clearTimeout(timer);
      void read(owners.split('\n'), controller.signal).then(
        (answer) => {
          if (controller.signal.aborted) return;
          missing.current = owners.split('\n').some((owner) => !answer[owner]) ? tries : undefined;
          again();
          // Only a changed state can change a list status; a working agent's newer activity time
          // alone is no reason to read the list again.
          const observed = JSON.stringify(
            Object.entries(answer)
              .map(([owner, row]) => [owner, row.state])
              .sort(),
          );
          if (observed === seen.current) return;
          seen.current = observed;
          own.current = true;
          reread();
        },
        () => {
          if (controller.signal.aborted) return;
          missing.current = tries;
          again();
        },
      );
    };
    if (own.current) {
      own.current = false;
      again();
    } else run();
    const onChange = () => {
      if (!pageHidden()) run();
    };
    addVisibilityListener(onChange);
    return () => {
      window.clearTimeout(timer);
      removeVisibilityListener(onChange);
      controller.abort();
    };
  }, [transport, owners, listed, reread]);
}
