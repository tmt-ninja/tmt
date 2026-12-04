import type { ReactNode } from 'react';
import { BrowserTopBar } from '@tmt/browser-ui/react';

/** The shell keeps the accessible route title; controls for the displayed document stay with it. */
export function DesignHeader({ actions, status }: { actions?: ReactNode; status?: ReactNode }) {
  return (
    <>
      <BrowserTopBar surface="flat" title={<h1 className="tmt-ui-visually-hidden">Design</h1>} />
      <div className="design-document-header">
        {status}
        {actions && <div className="design-header-actions">{actions}</div>}
      </div>
    </>
  );
}
