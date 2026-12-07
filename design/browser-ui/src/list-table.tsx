import { createElement, type ReactNode } from 'react';
export type { ListTableColumn, ListTableRowData } from './list-table-host.js';

export function BrowserPageSubheader({
  title,
  count,
  subtitle,
  actions,
  headingLevel = 2,
}: {
  title: string;
  count?: number;
  subtitle?: string;
  actions?: ReactNode;
  headingLevel?: 2 | 3 | 4 | 5 | 6;
}) {
  return (
    <header className="tmt-ui-subheader">
      <div className="tmt-ui-subheader-text">
        {createElement(
          `h${headingLevel}`,
          null,
          title,
          count !== undefined && (
            <>
              {' '}
              <span className="tmt-ui-shell-count">{count}</span>
            </>
          ),
        )}
        {subtitle !== undefined && <p>{subtitle}</p>}
      </div>
      {actions !== undefined && <div className="tmt-ui-subheader-actions">{actions}</div>}
    </header>
  );
}
