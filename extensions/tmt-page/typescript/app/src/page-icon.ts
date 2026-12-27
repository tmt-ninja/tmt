/** The most UTF-8 bytes a page icon holds (#6997). Mirrors `ICON_BYTES` in page_state.rs. */
export const PAGE_ICON_BYTES = 32;

const regional = (c: number) => c >= 0x1f1e6 && c <= 0x1f1ff;
const skinTone = (c: number) => c >= 0x1f3fb && c <= 0x1f3ff;
const keycapBase = (c: number) => (c >= 0x30 && c <= 0x39) || c === 0x23 || c === 0x2a;
const SINGLE = new Set([
  0x3030, 0x303d, 0x3297, 0x3299, 0xa9, 0xae, 0x203c, 0x2049, 0x2122, 0x2139, 0x24c2, 0x2934,
  0x2935,
]);
function pictographic(c: number) {
  return (
    ((c >= 0x1f000 && c <= 0x1faff) ||
      (c >= 0x2600 && c <= 0x27bf) ||
      (c >= 0x2300 && c <= 0x23ff) ||
      (c >= 0x2b00 && c <= 0x2bff) ||
      (c >= 0x2194 && c <= 0x21aa) ||
      (c >= 0x25aa && c <= 0x25fe) ||
      SINGLE.has(c)) &&
    !regional(c) &&
    !skinTone(c)
  );
}

/**
 * A page icon (`meta.icon`, #6997) is one emoji: a pictographic character (optionally with VS16
 * and a skin tone), a ZWJ sequence of them, a regional-indicator flag pair, a keycap, or a black
 * flag with its subdivision tags. Mirrors `valid_icon` in page_state.rs; both read
 * `contracts/vectors/page-icon-v1.json`.
 */
export function validPageIcon(value: unknown): value is string {
  if (typeof value !== 'string' || value === '') return false;
  if (new TextEncoder().encode(value).length > PAGE_ICON_BYTES) return false;
  const points = [...value].map((part) => part.codePointAt(0)!);
  const [first, second, third] = points;
  if (points.length === 2 && regional(first) && regional(second)) return true;
  if (
    keycapBase(first) &&
    ((points.length === 3 && second === 0xfe0f && third === 0x20e3) ||
      (points.length === 2 && second === 0x20e3))
  )
    return true;
  if (
    points.length >= 3 &&
    first === 0x1f3f4 &&
    points.at(-1) === 0xe007f &&
    points.slice(1, -1).every((c) => c >= 0xe0020 && c <= 0xe007e)
  )
    return true;
  let at = 0;
  for (;;) {
    if (at >= points.length || !pictographic(points[at])) return false;
    at += 1;
    if (points[at] === 0xfe0f) at += 1;
    if (at < points.length && skinTone(points[at])) at += 1;
    if (at === points.length) return true;
    if (points[at] !== 0x200d) return false;
    at += 1;
  }
}
