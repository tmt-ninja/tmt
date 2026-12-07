import { peekRegistry } from './browser-store.js';
import { storedCatalog } from './registry-catalog.js';

/** A remote this browser registered: its alias and its door's origin. Display data only. */
export interface RegisteredDoor {
  readonly alias: string;
  readonly origin: string;
}

/**
 * The remotes this browser registered in Remote, for another app on this door to recognise their
 * links (#7354). It only reads: a missing store is never created, nothing is written, and a store
 * that is missing, blocked or invalid reads as none. It never throws. Its entries are another
 * machine's doors and grant nothing.
 */
export async function registeredDoors(): Promise<readonly RegisteredDoor[]> {
  try {
    const catalog = await storedCatalog(await peekRegistry());
    return catalog.entries.map((entry) => ({
      alias: entry.name,
      origin: new URL(entry.url).origin,
    }));
  } catch {
    return [];
  }
}
