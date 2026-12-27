import { useSyncExternalStore, type ComponentProps } from 'react';
import type { SlotPlaces } from '../inline-slots.js';

/** The box of one card over its space in the page's frame. A move draws only this box again. */
export function InlineSlotBox({
  as: Box = 'div',
  id,
  places,
  ...props
}: Omit<ComponentProps<'div'>, 'id' | 'style'> & {
  as?: 'div' | 'section';
  id: string;
  places: SlotPlaces;
}) {
  const place = useSyncExternalStore(places.subscribe, () => places.get(id));
  return (
    <Box
      {...props}
      data-inline-slot={id}
      style={{
        display: place?.hidden ? 'none' : undefined,
        top: place?.top ?? 0,
        left: place?.left,
        width: place?.width,
      }}
    />
  );
}
