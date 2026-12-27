import { useCallback, useEffect, useState } from 'react';
import type { ThreadFilter } from './comments-listing.js';

const KEY = 'colab.comments.filter';
function read(): ThreadFilter {
  try {
    const value = localStorage.getItem(KEY);
    if (value === 'open' || value === 'needs' || value === 'resolved' || value === 'all')
      return value;
    return localStorage.getItem('colab.comments.showResolved') === '1' ? 'all' : 'open';
  } catch {
    return 'open';
  }
}
/** A device-local viewing preference, never synced page data or authority. */
export function useThreadFilter(viewingThread: boolean) {
  const [filter, setFilter] = useState(read);
  // A link can reveal a filtered-out thread without choosing All for future visits (#7572).
  const [revealing, setRevealing] = useState(false);
  const reveal = useCallback(() => setRevealing(true), []);
  useEffect(() => {
    if (!viewingThread) setRevealing(false);
  }, [viewingThread]);
  const set = useCallback((next: ThreadFilter) => {
    setRevealing(false);
    setFilter(next);
    try {
      localStorage.setItem(KEY, next);
    } catch {
      /* Holds for this visit only. */
    }
  }, []);
  return [viewingThread && revealing ? 'all' : filter, set, reveal] as const;
}
