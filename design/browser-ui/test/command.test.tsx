import { expect, it } from 'vite-plus/test';
import { renderToStaticMarkup } from 'react-dom/server';
import { BrowserCommand } from '../src/react.js';

it('keeps command bytes literal and one host feedback announcement without embedding copy behavior', () => {
  const html = renderToStaticMarkup(
    <BrowserCommand
      text={'tmt result "<id>"\n# café'}
      action={
        <button type="button" className="tmt-ui-command-copy">
          Copy
        </button>
      }
      feedback="Copied."
    />,
  );
  expect(html).toContain('&lt;id&gt;');
  expect(html).toContain('\n# café');
  expect(html.match(/role="status"/g)).toHaveLength(1);
  expect(html).toContain('class="tmt-ui-command-feedback"');
  expect(html).not.toContain('onclick');
});

it('keeps a word with dashes whole and leaves the command text as it is', () => {
  const command = 'tmt remote members invite Phone --role owner --confirm';
  const html = renderToStaticMarkup(<BrowserCommand text={command} />);
  const code = /<code>(.*)<\/code>/.exec(html)![1]!;
  expect(code.replace(/<[^>]+>/g, '')).toBe(command);
  expect(
    [...code.matchAll(/<span style="display:inline-block[^>]*>([^<]*)</g)].map((m) => m[1]),
  ).toEqual(['--role', '--confirm']);
});
