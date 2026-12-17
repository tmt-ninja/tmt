import { readdirSync, readFileSync } from 'node:fs';
type Sample = { name: string; source: string; layout: 'column' | 'full'; capture?: string };

export const references: Sample[] = ['layout', 'components'].flatMap((name) => {
  const text = readFileSync(
    new URL(`../../../skills/tmt-colab/references/${name}.md`, import.meta.url),
    'utf8',
  );
  return text
    .split('```html\n')
    .slice(1)
    .map((block, index) => ({
      name: `${name}.md #${index + 1}`,
      source: block.split('```')[0],
      layout: 'column' as const,
    }));
});

// A template names its layout on its first line; `page create --template` sets that layout, puts
// the page-style starter (without its body frame rule) where `{{style}}` stands and a fresh UUID
// where each `{{uuid:NAME}}` stands. These frozen fixture inputs preserve that markup coverage.
const pageStyle = readFileSync(
  new URL('../../../skills/tmt-colab/references/page-style.md', import.meta.url),
  'utf8',
);
const baseStyle = pageStyle
  .split('<!-- BEGIN generated page style -->')[1]
  .split('```html\n')[1]
  .split('```')[0]
  .replace('    max-width: 1280px;\n    margin: 0 auto;\n    padding: 16px;\n', '')
  .trimEnd();
const templateDirectory = new URL('./fixtures/page-templates/', import.meta.url);
export const templates: Sample[] = readdirSync(templateDirectory)
  .filter((file) => file.endsWith('.html.txt'))
  .sort()
  .map((file) => {
    const text = readFileSync(new URL(file, templateDirectory), 'utf8').replace(
      '{{style}}',
      () => baseStyle,
    );
    const names = [...new Set([...text.matchAll(/\{\{uuid:([a-z-]+)\}\}/g)].map((m) => m[1]))];
    const source = names.reduce(
      (rendered, name, index) =>
        rendered.replaceAll(`{{uuid:${name}}}`, `00000000-0000-4000-8000-00000000010${index}`),
      text,
    );
    const layout = /^<!-- layout: (column|full)\./.exec(text)?.[1] as 'column' | 'full';
    const name = file.replace(/\.html\.txt$/, '');
    return { name: `template ${name}`, source, layout, capture: name };
  });
