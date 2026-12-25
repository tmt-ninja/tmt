/** Only a local fragment reference can survive diagram styling. */
export const EXTERNAL_DIAGRAM_STYLE = /@import|expression\(|url\(\s*['"]?(?!#)/i;

/** Use CSSOM for Mermaid's generated rules under the app's style-src policy. Only rules scoped
 * inside this SVG are adopted, and the caller owns their lifetime. */
export function adoptDiagramRules(drawing: SVGElement, css: string): () => void {
  if (!css || !/^[a-z][\w-]*$/i.test(drawing.id) || EXTERNAL_DIAGRAM_STYLE.test(css))
    return () => {};
  const doc = drawing.ownerDocument;
  // A document adopts only a sheet made in its own window.
  const sheet = new (doc.defaultView ?? window).CSSStyleSheet();
  const parsed = new CSSStyleSheet();
  parsed.replaceSync(css);
  const id = `#${drawing.id}`;
  // Restrict each selector's subject to this SVG without requiring CSS @scope. Mermaid's own start at
  // its id and go down, so they are inside already. As written the browser asks them only of the few
  // elements they can match; restricted, of every element of the page, for each diagram (#9038).
  const inside = `:where(${id}, ${id} *)`;
  const own = new RegExp(`^${id}(?:$|\\s*>|\\s+[^\\s+~>])`);
  const restricted = (selector: string) =>
    selector.split(',').every((part) => own.test(part.trim()))
      ? selector
      : `:is(${selector})${inside}`;
  for (const rule of parsed.cssRules) {
    if (rule instanceof CSSStyleRule)
      sheet.insertRule(
        `${restricted(rule.selectorText)} { ${rule.style.cssText} }`,
        sheet.cssRules.length,
      );
  }
  doc.adoptedStyleSheets = [...doc.adoptedStyleSheets, sheet];
  return () => {
    doc.adoptedStyleSheets = doc.adoptedStyleSheets.filter((entry) => entry !== sheet);
  };
}

/** Mount only markup returned by the SVG cleaner. Parsed style attributes are inert until their
 * DOM CSS declarations are copied as properties, which the app's policy allows. */
export function mountDiagram(host: HTMLElement, svg: string) {
  const template = host.ownerDocument.createElement('template');
  template.innerHTML = svg;
  const drawing = template.content.querySelector('svg');
  if (!drawing) return;
  const styles = [...drawing.querySelectorAll('style')];
  const css = styles.map((style) => style.textContent ?? '').join('\n');
  styles.forEach((style) => style.remove());
  const styled = [...drawing.querySelectorAll<SVGElement>('[style]')];
  if (drawing.hasAttribute('style')) styled.unshift(drawing);
  const parser = new CSSStyleSheet();
  parser.insertRule('* {}');
  const declarations = (parser.cssRules[0] as CSSStyleRule).style;
  for (const node of styled) {
    // CSP leaves the attribute text in the template but can block its CSSStyleDeclaration.
    declarations.cssText = node.getAttribute('style') ?? '';
    node.removeAttribute('style');
    for (const name of declarations) {
      const value = declarations.getPropertyValue(name);
      if (!EXTERNAL_DIAGRAM_STYLE.test(value))
        node.style.setProperty(name, value, declarations.getPropertyPriority(name));
    }
  }
  host.replaceChildren(template.content);
  const release = adoptDiagramRules(drawing, css);
  return {
    drawing,
    clear: () => {
      release();
      host.replaceChildren();
    },
  };
}
