import { busyArc, busyFrames, browserUiClasses as c } from './static';

export { busyFrames };

/** Decorative single arc. The host names the busy state. */
export function BusyMark({ className }: { className?: string }) {
  return (
    <span className={className ? `${c.busyMark} ${className}` : c.busyMark} aria-hidden="true">
      <svg viewBox="0 0 16 16">
        <path className={c.busyDot} d={busyArc} />
      </svg>
    </span>
  );
}
