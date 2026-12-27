import { useEffect, type RefObject } from 'react';

/** A new view, filter or sort (`key`) starts the list at its top. The table draws only the rows
 * near the viewport (DataTable `windowed`), so the whole list is passed at once. */
export function useListTop(scroller: RefObject<HTMLElement | null>, key: string): void {
  useEffect(() => {
    scroller.current?.scrollTo({ top: 0 });
  }, [scroller, key]);
}
