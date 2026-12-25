import { brandMarkInner } from './brand-mark-svg.js';

/** Ben's selected cat at a red terminal, generated from the chosen artwork (#9267). */
export interface BrandMarkProps {
  /** Rendered square size in px; the 16 px and 24 px drawings have fewer details. */
  size?: number;
  className?: string;
}

export function BrandMark({ size, className }: BrandMarkProps) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      className={className ? `tmt-brand-mark ${className}` : 'tmt-brand-mark'}
      viewBox="0 0 96 96"
      aria-hidden="true"
      width={size}
      height={size}
      // Trusted constant markup from the mark's single definition, never user input.
      dangerouslySetInnerHTML={{ __html: brandMarkInner(size) }}
    />
  );
}

/** Bold lowercase `tmt` with `terminal team` beneath, beside the mark. */
export function BrandLockup({ size = 48 }: { size?: number }) {
  return (
    <span className="tmt-brand-lockup" style={{ ['--tmt-brand-size' as string]: `${size}px` }}>
      <BrandMark size={size} />
      <span className="tmt-brand-lockup-words">
        <span className="tmt-brand-lockup-name">tmt</span>
        <span className="tmt-brand-lockup-tag">terminal team</span>
      </span>
    </span>
  );
}
