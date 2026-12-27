import { BrowserTopBar } from '@tmt/browser-ui/react';

/** The shell keeps the accessible route title. The document owns its controls and heading. */
export function DesignHeader() {
  return (
    <BrowserTopBar surface="flat" title={<h1 className="tmt-ui-visually-hidden">Design</h1>} />
  );
}
