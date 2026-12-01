/**
 * The frame geometry the page lays its own chrome around (#7064). The frame owns these numbers:
 * `page-frame.css` sets the marker lane and the reading column, and the frame runtime draws a framed
 * page's 24px markers 4px after the column. `test/frame-geometry.test.ts` keeps these equal to them.
 */
export const FRAME_MARKER_LANE = 28;
export const FRAME_AUTHOR_COLUMN = 1280;
/** What a framed page's marker takes after its column: its 4px offset and its 24px button. */
export const FRAME_MARKER_FOOTPRINT = 4 + 24;
