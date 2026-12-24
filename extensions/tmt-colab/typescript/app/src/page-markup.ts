/** A page's source and its elements, parsed inertly when first asked for and once at most. Whoever
 * needs both passes this on rather than the source, so one mount reads its page once (#9038).
 * Readers only look: the document is shared. */
export interface PageMarkup {
  readonly source: string;
  readonly document: Document;
}

export function pageMarkup(source: string): PageMarkup {
  let parsed: Document | undefined;
  return {
    source,
    get document() {
      return (parsed ??= new DOMParser().parseFromString(source, 'text/html'));
    },
  };
}
