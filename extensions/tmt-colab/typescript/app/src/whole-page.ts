/** The pages on screen whose last blocks are still to be drawn (#9038). */
const unfinished = new Set<() => void>();
/** A page says here how to draw all it has left; the answer takes that back. */
export function unfinishedPage(finish: () => void): () => void {
  unfinished.add(finish);
  return () => void unfinished.delete(finish);
}
/** Draws every block now. Whoever goes to one block by its id asks for this first: the block may
 * not be in the document yet. It costs nothing once a page is whole. */
export function drawWholePage() {
  for (const finish of [...unfinished]) finish();
}
