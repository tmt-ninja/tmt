import { createRoot } from 'react-dom/client';
import { BrowserAction } from '@tmt/browser-ui/react';
import { Button, UiTheme } from '@tmt/browser-ui/ui';

const buttons = ['default', 'destructive', 'outline', 'secondary', 'ghost', 'link'] as const;
const actions = ['primary', 'secondary', 'text', 'ghost', 'destructive'] as const;

function Buttons() {
  return (
    <>
      {buttons.map((variant) => (
        <p key={variant} data-buttons={`Button ${variant}`}>
          <Button variant={variant}>Ready</Button>{' '}
          <Button variant={variant} busy busyLabel="Busy" />{' '}
          <Button variant={variant} disabled>
            Disabled
          </Button>{' '}
          <Button variant={variant} asChild>
            <a href="#link" onClick={(event) => event.preventDefault()}>
              Link
            </a>
          </Button>
        </p>
      ))}
      {actions.map((variant) => (
        <p key={variant} data-buttons={`BrowserAction ${variant}`}>
          <BrowserAction type="button" variant={variant} label="Ready" onActivate={() => {}} />{' '}
          <BrowserAction type="button" variant={variant} label="Busy" busy onActivate={() => {}} />{' '}
          <BrowserAction
            type="button"
            variant={variant}
            label="Disabled"
            disabled
            onActivate={() => {}}
          />
        </p>
      ))}
    </>
  );
}

/** Every variant of the two shared buttons, on the page and in a block that is selected. */
export function mount() {
  const host = document.body.appendChild(document.createElement('main'));
  createRoot(host).render(
    <UiTheme>
      <section aria-label="page">
        <Buttons />
      </section>
      <section
        aria-label="selected block"
        className="tmt-block"
        data-selected
        data-chosen="surface"
      >
        <Buttons />
      </section>
    </UiTheme>,
  );
}
